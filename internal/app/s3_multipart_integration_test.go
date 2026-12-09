//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdk "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/google/uuid"

	"oneimg/ent/s3credential"
	"oneimg/ent/s3multipartblob"
	"oneimg/ent/s3multipartpart"
	"oneimg/ent/s3multipartupload"
	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	entrepository "oneimg/internal/repository/ent"
)

func TestS3MultipartDurableLifecycle(t *testing.T) {
	ctx := t.Context()
	t.Setenv("S3_LISTEN_ADDR", "127.0.0.1:19000")
	t.Setenv("METRICS_TOKEN", "isolated-integration-metrics-token")
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = application.Close() }()

	admin := loginCookie(t, application.Handler(), cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	settingsRepo := entrepository.NewAuthSettingsRepository(application.entClient)
	originalSettings, err := settingsRepo.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := settingsRepo.Update(ctx, func(settings *domain.AuthSettings) error {
		settings.FileUploadMaxSize = domain.MaxFileUploadSize
		settings.FileUploadAllowedTypes = "*"
		settings.DefaultStorageID = domain.LocalBucketID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = entrepository.NewAuthSettingsRepository(application.entClient).Update(ctx, func(settings *domain.AuthSettings) error {
			settings.FileUploadMaxSize = originalSettings.FileUploadMaxSize
			settings.FileUploadAllowedTypes = originalSettings.FileUploadAllowedTypes
			settings.DefaultStorageID = originalSettings.DefaultStorageID
			return nil
		})
	}()

	badName := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/buckets", `{"name":"测试"}`, admin)
	if badName.Code != http.StatusBadRequest || !strings.Contains(badName.Body.String(), "小写字母") {
		t.Fatalf("invalid bucket name should explain format: %d %s", badName.Code, badName.Body)
	}
	bucketName := "multipart-" + uuid.NewString()
	bucketResponse := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/buckets",
		fmt.Sprintf(`{"name":%q}`, bucketName), admin)
	var bucket struct{ Data domain.S3Bucket }
	if err := json.Unmarshal(bucketResponse.Body.Bytes(), &bucket); err != nil || bucketResponse.Code != http.StatusOK {
		t.Fatalf("create S3 bucket = %d, %v, %s", bucketResponse.Code, err, bucketResponse.Body)
	}
	if bucket.Data.StorageBucketID != domain.LocalBucketID {
		t.Fatalf("omitted storage source bound to %d, want %d", bucket.Data.StorageBucketID, domain.LocalBucketID)
	}
	defer func() {
		client := application.entClient
		uploads, _ := client.S3MultipartUpload.Query().Where(s3multipartupload.S3BucketIDEQ(bucket.Data.ID)).IDs(ctx)
		_, _ = client.S3MultipartPart.Delete().Where(s3multipartpart.UploadIDIn(uploads...)).Exec(ctx)
		_, _ = client.S3MultipartUpload.Delete().Where(s3multipartupload.IDIn(uploads...)).Exec(ctx)
		_, _ = client.S3Credential.Delete().Where(s3credential.BucketIDEQ(bucket.Data.ID)).Exec(ctx)
		_ = client.S3Bucket.DeleteOneID(bucket.Data.ID).Exec(ctx)
	}()
	keyResponse := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/credentials",
		fmt.Sprintf(`{"label":"multipart test","bucket_id":%d,"read":true,"write":true,"delete":true}`, bucket.Data.ID), admin)
	var credential struct {
		Data struct {
			domain.S3Credential
			SecretKey string `json:"secret_key"`
		}
	}
	if err := json.Unmarshal(keyResponse.Body.Bytes(), &credential); err != nil || keyResponse.Code != http.StatusOK || credential.Data.SecretKey == "" {
		t.Fatalf("create S3 credential = %d, %v", keyResponse.Code, err)
	}
	newClient := func() (*sdk.Client, *httptest.Server) {
		t.Helper()
		if application.S3Handler() == nil {
			t.Fatal("S3 handler missing")
		}
		server := httptest.NewServer(application.S3Handler())
		client := sdk.New(sdk.Options{
			Region: "us-east-1", BaseEndpoint: aws.String(server.URL), UsePathStyle: true,
			Credentials: credentials.NewStaticCredentialsProvider(credential.Data.AccessKey, credential.Data.SecretKey, ""),
		})
		return client, server
	}
	client, server := newClient()
	defer func() { server.Close() }()
	if _, err := client.ListBuckets(ctx, &sdk.ListBucketsInput{}); err != nil {
		t.Fatalf("initial S3 key authentication: %v", err)
	}
	issueBody := fmt.Sprintf(`{"label":"multipart test","bucket_id":%d,"read":true,"write":true,"delete":true`, bucket.Data.ID)
	duplicate := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/credentials", issueBody+"}", admin)
	if duplicate.Code != http.StatusConflict {
		t.Fatalf("duplicate issue: got %d, want 409", duplicate.Code)
	}
	initial := application.entClient.S3Credential.GetX(ctx, credential.Data.ID)
	legacyKey := "OH" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:24])
	legacy := application.entClient.S3Credential.Create().SetOwnerID(initial.OwnerID).SetBucketID(initial.BucketID).
		SetLabel("legacy").SetAccessKey(legacyKey).SetSecretCiphertext(initial.SecretCiphertext).
		SetAllowRead(true).SetAllowWrite(false).SetAllowDelete(false).SaveX(ctx)
	rotationBody := fmt.Sprintf(`%s,"replace_id":%d}`, issueBody, legacy.ID)
	rotation := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/credentials", rotationBody, admin)
	oldClient := client
	if err := json.Unmarshal(rotation.Body.Bytes(), &credential); err != nil || rotation.Code != http.StatusOK || credential.Data.SecretKey == "" {
		t.Fatalf("rotate S3 credential: %d, %v", rotation.Code, err)
	}
	stale := performAppRequest(t, application.Handler(), http.MethodPost, "/api/s3/credentials", rotationBody, admin)
	if stale.Code != http.StatusConflict {
		t.Fatalf("stale rotation: got %d, want 409", stale.Code)
	}
	_, err = oldClient.ListBuckets(ctx, &sdk.ListBucketsInput{})
	requireS3ErrorCode(t, err, "InvalidAccessKeyId")
	if !application.entClient.S3Credential.GetX(ctx, legacy.ID).Revoked {
		t.Fatal("legacy key was left active after rotation")
	}
	server.Close()
	client, server = newClient()
	if _, err := client.ListBuckets(ctx, &sdk.ListBucketsInput{}); err != nil {
		t.Fatalf("rotated S3 key authentication: %v", err)
	}
	objectKey := "目录/分片 + %.bin"
	create := func(key string) *string {
		t.Helper()
		result, err := client.CreateMultipartUpload(ctx, &sdk.CreateMultipartUploadInput{
			Bucket: &bucketName, Key: &key, ContentType: aws.String("application/octet-stream"),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.UploadId
	}
	upload := func(key string, uploadID *string, number int32, data []byte) (*sdk.UploadPartOutput, error) {
		t.Helper()
		return client.UploadPart(ctx, &sdk.UploadPartInput{
			Bucket: &bucketName, Key: &key, UploadId: uploadID, PartNumber: &number, Body: bytes.NewReader(data),
		})
	}
	reserved := func(uploadID *string) int64 {
		t.Helper()
		return application.entClient.S3MultipartUpload.GetX(ctx, *uploadID).ReservedSize
	}

	uploadID := create(objectKey)
	const minimumPart = 5 << 20
	before := bytes.Repeat([]byte("a"), minimumPart+9)
	replacement := bytes.Repeat([]byte("b"), minimumPart)
	partOne, err := upload(objectKey, uploadID, 1, before)
	if err != nil {
		t.Fatal(err)
	}
	newPartOne, err := upload(objectKey, uploadID, 1, replacement)
	if err != nil || aws.ToString(partOne.ETag) == aws.ToString(newPartOne.ETag) || reserved(uploadID) != int64(len(replacement)) {
		t.Fatalf("part replacement did not change content and reserved storage, error = %v", err)
	}
	stage := application.entClient.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(*uploadID)).OnlyX(ctx)
	if len(stage.Ciphertext) != 0 {
		t.Fatal("new multipart ciphertext persisted in PostgreSQL")
	}
	stagingDir := filepath.Join(cfg.LocalStorageRoot, "s3-multipart")
	files, err := os.ReadDir(stagingDir)
	if err != nil || len(files) == 0 {
		t.Fatalf("persistent staging files = %v, %v", files, err)
	}
	for _, file := range files {
		ciphertext, err := os.ReadFile(filepath.Join(stagingDir, file.Name()))
		if err != nil || !media.IsPrivateEncryptedStored(ciphertext) || bytes.Contains(ciphertext, replacement[:32]) {
			t.Fatalf("staged file not encrypted: %v", err)
		}
	}

	server.Close()
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
	restarted, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	application = restarted
	client, server = newClient()
	open, err := client.ListMultipartUploads(ctx, &sdk.ListMultipartUploadsInput{
		Bucket: &bucketName, Prefix: aws.String("目录/"),
	})
	if err != nil || len(open.Uploads) != 1 || aws.ToString(open.Uploads[0].UploadId) != aws.ToString(uploadID) {
		t.Fatalf("multipart uploads after restart = %+v, %v", open, err)
	}
	list, err := client.ListParts(ctx, &sdk.ListPartsInput{Bucket: &bucketName, Key: &objectKey, UploadId: uploadID})
	if err != nil || len(list.Parts) != 1 || aws.ToString(list.Parts[0].ETag) != aws.ToString(newPartOne.ETag) {
		t.Fatalf("persisted part after restart = %+v, %v", list, err)
	}
	last := []byte("tail")
	partTwo, err := upload(objectKey, uploadID, 2, last)
	if err != nil {
		t.Fatal(err)
	}
	// Rows written by the previous release keep their ciphertext in PostgreSQL.
	legacyCiphertext, err := application.objects.EncodeStored(last)
	if err != nil {
		t.Fatal(err)
	}
	_, err = application.entClient.S3MultipartPart.Update().Where(s3multipartpart.UploadIDEQ(*uploadID), s3multipartpart.NumberEQ(2)).
		ClearBlobID().SetCiphertext(legacyCiphertext).Save(ctx)
	if err != nil {
		t.Fatal(err)
	}
	parts := []types.CompletedPart{
		{PartNumber: aws.Int32(1), ETag: newPartOne.ETag, ChecksumCRC64NVME: newPartOne.ChecksumCRC64NVME},
		{PartNumber: aws.Int32(2), ETag: partTwo.ETag, ChecksumCRC64NVME: partTwo.ChecksumCRC64NVME},
	}
	completion := &sdk.CompleteMultipartUploadInput{
		Bucket: &bucketName, Key: &objectKey, UploadId: uploadID,
		MultipartUpload: &types.CompletedMultipartUpload{Parts: parts},
	}
	missingPart := *completion
	missingPart.MultipartUpload = &types.CompletedMultipartUpload{Parts: []types.CompletedPart{
		parts[0], {PartNumber: aws.Int32(3), ETag: partTwo.ETag},
	}}
	_, err = client.CompleteMultipartUpload(ctx, &missingPart)
	requireS3ErrorCode(t, err, "InvalidPart")

	wrongPart := parts[1]
	wrongPart.ChecksumCRC64NVME = aws.String("AAAAAAAAAAA=")
	wrongChecksum := *completion
	wrongChecksum.MultipartUpload = &types.CompletedMultipartUpload{Parts: []types.CompletedPart{parts[0], wrongPart}}
	_, err = client.CompleteMultipartUpload(ctx, &wrongChecksum)
	requireS3ErrorCode(t, err, "BadDigest")
	_, err = client.GetObject(ctx, &sdk.GetObjectInput{Bucket: &bucketName, Key: &objectKey})
	requireS3ErrorCode(t, err, "NoSuchKey")

	first, err := client.CompleteMultipartUpload(ctx, completion)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := client.CompleteMultipartUpload(ctx, completion)
	if err != nil || aws.ToString(first.ETag) != aws.ToString(repeated.ETag) || reserved(uploadID) != 0 {
		t.Fatalf("retried completion = %+v, %v", repeated, err)
	}
	open, err = client.ListMultipartUploads(ctx, &sdk.ListMultipartUploadsInput{
		Bucket: &bucketName, Prefix: aws.String("目录/"),
	})
	if err != nil || len(open.Uploads) != 0 {
		t.Fatalf("multipart uploads after completion = %+v, %v", open, err)
	}
	response, err := client.GetObject(ctx, &sdk.GetObjectInput{Bucket: &bucketName, Key: &objectKey})
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(response.Body)
	response.Body.Close()
	if readErr != nil || len(data) != len(replacement)+len(last) ||
		!bytes.Equal(data[:len(replacement)], replacement) || !bytes.HasSuffix(data, last) {
		t.Fatalf("downloaded replacement and tail, bytes = %d, error = %v", len(data), readErr)
	}
	destination := "copied/分片 + %.bin"
	source := strings.ReplaceAll(url.PathEscape(bucketName+"/"+objectKey), "%2F", "/")
	_, err = client.CopyObject(ctx, &sdk.CopyObjectInput{Bucket: &bucketName, Key: &destination, CopySource: aws.String(source)})
	if err != nil {
		t.Fatalf("copy object: %v", err)
	}
	_, err = client.CopyObject(ctx, &sdk.CopyObjectInput{Bucket: &bucketName, Key: &destination, CopySource: aws.String("other-bucket/file.bin")})
	requireS3ErrorCode(t, err, "AccessDenied")
	presigned, err := sdk.NewPresignClient(client).PresignGetObject(ctx, &sdk.GetObjectInput{Bucket: &bucketName, Key: &destination})
	if err != nil {
		t.Fatal(err)
	}
	signedRequest, err := http.NewRequestWithContext(ctx, http.MethodGet, presigned.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	signedRequest.Header.Set("Range", "bytes=65530-65550")
	download, err := server.Client().Do(signedRequest)
	if err != nil {
		t.Fatal(err)
	}
	selected, downloadErr := io.ReadAll(download.Body)
	download.Body.Close()
	if downloadErr != nil || download.StatusCode != http.StatusPartialContent || !bytes.Equal(selected, data[65530:65551]) {
		t.Fatalf("presigned copy range = %d %q, %v", download.StatusCode, selected, downloadErr)
	}
	tampered := signedRequest.Clone(ctx)
	tampered.URL.RawQuery += "&extra=parameter"
	rejected, err := server.Client().Do(tampered)
	if err != nil {
		t.Fatal(err)
	}
	rejected.Body.Close()
	if rejected.StatusCode != http.StatusForbidden {
		t.Fatalf("tampered presigned download = %d", rejected.StatusCode)
	}
	if _, err := client.DeleteObject(ctx, &sdk.DeleteObjectInput{Bucket: &bucketName, Key: &destination}); err != nil {
		t.Fatal(err)
	}
	library := performAppRequest(t, application.Handler(), http.MethodGet, "/api/files", "", admin)
	var filePage struct {
		Data struct{ Files []domain.PrivateFile }
	}
	if err := json.Unmarshal(library.Body.Bytes(), &filePage); err != nil || library.Code != http.StatusOK {
		t.Fatalf("private file listing = %d, %v", library.Code, err)
	}
	matchingFiles := 0
	for _, file := range filePage.Data.Files {
		if file.S3Bucket == bucketName && file.S3Key == objectKey {
			matchingFiles++
		}
	}
	if matchingFiles != 1 {
		t.Fatalf("multipart completion published %d file rows", matchingFiles)
	}
	if _, err := client.DeleteObject(ctx, &sdk.DeleteObjectInput{Bucket: &bucketName, Key: &objectKey}); err != nil {
		t.Fatal(err)
	}

	conflictKey := "leased.bin"
	conflictUpload := create(conflictKey)
	staged, err := upload(conflictKey, conflictUpload, 1, last)
	if err != nil {
		t.Fatal(err)
	}
	repo := entrepository.NewS3Multipart(application.entClient)
	if _, err := repo.BeginComplete(ctx, bucket.Data.OwnerID, bucket.Data.ID, conflictKey, *conflictUpload,
		"test-fingerprint", "test-attempt", []domain.S3MultipartPart{{Number: 1, ETag: strings.Trim(aws.ToString(staged.ETag), "\"")}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	abort := &sdk.AbortMultipartUploadInput{Bucket: &bucketName, Key: &conflictKey, UploadId: conflictUpload}
	_, err = client.AbortMultipartUpload(ctx, abort)
	requireS3ErrorCode(t, err, "OperationAborted")
	if err := repo.ReleaseCompletion(ctx, *conflictUpload, "test-attempt"); err != nil {
		t.Fatal(err)
	}
	if _, err := client.AbortMultipartUpload(ctx, abort); err != nil {
		t.Fatal(err)
	}
	if application.entClient.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(*conflictUpload)).ExistX(ctx) {
		t.Fatal("aborted part remained persisted")
	}

	failureKey := "failed-write.bin"
	failureUpload := create(failureKey)
	blobID := uuid.NewString()
	stagedCiphertext, err := application.objects.EncodeStored(last)
	if err != nil {
		t.Fatal(err)
	}
	writeErr := errors.New("simulated publication failure")
	err = repo.StorePart(ctx, bucket.Data.OwnerID, bucket.Data.ID, failureKey, *failureUpload,
		domain.S3MultipartPart{Number: 1, ETag: "failed", Size: int64(len(last)), UpdatedAt: time.Now()}, blobID, int64(len(stagedCiphertext)),
		func(ctx context.Context) error {
			_, err := application.objects.PutPrivate(ctx, "s3-multipart/"+blobID, stagedCiphertext, int64(len(stagedCiphertext)))
			if err != nil {
				return err
			}
			return writeErr
		}, time.Now())
	if !errors.Is(err, writeErr) {
		t.Fatalf("failed part publication error = %v", err)
	}
	if reserved(failureUpload) != 0 || application.entClient.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(*failureUpload)).ExistX(ctx) {
		t.Fatal("failed part publication changed multipart metadata or quota")
	}
	sweepAt := time.Now().Add(3 * time.Minute)
	remove := func(ctx context.Context, id string) error {
		return application.objects.Delete(ctx, multipartStorageKey(id))
	}
	if err := repo.Sweep(ctx, sweepAt); err != nil {
		t.Fatal(err)
	}
	if err := repo.SweepBlobs(ctx, sweepAt, func(ctx context.Context, id string) error {
		if id == blobID {
			return os.ErrPermission
		}
		return remove(ctx, id)
	}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("cleanup failure error = %v", err)
	}
	storageReserved := func() int64 {
		return application.entClient.StorageBucket.GetX(ctx, domain.LocalBucketID).Reserved
	}
	beforeCleanup := storageReserved()
	if err := entrepository.ReconcileStorageAccounting(ctx, application.entClient); err != nil {
		t.Fatal(err)
	}
	if afterReconcile := storageReserved(); beforeCleanup != afterReconcile || afterReconcile < int64(len(stagedCiphertext)) {
		t.Fatalf("orphan reservation before and after reconciliation = %d, %d", beforeCleanup, afterReconcile)
	}
	for range 2 {
		if err := repo.SweepBlobs(ctx, sweepAt.Add(2*time.Minute), remove); err != nil {
			t.Fatalf("sweep orphaned multipart blob: %v", err)
		}
	}
	if got := storageReserved(); got != beforeCleanup-int64(len(stagedCiphertext)) {
		t.Fatalf("orphan cleanup released %d bytes, want %d", beforeCleanup-got, len(stagedCiphertext))
	}
	if application.entClient.S3MultipartBlob.Query().Where(s3multipartblob.IDEQ(blobID)).ExistX(ctx) {
		t.Fatal("orphan cleanup record remained after successful deletion")
	}
	if _, err := application.objects.ReadPrivate(ctx, "s3-multipart/"+blobID, int64(len(stagedCiphertext))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphaned ciphertext remains on disk: %v", err)
	}
	if _, err := client.AbortMultipartUpload(ctx, &sdk.AbortMultipartUploadInput{Bucket: &bucketName, Key: &failureKey, UploadId: failureUpload}); err != nil {
		t.Fatalf("abort upload after failed part publication: %v", err)
	}

	owner := application.entClient.User.GetX(ctx, bucket.Data.OwnerID)
	if err := application.entClient.User.UpdateOneID(owner.ID).SetQuotaBytes(6).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() {
		update := application.entClient.User.UpdateOneID(owner.ID)
		if owner.QuotaBytes == nil {
			update.ClearQuotaBytes()
		} else {
			update.SetQuotaBytes(*owner.QuotaBytes)
		}
		_ = update.Exec(ctx)
	}()
	sweptKey := "expired.bin"
	sweptUpload := create(sweptKey)
	if _, err := upload(sweptKey, sweptUpload, 1, last); err != nil {
		t.Fatal(err)
	}
	otherKey := "quota.bin"
	_, err = client.PutObject(ctx, &sdk.PutObjectInput{Bucket: &bucketName, Key: &otherKey, Body: bytes.NewReader(last)})
	requireS3ErrorCode(t, err, "QuotaExceeded")
	otherUpload := create(otherKey)
	_, err = upload(otherKey, otherUpload, 1, last)
	requireS3ErrorCode(t, err, "QuotaExceeded")
	expiredAt := time.Now().Add(-time.Minute)
	if err := application.entClient.S3MultipartUpload.UpdateOneID(*sweptUpload).SetExpiresAt(expiredAt).Exec(ctx); err != nil {
		t.Fatal(err)
	}
	if err := repo.Sweep(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	if application.entClient.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(*sweptUpload)).ExistX(ctx) {
		t.Fatal("expired part remained persisted")
	}
	if _, err := upload(otherKey, otherUpload, 1, last); err != nil {
		t.Fatalf("expired multipart reservation still consumed admin quota: %v", err)
	}
	if _, err := client.AbortMultipartUpload(ctx, &sdk.AbortMultipartUploadInput{Bucket: &bucketName, Key: &otherKey, UploadId: otherUpload}); err != nil {
		t.Fatal(err)
	}
	buckets := entrepository.NewS3Objects(application.entClient)
	if err := buckets.SetBucketEnabled(ctx, owner.ID, bucket.Data.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := buckets.DeleteBucket(ctx, owner.ID, bucket.Data.ID); err != nil {
		t.Fatal(err)
	}

	removedOwner := application.entClient.User.Create().SetUsername(uuid.NewString()).SetPasswordHash("test").
		SetRole(domain.RoleAdmin).SetPermissionCodes([]string{"storage:create"}).SaveX(ctx)
	users := entrepository.NewUserRepository(application.entClient)
	defer users.Delete(ctx, removedOwner.ID)
	removedBucket, err := buckets.CreateBucket(ctx, removedOwner.ID, "deleted-"+uuid.NewString(), domain.LocalBucketID)
	if err != nil {
		t.Fatal(err)
	}
	removedUpload := uuid.NewString()
	if err := repo.Create(ctx, removedOwner.ID, removedBucket.ID, domain.S3MultipartUpload{ID: removedUpload, Key: objectKey}, time.Now()); err != nil {
		t.Fatal(err)
	}
	backend := newS3MultipartBackend(repo, application.objects, nil, time.Now)
	if _, err := backend.UploadPart(ctx, s3Bucket(removedBucket), objectKey, removedUpload, 1, func(dst io.Writer) error {
		_, err := dst.Write(last)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	part := application.entClient.S3MultipartPart.Query().Where(s3multipartpart.UploadIDEQ(removedUpload)).OnlyX(ctx)
	if err := users.Delete(ctx, removedOwner.ID); err != nil {
		t.Fatal(err)
	}
	if application.entClient.S3MultipartUpload.Query().Where(s3multipartupload.IDEQ(removedUpload)).ExistX(ctx) {
		t.Fatal("account deletion left its multipart upload")
	}
	if err := backend.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := application.objects.ReadPrivate(ctx, multipartStorageKey(*part.BlobID), 64); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("account deletion left its staged part: %v", err)
	}
	scrape := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	anonymous := httptest.NewRecorder()
	application.Handler().ServeHTTP(anonymous, scrape)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated metrics = %d", anonymous.Code)
	}
	scrape = httptest.NewRequest(http.MethodGet, "/metrics", nil)
	scrape.Header.Set("Authorization", "Bearer isolated-integration-metrics-token")
	result := httptest.NewRecorder()
	application.Handler().ServeHTTP(result, scrape)
	if result.Code != http.StatusOK {
		t.Fatalf("metrics = %d", result.Code)
	}
	const getBytes = "oss_gateway_http_transferred_bytes_total{direction=\"out\",listener=\"s3\",method=\"GET\"} "
	var measured float64
	for _, line := range strings.Split(result.Body.String(), "\n") {
		if raw, ok := strings.CutPrefix(line, getBytes); ok {
			measured, err = strconv.ParseFloat(raw, 64)
			if err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	// The same series also includes the earlier NoSuchKey XML response.
	if measured < float64(len(replacement)+len(last)) {
		t.Fatalf("S3 download bytes = %v", measured)
	}
	for _, expected := range []string{
		"oss_gateway_http_request_duration_seconds_count{listener=\"s3\",method=\"PUT\",status=\"200\"}",
		"oss_gateway_http_request_duration_seconds_count{listener=\"s3\",method=\"PUT\",status=\"403\"}",
		"oss_gateway_worker_duration_seconds_count{outcome=\"ok\",worker=\"multipart_cleanup\"}",
		"oss_gateway_database_connections{state=\"open\"}",
		"oss_gateway_queue_query_success 1",
	} {
		if !strings.Contains(result.Body.String(), expected) {
			t.Errorf("metrics missing %q", expected)
		}
	}
}

func requireS3ErrorCode(t *testing.T, err error, want string) {
	t.Helper()
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) || apiErr.ErrorCode() != want {
		t.Fatalf("S3 error = %v, want %s", err, want)
	}
}
