package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type PrivateFiles interface {
	Buckets(context.Context, domain.Principal, domain.AuthSettings) ([]domain.LocalBucket, error)
	List(context.Context, int, int, int) ([]domain.PrivateFile, int, error)
	Owned(context.Context, int, int) (domain.PrivateFile, error)
	Reserve(context.Context, int, domain.PrivateFile, time.Time) (domain.PrivateFile, error)
	RecordStoragePart(context.Context, int, time.Time, domain.PrivateStoragePart) error
	Publish(context.Context, int, int, time.Time, time.Time) (domain.PrivateFile, error)
	BeginDeletion(context.Context, int, int, time.Time) (domain.PrivateFile, error)
	ClaimCleanup(context.Context, time.Time, time.Time) (domain.PrivateFile, bool, error)
	FinishCleanup(context.Context, domain.PrivateFile) error
	ListShares(context.Context, int, int, time.Time) ([]domain.FileShare, error)
	CreateShare(context.Context, int, int, string, time.Time, time.Time) (domain.FileShare, error)
	RevokeShare(context.Context, int, int, int) error
	SharedFile(context.Context, string, time.Time) (domain.PrivateFile, error)
	DeleteExpiredShares(context.Context, time.Time) error
}
