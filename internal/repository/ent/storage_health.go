package ent

import (
	"context"
	"time"

	"github.com/google/uuid"

	generated "oneimg/ent"
	"oneimg/ent/storagecheck"
	"oneimg/internal/repository"
)

type storageHealth struct{ client *generated.Client }

func NewStorageHealth(client *generated.Client) repository.StorageHealth {
	return &storageHealth{client: client}
}

func (r *storageHealth) Claim(ctx context.Context, bucketID int, slot, now time.Time, duration time.Duration) (repository.StorageCheckLease, error) {
	token := uuid.NewString()
	until := now.Add(duration)
	row, err := r.client.StorageCheck.Create().SetBucketID(bucketID).SetSlot(slot).
		SetLeaseToken(token).SetLeaseUntil(until).Save(ctx)
	if err == nil {
		return repository.StorageCheckLease{ID: row.ID, Token: token}, nil
	}
	if !generated.IsConstraintError(err) {
		return repository.StorageCheckLease{}, mapEntError(err)
	}
	// A canceled probe or an expired lease can be reclaimed. This conditional
	// update also serializes contenders after the original INSERT conflict.
	row, err = r.client.StorageCheck.Query().Where(storagecheck.BucketIDEQ(bucketID), storagecheck.SlotEQ(slot)).
		Select(storagecheck.FieldID).Only(ctx)
	if generated.IsNotFound(err) {
		return repository.StorageCheckLease{}, nil
	}
	if err != nil {
		return repository.StorageCheckLease{}, mapEntError(err)
	}
	err = r.client.StorageCheck.UpdateOneID(row.ID).Where(storagecheck.CheckedAtIsNil(),
		storagecheck.Or(storagecheck.LeaseUntilIsNil(), storagecheck.LeaseUntilLTE(now))).
		SetLeaseToken(token).SetLeaseUntil(until).Exec(ctx)
	if generated.IsNotFound(err) {
		return repository.StorageCheckLease{}, nil
	}
	if err != nil {
		return repository.StorageCheckLease{}, mapEntError(err)
	}
	return repository.StorageCheckLease{ID: row.ID, Token: token}, nil
}

func (r *storageHealth) Complete(ctx context.Context, lease repository.StorageCheckLease, check repository.StorageCheck) error {
	_, err := r.client.StorageCheck.Update().Where(storagecheck.IDEQ(lease.ID), storagecheck.LeaseTokenEQ(lease.Token),
		storagecheck.CheckedAtIsNil(), storagecheck.LeaseUntilGT(check.CheckedAt)).
		SetCheckedAt(check.CheckedAt).SetSuccess(check.Success).ClearLeaseUntil().SetLeaseToken("").
		SetDurationMs(check.DurationMS).SetMessage(check.Message).Save(ctx)
	return mapEntError(err)
}

func (r *storageHealth) Release(ctx context.Context, lease repository.StorageCheckLease) error {
	_, err := r.client.StorageCheck.Update().Where(storagecheck.IDEQ(lease.ID), storagecheck.LeaseTokenEQ(lease.Token),
		storagecheck.CheckedAtIsNil()).ClearLeaseUntil().SetLeaseToken("").Save(ctx)
	return mapEntError(err)
}

func (r *storageHealth) History(ctx context.Context, since time.Time) ([]repository.StorageCheck, error) {
	rows, err := r.client.StorageCheck.Query().Where(storagecheck.SlotGTE(since), storagecheck.CheckedAtNotNil()).
		Order(generated.Asc(storagecheck.FieldSlot)).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	checks := make([]repository.StorageCheck, 0, len(rows))
	for _, row := range rows {
		checks = append(checks, repository.StorageCheck{
			BucketID: row.BucketID, Slot: row.Slot, CheckedAt: *row.CheckedAt,
			Success: row.Success, DurationMS: row.DurationMs, Message: row.Message,
		})
	}
	return checks, nil
}

func (r *storageHealth) Prune(ctx context.Context, before time.Time) error {
	_, err := r.client.StorageCheck.Delete().Where(storagecheck.SlotLT(before)).Exec(ctx)
	return mapEntError(err)
}
