package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"path"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

var (
	ErrReplicaUnavailable = errors.New("replica source unavailable")
)

// ReplicaDriverResolver is implemented by the storage registry. It must return
// a driver whose credentials and endpoint belong to bucketID.
type ReplicaDriverResolver interface {
	Resolve(context.Context, int) (storage.Driver, error)
}

type ReplicaArtifact = domain.ReplicaArtifact

// ReplicaSource owns the database-side image and replica state transitions.
// Implementations must make MarkCopySuccess and MarkDeleteSuccess idempotent.
type ReplicaSource = repository.ReplicaSource

type ReplicaWorker struct {
	tasks    repository.ReplicaTasks
	source   ReplicaSource
	drivers  ReplicaDriverResolver
	now      func() time.Time
	lease    time.Duration
	maxRetry int
}

func NewReplicaWorker(tasks repository.ReplicaTasks, source ReplicaSource, drivers ReplicaDriverResolver, now func() time.Time) *ReplicaWorker {
	if now == nil {
		now = time.Now
	}
	return &ReplicaWorker{tasks: tasks, source: source, drivers: drivers, now: now, lease: 2 * time.Minute, maxRetry: 8}
}

func (w *ReplicaWorker) SetLeaseDuration(value time.Duration) {
	if value > 0 {
		w.lease = value
	}
}

func (w *ReplicaWorker) SetMaxRetries(value int) {
	if value > 0 {
		w.maxRetry = value
	}
}

// RunOnce claims at most one task. Empty queues are normal and return nil.
func (w *ReplicaWorker) RunOnce(ctx context.Context) error {
	now := w.now().UTC()
	if _, err := w.tasks.RequeueExpired(ctx, now); err != nil {
		return err
	}
	lease, err := w.tasks.Claim(ctx, now, w.lease)
	if errors.Is(err, repository.ErrReplicaTaskEmpty) {
		return nil
	}
	if err != nil {
		return err
	}
	opCtx, cancel := context.WithDeadline(ctx, lease.LeaseUntil)
	defer cancel()
	switch lease.Task.Operation {
	case domain.ReplicaTaskCopy:
		err = w.copy(opCtx, lease)
	case domain.ReplicaTaskDelete:
		err = w.delete(opCtx, lease)
	case domain.ReplicaTaskCleanup:
		err = w.cleanup(opCtx, lease)
	default:
		err = fmt.Errorf("unsupported replica operation %q", lease.Task.Operation)
	}
	if err == nil || errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		return nil
	}
	if errors.Is(err, repository.ErrReplicaTaskObsolete) {
		err = w.tasks.Complete(ctx, lease.Task.ID, lease.LeaseToken, lease.Task.OperationVersion)
	} else {
		err = w.fail(ctx, lease, err)
	}
	if errors.Is(err, repository.ErrReplicaTaskLeaseLost) {
		return nil
	}
	return err
}

// Run polls the durable task queue until the application context is canceled.
// A processing error stops the loop so the application can report or restart it.
func (w *ReplicaWorker) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := w.RunOnce(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (w *ReplicaWorker) copy(ctx context.Context, lease domain.ReplicaTaskLease) error {
	artifact, err := w.source.Artifact(ctx, lease)
	if err != nil {
		return err
	}
	source, err := w.drivers.Resolve(ctx, artifact.SourceBucketID)
	if err != nil {
		return errors.Join(ErrReplicaUnavailable, err)
	}
	target, err := w.drivers.Resolve(ctx, lease.Task.BucketID)
	if err != nil {
		return errors.Join(ErrReplicaUnavailable, err)
	}
	original := storage.Ref{Key: artifact.ObjectKey, Metadata: artifact.Metadata}
	thumbnail := storage.Ref{Key: artifact.ThumbnailKey, Metadata: artifact.ThumbnailMetadata}
	mainReader, mainSourceInfo, err := openReplicaObject(ctx, source, original, artifact.Size)
	if err != nil {
		return err
	}
	defer mainReader.Close()
	thumbnailReader, thumbnailSourceInfo, err := openReplicaObject(ctx, source, thumbnail, artifact.ThumbnailSize)
	if err != nil {
		return err
	}
	if thumbnailReader != nil {
		defer thumbnailReader.Close()
	}
	prefix := fmt.Sprintf("replicas/%d/%d/%d", lease.Task.ImageID, lease.Task.ID, lease.Task.OperationVersion)
	staged := domain.ReplicaArtifact{
		ObjectKey: path.Join(prefix, "original", path.Base(original.Key)),
		Size:      mainSourceInfo.Size, ThumbnailSize: thumbnailSourceInfo.Size,
	}
	if thumbnail.Key != "" {
		staged.ThumbnailKey = path.Join(prefix, "thumbnail", path.Base(thumbnail.Key))
	}
	if err := w.source.PrepareCopy(ctx, lease, staged); err != nil {
		return err
	}
	mainInfo, err := putReplicaObject(ctx, target, mainReader, staged.ObjectKey, mainSourceInfo, artifact.MIME)
	if err != nil {
		return err
	}
	staged.Metadata = mainInfo.Metadata
	if err := w.recordCopy(ctx, lease, staged, target); err != nil {
		return err
	}

	var thumbInfo storage.Info
	if staged.ThumbnailKey != "" {
		thumbInfo, err = putReplicaObject(ctx, target, thumbnailReader, staged.ThumbnailKey, thumbnailSourceInfo, artifact.ThumbnailMIME)
		if err != nil {
			return err
		}
		staged.ThumbnailMetadata = thumbInfo.Metadata
		if err := w.recordCopy(ctx, lease, staged, target); err != nil {
			return err
		}
	}
	return w.source.MarkCopySuccess(ctx, lease, staged, mainInfo, thumbInfo)
}

func openReplicaObject(ctx context.Context, driver storage.Driver, ref storage.Ref, expected int64) (io.ReadCloser, storage.Info, error) {
	if ref.Key == "" {
		return nil, storage.Info{}, nil
	}
	if stored, ok := driver.(storage.StoredObjectReader); ok {
		return stored.GetStored(ctx, ref)
	}
	info, err := driver.Stat(ctx, ref)
	if err != nil {
		return nil, storage.Info{}, err
	}
	if info.Size < 0 {
		info.Size = expected
	}
	info.Metadata = ref.Metadata
	reader, err := driver.Get(ctx, ref)
	return reader, info, err
}

func putReplicaObject(ctx context.Context, target storage.Driver, reader io.Reader, key string, sourceInfo storage.Info, mime string) (storage.Info, error) {
	encrypted := sourceInfo.Metadata[storage.MetadataEncrypted] == "true"
	if encrypted {
		mime = "application/octet-stream"
	}
	info, err := target.Put(ctx, storage.Ref{Key: key}, reader, storage.PutOptions{Size: sourceInfo.Size, ContentType: mime})
	if err == nil && encrypted {
		metadata := make(map[string]string, len(info.Metadata)+1)
		maps.Copy(metadata, info.Metadata)
		metadata[storage.MetadataEncrypted] = "true"
		info.Metadata = metadata
	}
	return info, err
}

func (w *ReplicaWorker) recordCopy(ctx context.Context, lease domain.ReplicaTaskLease, staged domain.ReplicaArtifact, target storage.Driver) error {
	journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := w.source.RecordCopy(journalCtx, lease, staged); err != nil {
		// The journal already contains the object keys. Clean up returned
		// provider IDs here if the journal could not persist them.
		return errors.Join(err, deleteReplicaObject(journalCtx, target, staged.ObjectKey, staged.Metadata),
			deleteReplicaObject(journalCtx, target, staged.ThumbnailKey, staged.ThumbnailMetadata))
	}
	return nil
}

func (w *ReplicaWorker) delete(ctx context.Context, lease domain.ReplicaTaskLease) error {
	artifact, err := w.source.Artifact(ctx, lease)
	if err != nil {
		return err
	}
	driver, err := resolveDriverForDelete(ctx, w.drivers, lease.Task.BucketID)
	if err != nil {
		return err
	}
	originalDeleted, thumbnailDeleted := artifact.OriginalDeleted, artifact.ThumbnailDeleted
	if !originalDeleted {
		if err := deleteReplicaObject(ctx, driver, artifact.ObjectKey, artifact.Metadata); err != nil {
			return err
		}
		originalDeleted = true
	}
	var deleteErr error
	if !thumbnailDeleted {
		deleteErr = deleteReplicaObject(ctx, driver, artifact.ThumbnailKey, artifact.ThumbnailMetadata)
		thumbnailDeleted = deleteErr == nil
	}
	return errors.Join(deleteErr, w.source.MarkDeleteSuccess(ctx, lease, originalDeleted, thumbnailDeleted))
}

func (w *ReplicaWorker) cleanup(ctx context.Context, lease domain.ReplicaTaskLease) error {
	driver, err := resolveDriverForDelete(ctx, w.drivers, lease.Task.BucketID)
	if err != nil {
		return err
	}
	artifact := lease.Task.Cleanup
	err = errors.Join(deleteReplicaObject(ctx, driver, artifact.ObjectKey, artifact.Metadata),
		deleteReplicaObject(ctx, driver, artifact.ThumbnailKey, artifact.ThumbnailMetadata))
	if err != nil {
		return err
	}
	return w.source.MarkCleanupSuccess(ctx, lease)
}

func resolveDriverForDelete(ctx context.Context, drivers ReplicaDriverResolver, bucketID int) (storage.Driver, error) {
	if resolver, ok := drivers.(interface {
		ResolveForDelete(context.Context, int) (storage.Driver, error)
	}); ok {
		return resolver.ResolveForDelete(ctx, bucketID)
	}
	return drivers.Resolve(ctx, bucketID)
}

func deleteReplicaObject(ctx context.Context, driver storage.Driver, key string, metadata map[string]string) error {
	if key == "" {
		return nil
	}
	err := driver.Delete(ctx, storage.Ref{Key: key, Metadata: metadata})
	if errors.Is(err, storage.ErrNotFound) {
		return nil
	}
	return err
}

func (w *ReplicaWorker) fail(ctx context.Context, lease domain.ReplicaTaskLease, cause error) error {
	delay := retryDelay(lease.Task.Attempts)
	if lease.Task.Attempts >= w.maxRetry {
		delay = 24 * time.Hour
	}
	if err := w.tasks.Fail(ctx, lease.Task.ID, lease.LeaseToken, lease.Task.OperationVersion, safeReplicaError(cause), w.now().UTC().Add(delay)); err != nil {
		return fmt.Errorf("record replica task %d failure: %w", lease.Task.ID, err)
	}
	slog.WarnContext(ctx, "replica task failed", "task_id", lease.Task.ID, "operation", lease.Task.Operation,
		"attempt", lease.Task.Attempts, "retry_in", delay)
	return nil
}

func retryDelay(attempt int) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if attempt > 10 {
		attempt = 10
	}
	return (1 << (attempt - 1)) * time.Second
}

func safeReplicaError(err error) string {
	if err == nil {
		return ""
	}
	const max = 512
	value := err.Error()
	if len(value) > max {
		return value[:max]
	}
	return value
}

// StableRead chooses a preferred successful replica and falls back through the
// supplied bucket order. It never reads a pending, deleting, or failed replica.
type StableReplica struct {
	BucketID int
	Driver   storage.Driver
	Ref      storage.Ref
	Info     storage.Info
}

type ReplicaCandidate struct {
	BucketID int
	Key      string
	Metadata map[string]string
}

func StableRead(ctx context.Context, resolver ReplicaDriverResolver, candidates []ReplicaCandidate) (io.ReadCloser, StableReplica, error) {
	var last error
	for _, candidate := range candidates {
		driver, err := resolver.Resolve(ctx, candidate.BucketID)
		if err != nil {
			last = err
			continue
		}
		reader, err := driver.Get(ctx, storage.Ref{Key: candidate.Key, Metadata: candidate.Metadata})
		if err != nil {
			last = err
			continue
		}
		info, statErr := driver.Stat(ctx, storage.Ref{Key: candidate.Key, Metadata: candidate.Metadata})
		if statErr != nil {
			_ = reader.Close()
			last = statErr
			continue
		}
		return reader, StableReplica{BucketID: candidate.BucketID, Driver: driver, Ref: storage.Ref{Key: candidate.Key, Metadata: candidate.Metadata}, Info: info}, nil
	}
	if last == nil {
		last = storage.ErrNotFound
	}
	return nil, StableReplica{}, last
}
