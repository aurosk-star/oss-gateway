package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/netip"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

var s3BucketNamePattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

type S3Objects struct {
	repo  repository.S3Objects
	files *PrivateFiles
}

func NewS3Objects(repo repository.S3Objects, files *PrivateFiles) *S3Objects {
	return &S3Objects{repo: repo, files: files}
}

func (s *S3Objects) CreateBucket(ctx context.Context, actor domain.Principal, name string, storageBucketID int) (domain.S3Bucket, error) {
	if !actor.CanManagePermission("storage:create") {
		return domain.S3Bucket{}, domain.Wrap(domain.KindForbidden, "无权创建 S3 桶", nil)
	}
	if len(name) < 3 || len(name) > 63 || !s3BucketNamePattern.MatchString(name) {
		return domain.S3Bucket{}, domain.Wrap(domain.KindValidation, "S3 桶名须为 3–63 个字符。每一段只能包含小写字母、数字和短横线，段之间用点分隔，每段首尾须为字母或数字。", nil)
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return domain.S3Bucket{}, domain.Wrap(domain.KindValidation, "S3 桶名不能使用 IP 地址。", nil)
	}
	if storageBucketID < 0 {
		return domain.S3Bucket{}, domain.Wrap(domain.KindValidation, "存储源 ID 无效。", nil)
	}
	if _, err := s.files.settings.Get(ctx); err != nil {
		return domain.S3Bucket{}, err
	}
	return s.repo.CreateBucket(ctx, actor.UserID, name, storageBucketID)
}

func (s *S3Objects) SetBucketEnabled(ctx context.Context, actor domain.Principal, id int, enabled bool) error {
	if !actor.CanManagePermission("storage:update") {
		return domain.Wrap(domain.KindForbidden, "无权更新 S3 桶", nil)
	}
	return s.repo.SetBucketEnabled(ctx, actor.UserID, id, enabled)
}

func (s *S3Objects) ListManagedBuckets(ctx context.Context, ownerID int) ([]domain.S3Bucket, error) {
	return s.repo.ListManagedBuckets(ctx, ownerID)
}

func (s *S3Objects) DeleteBucket(ctx context.Context, actor domain.Principal, id int) error {
	return s.repo.DeleteBucket(ctx, actor.UserID, id)
}

func (s *S3Objects) ListBucketSources(ctx context.Context, actor domain.Principal) ([]domain.StorageBucket, error) {
	if !actor.CanManagePermission("storage:create") {
		return nil, domain.Wrap(domain.KindForbidden, "无权创建 S3 桶", nil)
	}
	if _, err := s.files.settings.Get(ctx); err != nil {
		return nil, err
	}
	return s.repo.ListBucketSources(ctx, actor.UserID)
}

func (s *S3Objects) ListBuckets(ctx context.Context, ownerID int) ([]domain.S3Bucket, error) {
	return s.repo.ListBuckets(ctx, ownerID)
}

func (s *S3Objects) StatBucket(ctx context.Context, ownerID int, name string) (domain.S3Bucket, error) {
	return s.repo.StatBucket(ctx, ownerID, name)
}

func (s *S3Objects) ListObjects(ctx context.Context, ownerID int, bucketName, prefix, after string, limit int) ([]domain.S3Object, error) {
	if limit < 0 || limit > 1001 || !ValidS3KeyText(prefix) || !ValidS3KeyText(after) {
		return nil, domain.Wrap(domain.KindValidation, "S3 列表参数无效", nil)
	}
	bucket, err := s.repo.StatBucket(ctx, ownerID, bucketName)
	if err != nil {
		return nil, err
	}
	return s.repo.ListObjects(ctx, ownerID, bucket.ID, prefix, after, limit)
}

func (s *S3Objects) StatObject(ctx context.Context, ownerID int, bucketName, key string) (domain.S3Object, error) {
	if key == "" || !ValidS3KeyText(key) {
		return domain.S3Object{}, domain.ErrS3InvalidKey
	}
	bucket, err := s.repo.StatBucket(ctx, ownerID, bucketName)
	if err != nil {
		return domain.S3Object{}, err
	}
	return s.repo.StatObject(ctx, ownerID, bucket.ID, key)
}

func (s *S3Objects) OpenObject(ctx context.Context, ownerID int, bucketName, key string) (domain.S3Object, *PrivateFileContent, error) {
	object, err := s.StatObject(ctx, ownerID, bucketName, key)
	if err != nil {
		return domain.S3Object{}, nil, err
	}
	data, err := s.files.open(ctx, object.File)
	if err != nil && ctx.Err() == nil {
		current, statErr := s.StatObject(ctx, ownerID, bucketName, key)
		if statErr != nil {
			return domain.S3Object{}, nil, statErr
		}
		if current.File.ID != object.File.ID {
			data, err = s.files.open(ctx, current.File)
			return current, data, err
		}
	}
	return object, data, err
}

func (s *S3Objects) GetObject(ctx context.Context, ownerID int, bucketName, key string) (domain.S3Object, []byte, error) {
	object, reader, err := s.OpenObject(ctx, ownerID, bucketName, key)
	if err != nil {
		return object, nil, err
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	return object, data, err
}

func (s *S3Objects) PutObject(ctx context.Context, ownerID int, bucketName, key string, options domain.S3PutOptions, input io.Reader) (domain.S3Object, error) {
	if options.Size < 0 {
		return domain.S3Object{}, domain.Wrap(domain.KindValidation, "文件体积超过上传限制", media.ErrFileTooLarge)
	}
	return s.ReceiveObject(ctx, ownerID, bucketName, key, options, func(_ int64, dst io.Writer) error {
		if err := copyFileExact(dst, input, options.Size); err != nil {
			return domain.Wrap(domain.KindValidation, "无法读取上传文件", err)
		}
		return nil
	})
}

func (s *S3Objects) ReceiveObject(ctx context.Context, ownerID int, bucketName, key string, options domain.S3PutOptions, receive func(int64, io.Writer) error) (domain.S3Object, error) {
	if key == "" || !ValidS3KeyText(key) {
		return domain.S3Object{}, domain.ErrS3InvalidKey
	}
	if !validS3ObjectMetadata(options) {
		return domain.S3Object{}, domain.Wrap(domain.KindValidation, "S3 对象元数据无效", nil)
	}
	bucket, err := s.repo.StatBucket(ctx, ownerID, bucketName)
	if err != nil {
		return domain.S3Object{}, err
	}
	actor, err := s.repo.Owner(ctx, ownerID)
	if err != nil {
		return domain.S3Object{}, err
	}
	if !actor.CanUploadFile() {
		return domain.S3Object{}, domain.Wrap(domain.KindForbidden, "没有上传文件权限", nil)
	}
	settings, err := s.files.settings.Get(ctx)
	if err != nil {
		return domain.S3Object{}, err
	}
	limit := min(settings.FileUploadMaxSize, domain.MaxFileUploadSize)
	if options.Size > limit {
		return domain.S3Object{}, domain.Wrap(domain.KindValidation, "文件体积超过上传限制", media.ErrFileTooLarge)
	}
	filename := s3Filename(key)
	file, etag, encoded, discard, err := s.files.stage(ctx, bucket.StorageBucketID, filename, limit, func(dst io.Writer) error {
		return receive(limit, dst)
	})
	if err != nil {
		return domain.S3Object{}, err
	}
	defer discard()
	options.Size = file.Size
	if file.Size == 0 {
		file.MIME = "application/octet-stream"
		if options.ContentType != "" {
			file.MIME, _, _ = mime.ParseMediaType(options.ContentType)
		}
	}
	if !domain.FileTypeAllowed(settings.FileUploadAllowedTypes, file.MIME) {
		return domain.S3Object{}, domain.Wrap(domain.KindValidation, "文件类型不在允许范围内", nil)
	}
	if options.ETag != "" {
		etag = options.ETag
	}
	if len(etag) > 64 || !asciiHeaderValue(etag) {
		return domain.S3Object{}, domain.Wrap(domain.KindValidation, "S3 ETag 无效", nil)
	}
	deadline := file.CreatedAt.Add(fileCleanupLease)
	ctx, cancel := context.WithTimeout(ctx, fileOperationTimeout)
	defer cancel()
	file, err = s.repo.ReserveObject(ctx, ownerID, bucket, key, options, file, deadline)
	if err != nil {
		return domain.S3Object{}, err
	}
	if err := s.files.putReader(ctx, &file, encoded); err != nil {
		s.files.discardFailedUpload(ctx, file)
		return domain.S3Object{}, domain.Wrap(domain.KindUnavailable, "保存文件失败", err)
	}
	published, retired, err := s.repo.PublishObject(ctx, ownerID, bucket, key, etag, options.Metadata, options, file.ID, s.files.now(), deadline)
	if err == nil {
		s.cleanRetired(ctx, retired)
		return domain.S3Object{Key: key, ETag: etag, File: published, Metadata: options.Metadata, ContentType: options.ContentType}, nil
	}
	checkCtx, cancelCheck := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelCheck()
	if object, lookupErr := s.repo.StatObject(checkCtx, ownerID, bucket.ID, key); lookupErr == nil && object.File.ID == file.ID {
		return object, nil
	}
	// A transaction with an uncertain outcome is recovered by the existing upload lease.
	if errors.Is(err, domain.ErrS3Precondition) || errors.Is(err, domain.ErrS3NoSuchBucket) || domain.IsKind(err, domain.KindForbidden) {
		s.files.discardFailedUpload(ctx, file)
	}
	return domain.S3Object{}, err
}

func (s *S3Objects) DeleteObject(ctx context.Context, ownerID int, bucketName, key string) error {
	return s.DeleteObjectIfMatch(ctx, ownerID, bucketName, key, "")
}

func (s *S3Objects) DeleteObjectIfMatch(ctx context.Context, ownerID int, bucketName, key, ifMatch string) error {
	if key == "" || !ValidS3KeyText(key) {
		return domain.ErrS3InvalidKey
	}
	bucket, err := s.repo.StatBucket(ctx, ownerID, bucketName)
	if err != nil {
		return err
	}
	file, err := s.repo.DeleteObject(ctx, ownerID, bucket, key, ifMatch, s.files.now().Add(fileCleanupLease))
	if err == nil {
		s.cleanRetired(ctx, file)
	}
	return err
}

func (s *S3Objects) cleanRetired(ctx context.Context, file domain.PrivateFile) {
	if file.ID == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := s.files.clean(ctx, file); err != nil {
		slog.Warn("S3 file deletion queued for retry", "file_id", file.ID)
	}
}

func ValidS3KeyText(key string) bool {
	// XML 1.0 represents these Unicode code points without loss.
	return len(key) <= 1024 && utf8.ValidString(key) && !strings.ContainsFunc(key, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\t' && r != '\n' && r != '\r') || r == '\ufffe' || r == '\uffff'
	})
}

func s3Filename(key string) string {
	name := key
	if index := strings.LastIndexByte(key, '/'); index >= 0 {
		name = key[index+1:]
	}
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\\' {
			return '_'
		}
		return r
	}, name))
	for len(name) > 255 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" || name == "." || name == ".." {
		return "object"
	}
	return name
}

func validS3ObjectMetadata(options domain.S3PutOptions) bool {
	if contentType := options.ContentType; contentType != "" {
		if _, _, err := mime.ParseMediaType(contentType); len(contentType) > 255 || err != nil || !asciiHeaderValue(contentType) {
			return false
		}
	}
	size := 0
	for key, value := range options.Metadata {
		for _, c := range key {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
				return false
			}
		}
		size += len(key) + len(value)
		if key == "" || size > 2048 || !asciiHeaderValue(value) {
			return false
		}
	}
	return true
}

func asciiHeaderValue(value string) bool {
	for i := 0; i < len(value); i++ {
		if value[i] < 32 || value[i] > 126 {
			return false
		}
	}
	return true
}
