package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path"
	"strings"
	"time"

	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type DirectUploadWorker struct {
	tasks    repository.DirectUploadWorkerTasks
	provider DirectUploadWorkerProvider
	now      func() time.Time
	encode   func([]byte) ([]byte, error)
}

// WithEncryption supplies the stored-image encoder before the worker starts.
func (w *DirectUploadWorker) WithEncryption(encode func([]byte) ([]byte, error)) *DirectUploadWorker {
	w.encode = encode
	return w
}

func NewDirectUploadWorker(tasks repository.DirectUploadWorkerTasks, provider DirectUploadWorkerProvider, now func() time.Time) *DirectUploadWorker {
	if now == nil {
		now = time.Now
	}
	return &DirectUploadWorker{tasks: tasks, provider: provider, now: now}
}

func (w *DirectUploadWorker) RunOnce(ctx context.Context) error {
	const lease = 2 * time.Minute
	task, err := w.tasks.Claim(ctx, w.now(), lease)
	if errors.Is(err, repository.ErrDirectUploadEmpty) {
		return nil
	}
	if err != nil {
		return err
	}
	workCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if task.ImageID > 0 {
		if err = deleteDirectArtifacts(workCtx, w.provider, task); err != nil {
			return w.fail(ctx, task, "object_cleanup_failed", true, err)
		}
		return w.tasks.FinishCleanup(ctx, task.ID, task.LeaseToken)
	}
	return w.publish(workCtx, ctx, task)
}

func (w *DirectUploadWorker) publish(ctx, finalizeCtx context.Context, task domain.DirectUploadTask) error {
	settings, err := w.tasks.UploadSettings(ctx)
	if err != nil {
		return w.fail(finalizeCtx, task, "settings_unavailable", true, err)
	}
	if settings.EncryptedStorage && w.encode == nil {
		return w.fail(finalizeCtx, task, "encryption_unavailable", true, errors.New("direct upload storage encoder is unavailable"))
	}
	if task.DeclaredSize > media.UploadByteLimit(settings.MaxFileSize) {
		return w.fail(finalizeCtx, task, "invalid_size", false, media.ErrFileTooLarge)
	}
	reader, err := w.provider.Get(ctx, directObject(task, task.ObjectKey))
	if err != nil {
		return w.fail(finalizeCtx, task, "object_unavailable", true, err)
	}
	data, readErr := io.ReadAll(io.LimitReader(reader, task.DeclaredSize+1))
	if err := errors.Join(readErr, reader.Close()); err != nil {
		return w.fail(finalizeCtx, task, "object_unavailable", true, err)
	}
	if int64(len(data)) != task.DeclaredSize {
		return w.fail(finalizeCtx, task, "size_mismatch", false, errors.New("uploaded object size differs from declared size"))
	}
	if !matchesDirectChecksum(task.Checksum, data) {
		return w.fail(finalizeCtx, task, "checksum_mismatch", false, errors.New("uploaded object checksum differs from declared checksum"))
	}
	processed, err := media.Process(ctx, bytes.NewReader(data), media.Options{
		MaxBytes: settings.MaxFileSize, AllowedTypes: settings.AllowedTypes, DeclaredMIME: task.MimeType,
		ConvertWebP: settings.SaveWebP, Compress: settings.CompressImage, Thumbnail: settings.Thumbnail,
	})
	if err != nil {
		return w.fail(finalizeCtx, task, "invalid_image", ctx.Err() != nil, err)
	}

	dir := path.Join("uploads", "direct", task.ID)
	// Use a separate namespace for ciphertext. Retries for the same processed
	// image can reuse a reservation even when the encoder chooses a fresh nonce.
	if settings.EncryptedStorage {
		dir = path.Join(dir, "encrypted")
	}
	mainKey := directArtifactKey(dir, processed.Data, processed.Extension)
	file := domain.LocalImage{
		OwnerID: task.UserID, BucketID: task.BucketID, FolderID: task.FolderID,
		Filename: task.Filename, MIME: processed.MIME, Key: mainKey, URL: "/" + mainKey,
		Width: processed.Width, Height: processed.Height, Size: int64(len(processed.Data)),
		MD5: task.ID, CreatedAt: w.now().UTC(),
	}
	original, thumbnail := processed.Data, processed.Thumbnail
	originalMIME, thumbnailMIME := file.MIME, processed.ThumbnailMIME
	if settings.EncryptedStorage {
		original, err = w.encode(original)
		if err != nil {
			return w.fail(finalizeCtx, task, "encryption_failed", true, err)
		}
		if len(thumbnail) > 0 {
			thumbnail, err = w.encode(thumbnail)
			if err != nil {
				return w.fail(finalizeCtx, task, "encryption_failed", true, err)
			}
		}
		originalMIME, thumbnailMIME = "application/octet-stream", "application/octet-stream"
	}
	artifacts := map[string]int64{file.Key: int64(len(original))}
	if len(processed.Thumbnail) > 0 {
		file.ThumbnailKey = directArtifactKey(path.Join(dir, "thumbnails"), processed.Thumbnail, processed.ThumbnailExtension)
		file.ThumbnailURL = "/" + file.ThumbnailKey
		file.ThumbnailMIME, file.ThumbnailSize = processed.ThumbnailMIME, int64(len(processed.Thumbnail))
		artifacts[file.ThumbnailKey] = int64(len(thumbnail))
	}
	if err := w.tasks.StageArtifacts(ctx, task, artifacts); err != nil {
		if errors.Is(err, repository.ErrBucketCapacity) {
			return w.fail(finalizeCtx, task, "capacity_exceeded", false, err)
		}
		return w.fail(finalizeCtx, task, "publish_failed", true, err)
	}
	if err := w.provider.Put(ctx, directObject(task, file.Key), original, originalMIME); err != nil {
		return w.fail(finalizeCtx, task, "object_write_failed", true, err)
	}
	if file.ThumbnailKey != "" {
		if err := w.provider.Put(ctx, directObject(task, file.ThumbnailKey), thumbnail, thumbnailMIME); err != nil {
			return w.fail(finalizeCtx, task, "object_write_failed", true, err)
		}
	}
	if _, err := w.tasks.Publish(ctx, task, file, settings.EncryptedStorage); err != nil {
		switch {
		case errors.Is(err, repository.ErrImageQuota):
			return w.fail(finalizeCtx, task, "quota_exceeded", false, err)
		case errors.Is(err, repository.ErrBucketCapacity):
			return w.fail(finalizeCtx, task, "capacity_exceeded", false, err)
		case domain.IsKind(err, domain.KindForbidden), domain.IsKind(err, domain.KindUnauthorized):
			return w.fail(finalizeCtx, task, "storage_unavailable", false, err)
		default:
			return w.fail(finalizeCtx, task, "publish_failed", true, err)
		}
	}
	return nil
}

func (w *DirectUploadWorker) fail(ctx context.Context, task domain.DirectUploadTask, code string, retryable bool, cause error) error {
	delay := retryDelay(task.Attempts)
	if task.ImageID > 0 {
		delay = time.Minute
	}
	if err := w.tasks.Fail(ctx, task.ID, task.LeaseToken, code, retryable, w.now().Add(delay)); err != nil {
		return errors.Join(cause, fmt.Errorf("record direct upload task %s failure (%s): %w", task.ID, code, err))
	}
	slog.WarnContext(ctx, "direct upload failed", "task_id", task.ID, "bucket_id", task.BucketID,
		"attempt", task.Attempts, "code", code, "retryable_error", retryable)
	return cause
}

func directObject(task domain.DirectUploadTask, key string) DirectStorageObjectRequest {
	return DirectStorageObjectRequest{BucketID: task.BucketID, Key: key, ProviderUploadID: task.ProviderUploadID}
}

func directArtifactKey(dir string, data []byte, ext string) string {
	digest := sha256.Sum256(data)
	return path.Join(dir, fmt.Sprintf("%x%s", digest, ext))
}

func matchesDirectChecksum(checksum string, data []byte) bool {
	if checksum == "" {
		return true
	}
	digest := sha256.Sum256(data)
	return strings.EqualFold(checksum, hex.EncodeToString(digest[:]))
}
