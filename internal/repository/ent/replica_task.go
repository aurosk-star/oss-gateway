package ent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/predicate"
	"oneimg/ent/replicatask"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type replicaTasks struct{ client *generated.Client }

func NewReplicaTasks(client *generated.Client) repository.ReplicaTasks {
	return &replicaTasks{client: client}
}

func (r *replicaTasks) Enqueue(ctx context.Context, imageID, bucketID int, operation, key string) (domain.ReplicaTask, error) {
	row, err := r.client.ReplicaTask.Create().SetImageID(imageID).SetBucketID(bucketID).
		SetOperation(operation).SetIdempotencyKey(key).Save(ctx)
	if generated.IsConstraintError(err) {
		row, err = r.client.ReplicaTask.Query().Where(replicatask.IdempotencyKeyEQ(key)).Only(ctx)
	}
	if err != nil {
		return domain.ReplicaTask{}, mapEntError(err)
	}
	return mapReplicaTask(row), nil
}

func (r *replicaTasks) Claim(ctx context.Context, now time.Time, lease time.Duration) (domain.ReplicaTaskLease, error) {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return domain.ReplicaTaskLease{}, mapEntError(err)
	}
	defer tx.Rollback()
	query := tx.ReplicaTask.Query().Where(replicatask.StatusEQ(domain.ReplicaPending), replicatask.NextAttemptAtLTE(now)).
		Order(generated.Asc(replicatask.FieldNextAttemptAt), generated.Asc(replicatask.FieldID)).ForUpdate(entsql.WithLockAction(entsql.SkipLocked)).Limit(1)
	row, err := query.First(ctx)
	if generated.IsNotFound(err) {
		return domain.ReplicaTaskLease{}, repository.ErrReplicaTaskEmpty
	}
	if err != nil {
		return domain.ReplicaTaskLease{}, mapEntError(err)
	}
	token, err := randomLeaseToken()
	if err != nil {
		return domain.ReplicaTaskLease{}, err
	}
	until := now.Add(lease)
	row, err = tx.ReplicaTask.UpdateOne(row).SetStatus(domain.ReplicaRunning).AddAttempts(1).
		AddOperationVersion(1).SetLeaseToken(token).SetLeaseUntil(until).Save(ctx)
	if err != nil {
		return domain.ReplicaTaskLease{}, mapEntError(err)
	}
	if err := tx.Commit(); err != nil {
		return domain.ReplicaTaskLease{}, mapEntError(err)
	}
	return domain.ReplicaTaskLease{Task: mapReplicaTask(row), LeaseToken: token, LeaseUntil: until}, nil
}

func (r *replicaTasks) Complete(ctx context.Context, id int, token string, version int) error {
	where := replicatask.And(activeReplicaLease(id, token, version), replicatask.OperationNEQ(domain.ReplicaTaskCleanup))
	return finishReplicaTask(ctx, r.client.ReplicaTask, where)
}

func finishReplicaTask(ctx context.Context, client *generated.ReplicaTaskClient, where predicate.ReplicaTask) error {
	count, err := client.Update().Where(where).SetStatus(domain.ReplicaSuccess).SetLeaseToken("").ClearLeaseUntil().SetLastError("").Save(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if count != 1 {
		return repository.ErrReplicaTaskLeaseLost
	}
	return nil
}

func activeReplicaLease(id int, token string, version int) predicate.ReplicaTask {
	return replicatask.And(replicatask.IDEQ(id), replicatask.StatusEQ(domain.ReplicaRunning), replicatask.LeaseTokenEQ(token),
		replicatask.OperationVersionEQ(version), replicatask.LeaseUntilGT(time.Now()))
}

func lockReplicaTask(ctx context.Context, tx *generated.Tx, lease domain.ReplicaTaskLease) (*generated.ReplicaTask, error) {
	task, err := tx.ReplicaTask.Query().Where(activeReplicaLease(lease.Task.ID, lease.LeaseToken, lease.Task.OperationVersion),
		replicatask.ImageIDEQ(lease.Task.ImageID), replicatask.BucketIDEQ(lease.Task.BucketID),
		replicatask.OperationEQ(lease.Task.Operation)).ForUpdate().Only(ctx)
	if err != nil && !generated.IsNotFound(err) {
		return nil, mapEntError(err)
	}
	if task == nil || task.LeaseUntil == nil || !task.LeaseUntil.After(time.Now()) {
		return nil, repository.ErrReplicaTaskLeaseLost
	}
	return task, nil
}

func completeReplicaTask(ctx context.Context, tx *generated.Tx, lease domain.ReplicaTaskLease) error {
	return finishReplicaTask(ctx, tx.ReplicaTask, activeReplicaLease(lease.Task.ID, lease.LeaseToken, lease.Task.OperationVersion))
}

func (r *replicaTasks) Fail(ctx context.Context, id int, token string, version int, message string, next time.Time) error {
	count, err := r.client.ReplicaTask.Update().Where(activeReplicaLease(id, token, version)).SetStatus(domain.ReplicaPending).SetLeaseToken("").ClearLeaseUntil().SetLastError(message).SetNextAttemptAt(next).Save(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if count != 1 {
		return repository.ErrReplicaTaskLeaseLost
	}
	return nil
}

func (r *replicaTasks) RequeueExpired(ctx context.Context, now time.Time) (int, error) {
	count, err := r.client.ReplicaTask.Update().Where(replicatask.StatusEQ(domain.ReplicaRunning), replicatask.LeaseUntilLTE(now)).SetStatus(domain.ReplicaPending).SetLeaseToken("").ClearLeaseUntil().SetNextAttemptAt(now).Save(ctx)
	return count, mapEntError(err)
}

func (r *replicaTasks) Get(ctx context.Context, id int) (domain.ReplicaTask, error) {
	row, err := r.client.ReplicaTask.Get(ctx, id)
	return mapReplicaTask(row), mapEntError(err)
}

func mapReplicaTask(row *generated.ReplicaTask) domain.ReplicaTask {
	if row == nil {
		return domain.ReplicaTask{}
	}
	objectKey, _ := row.CleanupArtifacts["object_key"].(string)
	thumbnailKey, _ := row.CleanupArtifacts["thumbnail_key"].(string)
	return domain.ReplicaTask{ID: row.ID, ImageID: row.ImageID, BucketID: row.BucketID, Attempts: row.Attempts,
		OperationVersion: row.OperationVersion, Operation: row.Operation, IdempotencyKey: row.IdempotencyKey, Status: row.Status,
		LeaseToken: row.LeaseToken, NextAttemptAt: row.NextAttemptAt, LeaseUntil: row.LeaseUntil, LastError: row.LastError,
		Cleanup: domain.ReplicaArtifact{ObjectKey: objectKey, ThumbnailKey: thumbnailKey,
			Metadata: ReplicaMetadata(row.CleanupArtifacts, false), ThumbnailMetadata: ReplicaMetadata(row.CleanupArtifacts, true)}}
}

func randomLeaseToken() (string, error) {
	var value [18]byte
	if _, err := rand.Read(value[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(value[:]), nil
}
