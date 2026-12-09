package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func TestReplicaWorkerPreservesEncryptedLocalBytes(t *testing.T) {
	ctx := context.Background()
	const secret = "replica-test-secret"
	root := t.TempDir()
	local, err := storage.NewLocal(root, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = local.(io.Closer).Close() })
	decoder, err := media.NewLocalStore(root, secret)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = decoder.Close() })
	original := []byte("encrypted original")
	const key = "images/original.jpg"
	if _, err := local.Put(ctx, storage.Ref{Key: key}, bytes.NewReader(original), storage.PutOptions{Size: int64(len(original)), Encrypted: true}); err != nil {
		t.Fatal(err)
	}
	wantStored, err := decoder.ReadStored(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	tasks := &replicaTaskFake{lease: domain.ReplicaTaskLease{Task: domain.ReplicaTask{
		ID: 9, ImageID: 3, BucketID: 2, OperationVersion: 4, Operation: domain.ReplicaTaskCopy,
	}, LeaseToken: "lease", LeaseUntil: time.Now().Add(time.Minute)}}
	source := &replicaSourceFake{artifact: ReplicaArtifact{
		ImageID: 3, SourceBucketID: 1, ObjectKey: key, MIME: "image/jpeg", Size: int64(len(wantStored)),
	}}
	target := &replicaDriverFake{objects: make(map[string][]byte)}
	worker := NewReplicaWorker(tasks, source, replicaResolverFake{1: local, 2: target}, nil)
	if err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	gotStored := target.objects[source.prepared.ObjectKey]
	if !source.copied || !media.IsEncryptedStored(gotStored) || !bytes.Equal(gotStored, wantStored) {
		t.Fatal("replica did not store the canonical ciphertext")
	}
	if len(source.recorded) != 1 || source.recorded[0].Metadata[storage.MetadataEncrypted] != "true" {
		t.Fatal("replica did not retain its encryption marker")
	}
}

type replicaTaskFake struct {
	lease      domain.ReplicaTaskLease
	claimed    bool
	completed  bool
	failures   int
	failedText string
}

func (f *replicaTaskFake) Enqueue(context.Context, int, int, string, string) (domain.ReplicaTask, error) {
	return domain.ReplicaTask{}, nil
}
func (f *replicaTaskFake) Claim(context.Context, time.Time, time.Duration) (domain.ReplicaTaskLease, error) {
	if f.claimed {
		return domain.ReplicaTaskLease{}, repository.ErrReplicaTaskEmpty
	}
	f.claimed = true
	return f.lease, nil
}
func (f *replicaTaskFake) Complete(_ context.Context, id int, token string, version int) error {
	if id != f.lease.Task.ID || token != f.lease.LeaseToken || version != f.lease.Task.OperationVersion {
		return repository.ErrReplicaTaskLeaseLost
	}
	f.completed = true
	return nil
}
func (f *replicaTaskFake) Fail(_ context.Context, id int, token string, version int, message string, _ time.Time) error {
	if id != f.lease.Task.ID || token != f.lease.LeaseToken || version != f.lease.Task.OperationVersion {
		return repository.ErrReplicaTaskLeaseLost
	}
	f.failures++
	f.failedText = message
	return nil
}
func (f *replicaTaskFake) RequeueExpired(context.Context, time.Time) (int, error) { return 0, nil }
func (f *replicaTaskFake) Get(context.Context, int) (domain.ReplicaTask, error) {
	return f.lease.Task, nil
}

type replicaSourceFake struct {
	artifact ReplicaArtifact
	prepared ReplicaArtifact
	recorded []ReplicaArtifact
	copied   bool
}

func (f *replicaSourceFake) Artifact(context.Context, domain.ReplicaTaskLease) (ReplicaArtifact, error) {
	return f.artifact, nil
}
func (f *replicaSourceFake) PrepareCopy(_ context.Context, _ domain.ReplicaTaskLease, target ReplicaArtifact) error {
	f.prepared = target
	return nil
}
func (f *replicaSourceFake) RecordCopy(_ context.Context, _ domain.ReplicaTaskLease, target ReplicaArtifact) error {
	f.recorded = append(f.recorded, target)
	return nil
}
func (f *replicaSourceFake) MarkCopySuccess(_ context.Context, _ domain.ReplicaTaskLease, _ ReplicaArtifact, _, _ storage.Info) error {
	f.copied = true
	return nil
}
func (f *replicaSourceFake) MarkDeleteSuccess(context.Context, domain.ReplicaTaskLease, bool, bool) error {
	return nil
}
func (f *replicaSourceFake) MarkCleanupSuccess(context.Context, domain.ReplicaTaskLease) error {
	return nil
}

type replicaResolverFake map[int]storage.Driver

func (f replicaResolverFake) Resolve(_ context.Context, bucketID int) (storage.Driver, error) {
	driver, ok := f[bucketID]
	if !ok {
		return nil, errors.New("bucket not registered")
	}
	return driver, nil
}

type replicaDriverFake struct {
	objects map[string][]byte
	putErr  error
	statErr error
	readers []*trackingReadCloser
}

type trackingReadCloser struct {
	io.Reader
	closed bool
}

func (r *trackingReadCloser) Close() error {
	r.closed = true
	return nil
}

func (f *replicaDriverFake) Put(_ context.Context, ref storage.Ref, reader io.Reader, options storage.PutOptions) (storage.Info, error) {
	if f.putErr != nil {
		return storage.Info{}, f.putErr
	}
	value, err := io.ReadAll(reader)
	if err != nil {
		return storage.Info{}, err
	}
	f.objects[ref.Key] = value
	return storage.Info{Size: int64(len(value)), ContentType: options.ContentType, Metadata: map[string]string{"file_id": ref.Key}}, nil
}
func (f *replicaDriverFake) Get(_ context.Context, ref storage.Ref) (io.ReadCloser, error) {
	value, ok := f.objects[ref.Key]
	if !ok {
		return nil, storage.ErrNotFound
	}
	reader := &trackingReadCloser{Reader: strings.NewReader(string(value))}
	f.readers = append(f.readers, reader)
	return reader, nil
}
func (f *replicaDriverFake) Stat(_ context.Context, ref storage.Ref) (storage.Info, error) {
	if f.statErr != nil {
		return storage.Info{}, f.statErr
	}
	value, ok := f.objects[ref.Key]
	if !ok {
		return storage.Info{}, storage.ErrNotFound
	}
	return storage.Info{Size: int64(len(value))}, nil
}
func (f *replicaDriverFake) Delete(_ context.Context, ref storage.Ref) error {
	if _, ok := f.objects[ref.Key]; !ok {
		return storage.ErrNotFound
	}
	delete(f.objects, ref.Key)
	return nil
}
func (f *replicaDriverFake) Probe(context.Context) error { return nil }

func TestReplicaWorkerCopiesArtifactAndCompletesLease(t *testing.T) {
	ctx := context.Background()
	sourceDriver := &replicaDriverFake{objects: map[string][]byte{"images/a.jpg": []byte("image"), "images/a-thumb.jpg": []byte("thumb")}}
	targetDriver := &replicaDriverFake{objects: make(map[string][]byte)}
	tasks := &replicaTaskFake{lease: domain.ReplicaTaskLease{Task: domain.ReplicaTask{ID: 10, ImageID: 3, BucketID: 2, Attempts: 1, Operation: domain.ReplicaTaskCopy, OperationVersion: 4}, LeaseToken: "lease", LeaseUntil: time.Now().Add(time.Minute)}}
	source := &replicaSourceFake{artifact: ReplicaArtifact{ImageID: 3, SourceBucketID: 1, ObjectKey: "images/a.jpg", ThumbnailKey: "images/a-thumb.jpg", MIME: "image/jpeg", ThumbnailMIME: "image/jpeg", Size: 5, ThumbnailSize: 5}}
	worker := NewReplicaWorker(tasks, source, replicaResolverFake{1: sourceDriver, 2: targetDriver}, nil)

	if err := worker.RunOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if !source.copied || tasks.failures != 0 {
		t.Fatalf("copy was not completed: task=%+v source=%+v", tasks, source)
	}
	if string(targetDriver.objects["replicas/3/10/4/original/a.jpg"]) != "image" ||
		string(targetDriver.objects["replicas/3/10/4/thumbnail/a-thumb.jpg"]) != "thumb" {
		t.Fatalf("copied objects do not match source: %#v", targetDriver.objects)
	}
	if len(source.recorded) != 2 ||
		source.recorded[0].Metadata["file_id"] != source.prepared.ObjectKey ||
		source.recorded[0].ThumbnailMetadata != nil ||
		source.recorded[1].ThumbnailMetadata["file_id"] != source.prepared.ThumbnailKey {
		t.Fatalf("journaled provider metadata = %#v", source.recorded)
	}
}

func TestStableReadFallsBackToNextReplica(t *testing.T) {
	ctx := context.Background()
	driver := &replicaDriverFake{objects: map[string][]byte{"good/key": []byte("available")}}
	reader, selected, err := StableRead(ctx, replicaResolverFake{2: driver}, []ReplicaCandidate{{BucketID: 1, Key: "missing/key"}, {BucketID: 2, Key: "good/key"}})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	value, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "available" || selected.BucketID != 2 {
		t.Fatalf("fallback selected bucket %d with content %q", selected.BucketID, value)
	}
}

func TestStableReadFallsBackWhenStatCannotConfirmReader(t *testing.T) {
	ctx := context.Background()
	first := &replicaDriverFake{objects: map[string][]byte{"stale/key": []byte("stale")}, statErr: storage.ErrNotFound}
	second := &replicaDriverFake{objects: map[string][]byte{"good/key": []byte("available")}}
	reader, selected, err := StableRead(ctx, replicaResolverFake{1: first, 2: second}, []ReplicaCandidate{{BucketID: 1, Key: "stale/key"}, {BucketID: 2, Key: "good/key"}})
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	value, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != "available" || selected.BucketID != 2 {
		t.Fatalf("fallback selected bucket %d with content %q", selected.BucketID, value)
	}
	if len(first.readers) != 1 || !first.readers[0].closed {
		t.Fatalf("reader from failed Stat was not closed: %#v", first.readers)
	}
}

func TestRetryDelayIsExponentialAndBounded(t *testing.T) {
	if got := retryDelay(1); got != time.Second {
		t.Fatalf("retryDelay(1) = %s", got)
	}
	if got := retryDelay(4); got != 8*time.Second {
		t.Fatalf("retryDelay(4) = %s", got)
	}
	if got := retryDelay(30); got != 512*time.Second {
		t.Fatalf("retryDelay(30) = %s", got)
	}
}
