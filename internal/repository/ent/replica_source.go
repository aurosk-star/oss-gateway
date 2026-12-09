package ent

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/image"
	"oneimg/ent/imagereplica"
	"oneimg/ent/replicatask"
	"oneimg/ent/storagebucket"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type ReplicaSource struct{ client *generated.Client }

func NewReplicaSource(client *generated.Client) *ReplicaSource {
	return &ReplicaSource{client: client}
}

func (r *ReplicaSource) Artifact(ctx context.Context, lease domain.ReplicaTaskLease) (domain.ReplicaArtifact, error) {
	task := lease.Task
	row, err := r.client.Image.Get(ctx, task.ImageID)
	if generated.IsNotFound(err) {
		return domain.ReplicaArtifact{}, repository.ErrReplicaTaskObsolete
	}
	if err != nil {
		return domain.ReplicaArtifact{}, mapEntError(err)
	}
	bucketID := row.BucketID
	if task.Operation == domain.ReplicaTaskDelete {
		if !row.Deleting {
			return domain.ReplicaArtifact{}, repository.ErrReplicaTaskObsolete
		}
		bucketID = task.BucketID
	} else if row.Deleting || task.BucketID == row.BucketID {
		return domain.ReplicaArtifact{}, repository.ErrReplicaTaskObsolete
	}
	replica, err := r.client.ImageReplica.Query().Where(imagereplica.ImageIDEQ(row.ID), imagereplica.BucketIDEQ(bucketID)).Only(ctx)
	if generated.IsNotFound(err) && task.Operation == domain.ReplicaTaskDelete {
		return domain.ReplicaArtifact{}, repository.ErrReplicaTaskObsolete
	}
	if err != nil {
		return domain.ReplicaArtifact{}, mapEntError(err)
	}
	if task.Operation == domain.ReplicaTaskDelete {
		if replica.Status != domain.ReplicaDeleting {
			return domain.ReplicaArtifact{}, repository.ErrReplicaTaskObsolete
		}
	} else if replica.Status != domain.ReplicaSuccess || replica.OriginalDeleted || replica.ThumbnailDeleted {
		return domain.ReplicaArtifact{}, fmt.Errorf("source replica is unavailable")
	}
	objectKey, thumbnailKey := replica.ObjectKey, replica.ThumbnailKey
	if replica.BucketID == row.BucketID {
		if objectKey == "" {
			objectKey = row.ObjectKey
		}
		if thumbnailKey == "" {
			thumbnailKey = row.ThumbnailKey
		}
	}
	if objectKey == "" {
		return domain.ReplicaArtifact{}, fmt.Errorf("source replica has no object key")
	}
	return domain.ReplicaArtifact{
		ImageID: row.ID, SourceBucketID: bucketID,
		ObjectKey: objectKey, ThumbnailKey: thumbnailKey,
		MIME: row.MimeType, ThumbnailMIME: row.ThumbnailMime,
		Size: replica.FileSize, ThumbnailSize: replica.ThumbnailSize,
		Metadata: ReplicaMetadata(replica.Metadata, false), ThumbnailMetadata: ReplicaMetadata(replica.Metadata, true),
		OriginalDeleted: replica.OriginalDeleted, ThumbnailDeleted: replica.ThumbnailDeleted,
	}, nil
}

func (r *ReplicaSource) PrepareCopy(ctx context.Context, lease domain.ReplicaTaskLease, target domain.ReplicaArtifact) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if err := lockImageForCopy(ctx, tx, lease); err != nil {
		return err
	}
	if lease.Task.Operation != domain.ReplicaTaskCopy {
		return repository.ErrReplicaTaskLeaseLost
	}
	task, err := lockReplicaTask(ctx, tx, lease)
	if err != nil {
		return err
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(task.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bucket.Disabled {
		return fmt.Errorf("target bucket is disabled")
	}
	reserved := target.Size + target.ThumbnailSize
	if !replicaFits(bucket, reserved) {
		return repository.ErrImageQuota
	}
	// Persist known keys before opening any remote object. The grace period
	// lets an in-flight call return provider IDs at the end of the copy lease.
	// The cleanup only owns this lease generation's keys.
	if err := tx.ReplicaTask.Create().SetImageID(task.ImageID).SetBucketID(task.BucketID).
		SetOperation(domain.ReplicaTaskCleanup).SetIdempotencyKey(cleanupKey(lease)).
		SetNextAttemptAt(task.LeaseUntil.Add(30 * time.Second)).SetCleanupArtifacts(cleanupPayload(target)).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(reserved).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *ReplicaSource) RecordCopy(ctx context.Context, lease domain.ReplicaTaskLease, target domain.ReplicaArtifact) error {
	count, err := r.client.ReplicaTask.Update().Where(replicatask.IdempotencyKeyEQ(cleanupKey(lease)),
		replicatask.StatusEQ(domain.ReplicaPending)).SetCleanupArtifacts(cleanupPayload(target)).Save(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if count != 1 {
		return repository.ErrReplicaTaskLeaseLost
	}
	return nil
}

func (r *ReplicaSource) MarkCopySuccess(ctx context.Context, lease domain.ReplicaTaskLease, target domain.ReplicaArtifact, main, thumbnail storage.Info) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if err := lockImageForCopy(ctx, tx, lease); err != nil {
		return err
	}
	if lease.Task.Operation != domain.ReplicaTaskCopy {
		return repository.ErrReplicaTaskLeaseLost
	}
	task, err := lockReplicaTask(ctx, tx, lease)
	if err != nil {
		return err
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(task.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if bucket.Disabled {
		return fmt.Errorf("target bucket is disabled")
	}
	journal, err := tx.ReplicaTask.Query().Where(replicatask.IdempotencyKeyEQ(cleanupKey(lease)),
		replicatask.StatusEQ(domain.ReplicaPending)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return repository.ErrReplicaTaskLeaseLost
	}
	if err != nil {
		return mapEntError(err)
	}
	if journal.CleanupArtifacts["object_key"] != target.ObjectKey || journal.CleanupArtifacts["thumbnail_key"] != target.ThumbnailKey {
		return repository.ErrReplicaTaskLeaseLost
	}
	reserved := cleanupReservation(journal.CleanupArtifacts)
	if reserved > bucket.Reserved {
		return fmt.Errorf("replica reservation exceeds bucket reservations")
	}
	bucket.Reserved -= reserved
	size := main.Size + thumbnail.Size
	if !replicaFits(bucket, size) {
		return repository.ErrImageQuota
	}
	if err := tx.ImageReplica.Create().SetImageID(task.ImageID).SetBucketID(task.BucketID).
		SetStatus(domain.ReplicaSuccess).SetObjectKey(target.ObjectKey).SetThumbnailKey(target.ThumbnailKey).
		SetURL(replicaURL(bucket.PublicBaseURL, target.ObjectKey)).SetThumbnail(replicaURL(bucket.PublicBaseURL, target.ThumbnailKey)).
		SetMetadata(replicaMetadataPayload(main.Metadata, thumbnail.Metadata)).
		SetFileSize(main.Size).SetThumbnailSize(thumbnail.Size).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddUsage(size).SetReserved(bucket.Reserved).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.ReplicaTask.DeleteOne(journal).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := completeReplicaTask(ctx, tx, lease); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func (r *ReplicaSource) MarkCleanupSuccess(ctx context.Context, lease domain.ReplicaTaskLease) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(lease.Task.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if lease.Task.Operation != domain.ReplicaTaskCleanup {
		return repository.ErrReplicaTaskLeaseLost
	}
	task, err := lockReplicaTask(ctx, tx, lease)
	if err != nil {
		return err
	}
	reserved := cleanupReservation(task.CleanupArtifacts)
	if reserved > bucket.Reserved {
		return fmt.Errorf("replica reservation exceeds bucket reservations")
	}
	if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(-reserved).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.ReplicaTask.DeleteOne(task).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *ReplicaSource) MarkDeleteSuccess(ctx context.Context, lease domain.ReplicaTaskLease, original, thumbnail bool) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.Image.Query().Where(image.IDEQ(lease.Task.ImageID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return repository.ErrReplicaTaskObsolete
	}
	if err != nil {
		return mapEntError(err)
	}
	if !row.Deleting || lease.Task.Operation != domain.ReplicaTaskDelete {
		return repository.ErrReplicaTaskObsolete
	}
	task, err := lockReplicaTask(ctx, tx, lease)
	if err != nil {
		return err
	}
	replica, err := tx.ImageReplica.Query().Where(imagereplica.ImageIDEQ(row.ID), imagereplica.BucketIDEQ(task.BucketID)).
		ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return repository.ErrReplicaTaskObsolete
	}
	if err != nil {
		return mapEntError(err)
	}
	replica.OriginalDeleted = replica.OriginalDeleted || original
	replica.ThumbnailDeleted = replica.ThumbnailDeleted || thumbnail
	if replica.OriginalDeleted && replica.ThumbnailDeleted {
		if err := markReplicaDeleted(ctx, tx, replica); err != nil {
			return err
		}
		if err := completeReplicaTask(ctx, tx, lease); err != nil {
			return err
		}
		if err := finishImageDeletionTx(ctx, tx, row); err != nil {
			return err
		}
	} else if err := tx.ImageReplica.UpdateOne(replica).SetOriginalDeleted(replica.OriginalDeleted).
		SetThumbnailDeleted(replica.ThumbnailDeleted).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func lockImageForCopy(ctx context.Context, tx *generated.Tx, lease domain.ReplicaTaskLease) error {
	row, err := tx.Image.Query().Where(image.IDEQ(lease.Task.ImageID)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return repository.ErrReplicaTaskObsolete
	}
	if err != nil {
		return mapEntError(err)
	}
	if row.Deleting || row.BucketID == lease.Task.BucketID {
		return repository.ErrReplicaTaskObsolete
	}
	return nil
}

func markReplicaDeleted(ctx context.Context, tx *generated.Tx, replica *generated.ImageReplica) error {
	if replica.Status == domain.ReplicaDeleted {
		return nil
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(replica.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if err := tx.ImageReplica.UpdateOne(replica).SetStatus(domain.ReplicaDeleted).
		SetOriginalDeleted(true).SetThumbnailDeleted(true).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.StorageBucket.UpdateOne(bucket).
		SetUsage(max(0, bucket.Usage-replica.FileSize-replica.ThumbnailSize)).Exec(ctx))
}

func finishImageDeletionTx(ctx context.Context, tx *generated.Tx, row *generated.Image) error {
	pending, err := row.QueryReplicas().Where(imagereplica.StatusNEQ(domain.ReplicaDeleted)).Exist(ctx)
	if err != nil || pending {
		return mapEntError(err)
	}
	if err := tx.Image.DeleteOne(row).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	_, err = tx.ReplicaTask.Delete().Where(replicatask.ImageIDEQ(row.ID),
		replicatask.OperationNEQ(domain.ReplicaTaskCleanup)).Exec(ctx)
	return mapEntError(err)
}

func replicaFits(bucket *generated.StorageBucket, size int64) bool {
	return size >= 0 && (bucket.Capacity == 0 ||
		bucket.Usage <= bucket.Capacity && bucket.Reserved <= bucket.Capacity-bucket.Usage &&
			size <= bucket.Capacity-bucket.Usage-bucket.Reserved)
}

func replicaURL(base, key string) string {
	if key == "" || base == "" {
		return key
	}
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.TrimRight(base, "/") + "/" + strings.Join(parts, "/")
}

func cleanupKey(lease domain.ReplicaTaskLease) string {
	return fmt.Sprintf("cleanup:%d:%s", lease.Task.ID, lease.LeaseToken)
}

func cleanupPayload(target domain.ReplicaArtifact) map[string]any {
	payload := replicaMetadataPayload(target.Metadata, target.ThumbnailMetadata)
	payload["object_key"] = target.ObjectKey
	payload["thumbnail_key"] = target.ThumbnailKey
	payload["reserved_bytes"] = strconv.FormatInt(target.Size+target.ThumbnailSize, 10)
	return payload
}

func cleanupReservation(payload map[string]any) int64 {
	value, _ := payload["reserved_bytes"].(string)
	reserved, _ := strconv.ParseInt(value, 10, 64)
	return max(0, reserved)
}

func replicaMetadataPayload(original, thumbnail map[string]string) map[string]any {
	return map[string]any{"original": original, "thumbnail": thumbnail}
}

func ReplicaMetadata(metadata map[string]any, thumbnail bool) map[string]string {
	key := "original"
	if thumbnail {
		key = "thumbnail"
	}
	if value, ok := metadata[key].(map[string]string); ok {
		return value
	}
	values, _ := metadata[key].(map[string]any)
	result := make(map[string]string, len(values))
	for k, v := range values {
		if value, ok := v.(string); ok {
			result[k] = value
		}
	}
	return result
}
