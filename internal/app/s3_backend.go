package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	protocol "oneimg/internal/controller/s3"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
	"oneimg/internal/service"
)

type s3Backend struct {
	objects     *service.S3Objects
	credentials *service.S3Credentials
	*s3MultipartBackend
}

func (b *s3Backend) LookupCredential(ctx context.Context, key string) (protocol.Credential, error) {
	c, err := b.credentials.Lookup(ctx, key)
	if domain.IsKind(err, domain.KindUnauthorized) {
		return protocol.Credential{}, protocol.APIError{Code: "InvalidAccessKeyId", Message: "The access key is invalid.", Status: http.StatusForbidden}
	}
	return protocol.Credential{OwnerID: c.OwnerID, BucketID: c.BucketID, SecretKey: c.Secret, Read: c.Read, Write: c.Write, Delete: c.Delete}, s3Error(err)
}

func (b *s3Backend) ListBuckets(ctx context.Context, c protocol.Credential) ([]protocol.Bucket, error) {
	buckets, err := b.objects.ListBuckets(ctx, c.OwnerID)
	if err != nil {
		return nil, s3Error(err)
	}
	result := []protocol.Bucket{}
	for _, bucket := range buckets {
		if bucket.ID == c.BucketID {
			result = append(result, s3Bucket(bucket))
		}
	}
	return result, nil
}

func (b *s3Backend) GetBucket(ctx context.Context, c protocol.Credential, name string) (protocol.Bucket, error) {
	bucket, err := b.objects.StatBucket(ctx, c.OwnerID, name)
	if err != nil {
		return protocol.Bucket{}, s3Error(err)
	}
	if bucket.ID != c.BucketID {
		return protocol.Bucket{}, protocol.APIError{Code: "AccessDenied", Message: "Access denied.", Status: http.StatusForbidden}
	}
	return s3Bucket(bucket), nil
}

func (b *s3Backend) ListObjects(ctx context.Context, bucket protocol.Bucket, opts protocol.ListOptions) (protocol.ListResult, error) {
	var result protocol.ListResult
	if opts.MaxKeys == 0 {
		return result, nil
	}
	after := opts.StartAfter
	if opts.ContinuationToken != "" {
		decoded, err := base64.RawURLEncoding.DecodeString(opts.ContinuationToken)
		var cursor s3ListCursor
		if err != nil || json.Unmarshal(decoded, &cursor) != nil || cursor.Bucket != bucket.ID ||
			cursor.Prefix != opts.Prefix || cursor.Delimiter != opts.Delimiter || !service.ValidS3KeyText(cursor.After) {
			return result, protocol.APIError{Code: "InvalidArgument", Message: "The continuation token is invalid.", Status: http.StatusBadRequest}
		}
		after = cursor.After
	}
	count := 0
	lastReturned := after
	lastPrefix := ""
	for {
		rows, err := b.objects.ListObjects(ctx, bucket.OwnerID, bucket.Name, opts.Prefix, after, 256)
		if err != nil {
			return result, s3Error(err)
		}
		for _, row := range rows {
			after = row.Key
			common := ""
			if tail := strings.TrimPrefix(row.Key, opts.Prefix); opts.Delimiter != "" {
				if index := strings.Index(tail, opts.Delimiter); index >= 0 {
					common = opts.Prefix + tail[:index+len(opts.Delimiter)]
				}
			}
			if common != "" && (common == lastPrefix || common <= opts.StartAfter || common <= lastReturned) {
				if common == lastPrefix {
					lastReturned = row.Key
				}
				continue
			}
			if count == opts.MaxKeys {
				token, err := json.Marshal(s3ListCursor{Bucket: bucket.ID, Prefix: opts.Prefix, Delimiter: opts.Delimiter, After: lastReturned})
				if err != nil {
					return result, err
				}
				result.NextContinuationToken = base64.RawURLEncoding.EncodeToString(token)
				return result, nil
			}
			lastReturned = row.Key
			count++
			if common == "" {
				result.Objects = append(result.Objects, s3Object(row))
			} else {
				lastPrefix = common
				result.CommonPrefixes = append(result.CommonPrefixes, common)
			}
		}
		if len(rows) < 256 {
			return result, nil
		}
	}
}

type s3ListCursor struct {
	Bucket                   int
	Prefix, Delimiter, After string
}

func (b *s3Backend) HeadObject(ctx context.Context, bucket protocol.Bucket, key string) (protocol.Object, error) {
	row, err := b.objects.StatObject(ctx, bucket.OwnerID, bucket.Name, key)
	return s3Object(row), s3Error(err)
}

func (b *s3Backend) GetObject(ctx context.Context, bucket protocol.Bucket, key string) (protocol.Object, io.ReadSeekCloser, error) {
	row, data, err := b.objects.OpenObject(ctx, bucket.OwnerID, bucket.Name, key)
	return s3Object(row), data, s3Error(err)
}

func (b *s3Backend) PutObject(ctx context.Context, bucket protocol.Bucket, key string, input protocol.PutInput) (protocol.Object, error) {
	row, err := b.objects.ReceiveObject(ctx, bucket.OwnerID, bucket.Name, key, domain.S3PutOptions{
		ContentType: input.ContentType, Metadata: input.Metadata,
		IfMatch: input.Conditions.IfMatch, IfNoneMatch: input.Conditions.IfNoneMatch,
	}, input.Receive)
	return s3Object(row), s3Error(err)
}

func (b *s3Backend) DeleteObject(ctx context.Context, bucket protocol.Bucket, key string, cond protocol.Conditions) error {
	return s3Error(b.objects.DeleteObjectIfMatch(ctx, bucket.OwnerID, bucket.Name, key, cond.IfMatch))
}

func s3Bucket(bucket domain.S3Bucket) protocol.Bucket {
	return protocol.Bucket{ID: bucket.ID, OwnerID: bucket.OwnerID, Name: bucket.Name, CreatedAt: bucket.CreatedAt}
}

func s3Object(row domain.S3Object) protocol.Object {
	return protocol.Object{Key: row.Key, ETag: row.ETag, ContentType: row.ContentType, Metadata: row.Metadata, Size: row.File.Size, LastModified: row.File.CreatedAt}
}

func s3Error(err error) error {
	var apiError protocol.APIError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &apiError):
		return apiError
	case errors.Is(err, domain.ErrS3NoSuchBucket):
		return protocol.APIError{Code: "NoSuchBucket", Message: "The specified bucket does not exist.", Status: http.StatusNotFound}
	case errors.Is(err, domain.ErrS3NoSuchKey):
		return protocol.APIError{Code: "NoSuchKey", Message: "The specified key does not exist.", Status: http.StatusNotFound}
	case errors.Is(err, domain.ErrS3Precondition):
		return protocol.APIError{Code: "PreconditionFailed", Message: "An object precondition failed.", Status: http.StatusPreconditionFailed}
	case errors.Is(err, repository.ErrBucketCapacity), errors.Is(err, repository.ErrImageQuota):
		return protocol.APIError{Code: "QuotaExceeded", Message: "The storage quota would be exceeded.", Status: http.StatusForbidden}
	case domain.IsKind(err, domain.KindForbidden), domain.IsKind(err, domain.KindUnauthorized):
		return protocol.APIError{Code: "AccessDenied", Message: "Access denied.", Status: http.StatusForbidden}
	case domain.IsKind(err, domain.KindValidation), errors.Is(err, domain.ErrS3InvalidKey):
		return protocol.APIError{Code: "InvalidArgument", Message: err.Error(), Status: http.StatusBadRequest}
	case domain.IsKind(err, domain.KindConflict):
		return protocol.APIError{Code: "OperationAborted", Message: "A conflicting operation is in progress.", Status: http.StatusConflict}
	case domain.IsKind(err, domain.KindUnavailable):
		return protocol.APIError{Code: "ServiceUnavailable", Message: "Storage is temporarily unavailable.", Status: http.StatusServiceUnavailable}
	default:
		return err
	}
}
