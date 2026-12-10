package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
)

const privateStoragePartSize = 16 << 20

func (s *PrivateFiles) putPrivateParts(ctx context.Context, driver storage.Driver, file *domain.PrivateFile, input io.Reader) error {
	deadline := file.CreatedAt.Add(fileCleanupLease)
	ctx, cancel := context.WithTimeout(ctx, fileOperationTimeout)
	defer cancel()
	for remaining := file.StoredSize; remaining > 0; {
		size := min(remaining, int64(privateStoragePartSize))
		key := fmt.Sprintf("%s-%d", file.Key, len(file.StorageParts)+1)
		info, err := driver.Put(ctx, storage.Ref{Key: key}, io.LimitReader(input, size), storage.PutOptions{
			Size: size, ContentType: "application/octet-stream", Encrypted: true,
		})
		if err != nil {
			return err
		}
		part := domain.PrivateStoragePart{Key: key, Size: size, Metadata: info.Metadata, CreatedAt: s.now().UTC()}
		file.StorageParts = append(file.StorageParts, part)
		// Persist even if the initiating request was cancelled after the remote write.
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = s.recordPrivatePart(recordCtx, file.ID, deadline, part)
		cancel()
		if err != nil {
			return err
		}
		if info.Size != size || len(info.Metadata) == 0 {
			return io.ErrUnexpectedEOF
		}
		remaining -= size
	}
	return nil
}

func (s *PrivateFiles) recordPrivatePart(ctx context.Context, id int, deadline time.Time, part domain.PrivateStoragePart) error {
	err := s.repo.RecordStoragePart(ctx, id, deadline, part)
	if err == nil || domain.IsKind(err, domain.KindNotFound) {
		return err
	}
	// A commit may have succeeded despite a connection error. Recording the
	// same part again is idempotent under the upload lease.
	select {
	case <-ctx.Done():
		return errors.Join(err, ctx.Err())
	case <-time.After(100 * time.Millisecond):
		return s.repo.RecordStoragePart(ctx, id, deadline, part)
	}
}

func openPrivateParts(ctx context.Context, driver storage.Driver, file domain.PrivateFile) (io.ReadCloser, error) {
	var total int64
	for _, part := range file.StorageParts {
		if part.Size <= 0 || part.Size > file.StoredSize-total || len(part.Metadata) == 0 {
			return nil, errors.New("invalid private storage reference")
		}
		total += part.Size
	}
	if total != file.StoredSize {
		return nil, io.ErrUnexpectedEOF
	}
	return &privatePartsReader{ctx: ctx, driver: driver, parts: file.StorageParts}, nil
}

type privatePartsReader struct {
	ctx       context.Context
	driver    storage.Driver
	parts     []domain.PrivateStoragePart
	body      io.ReadCloser
	remaining int64
}

func (r *privatePartsReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if r.body == nil {
			if len(r.parts) == 0 {
				return 0, io.EOF
			}
			part := r.parts[0]
			body, err := r.driver.Get(r.ctx, storage.Ref{Key: part.Key, Metadata: part.Metadata})
			if err != nil {
				return 0, err
			}
			r.body, r.remaining, r.parts = body, part.Size, r.parts[1:]
		}
		if r.remaining == 0 {
			var extra [1]byte
			_, err := io.ReadFull(r.body, extra[:])
			closeErr := r.Close()
			if err != io.EOF {
				return 0, io.ErrUnexpectedEOF
			}
			if closeErr != nil {
				return 0, closeErr
			}
			continue
		}
		n, err := r.body.Read(p[:min(int64(len(p)), r.remaining)])
		r.remaining -= int64(n)
		if err == io.EOF {
			if r.remaining != 0 {
				return n, io.ErrUnexpectedEOF
			}
			err = nil
		}
		return n, err
	}
}

func (r *privatePartsReader) Close() error {
	if r.body == nil {
		return nil
	}
	err := r.body.Close()
	r.body = nil
	return err
}

func (s *PrivateFiles) deletePrivateParts(ctx context.Context, driver storage.Driver, file domain.PrivateFile) error {
	var cleanupErr error
	for _, part := range file.StorageParts {
		err := driver.Delete(ctx, storage.Ref{Key: part.Key, Metadata: part.Metadata})
		if errors.Is(err, storage.ErrMessageDeletionRestricted) && !s.now().Before(part.CreatedAt.Add(48*time.Hour)) {
			slog.Warn("Telegram retained an expired private storage message", "file_id", file.ID)
			continue
		}
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			cleanupErr = errors.Join(cleanupErr, err)
		}
	}
	return cleanupErr
}
