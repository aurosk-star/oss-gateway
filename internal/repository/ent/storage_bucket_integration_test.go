//go:build integration

package ent

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestStorageBucketRepositoryLifecycleAndRoleAssignments(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}

	repo := NewStorageBucketRepository(client)
	bucket, err := repo.Create(ctx, domain.StorageBucket{
		Name: "phase4-" + uuid.NewString(), Type: "s3", Capacity: 2048,
		ConfigCiphertext: "ciphertext", PublicBaseURL: "https://cdn.example",
	})
	if err != nil {
		t.Fatal(err)
	}
	policyRole := domain.RoleUser
	t.Cleanup(func() {
		_, _ = client.RoleStoragePolicy.Delete().Where(rolestoragepolicy.RoleEQ(policyRole)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
	})
	if bucket.ID <= 1 || bucket.ConfigCiphertext != "ciphertext" {
		t.Fatalf("created bucket = %+v", bucket)
	}

	updated, err := repo.Update(ctx, bucket.ID, domain.StorageBucket{
		Name: bucket.Name, Type: bucket.Type, Capacity: 4096,
		ConfigCiphertext: bucket.ConfigCiphertext, PublicBaseURL: bucket.PublicBaseURL,
	}, false)
	if err != nil || updated.Capacity != 4096 {
		t.Fatalf("Update = %+v, %v", updated, err)
	}
	uploads := NewLocalImages(client)
	now := time.Now().UTC()
	for _, id := range []string{"blocked-" + uuid.NewString(), "ready-" + uuid.NewString()} {
		if err := uploads.TrackUpload(ctx, repository.PendingLocalUpload{
			ID: id, BucketID: bucket.ID, Key: id, OriginalBytes: 12, ExpiresAt: now.Add(-time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		defer uploads.ForgetUpload(ctx, id)
	}
	current, err := repo.Get(ctx, bucket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Update(ctx, bucket.ID, current, true); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("relocate bucket with reserved uploads = %v, want conflict", err)
	}
	expired, err := uploads.ExpiredUploads(ctx, now)
	if err != nil || len(expired) != 2 {
		t.Fatalf("initial expired uploads = %+v, %v", expired, err)
	}
	first, second := expired[0].ID, expired[1].ID
	if claimed, err := uploads.ClaimExpiredUpload(ctx, first, now); err != nil || !claimed {
		t.Fatalf("claim expired upload = %t, %v", claimed, err)
	}
	expired, err = uploads.ExpiredUploads(ctx, now)
	if err != nil || len(expired) != 1 || expired[0].ID != second {
		t.Fatalf("deferred upload blocked the next candidate: %+v, %v", expired, err)
	}
	for _, id := range []string{first, second} {
		if err := uploads.ForgetUpload(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := repo.SetDisabled(ctx, bucket.ID, true); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.Get(ctx, bucket.ID)
	if err != nil || !loaded.Disabled {
		t.Fatalf("Get after disable = %+v, %v", loaded, err)
	}
	if err := repo.SetDisabled(ctx, bucket.ID, false); err != nil {
		t.Fatal(err)
	}

	policy := domain.RoleStoragePolicy{Role: policyRole, Mode: "custom", BucketIDs: []int{bucket.ID, bucket.ID}}
	if err := repo.SaveRolePolicy(ctx, policy); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, bucket.ID); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("Delete assigned bucket error = %v, want conflict", err)
	}
	policies, err := repo.RolePolicies(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, item := range policies {
		if item.Role == policyRole {
			found = true
			if item.Mode != "custom" || len(item.BucketIDs) != 1 || item.BucketIDs[0] != bucket.ID {
				t.Fatalf("role policy = %+v", item)
			}
		}
	}
	if !found {
		t.Fatalf("role %d policy missing from %v", policyRole, policies)
	}
	if _, err := client.RoleStoragePolicy.Delete().Where(rolestoragepolicy.RoleEQ(policyRole)).Exec(ctx); err != nil {
		t.Fatal(err)
	}

	if err := repo.Delete(ctx, bucket.ID); err != nil {
		t.Fatalf("Delete unused bucket: %v", err)
	}
	if _, err := repo.Get(ctx, bucket.ID); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("Get deleted bucket error = %v", err)
	}
}

func TestStorageBucketRepositoryRejectsDisabledRoleAssignment(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}

	repo := NewStorageBucketRepository(client)
	bucket := client.StorageBucket.Create().SetName("disabled-" + fmt.Sprint(time.Now().UnixNano())).SetType("s3").SetDisabled(true).SaveX(ctx)
	t.Cleanup(func() { _ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx) })
	err = repo.SaveRolePolicy(ctx, domain.RoleStoragePolicy{Role: domain.RoleGuest, Mode: "custom", BucketIDs: []int{bucket.ID}})
	if !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("SaveRolePolicy error = %v, want validation error", err)
	}
}

func TestReconcileBucketAccounting(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	name := uuid.NewString()
	bucket := client.StorageBucket.Create().SetName(name).SetType("r2").SetUsage(1).SetReserved(2).SaveX(ctx)
	key := "uploads/" + name
	img := client.Image.Create().SetObjectKey(key).SetURL("/" + key).SetFilename(name).SetMimeType("image/png").
		SetWidth(1).SetHeight(1).SetFileSize(100).SetThumbnailSize(10).SetUserID(1).SetBucketID(bucket.ID).SaveX(ctx)
	replica := client.ImageReplica.Create().SetImageID(img.ID).SetBucketID(bucket.ID).SetURL(img.URL).
		SetStatus(domain.ReplicaDeleting).SetFileSize(100).SetThumbnailSize(10).SaveX(ctx)
	direct := client.DirectUploadTask.Create().SetID(name).SetUserID(1).SetBucketID(bucket.ID).
		SetObjectKey("direct/" + name).SetFilename(name).SetDeclaredSize(30).SetReservedBytes(30).SetExpiresAt(time.Now()).SaveX(ctx)
	journal := client.ReplicaTask.Create().SetImageID(img.ID).SetBucketID(bucket.ID).SetOperation(domain.ReplicaTaskCleanup).
		SetIdempotencyKey(name).SetCleanupArtifacts(map[string]any{"reserved_bytes": "20"}).SaveX(ctx)
	t.Cleanup(func() {
		_ = client.ReplicaTask.DeleteOneID(journal.ID).Exec(ctx)
		_ = client.DirectUploadTask.DeleteOneID(direct.ID).Exec(ctx)
		_ = client.Image.DeleteOneID(img.ID).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
	})
	check := func(usage int64) {
		t.Helper()
		if err := reconcileBucket(ctx, client, bucket.ID); err != nil {
			t.Fatal(err)
		}
		row := client.StorageBucket.GetX(ctx, bucket.ID)
		if row.Usage != usage || row.Reserved != 50 {
			t.Fatalf("accounting = %d/%d, want %d/50", row.Usage, row.Reserved, usage)
		}
	}
	check(110)
	check(110)
	client.ImageReplica.UpdateOneID(replica.ID).SetStatus(domain.ReplicaDeleted).SaveX(ctx)
	check(0)
}
