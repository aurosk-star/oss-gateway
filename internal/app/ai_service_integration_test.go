//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	s3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
	"oneimg/ent/s3multipartupload"
	"oneimg/ent/s3object"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	entrepository "oneimg/internal/repository/ent"
	"oneimg/internal/service"
)

type aiFixture struct {
	app              *App
	endpoint, bucket string
	key              aiCredential
	rotate           func()
}

type aiCredential struct {
	domain.S3Credential
	SecretKey string `json:"secret_key"`
}

func startAIStorage(t *testing.T) aiFixture {
	t.Helper()
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	t.Setenv("S3_LISTEN_ADDR", "127.0.0.1:19000")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = app.Close() })
	admin := loginCookie(t, app.Handler(), cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	server := httptest.NewServer(app.S3Handler())
	t.Cleanup(server.Close)
	settings := entrepository.NewAuthSettingsRepository(app.entClient)
	original, err := settings.Get(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Update(t.Context(), func(s *domain.AuthSettings) error {
		s.FileUploadAllowedTypes = "*"
		s.FileUploadMaxSize = domain.MaxFileUploadSize
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := settings.Update(context.WithoutCancel(t.Context()), func(s *domain.AuthSettings) error {
			s.FileUploadAllowedTypes = original.FileUploadAllowedTypes
			s.FileUploadMaxSize = original.FileUploadMaxSize
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	name, key, rotate := addAIBucket(t, app, admin, true)
	return aiFixture{app: app, endpoint: server.URL, bucket: name, key: key, rotate: rotate}
}

func addAIBucket(t *testing.T, app *App, admin *http.Cookie, write bool) (string, aiCredential, func()) {
	t.Helper()
	name := "ai-" + uuid.NewString()
	var bucket domain.S3Bucket
	readAIResponse(t, performAppRequest(t, app.Handler(), http.MethodPost, "/api/s3/buckets", fmt.Sprintf(`{"name":%q,"storage_bucket_id":1}`, name), admin), 200, &bucket)
	t.Cleanup(func() {
		ctx := context.WithoutCancel(t.Context())
		// Retire objects through the normal repository, then sweep their storage.
		repo := entrepository.NewS3Objects(app.entClient)
		for _, key := range app.entClient.S3Object.Query().Where(s3object.S3BucketIDEQ(bucket.ID)).AllX(ctx) {
			if _, err := repo.DeleteObject(ctx, bucket.OwnerID, bucket, key.Key, "", time.Now()); err != nil {
				t.Error(err)
			}
		}
		cleanupAIStorage(t, app)
		if err := repo.SetBucketEnabled(ctx, bucket.OwnerID, bucket.ID, false); err != nil {
			t.Error(err)
		}
		if err := repo.DeleteBucket(ctx, bucket.OwnerID, bucket.ID); err != nil {
			t.Error(err)
		}
	})
	var key aiCredential
	issue := func(replace int) {
		body := fmt.Sprintf(`{"label":"AI contract","bucket_id":%d,"read":true,"write":%t,"delete":false,"replace_id":%d}`, bucket.ID, write, replace)
		readAIResponse(t, performAppRequest(t, app.Handler(), http.MethodPost, "/api/s3/credentials", body, admin), 200, &key)
	}
	issue(0)
	return name, key, func() { issue(key.ID) }
}

func (f aiFixture) sdk(key aiCredential) *s3.Client {
	return s3.New(s3.Options{Region: "us-east-1", BaseEndpoint: &f.endpoint, UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(key.AccessKey, key.SecretKey, "")})
}

func TestAIServiceContract(t *testing.T) {
	f := startAIStorage(t)
	ctx := t.Context()
	client := f.sdk(f.key)
	put := func(key, data string) error {
		_, err := client.PutObject(ctx, &s3.PutObjectInput{Bucket: &f.bucket, Key: &key, Body: strings.NewReader(data), IfNoneMatch: aws.String("*")})
		return err
	}
	read := func(key, span string) string {
		var byteRange *string
		if span != "" {
			byteRange = &span
		}
		obj, err := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &f.bucket, Key: &key, Range: byteRange})
		if err != nil {
			t.Fatal(err)
		}
		defer obj.Body.Close()
		data, err := io.ReadAll(obj.Body)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	contest := func(key string, writes ...func() error) int {
		out := make(chan struct {
			i   int
			err error
		}, len(writes))
		start := make(chan struct{})
		for i, write := range writes {
			go func() {
				<-start
				out <- struct {
					i   int
					err error
				}{i, write()}
			}()
		}
		close(start)
		winner := -1
		for range writes {
			r := <-out
			if r.err == nil {
				if winner >= 0 {
					t.Fatal("both conditional writes succeeded")
				}
				winner = r.i
			} else {
				requireS3ErrorCode(t, r.err, "PreconditionFailed")
			}
		}
		if winner < 0 || read(key, "") != []string{"first", "second"}[winner] {
			t.Fatal("conditional winner mismatch")
		}
		return winner
	}
	contest("put.txt", func() error { return put("put.txt", "first") }, func() error { return put("put.txt", "second") })
	key := "multipart.txt"
	complete := func(data string) *s3.CompleteMultipartUploadInput {
		u, err := client.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &f.bucket, Key: &key})
		if err != nil {
			t.Fatal(err)
		}
		part, err := client.UploadPart(ctx, &s3.UploadPartInput{Bucket: &f.bucket, Key: &key, UploadId: u.UploadId, PartNumber: aws.Int32(1), Body: bytes.NewReader([]byte(data))})
		if err != nil {
			t.Fatal(err)
		}
		return &s3.CompleteMultipartUploadInput{Bucket: &f.bucket, Key: &key, UploadId: u.UploadId, IfNoneMatch: aws.String("*"), MultipartUpload: &types.CompletedMultipartUpload{Parts: []types.CompletedPart{{PartNumber: aws.Int32(1), ETag: part.ETag}}}}
	}
	inputA, inputB := complete("first"), complete("second")
	winner := contest(key, func() error { _, err := client.CompleteMultipartUpload(ctx, inputA); return err }, func() error { _, err := client.CompleteMultipartUpload(ctx, inputB); return err })
	winnerInput := []*s3.CompleteMultipartUploadInput{inputA, inputB}[winner]
	if _, err := client.CompleteMultipartUpload(ctx, winnerInput); err != nil {
		t.Fatal(err)
	}
	if got := read(key, "bytes=0-1"); got != "fi" && got != "se" {
		t.Fatalf("Range got %q", got)
	}
	if head, err := client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &f.bucket, Key: &key}); err != nil || aws.ToInt64(head.ContentLength) < 5 {
		t.Fatalf("HEAD: %v", err)
	}
	page, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &f.bucket, MaxKeys: aws.Int32(1)})
	if err != nil || page.NextContinuationToken == nil || len(page.Contents) != 1 {
		t.Fatalf("first page: %v", err)
	}
	next, err := client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &f.bucket, ContinuationToken: page.NextContinuationToken})
	if err != nil || len(next.Contents) != 1 || *page.Contents[0].Key == *next.Contents[0].Key {
		t.Fatalf("second page: %v", err)
	}
	aborted := complete("aborted")
	if _, err := client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: &f.bucket, Key: &key, UploadId: aborted.UploadId}); err != nil {
		t.Fatal(err)
	}
	_, err = client.CompleteMultipartUpload(ctx, aborted)
	requireS3ErrorCode(t, err, "NoSuchUpload")
	// Abort the losing upload and verify reservations are released.
	loser := []*s3.CompleteMultipartUploadInput{inputA, inputB}[1-winner]
	if _, err := client.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: &f.bucket, Key: &key, UploadId: loser.UploadId}); err != nil {
		t.Fatal(err)
	}
	ids := []string{*inputA.UploadId, *inputB.UploadId, *aborted.UploadId}
	reserved, err := f.app.entClient.S3MultipartUpload.Query().Where(s3multipartupload.IDIn(ids...), s3multipartupload.ReservedSizeGT(0)).Exist(ctx)
	if err != nil || reserved {
		t.Fatalf("multipart reservation was not released: %v", err)
	}
	quota := int64(len(read("put.txt", "")) + len(read(key, "")))
	f.app.entClient.User.UpdateOneID(f.key.OwnerID).SetQuotaBytes(quota).SaveX(ctx)
	quotaErr := put("over-quota.txt", "x")
	f.app.entClient.User.UpdateOneID(f.key.OwnerID).ClearQuotaBytes().SaveX(ctx)
	requireS3ErrorCode(t, quotaErr, "QuotaExceeded")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.app.Handler(), cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	other, readKey, _ := addAIBucket(t, f.app, admin, false)
	_, err = client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &other})
	if err == nil {
		t.Fatal("cross-bucket list succeeded")
	}
	_, err = f.sdk(readKey).PutObject(ctx, &s3.PutObjectInput{Bucket: &other, Key: &key, Body: strings.NewReader("wrong")})
	requireS3ErrorCode(t, err, "AccessDenied")
	link, err := s3.NewPresignClient(client).PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &f.bucket, Key: &key})
	if err != nil {
		t.Fatal(err)
	}
	f.rotate()
	_, err = client.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &f.bucket})
	requireS3ErrorCode(t, err, "InvalidAccessKeyId")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked link got %d", resp.StatusCode)
	}
}

func cleanupAIStorage(t *testing.T, app *App) {
	t.Helper()
	files := service.NewPrivateFiles(entrepository.NewPrivateFiles(app.entClient), nil, app.objects, app.storage, nil, time.Now)
	if err := files.Sweep(context.WithoutCancel(t.Context())); err != nil {
		t.Error(err)
	}
}

func readAIResponse(t *testing.T, response *httptest.ResponseRecorder, status int, target any) {
	t.Helper()
	if response.Code != status {
		t.Fatalf("got status %d, want %d", response.Code, status)
	}
	var envelope struct{ Data json.RawMessage }
	if json.Unmarshal(response.Body.Bytes(), &envelope) != nil || json.Unmarshal(envelope.Data, target) != nil {
		t.Fatal("could not decode the storage configuration response")
	}
}
