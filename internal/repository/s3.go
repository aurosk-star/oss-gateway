package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type S3Objects interface {
	CreateBucket(context.Context, int, string, int) (domain.S3Bucket, error)
	SetBucketEnabled(context.Context, int, int, bool) error
	DeleteBucket(context.Context, int, int) error
	ListBucketSources(context.Context, int) ([]domain.StorageBucket, error)
	ListManagedBuckets(context.Context, int) ([]domain.S3Bucket, error)
	ListBuckets(context.Context, int) ([]domain.S3Bucket, error)
	StatBucket(context.Context, int, string) (domain.S3Bucket, error)
	Owner(context.Context, int) (domain.Principal, error)
	ListObjects(context.Context, int, int, string, string, int) ([]domain.S3Object, error)
	StatObject(context.Context, int, int, string) (domain.S3Object, error)
	ReserveObject(context.Context, int, domain.S3Bucket, string, domain.S3PutOptions, domain.PrivateFile, time.Time) (domain.PrivateFile, error)
	PublishObject(context.Context, int, domain.S3Bucket, string, string, map[string]string, domain.S3PutOptions, int, time.Time, time.Time) (domain.PrivateFile, domain.PrivateFile, error)
	DeleteObject(context.Context, int, domain.S3Bucket, string, string, time.Time) (domain.PrivateFile, error)
}

type S3CredentialRecord struct {
	domain.S3Credential
	SecretCiphertext string
}

type S3Credentials interface {
	Create(context.Context, S3CredentialRecord, int) (domain.S3Credential, error)
	Lookup(context.Context, string) (S3CredentialRecord, error)
	List(context.Context, int) ([]domain.S3Credential, error)
	Revoke(context.Context, int, int) error
}
