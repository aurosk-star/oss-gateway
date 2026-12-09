package repository

import (
	"context"
	"errors"
	"time"

	"oneimg/internal/domain"
)

var (
	ErrImageQuota           = errors.New("image quota exceeded")
	ErrImageCommitUncertain = errors.New("image commit outcome unknown")
)

type LocalImages interface {
	Buckets(context.Context) ([]domain.LocalBucket, error)
	Tags(context.Context) ([]UploadTag, error)
	ValidateFolder(context.Context, int, int) error
	TrackUpload(context.Context, PendingLocalUpload) error
	RecordUploadArtifact(context.Context, string, bool, map[string]string) error
	ExpiredUploads(context.Context, time.Time) ([]PendingLocalUpload, error)
	ClaimExpiredUpload(context.Context, string, time.Time) (bool, error)
	ForgetUpload(context.Context, string) error
	Publish(context.Context, string, domain.Principal, domain.LocalImage, []int) (domain.LocalImage, error)
	FindByPath(context.Context, string) (domain.LocalImage, error)
	FindByID(context.Context, int) (domain.LocalImage, error)
	BeginDeletion(context.Context, int) (domain.LocalImageDeletion, error)
	MarkArtifactDeleted(context.Context, int, bool) error
	FinishDeletion(context.Context, int) error
}

type UploadTag struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type PendingLocalUpload struct {
	ID, Key, ThumbnailKey         string
	ExpiresAt                     time.Time
	BucketID                      int
	OriginalBytes, ThumbnailBytes int64
	Metadata, ThumbnailMetadata   map[string]string
}
