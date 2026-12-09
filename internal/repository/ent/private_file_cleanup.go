package ent

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/privatefile"
	"oneimg/ent/s3object"
	"oneimg/ent/storagebucket"
	"oneimg/ent/user"
	"oneimg/internal/domain"
)

func (r *privateFiles) BeginDeletion(ctx context.Context, userID, fileID int, leaseUntil time.Time) (domain.PrivateFile, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	defer tx.Rollback()
	if _, err := tx.User.Query().Where(user.IDEQ(userID)).ForUpdate().Only(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	row, err := tx.PrivateFile.Query().Where(privatefile.IDEQ(fileID), privatefile.UserIDEQ(userID),
		privatefile.StatusIn(privatefile.StatusReady, privatefile.StatusDeleting)).ForUpdate().Only(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	if row.Status == privatefile.StatusDeleting {
		// A previous delete already made the file and its shares inaccessible.
		return domain.PrivateFile{}, nil
	}
	if _, err := tx.S3Object.Delete().Where(s3object.FileIDEQ(fileID)).Exec(ctx); err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	row, err = tx.PrivateFile.UpdateOne(row).SetStatus(privatefile.StatusDeleting).SetCleanupAfter(leaseUntil).Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, mapEntError(err)
	}
	return mapPrivateFile(row), mapEntError(tx.Commit())
}

func (r *privateFiles) ClaimCleanup(ctx context.Context, now, leaseUntil time.Time) (domain.PrivateFile, bool, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.PrivateFile{}, false, mapEntError(err)
	}
	defer tx.Rollback()
	rows, err := tx.PrivateFile.Query().Where(privatefile.StatusIn(privatefile.StatusPending, privatefile.StatusDeleting),
		privatefile.CleanupAfterLTE(now)).Order(generated.Asc(privatefile.FieldCleanupAfter)).
		Limit(1).ForUpdate(entsql.WithLockAction(entsql.SkipLocked)).All(ctx)
	if err != nil || len(rows) == 0 {
		return domain.PrivateFile{}, false, mapEntError(err)
	}
	row, err := tx.PrivateFile.UpdateOne(rows[0]).SetCleanupAfter(leaseUntil).Save(ctx)
	if err != nil {
		return domain.PrivateFile{}, false, mapEntError(err)
	}
	return mapPrivateFile(row), true, mapEntError(tx.Commit())
}

func (r *privateFiles) FinishCleanup(ctx context.Context, file domain.PrivateFile) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	row, err := tx.PrivateFile.Query().Where(privatefile.IDEQ(file.ID), privatefile.StatusEQ(privatefile.Status(file.Status))).ForUpdate().Only(ctx)
	if generated.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return mapEntError(err)
	}
	bucket, err := tx.StorageBucket.Query().Where(storagebucket.IDEQ(row.BucketID)).ForUpdate().Only(ctx)
	if err != nil {
		return mapEntError(err)
	}
	update := tx.StorageBucket.UpdateOne(bucket)
	if row.Status == privatefile.StatusPending {
		update.SetReserved(max(0, bucket.Reserved-row.StoredSize))
	} else {
		update.SetUsage(max(0, bucket.Usage-row.StoredSize))
	}
	if err := update.Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if err := tx.PrivateFile.DeleteOne(row).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	return mapEntError(tx.Commit())
}
