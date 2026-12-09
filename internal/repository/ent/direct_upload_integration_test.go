//go:build integration

package ent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"oneimg/ent/directuploadtask"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestDirectUploadExpiryAndSignedStateCAS(t *testing.T) {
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

	user := client.User.Create().SetUsername("direct-upload-" + uuid.NewString()).SetPasswordHash("test").SaveX(ctx)
	bucket := client.StorageBucket.Create().SetName("direct-upload-" + uuid.NewString()).SetType("r2").SetCapacity(1000).SetReserved(121).SaveX(ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	expiredID := uuid.NewString()
	cancelledID := uuid.NewString()
	client.DirectUploadTask.Create().SetID(expiredID).SetUserID(user.ID).SetBucketID(bucket.ID).SetStatus("signed").
		SetObjectKey("direct/expired.png").SetFilename("expired.png").SetDeclaredSize(120).SetReservedBytes(120).
		SetExpiresAt(now.Add(-time.Minute)).SaveX(ctx)
	client.DirectUploadTask.Create().SetID(cancelledID).SetUserID(user.ID).SetBucketID(bucket.ID).SetStatus("cancelled").
		SetObjectKey("direct/cancelled.png").SetFilename("cancelled.png").SetDeclaredSize(1).SetReservedBytes(1).
		SetExpiresAt(now.Add(-time.Minute)).SaveX(ctx)
	t.Cleanup(func() {
		_, _ = client.DirectUploadTask.Delete().Where(directuploadtask.UserIDEQ(user.ID)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
		_ = client.User.DeleteOneID(user.ID).Exec(ctx)
	})

	repo := NewDirectUploadTasks(client)
	expired, err := repo.Expired(ctx, now, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(expired) != 1 || expired[0].ID != expiredID {
		t.Fatalf("expired tasks = %+v, want only %s", expired, expiredID)
	}

	if _, err := repo.SetSigned(ctx, user.ID, cancelledID, "created", "https://objects.example.test/upload", "", now.Add(time.Minute), true); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("late signing update error = %v, want conflict", err)
	}
	cancelled, err := client.DirectUploadTask.Get(ctx, cancelledID)
	if err != nil || cancelled.Status != "cancelled" {
		t.Fatalf("cancelled task after late sign = %+v, %v", cancelled, err)
	}

	if _, err := repo.BeginCleanup(ctx, user.ID, expiredID, "expiring", now); err != nil {
		t.Fatal(err)
	}
	updated, err := repo.Expire(ctx, user.ID, expiredID, now)
	if err != nil || updated.Status != "expired" || updated.ReservedBytes != 0 {
		t.Fatalf("Expire() = %+v, %v", updated, err)
	}
	storedBucket, err := client.StorageBucket.Get(ctx, bucket.ID)
	if err != nil || storedBucket.Reserved != 1 {
		t.Fatalf("bucket after expiry = %+v, %v", storedBucket, err)
	}
	if _, err := repo.Expire(ctx, user.ID, expiredID, now); err != nil {
		t.Fatalf("repeated expiry = %v", err)
	}
	activeID := uuid.NewString()
	activeExpiry := now.Add(time.Minute)
	client.StorageBucket.UpdateOneID(bucket.ID).AddReserved(5).SaveX(ctx)
	client.DirectUploadTask.Create().SetID(activeID).SetUserID(user.ID).SetBucketID(bucket.ID).SetStatus("signed").
		SetObjectKey("direct/active.png").SetFilename("active.png").SetDeclaredSize(5).SetReservedBytes(5).
		SetUploadURL("https://objects.example.test/upload").SetExpiresAt(activeExpiry).SaveX(ctx)
	cancelling, err := repo.BeginCleanup(ctx, user.ID, activeID, "cancelling", now)
	if err != nil || cancelling.Status != "cancelling" || cancelling.UploadURL != "" {
		t.Fatalf("active cancellation = %+v, %v", cancelling, err)
	}
	if _, err := repo.Expire(ctx, user.ID, activeID, activeExpiry); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("cleanup before in-flight grace = %v", err)
	}
	if _, err := repo.Queue(ctx, user.ID, activeID, now); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("queue after cancellation = %v", err)
	}
	finished, err := repo.Expire(ctx, user.ID, activeID, activeExpiry.Add(repository.DirectUploadCleanupGrace))
	if err != nil || finished.Status != "cancelled" || finished.ReservedBytes != 0 {
		t.Fatalf("cleanup after signed PUT expires = %+v, %v", finished, err)
	}
}

func TestDirectUploadPublishesOnceAndSharesOwnerQuota(t *testing.T) {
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
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	bucket := client.StorageBucket.Create().SetName("r2-" + uuid.NewString()).SetType("r2").SetCapacity(100).SaveX(ctx)
	owner := client.User.Create().SetUsername("direct-user-" + uuid.NewString()).SetPasswordHash("test").
		SetBucketPermissions([]int{bucket.ID}).SetQuotaBytes(20).SaveX(ctx)
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = client.DirectUploadTask.Delete().Where(directuploadtask.UserIDEQ(owner.ID)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
		_ = client.User.DeleteOneID(owner.ID).Exec(ctx)
	})
	repo := NewDirectUploadTasks(client)
	now := time.Now().UTC()
	id := uuid.NewString()
	input := repository.DirectUploadReservation{
		UserID: owner.ID, BucketID: bucket.ID, TaskID: id, ObjectKey: "direct/" + id,
		Filename: "upload.png", Size: 12, MIME: "image/png", ExpiresAt: now.Add(time.Minute),
	}
	if _, err := repo.Reserve(ctx, input); err != nil {
		t.Fatal(err)
	}
	tx, err := client.Tx(ctx)
	if err != nil {
		t.Fatal(err)
	}
	settings := tx.AuthSetting.GetX(ctx, 1)
	err = lockOwnerQuota(ctx, tx, domain.Principal{UserID: owner.ID, Role: domain.RoleUser}, settings, 9)
	_ = tx.Rollback()
	if !errors.Is(err, repository.ErrImageQuota) {
		t.Fatalf("ordinary quota during direct reservation = %v", err)
	}
	if _, err := repo.SetSigned(ctx, owner.ID, id, "created", "https://objects.example.test/upload", "", input.ExpiresAt, false); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Queue(ctx, owner.ID, id, now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Queue(ctx, owner.ID, id, now); err != nil {
		t.Fatalf("repeated confirmation: %v", err)
	}
	first, err := repo.Claim(ctx, now, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repo.BeginCleanup(ctx, owner.ID, id, "cancelling", now); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("cancel after worker claim = %v", err)
	}
	second, err := repo.Claim(ctx, now.Add(2*time.Second), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	key := "uploads/direct/" + id + "/image.png"
	client.AuthSetting.UpdateOneID(1).SetEncryptedStorage(true).SaveX(ctx)
	t.Cleanup(func() {
		_, _ = client.AuthSetting.UpdateOneID(1).SetEncryptedStorage(settings.EncryptedStorage).Save(context.Background())
	})
	if err := repo.StageArtifacts(ctx, first, map[string]int64{key: 10}); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("stale staging lease: %v", err)
	}
	if err := repo.StageArtifacts(ctx, second, map[string]int64{key: 16}); err != nil {
		t.Fatal(err)
	}
	if err := repo.StageArtifacts(ctx, second, map[string]int64{key: 16}); err != nil {
		t.Fatalf("repeated staging: %v", err)
	}
	if bucket := client.StorageBucket.GetX(ctx, bucket.ID); bucket.Reserved != 28 || bucket.Usage != 0 {
		t.Fatalf("bucket after staging = %+v", bucket)
	}
	file := domain.LocalImage{Key: key, URL: "/" + key, MIME: "image/png", Filename: "upload.png", Size: 10, Width: 1, Height: 1, CreatedAt: now}
	if _, err := repo.Publish(ctx, second, file, false); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("publishing plaintext under the encrypted storage policy = %v", err)
	}
	published, err := repo.Publish(ctx, second, file, true)
	if err != nil || published.ImageID <= 0 || published.URL != file.URL || published.ReservedBytes != 12 {
		t.Fatalf("publish = %+v, %v", published, err)
	}
	t.Cleanup(func() { _ = client.Image.DeleteOneID(published.ImageID).Exec(context.Background()) })
	row := client.Image.GetX(ctx, published.ImageID)
	replica := row.QueryReplicas().OnlyX(ctx)
	if row.FileSize != file.Size || replica.FileSize != 16 || replica.Metadata["encrypted"] != true {
		t.Fatalf("logical image bytes = %d, replica bytes = %d, metadata = %v", row.FileSize, replica.FileSize, replica.Metadata)
	}
	if _, err := repo.Publish(ctx, second, file, true); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("stale second publish = %v", err)
	}
	if _, err := repo.Claim(ctx, input.ExpiresAt, time.Minute); !errors.Is(err, repository.ErrDirectUploadEmpty) {
		t.Fatalf("raw cleanup before grace = %v", err)
	}
	cleanup, err := repo.Claim(ctx, input.ExpiresAt.Add(repository.DirectUploadCleanupGrace), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.FinishCleanup(ctx, id, cleanup.LeaseToken); err != nil {
		t.Fatal(err)
	}
	if bucket := client.StorageBucket.GetX(ctx, bucket.ID); bucket.Reserved != 0 || bucket.Usage != 16 {
		t.Fatalf("bucket after cleanup = %+v", bucket)
	}
}

func TestDirectUploadRecoverySkipsDeferredCleanup(t *testing.T) {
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
	t.Cleanup(func() { _ = client.Close() })
	if err := postgres.EnsureSchema(ctx, client); err != nil {
		t.Fatal(err)
	}
	user := client.User.Create().SetUsername("direct-recovery-" + uuid.NewString()).SetPasswordHash("test").SaveX(ctx)
	bucket := client.StorageBucket.Create().SetName("direct recovery").SetType("r2").SetReserved(20).SaveX(ctx)
	defer client.User.DeleteOneID(user.ID).Exec(ctx)
	defer client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
	defer client.DirectUploadTask.Delete().Where(directuploadtask.UserIDEQ(user.ID)).Exec(ctx)

	now := time.Now().UTC().Truncate(time.Microsecond)
	stalled := client.DirectUploadTask.Create().SetID(uuid.NewString()).SetUserID(user.ID).SetBucketID(bucket.ID).
		SetStatus("processing").SetLeaseToken("worker-stopped").SetLeaseUntil(now.Add(-time.Minute)).
		SetAttempts(repository.DirectUploadMaxAttempts).SetObjectKey("direct/stalled").SetFilename("image.png").
		SetDeclaredSize(10).SetReservedBytes(10).SetExpiresAt(now.Add(-time.Hour)).SaveX(ctx)
	healthy := client.DirectUploadTask.Create().SetID(uuid.NewString()).SetUserID(user.ID).SetBucketID(bucket.ID).
		SetStatus("signed").SetObjectKey("direct/healthy").SetFilename("image.png").
		SetDeclaredSize(10).SetReservedBytes(10).SetExpiresAt(now.Add(-time.Minute)).SaveX(ctx)

	repo := NewDirectUploadTasks(client)
	if _, err := repo.Claim(ctx, now, time.Minute); !errors.Is(err, repository.ErrDirectUploadEmpty) {
		t.Fatalf("claim after exhausted lease = %v", err)
	}
	candidates, err := repo.Expired(ctx, now, 1)
	if err != nil || len(candidates) != 1 || candidates[0].ID != stalled.ID || candidates[0].Retryable {
		t.Fatalf("exhausted task didn't enter cleanup: %+v, %v", candidates, err)
	}
	if _, err := repo.BeginCleanup(ctx, user.ID, stalled.ID, "expiring", now); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeferCleanup(ctx, stalled.ID, now.Add(5*time.Minute)); err != nil {
		t.Fatal(err)
	}
	candidates, err = repo.Expired(ctx, now, 1)
	if err != nil || len(candidates) != 1 || candidates[0].ID != healthy.ID {
		t.Fatalf("deferred cleanup blocked other uploads: %+v, %v", candidates, err)
	}
	if _, err := repo.BeginCleanup(ctx, user.ID, healthy.ID, "expiring", now); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.Expire(ctx, user.ID, healthy.ID, now); err != nil {
		t.Fatal(err)
	}
	now = now.Add(5 * time.Minute)
	candidates, err = repo.Expired(ctx, now, 1)
	if err != nil || len(candidates) != 1 || candidates[0].ID != stalled.ID {
		t.Fatalf("failed cleanup wasn't rescheduled: %+v, %v", candidates, err)
	}
	for range 2 {
		if _, err := repo.Expire(ctx, user.ID, stalled.ID, now); err != nil {
			t.Fatal(err)
		}
	}
	if reserved := client.StorageBucket.GetX(ctx, bucket.ID).Reserved; reserved != 0 {
		t.Fatalf("remaining reservation = %d", reserved)
	}
}
