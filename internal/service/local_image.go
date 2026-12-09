package service

import (
	"bytes"
	"context"
	"crypto/md5"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"path"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type LocalObjects interface {
	Put(context.Context, string, []byte, bool) (int64, error)
	Read(context.Context, string) ([]byte, error)
	Delete(context.Context, string) error
}

type LocalImages struct {
	repo     repository.LocalImages
	settings repository.AuthSettingsRepository
	objects  LocalObjects
	now      func() time.Time
	delivery repository.ImageDelivery
	drivers  ReplicaDriverResolver
}

func NewLocalImages(repo repository.LocalImages, settings repository.AuthSettingsRepository, objects LocalObjects, now func() time.Time) *LocalImages {
	return &LocalImages{repo: repo, settings: settings, objects: objects, now: now}
}

type LocalUploadPolicy struct {
	Settings      domain.AuthSettings
	Buckets       []domain.LocalBucket
	DirectBuckets []domain.LocalBucket
	SyncBuckets   []domain.LocalBucket
	Tags          []repository.UploadTag
	Default       int
}

func (s *LocalImages) Buckets(ctx context.Context) ([]domain.LocalBucket, error) {
	return s.repo.Buckets(ctx)
}

func (s *LocalImages) UploadPolicy(ctx context.Context, actor domain.Principal) (LocalUploadPolicy, error) {
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return LocalUploadPolicy{}, err
	}
	buckets, err := s.repo.Buckets(ctx)
	if err != nil {
		return LocalUploadPolicy{}, err
	}
	tags, err := s.repo.Tags(ctx)
	if err != nil {
		return LocalUploadPolicy{}, err
	}
	preferred := settings.DefaultStorageID
	if actor.Role == domain.RoleGuest {
		preferred = settings.EffectiveGuestStorageID()
	}
	policy := LocalUploadPolicy{Settings: settings, Tags: tags, Buckets: []domain.LocalBucket{}, SyncBuckets: []domain.LocalBucket{}}
	if s.delivery != nil {
		if settings.MultiStorageSync {
			policy.SyncBuckets, err = s.delivery.SyncBuckets(ctx, actor, settings)
			if err != nil {
				return LocalUploadPolicy{}, err
			}
		}
		policy.DirectBuckets, err = s.delivery.DirectBuckets(ctx, actor, settings)
		if err != nil {
			return LocalUploadPolicy{}, err
		}
	}
	if !settings.MultiStorageSync && s.delivery != nil {
		policy.Buckets, err = s.delivery.OrdinaryBuckets(ctx, actor, settings)
		if err != nil {
			return LocalUploadPolicy{}, err
		}
	} else {
		for _, bucket := range buckets {
			if !bucket.Disabled && bucket.Type == "default" {
				policy.Buckets = append(policy.Buckets, bucket)
			}
		}
		if settings.MultiStorageSync {
			preferred = domain.LocalBucketID
		}
	}
	for _, bucket := range policy.Buckets {
		if policy.Default == 0 || bucket.ID == preferred {
			policy.Default = bucket.ID
		}
	}
	return policy, nil
}

func (s *LocalImages) ValidateUpload(ctx context.Context, policy LocalUploadPolicy, actor domain.Principal, bucketID, folderID int) (int, error) {
	if actor.Role == domain.RoleGuest && !policy.Settings.Tourist {
		return 0, domain.Wrap(domain.KindForbidden, "游客上传已关闭", nil)
	}
	if bucketID == 0 || policy.Settings.MultiStorageSync {
		bucketID = policy.Default
	}
	for _, bucket := range policy.Buckets {
		if bucket.ID == bucketID {
			return bucketID, s.repo.ValidateFolder(ctx, actor.UserID, folderID)
		}
	}
	return 0, domain.Wrap(domain.KindForbidden, "没有可用的存储源", nil)
}

func (s *LocalImages) Upload(ctx context.Context, actor domain.Principal, policy LocalUploadPolicy, bucketID, folderID int, tags []int, filename, declaredMIME string, contents io.Reader) (domain.LocalImage, error) {
	cfg := policy.Settings
	processed, err := media.Process(ctx, contents, media.Options{
		MaxBytes: cfg.MaxFileSize, AllowedTypes: cfg.AllowedTypes, DeclaredMIME: declaredMIME,
		ConvertWebP: cfg.SaveWebP, Compress: cfg.CompressImage, Thumbnail: cfg.Thumbnail,
	})
	if err != nil {
		return domain.LocalImage{}, err
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return domain.LocalImage{}, err
	}
	now := s.now().UTC()
	dir := uploadDirectory(cfg.DefaultPath, filename, id.String(), now, actor.Role)
	name := id.String() + processed.Extension
	file := domain.LocalImage{
		Key: path.Join(dir, name), Filename: name, MIME: processed.MIME,
		Width: processed.Width, Height: processed.Height, OwnerID: actor.UserID, OwnerName: actor.Username,
		BucketID: bucketID, FolderID: folderID, CreatedAt: now,
		MD5: fmt.Sprintf("%x", md5.Sum([]byte(actor.Username+name))),
	}
	file.URL = "/" + file.Key
	if len(processed.Thumbnail) > 0 {
		file.ThumbnailKey = path.Join(dir, "thumbnails", id.String()+processed.ThumbnailExtension)
		file.ThumbnailURL = "/" + file.ThumbnailKey
		file.ThumbnailMIME = processed.ThumbnailMIME
	}
	pending := repository.PendingLocalUpload{
		ID: id.String(), Key: file.Key, ThumbnailKey: file.ThumbnailKey, ExpiresAt: now.Add(10 * time.Minute), BucketID: bucketID,
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	remote := false
	for _, bucket := range policy.Buckets {
		if bucket.ID == bucketID {
			remote = bucket.Type != "default"
			break
		}
	}
	if remote {
		err = s.writeRemoteUpload(ctx, &pending, &file, processed.Data, processed.Thumbnail, cfg.EncryptedStorage)
	} else {
		err = s.writeLocalUpload(ctx, pending, &file, processed.Data, processed.Thumbnail, cfg.EncryptedStorage)
	}
	if err != nil {
		return domain.LocalImage{}, err
	}

	published, err := s.repo.Publish(ctx, pending.ID, actor, file, tags)
	if err == nil {
		return published, nil
	}
	if errors.Is(err, repository.ErrImageCommitUncertain) {
		checkContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		stored, lookupErr := s.repo.FindByPath(checkContext, file.URL)
		cancel()
		if lookupErr == nil {
			for _, bucket := range policy.Buckets {
				if bucket.ID == stored.BucketID {
					stored.StorageType = bucket.Type
					break
				}
			}
			stored.SyncTargets = len(policy.SyncBuckets)
			return stored, nil
		}
		// A negative result may precede COMMIT visibility. Only the recovery
		// worker can remove these files after claiming the journal row.
		slog.Error("image publication could not be confirmed", "key", file.Key, "error", lookupErr)
		return domain.LocalImage{}, err
	}
	s.cleanupFailedUpload(ctx, pending)
	return domain.LocalImage{}, err
}

func (s *LocalImages) writeLocalUpload(ctx context.Context, upload repository.PendingLocalUpload, file *domain.LocalImage, original, thumbnail []byte, encrypted bool) error {
	if err := s.repo.TrackUpload(ctx, upload); err != nil {
		return err
	}
	var err error
	file.Size, err = s.objects.Put(ctx, file.Key, original, encrypted)
	if err == nil && file.ThumbnailKey != "" {
		file.ThumbnailSize, err = s.objects.Put(ctx, file.ThumbnailKey, thumbnail, encrypted)
	}
	if err != nil {
		s.cleanupFailedUpload(ctx, upload)
		return domain.Wrap(domain.KindInternal, "保存图片失败", err)
	}
	return nil
}

func (s *LocalImages) writeRemoteUpload(ctx context.Context, upload *repository.PendingLocalUpload, file *domain.LocalImage, original, thumbnail []byte, encrypted bool) error {
	var err error
	file.Size, file.ThumbnailSize = int64(len(original)), int64(len(thumbnail))
	originalMIME, thumbnailMIME := file.MIME, file.ThumbnailMIME
	if encrypted {
		codec, ok := s.objects.(interface{ EncodeStored([]byte) ([]byte, error) })
		if !ok {
			return domain.Wrap(domain.KindInternal, "图片加密不可用", nil)
		}
		original, err = codec.EncodeStored(original)
		if err == nil && len(thumbnail) > 0 {
			thumbnail, err = codec.EncodeStored(thumbnail)
		}
		if err != nil {
			return domain.Wrap(domain.KindInternal, "图片加密失败", err)
		}
		originalMIME, thumbnailMIME = "application/octet-stream", "application/octet-stream"
	}
	upload.OriginalBytes, upload.ThumbnailBytes = int64(len(original)), int64(len(thumbnail))
	if err := s.repo.TrackUpload(ctx, *upload); err != nil {
		return err
	}
	driver, err := s.drivers.Resolve(ctx, upload.BucketID)
	if err != nil {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if releaseErr := s.repo.ForgetUpload(releaseCtx, upload.ID); releaseErr != nil {
			slog.Error("release unused upload reservation", "upload_id", upload.ID, "error", releaseErr)
		}
		return domain.Wrap(domain.KindUnavailable, "存储源不可用", err)
	}
	upload.Metadata, err = s.putUploadArtifact(ctx, driver, upload.ID, file.Key, originalMIME, original, false, encrypted)
	if err == nil && file.ThumbnailKey != "" {
		upload.ThumbnailMetadata, err = s.putUploadArtifact(ctx, driver, upload.ID, file.ThumbnailKey, thumbnailMIME, thumbnail, true, encrypted)
	}
	if err != nil {
		s.cleanupFailedUpload(ctx, *upload)
		return domain.Wrap(domain.KindUnavailable, "保存远端图片失败", err)
	}
	return nil
}

func (s *LocalImages) putUploadArtifact(ctx context.Context, driver storage.Driver, id, key, mime string, data []byte, thumbnail, encrypted bool) (map[string]string, error) {
	var pending map[string]string
	if requiresDeleteMetadata(driver) {
		pending = map[string]string{"write_pending": "true"}
		if err := s.repo.RecordUploadArtifact(ctx, id, thumbnail, pending); err != nil {
			return nil, err
		}
	}
	info, err := driver.Put(ctx, storage.Ref{Key: key}, bytes.NewReader(data),
		storage.PutOptions{Size: int64(len(data)), ContentType: mime})
	if err != nil {
		return pending, err
	}
	metadata := info.Metadata
	if encrypted {
		if metadata == nil {
			metadata = make(map[string]string, 1)
		}
		metadata[storage.MetadataEncrypted] = "true"
	}
	journalCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return metadata, s.repo.RecordUploadArtifact(journalCtx, id, thumbnail, metadata)
}

func (s *LocalImages) cleanupFailedUpload(ctx context.Context, upload repository.PendingLocalUpload) {
	cleanupContext, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.removeUnpublished(cleanupContext, upload); err != nil {
		slog.Error("unpublished image artifact cleanup failed", "key", upload.Key, "error", err)
	}
}

func (s *LocalImages) removeUnpublished(ctx context.Context, upload repository.PendingLocalUpload) error {
	if upload.OriginalBytes > 0 {
		driver, err := resolveDriverForDelete(ctx, s.drivers, upload.BucketID)
		if err != nil {
			return err
		}
		var unknown error
		if requiresDeleteMetadata(driver) {
			// A write marked before submission can outlive a lost Telegram response.
			if upload.Metadata["write_pending"] == "true" || upload.ThumbnailMetadata["write_pending"] == "true" {
				unknown = fmt.Errorf("upload %s needs Telegram message reconciliation", upload.ID)
			}
			if upload.Metadata["message_id"] == "" {
				upload.Key = ""
			}
			if upload.ThumbnailMetadata["message_id"] == "" {
				upload.ThumbnailKey = ""
			}
		}
		if err := errors.Join(unknown, deleteReplicaObject(ctx, driver, upload.Key, upload.Metadata),
			deleteReplicaObject(ctx, driver, upload.ThumbnailKey, upload.ThumbnailMetadata)); err != nil {
			return err
		}
		return s.repo.ForgetUpload(ctx, upload.ID)
	}
	var cleanupErr error
	for _, key := range []string{upload.Key, upload.ThumbnailKey} {
		if key != "" {
			cleanupErr = errors.Join(cleanupErr, s.objects.Delete(ctx, key))
		}
	}
	if cleanupErr != nil {
		return cleanupErr
	}
	return s.repo.ForgetUpload(ctx, upload.ID)
}

func requiresDeleteMetadata(driver storage.Driver) bool {
	provider, ok := driver.(interface{ RequiresDeleteMetadata() bool })
	return ok && provider.RequiresDeleteMetadata()
}

func (s *LocalImages) RecoverExpiredUploads(ctx context.Context) error {
	now := s.now()
	uploads, err := s.repo.ExpiredUploads(ctx, now)
	if err != nil {
		return err
	}
	var cleanupErr error
	for _, upload := range uploads {
		claimed, err := s.repo.ClaimExpiredUpload(ctx, upload.ID, now)
		if err == nil && claimed {
			cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err = s.removeUnpublished(cleanupCtx, upload)
			cancel()
		}
		if ctx.Err() != nil {
			return errors.Join(cleanupErr, err, ctx.Err())
		}
		cleanupErr = errors.Join(cleanupErr, err)
	}
	return cleanupErr
}

func uploadDirectory(pattern, filename, id string, now time.Time, role int) string {
	const fallback = "/uploads/{year}/{month}"
	if pattern == "" {
		pattern = fallback
	}
	roleName := "guest"
	if role == domain.RoleAdmin {
		roleName = "admin"
	}
	base := path.Base(strings.ReplaceAll(filename, "\\", "/"))
	base = strings.TrimSuffix(base, path.Ext(base))
	stem := strings.Map(func(value rune) rune {
		if unicode.IsLetter(value) || unicode.IsNumber(value) || value == '-' || value == '_' {
			return value
		}
		return '_'
	}, base)
	if len(stem) > 100 || stem == "" {
		stem = "image"
	}
	values := strings.NewReplacer(
		"{year}", now.Format("2006"), "{month}", now.Format("01"), "{moon}", now.Format("01"),
		"{day}", now.Format("02"), "{hour}", now.Format("15"), "{minute}", now.Format("04"),
		"{second}", now.Format("05"), "{role}", roleName, "{random}", id, "{uuid}", id, "{filename}", stem,
	)
	dir := path.Clean(values.Replace(pattern))
	if (dir != "/uploads" && !strings.HasPrefix(dir, "/uploads/")) || strings.ContainsAny(dir, "\\:%?#\x00") ||
		strings.ContainsFunc(dir, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }) {
		dir = values.Replace(fallback)
	}
	return strings.TrimPrefix(dir, "/")
}

func (s *LocalImages) FindPublic(ctx context.Context, requestPath string) (domain.LocalImage, error) {
	return s.repo.FindByPath(ctx, requestPath)
}

func (s *LocalImages) ReadPublic(ctx context.Context, file domain.LocalImage, requestPath string) ([]byte, string, error) {
	key, mediaType := file.Key, file.MIME
	if requestPath == file.ThumbnailURL {
		key, mediaType = file.ThumbnailKey, file.ThumbnailMIME
	}
	if s.delivery != nil {
		data, _, err := s.readDelivery(ctx, file, requestPath == file.ThumbnailURL, "", "")
		return data, mediaType, err
	}
	data, err := s.objects.Read(ctx, key)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, "", domain.Wrap(domain.KindNotFound, "图片不存在", err)
	}
	if err != nil {
		return nil, "", domain.Wrap(domain.KindInternal, "读取图片失败", err)
	}
	return data, mediaType, nil
}

type PublicImageDeliveryPolicy struct {
	RefererAllowed    bool
	RefererRestricted bool
	CanRedirect       bool
	Watermark         domain.ImageWatermark
}

func (s *LocalImages) PublicDeliveryPolicy(ctx context.Context, referer string, appOrigins ...string) (PublicImageDeliveryPolicy, error) {
	cfg, err := s.settings.Get(ctx)
	if err != nil {
		return PublicImageDeliveryPolicy{}, err
	}
	return PublicImageDeliveryPolicy{
		RefererAllowed:    !cfg.RefererWhiteEnable || publicImageRefererAllowed(cfg, referer, appOrigins),
		RefererRestricted: cfg.RefererWhiteEnable,
		CanRedirect:       !cfg.RefererWhiteEnable && !cfg.EncryptedStorage && !cfg.Watermark.Enabled,
		Watermark:         cfg.Watermark,
	}, nil
}

func publicImageRefererAllowed(cfg domain.AuthSettings, referer string, appOrigins []string) bool {
	if referer == "" {
		return cfg.RefererAllowEmpty
	}
	origin, err := url.Parse(referer)
	if err != nil || origin.User != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Hostname() == "" {
		return false
	}
	list := append(strings.Split(cfg.RefererWhiteList, ","), appOrigins...)
	host := strings.TrimSuffix(strings.ToLower(origin.Hostname()), ".")
	for _, item := range list {
		item = strings.TrimSpace(item)
		if !strings.Contains(item, "://") {
			if strings.Count(item, ":") > 1 && !strings.HasPrefix(item, "[") {
				item = "[" + item + "]"
			}
			item = "http://" + item
		}
		allowed, err := url.Parse(item)
		if err == nil && allowed.User == nil && host == strings.TrimSuffix(strings.ToLower(allowed.Hostname()), ".") {
			return true
		}
	}
	return false
}

func (s *LocalImages) Delete(ctx context.Context, actor domain.Principal, id int) error {
	file, err := s.repo.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if !CanAccessGalleryImage(actor, file.OwnerID, file.OwnerName, "image:delete") {
		return domain.Wrap(domain.KindForbidden, "无权访问或删除此图片", nil)
	}
	deletion, err := s.repo.BeginDeletion(ctx, id)
	if domain.IsKind(err, domain.KindNotFound) {
		return nil // A concurrent deletion already removed the image.
	}
	if err != nil {
		return err
	}
	if deletion.RemoteCanonical {
		return nil
	}
	if err := s.deleteArtifact(ctx, deletion.ReplicaID, file.Key, false, deletion.OriginalDeleted); err != nil {
		return err
	}
	if err := s.deleteArtifact(ctx, deletion.ReplicaID, file.ThumbnailKey, true, deletion.ThumbnailDeleted); err != nil {
		return err
	}
	return s.repo.FinishDeletion(ctx, id)
}

func (s *LocalImages) deleteArtifact(ctx context.Context, replicaID int, key string, thumbnail, done bool) error {
	if done {
		return nil
	}
	if key != "" {
		if err := s.objects.Delete(ctx, key); err != nil {
			return domain.Wrap(domain.KindUnavailable, "图片文件删除未完成，请重试", err)
		}
	}
	return s.repo.MarkArtifactDeleted(ctx, replicaID, thumbnail)
}
