package service

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/url"
	"slices"
	"strings"
	"time"

	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func (s *LocalImages) WithDelivery(delivery repository.ImageDelivery, drivers ReplicaDriverResolver) *LocalImages {
	s.delivery, s.drivers = delivery, drivers
	return s
}

func (s *LocalImages) SetAccessSource(ctx context.Context, actor domain.Principal, ids []int, bucketID int) ([]int, domain.LocalBucket, error) {
	slices.Sort(ids)
	ids = slices.DeleteFunc(slices.Compact(ids), func(id int) bool { return id <= 0 })
	if len(ids) == 0 || len(ids) > 100 || bucketID <= 0 {
		return nil, domain.LocalBucket{}, domain.Wrap(domain.KindValidation, "请选择 1 至 100 张图片和一个存储源", nil)
	}
	bucket, err := s.delivery.SetAccessSource(ctx, ids, bucketID, func(file domain.LocalImage) bool {
		return CanAccessGalleryImage(actor, file.OwnerID, file.OwnerName, "image:access:source")
	})
	return ids, bucket, err
}

func (s *LocalImages) ReadPublicWithCDN(ctx context.Context, file domain.LocalImage, requestPath, redirectMethod, requestHost string) ([]byte, string, error) {
	if s.delivery == nil {
		data, _, err := s.ReadPublic(ctx, file, requestPath)
		return data, "", err
	}
	return s.readDelivery(ctx, file, requestPath == file.ThumbnailURL, redirectMethod, requestHost)
}

func (s *LocalImages) readDelivery(ctx context.Context, file domain.LocalImage, thumbnail bool, redirectMethod, requestHost string) ([]byte, string, error) {
	sources, err := s.delivery.ReadSources(ctx, file, thumbnail)
	if err != nil {
		return nil, "", err
	}
	var failed error
	for _, source := range sources {
		data, location, err := s.readSource(ctx, source, redirectMethod, requestHost)
		if err == nil {
			return data, location, nil
		}
		if !errors.Is(err, storage.ErrNotFound) {
			failed = err
		}
	}
	if failed != nil {
		return nil, "", domain.Wrap(domain.KindUnavailable, "读取图片失败，请重试", failed)
	}
	return nil, "", domain.Wrap(domain.KindNotFound, "图片不存在", nil)
}

func (s *LocalImages) readSource(ctx context.Context, source repository.ImageReadSource, redirectMethod, requestHost string) ([]byte, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	driver, err := s.drivers.Resolve(ctx, source.BucketID)
	if err != nil {
		return nil, "", err
	}
	ref := storage.Ref{Key: source.Key, Metadata: source.Metadata}
	if redirectMethod != "" && !source.Encrypted {
		location, err := replicaCDN(ctx, driver, ref, source.PublicBaseURL, redirectMethod, requestHost)
		if err != nil || location != "" {
			return nil, location, err
		}
	}
	reader, err := driver.Get(ctx, ref)
	if err != nil {
		return nil, "", err
	}
	defer reader.Close()
	const maxRead = 64 << 20
	data, err := io.ReadAll(io.LimitReader(reader, maxRead+1))
	if len(data) > maxRead {
		return nil, "", errors.New("stored image exceeds read limit")
	}
	if err != nil {
		return nil, "", err
	}
	if codec, ok := s.objects.(interface {
		DecodeStored([]byte) ([]byte, error)
	}); ok {
		data, err = codec.DecodeStored(data)
	}
	return data, "", err
}

func replicaCDN(ctx context.Context, driver storage.Driver, ref storage.Ref, public, method, requestHost string) (string, error) {
	var location string
	var err error
	if public != "" {
		base, parseErr := url.Parse(public)
		if parseErr != nil || base.Scheme != "https" || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || strings.EqualFold(base.Host, requestHost) {
			return "", nil
		}
		base.Path = strings.TrimRight(base.Path, "/") + "/" + strings.TrimLeft(ref.Key, "/")
		base.RawPath = ""
		location = base.String()
	} else if signer, ok := driver.(interface {
		SignedDeliveryURL(context.Context, storage.Ref, string, string) (string, error)
	}); ok {
		location, err = signer.SignedDeliveryURL(ctx, ref, method, requestHost)
		if err != nil {
			return "", nil
		}
	}
	if location == "" {
		return "", nil
	}
	info, err := driver.Stat(ctx, ref)
	if err != nil {
		return "", err
	}
	contentType, _, _ := mime.ParseMediaType(info.ContentType)
	switch contentType {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
		return location, nil
	default:
		return "", nil
	}
}
