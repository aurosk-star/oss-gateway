package repository

import (
	"context"
	"errors"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
)

var (
	ErrReplicaTaskEmpty     = errors.New("no replica task available")
	ErrReplicaTaskLeaseLost = errors.New("replica task lease lost")
	ErrReplicaTaskObsolete  = errors.New("replica task is obsolete")
)

type ReplicaTasks interface {
	Enqueue(context.Context, int, int, string, string) (domain.ReplicaTask, error)
	Claim(context.Context, time.Time, time.Duration) (domain.ReplicaTaskLease, error)
	Complete(context.Context, int, string, int) error
	Fail(context.Context, int, string, int, string, time.Time) error
	RequeueExpired(context.Context, time.Time) (int, error)
	Get(context.Context, int) (domain.ReplicaTask, error)
}

type ReplicaSource interface {
	Artifact(context.Context, domain.ReplicaTaskLease) (domain.ReplicaArtifact, error)
	PrepareCopy(context.Context, domain.ReplicaTaskLease, domain.ReplicaArtifact) error
	RecordCopy(context.Context, domain.ReplicaTaskLease, domain.ReplicaArtifact) error
	MarkCopySuccess(context.Context, domain.ReplicaTaskLease, domain.ReplicaArtifact, storage.Info, storage.Info) error
	MarkDeleteSuccess(context.Context, domain.ReplicaTaskLease, bool, bool) error
	MarkCleanupSuccess(context.Context, domain.ReplicaTaskLease) error
}
