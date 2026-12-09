package ent

import (
	"context"
	entsql "entgo.io/ent/dialect/sql"
	"maps"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/localupload"
	"oneimg/ent/storagebucket"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func (r *localImages) TrackUpload(ctx context.Context, upload repository.PendingLocalUpload) error {
	bucketID := upload.BucketID
	if bucketID == 0 {
		bucketID = domain.LocalBucketID
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	reserved := upload.OriginalBytes + upload.ThumbnailBytes
	if reserved > 0 {
		bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(bucketID)).ForUpdate().Only(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if bucket.Disabled || bucket.Type == "default" {
			return domain.Wrap(domain.KindForbidden, "存储源不可用", nil)
		}
		if !replicaFits(bucket, reserved) {
			return domain.Wrap(domain.KindForbidden, "存储源容量不足", repository.ErrBucketCapacity)
		}
		if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(reserved).Exec(ctx); err != nil {
			return mapEntError(err)
		}
	}
	if err := tx.LocalUpload.Create().SetID(upload.ID).SetBucketID(bucketID).
		SetObjectKey(upload.Key).SetThumbnailKey(upload.ThumbnailKey).SetExpiresAt(upload.ExpiresAt).
		SetOriginalBytes(upload.OriginalBytes).SetThumbnailBytes(upload.ThumbnailBytes).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func (r *localImages) RecordUploadArtifact(ctx context.Context, id string, thumbnail bool, metadata map[string]string) error {
	if len(metadata) == 0 {
		return nil
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.LocalUpload.Query().Where(localupload.IDEQ(id), localupload.ExpiredEQ(false)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	values := make(map[string]any, 2)
	maps.Copy(values, row.Metadata)
	key := "original"
	if thumbnail {
		key = "thumbnail"
	}
	values[key] = metadata
	if err := tx.LocalUpload.UpdateOne(row).SetMetadata(values).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}

func uploadReservation(upload *generated.LocalUpload) int64 {
	return upload.OriginalBytes + upload.ThumbnailBytes
}

func (r *localImages) ExpiredUploads(ctx context.Context, now time.Time) ([]repository.PendingLocalUpload, error) {
	rows, err := r.client.LocalUpload.Query().Where(localupload.ExpiresAtLTE(now),
		localupload.Or(localupload.CleanupAfterIsNil(), localupload.CleanupAfterLTE(now))).
		Order(localupload.ByCleanupAfter(entsql.OrderNullsFirst()), generated.Asc(localupload.FieldExpiresAt)).Limit(100).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	uploads := make([]repository.PendingLocalUpload, 0, len(rows))
	for _, row := range rows {
		uploads = append(uploads, repository.PendingLocalUpload{
			ID: row.ID, Key: row.ObjectKey, ThumbnailKey: row.ThumbnailKey, ExpiresAt: row.ExpiresAt,
			BucketID: row.BucketID, OriginalBytes: row.OriginalBytes, ThumbnailBytes: row.ThumbnailBytes,
			Metadata: ReplicaMetadata(row.Metadata, false), ThumbnailMetadata: ReplicaMetadata(row.Metadata, true),
		})
	}
	return uploads, nil
}

func (r *localImages) ClaimExpiredUpload(ctx context.Context, id string, now time.Time) (bool, error) {
	// Publication holds the same row lock and removes the journal entry in its
	// transaction. Cleanup can only touch keys whose publication lost the race.
	count, err := r.client.LocalUpload.Update().Where(localupload.IDEQ(id), localupload.ExpiresAtLTE(now), localupload.OriginalBytesGT(0),
		localupload.Or(localupload.CleanupAfterIsNil(), localupload.CleanupAfterLTE(now))).
		SetExpired(true).SetCleanupAfter(now.Add(5 * time.Minute)).Save(ctx)
	if err != nil || count > 0 {
		return count > 0, mapEntError(err)
	}
	count, err = r.client.LocalUpload.Update().Where(localupload.IDEQ(id), localupload.ExpiresAtLTE(now),
		localupload.OriginalBytesEQ(0)).SetExpired(true).Save(ctx)
	return count > 0, mapEntError(err)
}

func (r *localImages) ForgetUpload(ctx context.Context, id string) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	upload, err := tx.LocalUpload.Query().Where(localupload.IDEQ(id)).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return mapEntError(err)
	}
	if reserved := uploadReservation(upload); reserved > 0 {
		bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(upload.BucketID)).ForUpdate().Only(ctx)
		if err != nil {
			return mapEntError(err)
		}
		if reserved > bucket.Reserved {
			return domain.Wrap(domain.KindInternal, "上传容量预留记录不一致", nil)
		}
		if err := tx.StorageBucket.UpdateOne(bucket).AddReserved(-reserved).Exec(ctx); err != nil {
			return mapEntError(err)
		}
	}
	if err := tx.LocalUpload.DeleteOne(upload).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}
