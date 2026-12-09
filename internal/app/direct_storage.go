package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type directStorageProvider struct {
	registry *storage.Registry
}

func (p directStorageProvider) Sign(ctx context.Context, request service.DirectStorageSignRequest) (service.DirectStorageSignResult, error) {
	driver, err := p.registry.Resolve(ctx, request.BucketID)
	if err != nil {
		return service.DirectStorageSignResult{}, err
	}
	presigner, ok := driver.(interface {
		Presign(context.Context, storage.Ref, storage.PutOptions, time.Duration) (string, error)
	})
	if !ok {
		return service.DirectStorageSignResult{}, errors.New("storage driver does not support signed uploads")
	}
	url, err := presigner.Presign(ctx, storage.Ref{Key: request.Key}, storage.PutOptions{Size: request.Size, ContentType: request.MIME}, request.TTL)
	if err != nil {
		return service.DirectStorageSignResult{}, err
	}
	return service.DirectStorageSignResult{UploadURL: url, ExpiresAt: time.Now().Add(request.TTL)}, nil
}

func (p directStorageProvider) Head(ctx context.Context, request service.DirectStorageObjectRequest) (service.DirectStorageObject, error) {
	driver, err := p.registry.Resolve(ctx, request.BucketID)
	if err != nil {
		return service.DirectStorageObject{}, err
	}
	info, err := driver.Stat(ctx, storage.Ref{Key: request.Key})
	if err != nil {
		return service.DirectStorageObject{}, err
	}
	return service.DirectStorageObject{Size: info.Size, Checksum: info.Metadata["sha256"]}, nil
}

func (p directStorageProvider) Get(ctx context.Context, request service.DirectStorageObjectRequest) (io.ReadCloser, error) {
	driver, err := p.registry.Resolve(ctx, request.BucketID)
	if err != nil {
		return nil, err
	}
	return driver.Get(ctx, storage.Ref{Key: request.Key})
}

func (p directStorageProvider) Delete(ctx context.Context, request service.DirectStorageObjectRequest) error {
	driver, err := p.registry.ResolveForDelete(ctx, request.BucketID)
	if err != nil {
		return err
	}
	return driver.Delete(ctx, storage.Ref{Key: request.Key})
}

func (p directStorageProvider) Put(ctx context.Context, request service.DirectStorageObjectRequest, data []byte, contentType string) error {
	driver, err := p.registry.Resolve(ctx, request.BucketID)
	if err != nil {
		return err
	}
	_, err = driver.Put(ctx, storage.Ref{Key: request.Key}, bytes.NewReader(data), storage.PutOptions{Size: int64(len(data)), ContentType: contentType})
	return err
}

type storageProbeFactory struct {
	localRoot string
	secret    string
	outbound  *storage.OutboundPolicy
}

func (p storageProbeFactory) Probe(ctx context.Context, bucket domain.StorageBucket, values map[string]string) error {
	cfg := storage.Config{
		Type: bucket.Type, Endpoint: values["endpoint"], Bucket: values["bucket"],
		Region:    values["region"],
		AccessKey: values["access_key"], SecretKey: values["secret_key"],
		Username: values["username"], Password: values["password"],
		Root: p.localRoot, Token: values["token"], ChatID: values["chat_id"],
	}
	driver, err := p.outbound.NewDriver(ctx, cfg, p.secret)
	if err != nil {
		return err
	}
	defer func() {
		if closer, ok := driver.(interface{ Close() error }); ok {
			_ = closer.Close()
		}
	}()
	return driver.Probe(ctx)
}
