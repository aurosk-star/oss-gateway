package domain

import (
	"errors"
	"time"
)

var (
	ErrS3NoSuchBucket = errors.New("no such bucket")
	ErrS3NoSuchKey    = errors.New("no such key")
	ErrS3Precondition = errors.New("object precondition failed")
	ErrS3BucketExists = errors.New("bucket already exists")
	ErrS3InvalidKey   = errors.New("invalid object key")
)

type S3Bucket struct {
	ID              int       `json:"id"`
	Name            string    `json:"name"`
	OwnerID         int       `json:"owner_id"`
	StorageBucketID int       `json:"storage_bucket_id"`
	Enabled         bool      `json:"enabled"`
	CreatedAt       time.Time `json:"created_at"`
}

type S3Object struct {
	Key         string
	ETag        string
	ContentType string
	File        PrivateFile
	Metadata    map[string]string
}

type S3PutOptions struct {
	Size              int64
	ContentType       string
	Metadata          map[string]string
	IfMatch           string
	IfNoneMatch       string
	ETag              string
	MultipartUploadID string
	MultipartAttempt  string
}

type S3Credential struct {
	ID        int        `json:"id"`
	OwnerID   int        `json:"owner_id"`
	BucketID  int        `json:"bucket_id"`
	Label     string     `json:"label"`
	AccessKey string     `json:"access_key"`
	Secret    string     `json:"-"`
	Read      bool       `json:"read"`
	Write     bool       `json:"write"`
	Delete    bool       `json:"delete"`
	ExpiresAt *time.Time `json:"expires_at"`
	Revoked   bool       `json:"revoked"`
	CreatedAt time.Time  `json:"created_at"`
}
