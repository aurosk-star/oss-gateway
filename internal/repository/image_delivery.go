package repository

import (
	"context"

	"oneimg/internal/domain"
)

type ImageReadSource struct {
	BucketID      int
	Key           string
	Metadata      map[string]string
	PublicBaseURL string
	Encrypted     bool
}

type ImageDelivery interface {
	OrdinaryBuckets(context.Context, domain.Principal, domain.AuthSettings) ([]domain.LocalBucket, error)
	SyncBuckets(context.Context, domain.Principal, domain.AuthSettings) ([]domain.LocalBucket, error)
	DirectBuckets(context.Context, domain.Principal, domain.AuthSettings) ([]domain.LocalBucket, error)
	ReadSources(context.Context, domain.LocalImage, bool) ([]ImageReadSource, error)
	SetAccessSource(context.Context, []int, int, func(domain.LocalImage) bool) (domain.LocalBucket, error)
}
