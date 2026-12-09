package app

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"oneimg/internal/adapter/media"
	protocol "oneimg/internal/controller/s3"
	"oneimg/internal/domain"
	entrepository "oneimg/internal/repository/ent"
	"oneimg/internal/service"
)

type s3MultipartBackend struct {
	repo    *entrepository.S3Multipart
	staging *media.LocalStore
	objects *service.S3Objects
	now     func() time.Time
}

func newS3MultipartBackend(repo *entrepository.S3Multipart, staging *media.LocalStore, objects *service.S3Objects, now func() time.Time) *s3MultipartBackend {
	return &s3MultipartBackend{repo: repo, staging: staging, objects: objects, now: now}
}

func (m *s3MultipartBackend) CreateMultipart(ctx context.Context, bucket protocol.Bucket, key string, input protocol.PutInput) (string, error) {
	id := uuid.NewString()
	err := m.repo.Create(ctx, bucket.OwnerID, bucket.ID, domain.S3MultipartUpload{
		ID: id, Key: key, ContentType: input.ContentType, Metadata: input.Metadata,
	}, m.now().UTC())
	return id, multipartProtocolError(err)
}

func (m *s3MultipartBackend) UploadPart(ctx context.Context, bucket protocol.Bucket, key, uploadID string, number int, receive func(io.Writer) error) (protocol.Part, error) {
	blobID := uuid.NewString()
	storageKey := multipartStorageKey(blobID)
	digest := md5.New()
	output := &partCounter{}
	file, discard, storedSize, err := media.StagePrivate(m.staging, storageKey, func(dst io.Writer) (int64, error) {
		err := receive(io.MultiWriter(output, digest, dst))
		return output.size, err
	})
	if err != nil {
		return protocol.Part{}, multipartProtocolError(err)
	}
	defer discard()
	part := domain.S3MultipartPart{
		Number: number, ETag: hex.EncodeToString(digest.Sum(nil)), Size: output.size, UpdatedAt: m.now().UTC(),
	}
	write := func(ctx context.Context) error {
		_, err := m.staging.PutPrivateReader(ctx, storageKey, file, storedSize)
		return err
	}
	if err := m.repo.StorePart(ctx, bucket.OwnerID, bucket.ID, key, uploadID, part, blobID, storedSize, write, part.UpdatedAt); err != nil {
		return protocol.Part{}, multipartProtocolError(err)
	}
	return multipartPart(part), nil
}

type partCounter struct{ size int64 }

func (w *partCounter) Write(data []byte) (int, error) {
	w.size += int64(len(data))
	return len(data), nil
}

func (m *s3MultipartBackend) ListParts(ctx context.Context, bucket protocol.Bucket, key, uploadID string, marker, limit int) (protocol.PartList, error) {
	rows, err := m.repo.ListParts(ctx, bucket.OwnerID, bucket.ID, key, uploadID, marker, limit+1, m.now().UTC())
	if err != nil {
		return protocol.PartList{}, multipartProtocolError(err)
	}
	if limit == 0 {
		return protocol.PartList{}, nil
	}
	result := protocol.PartList{Parts: make([]protocol.Part, 0, min(len(rows), limit))}
	for _, row := range rows[:min(len(rows), limit)] {
		result.Parts = append(result.Parts, multipartPart(row))
	}
	if len(rows) > limit {
		result.NextMarker = result.Parts[len(result.Parts)-1].Number
	}
	return result, nil
}

func (m *s3MultipartBackend) ListMultipart(ctx context.Context, bucket protocol.Bucket, opts protocol.MultipartListOptions) (protocol.MultipartList, error) {
	rows, err := m.repo.ListUploads(ctx, bucket.OwnerID, bucket.ID, opts.Prefix, m.now().UTC())
	if err != nil {
		return protocol.MultipartList{}, multipartProtocolError(err)
	}
	if opts.MaxUploads == 0 {
		return protocol.MultipartList{}, nil
	}
	slices.SortFunc(rows, func(a, b domain.S3MultipartUpload) int {
		if a.Key != b.Key {
			return strings.Compare(a.Key, b.Key)
		}
		return strings.Compare(a.ID, b.ID)
	})
	var result protocol.MultipartList
	var lastKey, lastID, common string
	for _, row := range rows {
		if row.Key < opts.KeyMarker || (row.Key == opts.KeyMarker && (opts.UploadIDMarker == "" || row.ID <= opts.UploadIDMarker)) {
			continue
		}
		if opts.Delimiter != "" {
			suffix := strings.TrimPrefix(row.Key, opts.Prefix)
			if offset := strings.Index(suffix, opts.Delimiter); offset >= 0 {
				prefix := opts.Prefix + suffix[:offset+len(opts.Delimiter)]
				if prefix == common || prefix <= opts.KeyMarker {
					continue
				}
				common = prefix
				row.Key, row.ID = prefix, ""
			}
		}
		if len(result.Uploads)+len(result.CommonPrefixes) == opts.MaxUploads {
			result.NextKeyMarker, result.NextUploadIDMarker = lastKey, lastID
			break
		}
		lastKey, lastID = row.Key, row.ID
		if row.ID == "" {
			result.CommonPrefixes = append(result.CommonPrefixes, row.Key)
		} else {
			result.Uploads = append(result.Uploads, protocol.MultipartUpload{Key: row.Key, UploadID: row.ID, Initiated: row.CreatedAt})
		}
	}
	return result, nil
}

func (m *s3MultipartBackend) CompleteMultipart(ctx context.Context, bucket protocol.Bucket, key, uploadID string, parts []protocol.CompletedPart, conditions protocol.Conditions) (protocol.Object, error) {
	requested := make([]domain.S3MultipartPart, 0, len(parts))
	checksums := make(map[int]string)
	partDigest := md5.New()
	for _, p := range parts {
		etag := strings.TrimSuffix(strings.TrimPrefix(p.ETag, "\""), "\"")
		hash, err := hex.DecodeString(etag)
		if err != nil || len(hash) != md5.Size {
			return protocol.Object{}, multipartProtocolError(domain.ErrS3InvalidPart)
		}
		_, _ = partDigest.Write(hash)
		requested = append(requested, domain.S3MultipartPart{Number: p.Number, ETag: etag})
		if p.ChecksumCRC64NVME != "" {
			checksums[p.Number] = p.ChecksumCRC64NVME
		}
	}
	canonical, err := json.Marshal(struct {
		Parts      []domain.S3MultipartPart
		Conditions protocol.Conditions
		Checksums  map[int]string `json:",omitempty"`
	}{requested, conditions, checksums})
	if err != nil {
		return protocol.Object{}, err
	}
	fingerprint := sha256.Sum256(canonical)
	attempt := uuid.NewString()
	completion, err := m.repo.BeginComplete(ctx, bucket.OwnerID, bucket.ID, key, uploadID, hex.EncodeToString(fingerprint[:]), attempt, requested, m.now().UTC())
	if err != nil {
		return protocol.Object{}, multipartProtocolError(err)
	}
	if completion.Upload.ResultETag != "" {
		return protocol.Object{Key: key, ETag: completion.Upload.ResultETag}, nil
	}
	reader := &multipartReader{
		ctx: ctx, repo: m.repo, staging: m.staging, uploadID: uploadID, attempt: attempt,
		parts: completion.Parts, checksums: checksums,
	}
	defer reader.closePart()
	options := domain.S3PutOptions{
		Size: completion.Size, ContentType: completion.Upload.ContentType, Metadata: completion.Upload.Metadata,
		IfMatch: conditions.IfMatch, IfNoneMatch: conditions.IfNoneMatch,
		ETag:              hex.EncodeToString(partDigest.Sum(nil)) + "-" + strconv.Itoa(len(parts)),
		MultipartUploadID: uploadID, MultipartAttempt: attempt,
	}
	published, err := m.objects.PutObject(ctx, bucket.OwnerID, bucket.Name, key, options, reader)
	if err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if cleanupErr := m.repo.ReleaseCompletion(cleanup, uploadID, attempt); cleanupErr != nil {
			return protocol.Object{}, multipartProtocolError(errors.Join(err, cleanupErr))
		}
	}
	return s3Object(published), multipartProtocolError(err)
}

func (m *s3MultipartBackend) AbortMultipart(ctx context.Context, bucket protocol.Bucket, key, uploadID string) error {
	return multipartProtocolError(m.repo.Abort(ctx, bucket.OwnerID, bucket.ID, key, uploadID, m.now().UTC()))
}

func (m *s3MultipartBackend) Sweep(ctx context.Context) error {
	now := m.now().UTC()
	return errors.Join(m.repo.Sweep(ctx, now), m.repo.SweepBlobs(ctx, now, func(ctx context.Context, id string) error {
		return m.staging.Delete(ctx, multipartStorageKey(id))
	}))
}

func multipartStorageKey(id string) string { return "s3-multipart/" + id }

func multipartPart(part domain.S3MultipartPart) protocol.Part {
	return protocol.Part{Number: part.Number, ETag: part.ETag, Size: part.Size, LastModified: part.UpdatedAt}
}

func multipartProtocolError(err error) error {
	var apiError protocol.APIError
	switch {
	case errors.As(err, &apiError):
		return apiError
	case errors.Is(err, domain.ErrS3NoSuchUpload):
		return protocol.APIError{Code: "NoSuchUpload", Message: "The specified multipart upload does not exist.", Status: http.StatusNotFound}
	case errors.Is(err, domain.ErrS3InvalidPart):
		return protocol.APIError{Code: "InvalidPart", Message: "A specified part could not be found or did not match its ETag.", Status: http.StatusBadRequest}
	case errors.Is(err, domain.ErrS3InvalidPartOrder):
		return protocol.APIError{Code: "InvalidPartOrder", Message: "The list of parts was not in ascending order.", Status: http.StatusBadRequest}
	case errors.Is(err, domain.ErrS3PartTooSmall):
		return protocol.APIError{Code: "EntityTooSmall", Message: "The proposed upload is smaller than the minimum allowed size.", Status: http.StatusBadRequest}
	case errors.Is(err, domain.ErrS3MultipartBusy):
		return protocol.APIError{Code: "OperationAborted", Message: "A conflicting operation is in progress.", Status: http.StatusConflict}
	case errors.Is(err, domain.ErrS3MultipartLimit):
		return protocol.APIError{Code: "SlowDown", Message: "The account has too many open multipart uploads.", Status: http.StatusServiceUnavailable}
	case errors.Is(err, media.ErrFileTooLarge):
		return protocol.APIError{Code: "EntityTooLarge", Message: "The proposed upload exceeds the maximum allowed size.", Status: http.StatusRequestEntityTooLarge}
	default:
		return s3Error(err)
	}
}

type multipartReader struct {
	ctx               context.Context
	repo              *entrepository.S3Multipart
	staging           *media.LocalStore
	uploadID, attempt string
	parts             []domain.S3MultipartPart
	checksums         map[int]string
	current           *io.SectionReader
	closer            io.Closer
	digest            hash.Hash64
	checksum          string
}

func (r *multipartReader) closePart() {
	if r.closer != nil {
		_ = r.closer.Close()
		r.closer = nil
	}
	r.current = nil
}

func (r *multipartReader) Read(target []byte) (int, error) {
	for {
		if r.current != nil {
			n, err := r.current.Read(target)
			if r.checksum != "" {
				_, _ = r.digest.Write(target[:n])
			}
			if err != io.EOF {
				return n, err
			}
			r.closePart()
			if err := protocol.ValidateMultipartChecksum(r.checksum, r.digest); err != nil {
				return n, err
			}
			if n > 0 {
				return n, nil
			}
		}
		if len(r.parts) == 0 {
			return 0, io.EOF
		}
		if err := r.openPart(r.parts[0]); err != nil {
			return 0, err
		}
		r.parts = r.parts[1:]
	}
}

func (r *multipartReader) openPart(part domain.S3MultipartPart) error {
	blobID, legacy, err := r.repo.ReadPart(r.ctx, r.uploadID, r.attempt, part.Number)
	if err != nil {
		return err
	}
	key := multipartStorageKey(blobID)
	var ciphertext io.ReaderAt = bytes.NewReader(legacy)
	storedSize := int64(len(legacy))
	if blobID != "" {
		file, err := r.staging.OpenPrivate(key)
		if err != nil {
			return err
		}
		r.closer = file
		info, err := file.Stat()
		if err != nil {
			return err
		}
		ciphertext, storedSize = file, info.Size()
	}
	r.current, err = r.staging.OpenPrivatePlain(ciphertext, key, part.Size, storedSize)
	r.checksum = r.checksums[part.Number]
	if r.checksum != "" {
		r.digest = protocol.MultipartChecksum()
	}
	return err
}

var _ protocol.MultipartBackend = (*s3MultipartBackend)(nil)
