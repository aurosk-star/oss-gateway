//go:build integration

package ent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/replicatask"
	"oneimg/ent/rolestoragepolicy"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestLocalPublicationEnqueuesEnabledRoleReplicas(t *testing.T) {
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
	if _, err := NewAuthSettingsRepository(client).Get(ctx); err != nil {
		t.Fatal(err)
	}
	settings := client.AuthSetting.GetX(ctx, 1)
	t.Cleanup(func() { client.AuthSetting.UpdateOneID(1).SetMultiStorageSync(settings.MultiStorageSync).ExecX(ctx) })
	name := "replica-publish-" + uuid.NewString()
	owner := client.User.Create().SetUsername(name).SetRole(domain.RoleUser).SetPasswordHash("unused").SaveX(ctx)
	t.Cleanup(func() { _ = client.User.DeleteOneID(owner.ID).Exec(ctx) })
	makeBucket := func(typ string, disabled bool) int {
		row := client.StorageBucket.Create().SetName(name).SetType(typ).SetDisabled(disabled).SaveX(ctx)
		t.Cleanup(func() { _ = client.StorageBucket.DeleteOneID(row.ID).Exec(ctx) })
		return row.ID
	}
	canonical, allowed, disabled, other := makeBucket("default", false), makeBucket("s3", false), makeBucket("r2", true), makeBucket("webdav", false)
	_ = makeBucket("ftp", false)
	client.User.UpdateOne(owner).SetBucketPermissions([]int{other}).ExecX(ctx)
	policy := client.RoleStoragePolicy.Create().SetRole(domain.RoleUser).SetMode("custom").SetBucketIds([]int{canonical, allowed, disabled}).SaveX(ctx)
	t.Cleanup(func() { _, _ = client.RoleStoragePolicy.Delete().Where(rolestoragepolicy.IDEQ(policy.ID)).Exec(ctx) })
	repo := NewLocalImages(client)
	for _, enabled := range []bool{false, true} {
		client.AuthSetting.UpdateOneID(1).SetMultiStorageSync(enabled).ExecX(ctx)
		key := name + "/" + uuid.NewString() + ".jpg"
		pending := repository.PendingLocalUpload{ID: uuid.NewString(), Key: key, ExpiresAt: time.Now().Add(time.Minute)}
		if err := repo.TrackUpload(ctx, pending); err != nil {
			t.Fatal(err)
		}
		file, err := repo.Publish(ctx, pending.ID, domain.Principal{UserID: owner.ID, Role: owner.Role}, domain.LocalImage{
			OwnerID: owner.ID, BucketID: canonical, Width: 1, Height: 1, Filename: "a.jpg", MIME: "image/jpeg", Key: key, URL: "/" + key, Size: 10, CreatedAt: time.Now(),
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = client.ReplicaTask.Delete().Where(replicatask.ImageIDEQ(file.ID)).Exec(ctx)
			_ = client.Image.DeleteOneID(file.ID).Exec(ctx)
		})
		tasks := client.ReplicaTask.Query().Where(replicatask.ImageIDEQ(file.ID)).AllX(ctx)
		if !enabled && len(tasks) != 0 {
			t.Fatalf("disabled sync enqueued %d tasks", len(tasks))
		}
		if enabled {
			seen := map[int]bool{}
			for _, task := range tasks {
				if task.Operation != domain.ReplicaTaskCopy {
					t.Fatalf("unexpected copy operation: %v", task)
				}
				seen[task.BucketID] = true
			}
			if len(tasks) != 2 || !seen[allowed] || !seen[other] {
				t.Fatalf("unexpected copy tasks: %v", tasks)
			}
		}
	}
}

func TestReplicaSourceTransitionsAreFencedAndIdempotent(t *testing.T) {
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
	name := "replica-source-" + uuid.NewString()
	owner := client.User.Create().SetUsername(name).SetPasswordHash("unused").SaveX(ctx)
	sourceBucket := client.StorageBucket.Create().SetName(name + "-source").SetType("default").SetUsage(30).SaveX(ctx)
	targetBucket := client.StorageBucket.Create().SetName(name + "-target").SetType("s3").SetCapacity(100).SetReserved(20).SaveX(ctx)
	row := client.Image.Create().SetObjectKey(name + "/source.jpg").SetThumbnailKey(name + "/source-thumb.jpg").
		SetFilename("source.jpg").SetMimeType("image/jpeg").SetThumbnailMime("image/jpeg").SetWidth(1).SetHeight(1).
		SetFileSize(20).SetThumbnailSize(10).SetUserID(owner.ID).SetBucketID(sourceBucket.ID).
		SetURL("/uploads/" + name + ".jpg").SetThumbnail("/uploads/" + name + "-thumb.jpg").SaveX(ctx)
	sourceReplica := client.ImageReplica.Create().SetImageID(row.ID).SetBucketID(sourceBucket.ID).
		SetStatus(domain.ReplicaSuccess).SetURL(row.URL).SetThumbnail(row.Thumbnail).
		SetObjectKey(row.ObjectKey).SetThumbnailKey(row.ThumbnailKey).SetFileSize(row.FileSize).
		SetThumbnailSize(row.ThumbnailSize).SaveX(ctx)
	t.Cleanup(func() {
		_, _ = client.Image.Delete().Where(image.IDEQ(row.ID)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(targetBucket.ID).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(sourceBucket.ID).Exec(ctx)
		_ = client.User.DeleteOneID(owner.ID).Exec(ctx)
	})
	t.Cleanup(func() { _, _ = client.ReplicaTask.Delete().Where(replicatask.ImageIDEQ(row.ID)).Exec(ctx) })
	source := NewReplicaSource(client)
	tasks := NewReplicaTasks(client)
	if _, err := tasks.Enqueue(ctx, row.ID, targetBucket.ID, domain.ReplicaTaskCopy, name); err != nil {
		t.Fatal(err)
	}
	claim := func() domain.ReplicaTaskLease {
		t.Helper()
		lease, err := tasks.Claim(ctx, time.Now(), time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	stale := claim()
	artifact, err := source.Artifact(ctx, stale)
	if err != nil || artifact.SourceBucketID != sourceBucket.ID || artifact.ObjectKey != row.ObjectKey {
		t.Fatalf("Artifact() = %+v, %v", artifact, err)
	}
	artifact.ObjectKey, artifact.ThumbnailKey = name+"/stale.jpg", name+"/stale-thumb.jpg"
	if err := source.PrepareCopy(ctx, stale, artifact); err != nil {
		t.Fatal(err)
	}
	main := storage.Info{Size: 20, Metadata: map[string]string{"file_id": "original-id"}}
	thumbnail := storage.Info{Size: 10, Metadata: map[string]string{"file_id": "thumbnail-id"}}
	client.ReplicaTask.UpdateOneID(stale.Task.ID).SetLeaseUntil(time.Now().Add(-time.Second)).ExecX(ctx)
	if err := source.MarkCopySuccess(ctx, stale, artifact, main, thumbnail); !errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		t.Fatalf("expired worker publication = %v", err)
	}
	if _, err := tasks.RequeueExpired(ctx, time.Now()); err != nil {
		t.Fatal(err)
	}
	active := claim()
	artifact.ObjectKey, artifact.ThumbnailKey = name+"/active.jpg", name+"/active-thumb.jpg"
	if err := source.PrepareCopy(ctx, active, artifact); err != nil {
		t.Fatal(err)
	}
	client.StorageBucket.UpdateOneID(targetBucket.ID).SetDisabled(true).ExecX(ctx)
	if err := source.MarkCopySuccess(ctx, active, artifact, main, thumbnail); err == nil {
		t.Fatal("copy success accepted a disabled target bucket")
	}
	client.StorageBucket.UpdateOneID(targetBucket.ID).SetDisabled(false).ExecX(ctx)
	if err := source.MarkCopySuccess(ctx, active, artifact, main, thumbnail); err != nil {
		t.Fatal(err)
	}
	if err := source.MarkCopySuccess(ctx, active, artifact, main, thumbnail); !errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		t.Fatalf("duplicate copy completion = %v", err)
	}
	if got := client.StorageBucket.GetX(ctx, targetBucket.ID).Usage; got != 30 {
		t.Fatalf("target usage after completion = %d, want 30", got)
	}
	// A stale generation still owns an independent cleanup journal.
	if !client.ReplicaTask.Query().Where(replicatask.IdempotencyKeyEQ(cleanupKey(stale))).ExistX(ctx) {
		t.Fatal("expired generation lost its cleanup journal")
	}
	if client.ReplicaTask.Query().Where(replicatask.IdempotencyKeyEQ(cleanupKey(active))).ExistX(ctx) {
		t.Fatal("successful generation still has a cleanup task")
	}
	if got := client.StorageBucket.GetX(ctx, targetBucket.ID).Reserved; got != 50 {
		t.Fatalf("reserved after copy = %d, want direct 20 plus stale copy 30", got)
	}
	client.ReplicaTask.Update().Where(replicatask.IdempotencyKeyEQ(cleanupKey(stale))).SetNextAttemptAt(time.Now()).ExecX(ctx)
	cleanup := claim()
	if cleanup.Task.Operation != domain.ReplicaTaskCleanup || cleanup.Task.Cleanup.ObjectKey != name+"/stale.jpg" {
		t.Fatalf("wrong generation marked for cleanup: %+v", cleanup.Task)
	}
	if err := source.MarkCleanupSuccess(ctx, cleanup); err != nil {
		t.Fatal(err)
	}
	if got := client.StorageBucket.GetX(ctx, targetBucket.ID).Reserved; got != 20 {
		t.Fatalf("reserved after cleanup = %d, want 20", got)
	}
	if _, err := tasks.Enqueue(ctx, row.ID, targetBucket.ID, domain.ReplicaTaskCopy, name+"-racing"); err != nil {
		t.Fatal(err)
	}
	racing := claim()
	if err := source.PrepareCopy(ctx, racing, artifact); err != nil {
		t.Fatal(err)
	}

	images := NewLocalImages(client)
	deletion, err := images.BeginDeletion(ctx, row.ID)
	if err != nil || deletion.RemoteCanonical || deletion.ReplicaID != sourceReplica.ID {
		t.Fatalf("begin deletion = %+v, %v", deletion, err)
	}
	if err := source.MarkCopySuccess(ctx, racing, artifact, main, thumbnail); !errors.Is(err, repository.ErrReplicaTaskObsolete) {
		t.Fatalf("copy was not fenced by image deletion: %v", err)
	}
	for _, isThumbnail := range []bool{false, true} {
		if err := images.MarkArtifactDeleted(ctx, sourceReplica.ID, isThumbnail); err != nil {
			t.Fatal(err)
		}
	}
	if err := images.FinishDeletion(ctx, row.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Image.Get(ctx, row.ID); err != nil {
		t.Fatalf("local finalization dropped pending remote replica: %v", err)
	}

	remoteDelete := claim()
	target, err := source.Artifact(ctx, remoteDelete)
	if err != nil || target.Metadata["file_id"] != "original-id" || target.ThumbnailMetadata["file_id"] != "thumbnail-id" {
		t.Fatalf("read deletion artifacts = %+v, %v", target, err)
	}
	if err := source.MarkDeleteSuccess(ctx, remoteDelete, true, false); err != nil {
		t.Fatal(err)
	}
	target, err = source.Artifact(ctx, remoteDelete)
	if err != nil || !target.OriginalDeleted || target.ThumbnailDeleted {
		t.Fatalf("partial deletion was not persisted: %+v, %v", target, err)
	}
	if got := client.StorageBucket.GetX(ctx, targetBucket.ID).Usage; got != 30 {
		t.Fatalf("partial deletion consumed usage; got %d", got)
	}
	if err := source.MarkDeleteSuccess(ctx, remoteDelete, true, true); err != nil {
		t.Fatal(err)
	}
	if got := client.StorageBucket.GetX(ctx, targetBucket.ID).Usage; got != 0 {
		t.Fatalf("target usage after delete = %d, want 0", got)
	}
	if got := client.StorageBucket.GetX(ctx, sourceBucket.ID).Usage; got != 0 {
		t.Fatalf("canonical bucket usage after FinishDeletion = %d, want 0", got)
	}
	if _, err := client.Image.Get(ctx, row.ID); !generated.IsNotFound(err) {
		t.Fatalf("deleted image still exists or lookup failed: %v", err)
	}
}

func TestReplicaSourceRequiresSuccessfulCanonicalReplica(t *testing.T) {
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
	name := "replica-source-missing-" + uuid.NewString()
	owner := client.User.Create().SetUsername(name).SetPasswordHash("unused").SaveX(ctx)
	bucket := client.StorageBucket.Create().SetName(name).SetType("default").SaveX(ctx)
	row := client.Image.Create().SetObjectKey(name + "/a.jpg").SetFilename("a.jpg").SetMimeType("image/jpeg").
		SetWidth(1).SetHeight(1).SetFileSize(1).SetThumbnailSize(0).SetUserID(owner.ID).SetBucketID(bucket.ID).
		SetURL("/uploads/" + name + ".jpg").SaveX(ctx)
	replica := client.ImageReplica.Create().SetImageID(row.ID).SetBucketID(bucket.ID).SetStatus(domain.ReplicaFailed).
		SetObjectKey(row.ObjectKey).SetURL(row.URL).SetFileSize(1).SetThumbnailSize(0).SaveX(ctx)
	t.Cleanup(func() {
		_, _ = client.Image.Delete().Where(image.IDEQ(row.ID)).Exec(ctx)
		_ = client.StorageBucket.DeleteOneID(bucket.ID).Exec(ctx)
		_ = client.User.DeleteOneID(owner.ID).Exec(ctx)
	})
	if _, err := NewReplicaSource(client).Artifact(ctx, domain.ReplicaTaskLease{Task: domain.ReplicaTask{ImageID: row.ID, BucketID: bucket.ID + 1, Operation: domain.ReplicaTaskCopy}}); err == nil {
		t.Fatal("Artifact() accepted failed source replica")
	}
	client.ImageReplica.UpdateOne(replica).SetStatus(domain.ReplicaSuccess).SetOriginalDeleted(true).ExecX(ctx)
	if _, err := NewReplicaSource(client).Artifact(ctx, domain.ReplicaTaskLease{Task: domain.ReplicaTask{ImageID: row.ID, BucketID: bucket.ID + 1, Operation: domain.ReplicaTaskCopy}}); err == nil {
		t.Fatal("Artifact() accepted deleted source object")
	}
	if err := client.StorageBucket.UpdateOneID(bucket.ID).SetDisabled(true).Exec(ctx); err != nil {
		t.Fatal(err)
	}
}
