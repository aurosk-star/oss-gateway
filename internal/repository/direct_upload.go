package repository

import (
	"context"
	"errors"
	"time"

	"oneimg/internal/domain"
)

var (
	ErrBucketCapacity    = errors.New("storage bucket capacity exceeded")
	ErrDirectUploadSize  = errors.New("direct upload exceeds site file size")
	ErrDirectUploadType  = errors.New("direct upload media type is disabled")
	ErrDirectUploadEmpty = errors.New("no direct upload task available")
)

const (
	DirectUploadMaxAttempts = 3
	// Allow a provider that accepted a PUT near signature expiry to finish.
	DirectUploadCleanupGrace = 30 * time.Second
)

type DirectUploadReservation struct {
	UserID, BucketID                            int
	TaskID, ObjectKey, Filename, MIME, Checksum string
	Size                                        int64
	ExpiresAt                                   time.Time
	APIToken                                    bool
	ClientID                                    string
	FolderID                                    int
	Tags                                        []string
}

type DirectUploadTasks interface {
	Reserve(context.Context, DirectUploadReservation) (domain.DirectUploadTask, error)
	Get(context.Context, int, string) (domain.DirectUploadTask, error)
	List(context.Context, int, int) ([]domain.DirectUploadTask, error)
	Expired(context.Context, time.Time, int) ([]domain.DirectUploadTask, error)
	DeferCleanup(context.Context, string, time.Time) error
	SetSigned(context.Context, int, string, string, string, string, time.Time, bool) (domain.DirectUploadTask, error)
	Retry(context.Context, int, string) (domain.DirectUploadTask, error)
	Expire(context.Context, int, string, time.Time) (domain.DirectUploadTask, error)
	BeginCleanup(context.Context, int, string, string, time.Time) (domain.DirectUploadTask, error)
	BeginFallback(context.Context, int, string, time.Time, time.Duration) (domain.DirectUploadTask, error)
	EndFallback(context.Context, domain.DirectUploadTask, string) (domain.DirectUploadTask, error)
	Queue(context.Context, int, string, time.Time) (domain.DirectUploadTask, error)
}

type DirectUploadWorkerTasks interface {
	DirectUploadTasks
	UploadSettings(context.Context) (domain.AuthSettings, error)
	Claim(context.Context, time.Time, time.Duration) (domain.DirectUploadTask, error)
	StageArtifacts(context.Context, domain.DirectUploadTask, map[string]int64) error
	Publish(context.Context, domain.DirectUploadTask, domain.LocalImage, bool) (domain.DirectUploadTask, error)
	FinishCleanup(context.Context, string, string) error
	Fail(context.Context, string, string, string, bool, time.Time) error
}
