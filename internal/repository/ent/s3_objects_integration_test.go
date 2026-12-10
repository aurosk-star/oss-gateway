//go:build integration

package ent

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"oneimg/ent/privatefile"
	"oneimg/ent/s3bucket"
	"oneimg/ent/s3credential"
	"oneimg/ent/s3object"
	authadapter "oneimg/internal/adapter/auth"
	cryptoadapter "oneimg/internal/adapter/crypto"
	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
	"oneimg/internal/service"
)

func TestS3ObjectLifecycle(t *testing.T) {
	ctx := t.Context()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	defer client.Close()
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLocalBucket(ctx, client); err != nil {
		t.Fatal(err)
	}
	name := "s3-test-" + uuid.NewString()
	account := client.User.Create().SetUsername(name).SetPasswordHash("unused").SetRole(domain.RoleUser).
		SetPermissionCodes([]string{"storage:create", "storage:update", domain.PermissionSettingAPI, domain.PermissionFileUpload}).
		SetQuotaBytes(8).SaveX(ctx)
	actor := s3OwnerPrincipal(account)
	defer func() {
		_, _ = client.S3Credential.Delete().Where(s3credential.OwnerIDEQ(account.ID)).Exec(ctx)
		buckets := client.S3Bucket.Query().Where(s3bucket.OwnerIDEQ(account.ID)).IDsX(ctx)
		_, _ = client.S3Object.Delete().Where(s3object.S3BucketIDIn(buckets...)).Exec(ctx)
		_, _ = client.S3Bucket.Delete().Where(s3bucket.OwnerIDEQ(account.ID)).Exec(ctx)
		_, _ = client.PrivateFile.Delete().Where(privatefile.UserIDEQ(account.ID)).Exec(ctx)
		_ = client.User.DeleteOneID(account.ID).Exec(ctx)
	}()
	settings := NewAuthSettingsRepository(client)
	originalSettings, err := settings.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = settings.Update(ctx, func(settings *domain.AuthSettings) error {
			settings.FileUploadAllowedTypes = originalSettings.FileUploadAllowedTypes
			settings.DefaultStorageID = originalSettings.DefaultStorageID
			return nil
		})
	}()
	if err := settings.Update(ctx, func(settings *domain.AuthSettings) error {
		settings.FileUploadAllowedTypes = "*"
		settings.DefaultStorageID = domain.LocalBucketID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	local, err := media.NewLocalStore(t.TempDir(), cfg.ConfigSecret)
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	priorBucket := client.StorageBucket.GetX(ctx, domain.LocalBucketID)
	defer func() {
		_ = client.StorageBucket.UpdateOneID(priorBucket.ID).SetUsage(priorBucket.Usage).SetReserved(priorBucket.Reserved).Exec(ctx)
	}()
	clock := time.Now
	files := service.NewPrivateFiles(NewPrivateFiles(client), settings, local, nil, authadapter.RandomTokenSource{}, clock)
	objects := service.NewS3Objects(NewS3Objects(client), files)
	credentials := service.NewS3Credentials(NewS3Credentials(client), cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret), clock)

	bucket, err := objects.CreateBucket(ctx, actor, name, domain.LocalBucketID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := objects.CreateBucket(ctx, actor, name, domain.LocalBucketID); !errors.Is(err, domain.ErrS3BucketExists) {
		t.Fatalf("duplicate bucket = %v", err)
	}
	credential, err := credentials.Issue(ctx, account.ID, bucket.ID, "test", true, true, false, nil, 0)
	if err != nil || credential.Secret == "" {
		t.Fatalf("credential issue failed: %v", err)
	}
	decoded, err := credentials.Lookup(ctx, credential.AccessKey)
	if err != nil || decoded.Secret != credential.Secret || decoded.Delete {
		t.Fatalf("credential lookup failed: %v", err)
	}
	if encoded, _ := json.Marshal(credential); bytes.Contains(encoded, []byte(credential.Secret)) {
		t.Fatal("secret appeared in serialized metadata")
	}
	if err := objects.SetBucketEnabled(ctx, actor, bucket.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := credentials.Lookup(ctx, credential.AccessKey); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("credential in disabled bucket = %v", err)
	}
	if err := objects.SetBucketEnabled(ctx, actor, bucket.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.StatBucket(ctx, account.ID+1, name); !errors.Is(err, domain.ErrS3NoSuchBucket) {
		t.Fatalf("cross-account bucket = %v", err)
	}

	put := func(key, data string, options domain.S3PutOptions) (domain.S3Object, error) {
		options.Size = int64(len(data))
		return objects.PutObject(ctx, account.ID, name, key, options, strings.NewReader(data))
	}
	key := "目录/文件 + %.txt"
	first, err := put(key, "one", domain.S3PutOptions{ContentType: "text/plain; charset=utf-8", Metadata: map[string]string{"mtime": "123"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := put("over-quota", "123456", domain.S3PutOptions{}); !errors.Is(err, repository.ErrImageQuota) {
		t.Fatalf("quota = %v", err)
	}
	if _, err := put("目录/", "", domain.S3PutOptions{}); err != nil {
		t.Fatalf("empty marker: %v", err)
	}
	listed, err := objects.ListObjects(ctx, account.ID, name, "目录/", "目录/", 1)
	if err != nil || len(listed) != 1 || listed[0].Key != key || listed[0].Metadata["mtime"] != "123" ||
		listed[0].ContentType != "text/plain; charset=utf-8" {
		t.Fatalf("list = %#v, %v", listed, err)
	}
	listed, err = objects.ListObjects(ctx, account.ID, name, key, "", 1)
	if err != nil || len(listed) != 1 || listed[0].Key != key {
		t.Fatalf("literal prefix = %#v, %v", listed, err)
	}
	page, err := files.List(ctx, actor, 1, 10)
	if err != nil || page.Total != 2 || len(page.Files) != 2 || page.Files[1].ID != first.File.ID || page.Files[1].S3Key != key {
		t.Fatalf("website file list = %#v, %v", page, err)
	}
	share, err := files.CreateShare(ctx, actor, first.File.ID, 60)
	if err != nil {
		t.Fatal(err)
	}
	shareURL, err := url.Parse(share.URL)
	if err != nil {
		t.Fatal(err)
	}
	token := shareURL.Query().Get("token")
	if _, data, err := files.DownloadShared(ctx, token); err != nil || string(data) != "one" {
		t.Fatalf("share download = %q, %v", data, err)
	}
	if _, err := put(key, "x", domain.S3PutOptions{IfNoneMatch: "*"}); !errors.Is(err, domain.ErrS3Precondition) {
		t.Fatalf("conditional put = %v", err)
	}

	results := make(chan error, 2)
	var writers sync.WaitGroup
	for _, content := range []string{"A", "B"} {
		writers.Add(1)
		go func() {
			defer writers.Done()
			_, err := put(key, content, domain.S3PutOptions{IfMatch: "\"" + first.ETag + "\""})
			results <- err
		}()
	}
	writers.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, domain.ErrS3Precondition):
			conflicts++
		default:
			t.Fatalf("concurrent conditional put = %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("concurrent put had %d successes and %d conflicts", successes, conflicts)
	}
	current, data, err := objects.GetObject(ctx, account.ID, name, key)
	if err != nil || (string(data) != "A" && string(data) != "B") || current.File.ID == first.File.ID {
		t.Fatalf("replacement object = %q, %v", data, err)
	}
	if _, _, err := files.DownloadShared(ctx, token); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("old share after replacement = %v", err)
	}
	if err := objects.DeleteObjectIfMatch(ctx, account.ID, name, key, "\""+first.ETag+"\""); !errors.Is(err, domain.ErrS3Precondition) {
		t.Fatalf("mismatched delete = %v", err)
	}
	if err := files.Delete(ctx, actor, current.File.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := objects.StatObject(ctx, account.ID, name, key); !errors.Is(err, domain.ErrS3NoSuchKey) {
		t.Fatalf("S3 object after website delete = %v", err)
	}
	for range 2 {
		if err := objects.DeleteObject(ctx, account.ID, name, "目录/"); err != nil {
			t.Fatalf("idempotent delete: %v", err)
		}
	}
	row := client.StorageBucket.GetX(ctx, domain.LocalBucketID)
	if row.Reserved != priorBucket.Reserved || row.Usage != priorBucket.Usage {
		t.Fatalf("storage accounting after cleanup: reserved = %d, usage = %d", row.Reserved, row.Usage)
	}
	if err := credentials.Revoke(ctx, account.ID, credential.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := credentials.Lookup(ctx, credential.AccessKey); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("revoked credential = %v", err)
	}
}

func TestS3ObjectStorageSourceBinding(t *testing.T) {
	ctx := t.Context()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	defer client.Close()
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	name := "s3-binding-" + uuid.NewString()
	owner := client.User.Create().SetUsername(name).SetPasswordHash("unused").SetRole(domain.RoleAdmin).
		SetPermissionCodes([]string{"storage:create", "storage:delete"}).SaveX(ctx)
	defer client.User.DeleteOneID(owner.ID).Exec(ctx)
	source := client.StorageBucket.Create().SetName(name).SetType("s3").SaveX(ctx)
	defer client.StorageBucket.DeleteOneID(source.ID).Exec(ctx)
	logical := client.S3Bucket.Create().SetName(name).SetOwnerID(owner.ID).SetStorageBucketID(source.ID).SetEnabled(false).SaveX(ctx)
	defer client.S3Bucket.DeleteOneID(logical.ID).Exec(ctx)
	storage := NewStorageBucketRepository(client)
	if err := storage.Delete(ctx, source.ID); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("delete bound storage source = %v", err)
	}
	objects := NewS3Objects(client)
	sources, err := objects.ListBucketSources(ctx, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range sources {
		if item.ID == source.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("authorized source is unavailable to a bucket manager without file:upload")
	}
	if err := objects.DeleteBucket(ctx, owner.ID, logical.ID); err != nil {
		t.Fatal(err)
	}
	if err := storage.Delete(ctx, source.ID); err != nil {
		t.Fatalf("delete released storage source: %v", err)
	}
}

func TestS3RemoteBucketSources(t *testing.T) {
	ctx := t.Context()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	defer client.Close()
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	if err := EnsureLocalBucket(ctx, client); err != nil {
		t.Fatal(err)
	}
	if _, err := NewAuthSettingsRepository(client).Get(ctx); err != nil {
		t.Fatal(err)
	}
	owner := client.User.Create().SetUsername(uuid.NewString()).SetPasswordHash("unused").
		SetRole(domain.RoleAdmin).SetPermissionCodes([]string{"storage:create", "storage:update", "storage:delete"}).SaveX(ctx)
	defer client.User.DeleteOneID(owner.ID).Exec(ctx)
	repo := NewS3Objects(client)
	for _, kind := range []string{"webdav", "ftp"} {
		t.Run(kind, func(t *testing.T) {
			name := kind + "-" + uuid.NewString()
			source := client.StorageBucket.Create().SetName(name).SetType(kind).SaveX(ctx)
			defer client.StorageBucket.DeleteOneID(source.ID).Exec(ctx)
			sources, err := repo.ListBucketSources(ctx, owner.ID)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.ContainsFunc(sources, func(item domain.StorageBucket) bool { return item.ID == source.ID }) {
				t.Fatalf("%s source missing from S3 candidates", kind)
			}
			bucket, err := repo.CreateBucket(ctx, owner.ID, name, source.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer client.S3Bucket.DeleteOneID(bucket.ID).Exec(ctx)
			found, err := repo.StatBucket(ctx, owner.ID, name)
			if err != nil || found.StorageBucketID != source.ID {
				t.Fatalf("bound source = %d, error = %v", found.StorageBucketID, err)
			}
		})
	}
}
