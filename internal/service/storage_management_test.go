package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"oneimg/internal/domain"
)

func TestStorageManagementRejectsUnauthorizedCreate(t *testing.T) {
	repository := &storageBucketsFake{}
	service := NewStorageManagementService(repository, testStorageCipher{}, storageDriverFactoryFake{})
	_, err := service.Create(context.Background(), domain.Principal{UserID: 7, Role: domain.RoleUser}, StorageBucketCommand{Name: "archive", Type: "s3"})
	if !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("Create error = %v, want forbidden", err)
	}
	if repository.created != 0 {
		t.Fatalf("created buckets = %d, want 0", repository.created)
	}
}

func TestStorageManagementRejectsCreatingAnotherDefaultBucket(t *testing.T) {
	repository := &storageBucketsFake{}
	service := NewStorageManagementService(repository, testStorageCipher{}, storageDriverFactoryFake{})
	actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
	_, err := service.Create(context.Background(), actor, StorageBucketCommand{Name: "second local", Type: "default"})
	if !domain.IsKind(err, domain.KindValidation) || repository.created != 0 {
		t.Fatalf("Create error = %v, created = %d", err, repository.created)
	}
}

func TestStorageManagementRejectsCapacityBelowCurrentUsage(t *testing.T) {
	repository := &storageBucketsFake{bucket: domain.StorageBucket{ID: 2, Name: "archive", Type: "s3", Usage: 900, Reserved: 100}}
	config, _ := json.Marshal(map[string]string{"endpoint": "https://storage.example", "bucket": "images", "access_key": "old", "secret_key": "private"})
	repository.bucket.ConfigCiphertext = "encrypted:" + string(config)
	service := NewStorageManagementService(repository, testStorageCipher{}, storageDriverFactoryFake{})
	actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
	_, err := service.Update(context.Background(), actor, 2, StorageBucketCommand{Name: "archive", Type: "s3", Capacity: 999})
	if !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("Update error = %v, want conflict", err)
	}
}

func TestStorageManagementEncryptsSecretsAndRedactsResponses(t *testing.T) {
	repository := &storageBucketsFake{}
	service := NewStorageManagementService(repository, testStorageCipher{}, storageDriverFactoryFake{})
	actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
	request := StorageBucketCommand{Name: "archive", Type: "s3", Capacity: 10_000, Config: map[string]string{
		"endpoint": "https://storage.example", "bucket": "images", "access_key": "key", "secret_key": "private",
	}}
	created, err := service.Create(context.Background(), actor, request)
	if err != nil {
		t.Fatal(err)
	}
	if repository.bucket.ConfigCiphertext == "" || repository.bucket.ConfigCiphertext == "private" {
		t.Fatalf("stored config is not encrypted: %q", repository.bucket.ConfigCiphertext)
	}
	if !created.SecretsConfigured {
		t.Fatalf("create response omits secret status: %+v", created)
	}
	if created.Config["endpoint"] != "https://storage.example" {
		t.Fatalf("create response omitted public config: %+v", created.Config)
	}
	stored, err := json.Marshal(created)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte("private")) || bytes.Contains(stored, []byte("key")) {
		t.Fatalf("response JSON unexpectedly contains secret: %s", stored)
	}
}

func TestStorageManagementUpdatePreservesOmittedSecrets(t *testing.T) {
	repository := &storageBucketsFake{bucket: domain.StorageBucket{ID: 2, Name: "archive", Type: "s3"}}
	config, _ := json.Marshal(map[string]string{"endpoint": "https://storage.example", "bucket": "images", "access_key": "old", "secret_key": "private"})
	repository.bucket.ConfigCiphertext = "encrypted:" + string(config)
	service := NewStorageManagementService(repository, testStorageCipher{}, storageDriverFactoryFake{})
	actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
	updated, err := service.Update(context.Background(), actor, 2, StorageBucketCommand{Name: "archive-v2", Type: "s3", Config: map[string]string{"endpoint": "https://storage.example", "bucket": "images"}})
	if err != nil {
		t.Fatal(err)
	}
	if !updated.SecretsConfigured {
		t.Fatal("update response omitted secret status")
	}
	var persisted map[string]string
	raw := repository.bucket.ConfigCiphertext[len("encrypted:"):]
	if err := json.Unmarshal([]byte(raw), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted["access_key"] != "old" || persisted["secret_key"] != "private" {
		t.Fatalf("omitted credentials were not preserved: %#v", persisted)
	}
}

func TestStorageManagementProbeReportsConnectionError(t *testing.T) {
	factory := storageDriverFactoryFake{probeErr: errors.New("connection refused")}
	service := NewStorageManagementService(&storageBucketsFake{}, testStorageCipher{}, factory)
	actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
	err := service.Test(context.Background(), actor, StorageBucketCommand{Name: "archive", Type: "s3", Config: map[string]string{
		"endpoint": "https://storage.example", "bucket": "images", "access_key": "key", "secret_key": "private",
	}})
	if err == nil || !errors.Is(err, factory.probeErr) {
		t.Fatalf("Test error = %v, want connection error", err)
	}
}

func TestTestingSavedStorageRequiresUpdatePermission(t *testing.T) {
	repo := &storageBucketsFake{bucket: domain.StorageBucket{
		ID: 2, Type: "default", ConfigCiphertext: "encrypted:{}",
	}}
	service := NewStorageManagementService(repo, testStorageCipher{}, storageDriverFactoryFake{})
	actor := domain.Principal{UserID: 7, Role: domain.RoleAdmin, PermissionCodes: []string{"storage:create"}}
	if err := service.Test(t.Context(), actor, StorageBucketCommand{ID: 2}); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("testing saved storage with create permission = %v, want forbidden", err)
	}
	if err := service.Test(t.Context(), actor, StorageBucketCommand{Type: "default"}); err != nil {
		t.Fatalf("testing unsaved storage with create permission = %v", err)
	}
	actor.PermissionCodes = []string{"storage:update"}
	if err := service.Test(t.Context(), actor, StorageBucketCommand{ID: 2}); err != nil {
		t.Fatalf("testing saved storage with update permission = %v", err)
	}
}

func TestTelegramStorageUpdatePreservesBotIdentity(t *testing.T) {
	for _, tc := range []struct {
		token    string
		conflict bool
	}{
		{token: "123:rotated"},
		{token: "456:unrelated", conflict: true},
	} {
		repo := &storageBucketsFake{bucket: domain.StorageBucket{
			ID: 2, Type: "telegram", Usage: 1,
			ConfigCiphertext: `encrypted:{"chat_id":"-10042","token":"123:original"}`,
		}}
		svc := NewStorageManagementService(repo, testStorageCipher{}, storageDriverFactoryFake{})
		actor := domain.Principal{UserID: domain.SuperAdminID, Role: domain.RoleAdmin}
		_, err := svc.Update(t.Context(), actor, 2, StorageBucketCommand{
			Name: "chat", Type: "telegram", Config: map[string]string{"token": tc.token},
		})
		if tc.conflict && !domain.IsKind(err, domain.KindConflict) || !tc.conflict && err != nil {
			t.Fatalf("update with changed identity %t: %v", tc.conflict, err)
		}
	}
}

type storageBucketsFake struct {
	bucket  domain.StorageBucket
	created int
}

func (f *storageBucketsFake) List(context.Context) ([]domain.StorageBucket, error) {
	return []domain.StorageBucket{f.bucket}, nil
}
func (f *storageBucketsFake) Get(_ context.Context, _ int) (domain.StorageBucket, error) {
	return f.bucket, nil
}
func (f *storageBucketsFake) Create(_ context.Context, bucket domain.StorageBucket) (domain.StorageBucket, error) {
	f.created++
	bucket.ID = 2
	f.bucket = bucket
	return bucket, nil
}
func (f *storageBucketsFake) Update(_ context.Context, _ int, bucket domain.StorageBucket, destinationChanged bool) (domain.StorageBucket, error) {
	if destinationChanged && (f.bucket.Usage > 0 || f.bucket.Reserved > 0) {
		return domain.StorageBucket{}, domain.Wrap(domain.KindConflict, "storage still in use", nil)
	}
	bucket.Usage = f.bucket.Usage
	bucket.Reserved = f.bucket.Reserved
	bucket.ID = 2
	f.bucket = bucket
	return bucket, nil
}
func (*storageBucketsFake) SetDisabled(context.Context, int, bool) error { return nil }
func (*storageBucketsFake) Delete(context.Context, int) error            { return nil }
func (*storageBucketsFake) RolePolicies(context.Context) ([]domain.RoleStoragePolicy, error) {
	return nil, nil
}
func (*storageBucketsFake) SaveRolePolicy(context.Context, domain.RoleStoragePolicy) error {
	return nil
}

type testStorageCipher struct{}

func (testStorageCipher) Encrypt(value string) (string, error) { return "encrypted:" + value, nil }
func (testStorageCipher) Decrypt(value string) (string, error) {
	if len(value) < len("encrypted:") || value[:len("encrypted:")] != "encrypted:" {
		return "", errors.New("invalid test ciphertext")
	}
	return value[len("encrypted:"):], nil
}

type storageDriverFactoryFake struct{ probeErr error }

func (f storageDriverFactoryFake) Probe(context.Context, domain.StorageBucket, map[string]string) error {
	return f.probeErr
}
