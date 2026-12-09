package domain

import (
	"errors"
	"time"
)

var (
	ErrS3NoSuchUpload     = errors.New("no such multipart upload")
	ErrS3InvalidPart      = errors.New("invalid multipart part")
	ErrS3InvalidPartOrder = errors.New("invalid multipart part order")
	ErrS3PartTooSmall     = errors.New("multipart part is too small")
	ErrS3MultipartBusy    = errors.New("multipart upload is completing")
	ErrS3MultipartLimit   = errors.New("too many pending multipart uploads")
)

type S3MultipartUpload struct {
	ID, Key, ContentType, ResultETag string
	Metadata                         map[string]string
	CreatedAt                        time.Time
}

type S3MultipartPart struct {
	Number    int
	ETag      string
	Size      int64
	UpdatedAt time.Time
}

type S3MultipartCompletion struct {
	Upload S3MultipartUpload
	Parts  []S3MultipartPart
	Size   int64
}
