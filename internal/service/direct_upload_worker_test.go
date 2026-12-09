package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/png"
	"io"
	"maps"
	"strings"
	"testing"
	"time"

	"oneimg/internal/domain"
)

func TestDirectUploadWorkerPublishesVerifiedImage(t *testing.T) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	digest := sha256.Sum256(data)
	task := testDirectUploadTask()
	task.DeclaredSize, task.Checksum = int64(len(data)), hex.EncodeToString(digest[:])
	task.LeaseToken = "worker-lease"
	tasks := &directWorkerTasksFake{directUploadTasksFake: directUploadTasksFake{task: task}}
	provider := &directWorkerProviderFake{data: data, stored: map[string][]byte{}}
	worker := NewDirectUploadWorker(tasks, provider, time.Now)

	if err := worker.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	file := tasks.published
	if !strings.HasPrefix(file.URL, "/uploads/direct/"+task.ID+"/") ||
		file.Width != 8 || file.Height != 6 || file.MIME != "image/png" || file.ThumbnailMIME != "image/webp" {
		t.Fatalf("published image = %+v", file)
	}
	for _, key := range []string{file.Key, file.ThumbnailKey} {
		if size := int64(len(provider.stored[key])); size <= 0 || tasks.artifacts[key] != size {
			t.Fatalf("object %q stored %d bytes, reserved %d bytes", key, size, tasks.artifacts[key])
		}
	}
	if len(provider.deleted) != 0 {
		t.Fatalf("temporary object removed before its PUT signature expired: %v", provider.deleted)
	}

	tasks.task.ImageID = 1
	tasks.task.CleanupArtifacts = map[string]int64{"stale-object": 10}
	if err := worker.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !tasks.finished || len(provider.deleted) != 2 || provider.deleted[0] != task.ObjectKey || provider.deleted[1] != "stale-object" {
		t.Fatalf("completed cleanup = %t, %v", tasks.finished, provider.deleted)
	}
}

func TestDirectUploadWorkerRejectsChecksumMismatchBeforeWriting(t *testing.T) {
	task := testDirectUploadTask()
	data := []byte("data with wrong checksum")
	task.DeclaredSize, task.Checksum = int64(len(data)), strings.Repeat("0", 64)
	tasks := &directWorkerTasksFake{directUploadTasksFake: directUploadTasksFake{task: task}}
	provider := &directWorkerProviderFake{data: data, stored: map[string][]byte{}}
	err := NewDirectUploadWorker(tasks, provider, time.Now).RunOnce(t.Context())
	if err == nil || tasks.failure != "checksum_mismatch" || tasks.retryable || len(provider.stored) > 0 {
		t.Fatalf("worker error = %v, failure = %q, retryable = %t, objects = %v", err, tasks.failure, tasks.retryable, len(provider.stored))
	}
}

func TestDirectUploadWorkerReservesEncodedBytesAndPublishesLogicalSizes(t *testing.T) {
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 8, 6))); err != nil {
		t.Fatal(err)
	}
	task := testDirectUploadTask()
	task.DeclaredSize = int64(imageData.Len())
	tasks := &directWorkerTasksFake{directUploadTasksFake: directUploadTasksFake{task: task}, encrypted: true}
	provider := &directWorkerProviderFake{data: imageData.Bytes(), stored: map[string][]byte{}}
	prefix := []byte("stored-format")
	worker := NewDirectUploadWorker(tasks, provider, time.Now).WithEncryption(func(data []byte) ([]byte, error) {
		return append(bytes.Clone(prefix), data...), nil
	})
	if err := worker.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	file := tasks.published
	if !tasks.publishedEncrypted || file.Size != task.DeclaredSize || file.ThumbnailSize <= 0 {
		t.Fatalf("publication = %+v, encrypted = %t", file, tasks.publishedEncrypted)
	}
	for key, logical := range map[string]int64{file.Key: file.Size, file.ThumbnailKey: file.ThumbnailSize} {
		if raw := provider.stored[key]; !bytes.HasPrefix(raw, prefix) || int64(len(raw)) != logical+int64(len(prefix)) || tasks.artifacts[key] != int64(len(raw)) {
			t.Fatalf("object %q stored %d bytes for logical size %d with reservation %d", key, len(raw), logical, tasks.artifacts[key])
		}
	}
}

type directWorkerTasksFake struct {
	directUploadTasksFake
	artifacts          map[string]int64
	published          domain.LocalImage
	failure            string
	retryable          bool
	finished           bool
	encrypted          bool
	publishedEncrypted bool
}

func (f *directWorkerTasksFake) UploadSettings(context.Context) (domain.AuthSettings, error) {
	return domain.AuthSettings{MaxFileSize: 1000, AllowedTypes: "image/png", Thumbnail: true, EncryptedStorage: f.encrypted}, nil
}

func (f *directWorkerTasksFake) Claim(context.Context, time.Time, time.Duration) (domain.DirectUploadTask, error) {
	return f.task, nil
}

func (f *directWorkerTasksFake) StageArtifacts(_ context.Context, _ domain.DirectUploadTask, artifacts map[string]int64) error {
	f.artifacts = maps.Clone(artifacts)
	return nil
}

func (f *directWorkerTasksFake) Publish(_ context.Context, _ domain.DirectUploadTask, file domain.LocalImage, encrypted bool) (domain.DirectUploadTask, error) {
	f.published = file
	f.publishedEncrypted = encrypted
	return f.task, nil
}

func (f *directWorkerTasksFake) FinishCleanup(context.Context, string, string) error {
	f.finished = true
	return nil
}

func (f *directWorkerTasksFake) Fail(_ context.Context, _, _, code string, retryable bool, _ time.Time) error {
	f.failure, f.retryable = code, retryable
	return nil
}

type directWorkerProviderFake struct {
	directStorageProviderFake
	data    []byte
	stored  map[string][]byte
	deleted []string
}

func (f *directWorkerProviderFake) Get(context.Context, DirectStorageObjectRequest) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(f.data)), nil
}

func (f *directWorkerProviderFake) Put(_ context.Context, request DirectStorageObjectRequest, data []byte, _ string) error {
	f.stored[request.Key] = bytes.Clone(data)
	return nil
}

func (f *directWorkerProviderFake) Delete(_ context.Context, request DirectStorageObjectRequest) error {
	f.deleted = append(f.deleted, request.Key)
	return nil
}
