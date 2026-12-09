package domain

import "time"

const (
	ReplicaTaskCopy    = "copy"
	ReplicaTaskDelete  = "delete"
	ReplicaTaskCleanup = "cleanup"
	ReplicaPending     = "pending"
	ReplicaRunning     = "running"
	ReplicaSuccess     = "success"
	ReplicaFailed      = "failed"
	ReplicaCanceled    = "canceled"
	ReplicaDeleting    = "deleting"
	ReplicaDeleted     = "deleted"
)

type ReplicaTask struct {
	ID, ImageID, BucketID, Attempts, OperationVersion int
	Operation, IdempotencyKey, Status, LeaseToken     string
	NextAttemptAt                                     time.Time
	LeaseUntil                                        *time.Time
	LastError                                         string
	Cleanup                                           ReplicaArtifact
}

type ReplicaTaskLease struct {
	Task       ReplicaTask
	LeaseToken string
	LeaseUntil time.Time
}

type ReplicaArtifact struct {
	ImageID, SourceBucketID           int
	ObjectKey, ThumbnailKey           string
	MIME, ThumbnailMIME               string
	Size, ThumbnailSize               int64
	Metadata, ThumbnailMetadata       map[string]string
	OriginalDeleted, ThumbnailDeleted bool
}
