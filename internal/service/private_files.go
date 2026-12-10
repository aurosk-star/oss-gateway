package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gabriel-vasile/mimetype"
	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const (
	fileOperationTimeout = 2 * time.Minute
	fileCleanupLease     = 10 * time.Minute
	MinFileShareSeconds  = 60
	MaxFileShareSeconds  = 30 * 24 * 60 * 60
)

type PrivateFileStore interface {
	EncryptPrivate(io.Writer, string) (io.WriteCloser, error)
	OpenPrivatePlain(io.ReaderAt, string, int64, int64) (*io.SectionReader, error)
	PutPrivateReader(context.Context, string, io.Reader, int64) (int64, error)
	OpenPrivate(string) (*os.File, error)
	Delete(context.Context, string) error
}

type privateFileDrivers interface {
	ReplicaDriverResolver
	ResolveForDelete(context.Context, int) (storage.Driver, error)
}

type PrivateFiles struct {
	repo     repository.PrivateFiles
	settings repository.AuthSettingsRepository
	local    PrivateFileStore
	drivers  privateFileDrivers
	tokens   SessionTokenSource
	now      func() time.Time
}

func NewPrivateFiles(repo repository.PrivateFiles, settings repository.AuthSettingsRepository, local PrivateFileStore, drivers privateFileDrivers, tokens SessionTokenSource, now func() time.Time) *PrivateFiles {
	return &PrivateFiles{repo: repo, settings: settings, local: local, drivers: drivers, tokens: tokens, now: now}
}

type FileUploadPolicy struct {
	CanUpload    bool                 `json:"can_upload"`
	MaxFileSize  int64                `json:"max_file_size"`
	AllowedTypes []string             `json:"allowed_types"`
	Buckets      []domain.LocalBucket `json:"buckets"`
	Default      int                  `json:"default_bucket"`
	rawTypes     string
}

func (s *PrivateFiles) UploadPolicy(ctx context.Context, actor domain.Principal) (FileUploadPolicy, error) {
	if err := requireFileAccount(actor); err != nil {
		return FileUploadPolicy{}, err
	}
	settings, err := s.settings.Get(ctx)
	if err != nil {
		return FileUploadPolicy{}, err
	}
	policy := FileUploadPolicy{
		CanUpload: actor.CanUploadFile(), MaxFileSize: min(max(settings.FileUploadMaxSize, 1), domain.MaxFileUploadSize),
		AllowedTypes: domain.FileUploadTypes(settings.FileUploadAllowedTypes), rawTypes: settings.FileUploadAllowedTypes,
		Buckets: []domain.LocalBucket{},
	}
	if !policy.CanUpload {
		return policy, nil
	}
	policy.Buckets, err = s.repo.Buckets(ctx, actor, settings)
	if err != nil {
		return FileUploadPolicy{}, err
	}
	for _, bucket := range policy.Buckets {
		if policy.Default == 0 || bucket.ID == settings.DefaultStorageID {
			policy.Default = bucket.ID
		}
	}
	return policy, nil
}

type PrivateFilePage struct {
	Files      []domain.PrivateFile `json:"files"`
	Total      int                  `json:"total"`
	Page       int                  `json:"page"`
	TotalPages int                  `json:"total_pages"`
}

func (s *PrivateFiles) List(ctx context.Context, actor domain.Principal, page, pageSize int) (PrivateFilePage, error) {
	if err := requireFileAccount(actor); err != nil {
		return PrivateFilePage{}, err
	}
	files, total, err := s.repo.List(ctx, actor.UserID, (page-1)*pageSize, pageSize)
	if err != nil {
		return PrivateFilePage{}, err
	}
	return PrivateFilePage{Files: files, Total: total, Page: page, TotalPages: (total + pageSize - 1) / pageSize}, nil
}

func (s *PrivateFiles) Upload(ctx context.Context, actor domain.Principal, policy FileUploadPolicy, bucketID int, filename string, size int64, input io.Reader) (domain.PrivateFile, error) {
	if !policy.CanUpload || !actor.CanUploadFile() {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "没有上传文件权限", nil)
	}
	if bucketID == 0 {
		bucketID = policy.Default
	}
	ok := false
	for _, bucket := range policy.Buckets {
		if bucket.ID == bucketID {
			ok = true
			break
		}
	}
	if !ok {
		return domain.PrivateFile{}, domain.Wrap(domain.KindForbidden, "无权使用该文件存储源", nil)
	}
	filename = strings.TrimSpace(path.Base(strings.ReplaceAll(filename, "\\", "/")))
	if len(filename) == 0 || len(filename) > 255 || filename == "." || filename == ".." ||
		!utf8.ValidString(filename) || strings.ContainsFunc(filename, unicode.IsControl) {
		return domain.PrivateFile{}, domain.Wrap(domain.KindValidation, "文件名无效", nil)
	}
	if size <= 0 {
		return domain.PrivateFile{}, domain.Wrap(domain.KindValidation, "请选择非空文件", nil)
	}
	if size > policy.MaxFileSize {
		return domain.PrivateFile{}, domain.Wrap(domain.KindValidation, "文件体积超过上传限制", media.ErrFileTooLarge)
	}
	file, _, encoded, discard, err := s.stage(ctx, bucketID, filename, size, func(dst io.Writer) error {
		if err := copyFileExact(dst, input, size); err != nil {
			return domain.Wrap(domain.KindValidation, "无法读取上传文件", err)
		}
		return nil
	})
	if err != nil {
		return domain.PrivateFile{}, err
	}
	defer discard()
	if !domain.FileTypeAllowed(policy.rawTypes, file.MIME) {
		return domain.PrivateFile{}, domain.Wrap(domain.KindValidation, "文件类型不在允许范围内", nil)
	}
	deadline := file.CreatedAt.Add(fileCleanupLease)
	ctx, cancel := context.WithTimeout(ctx, fileOperationTimeout)
	defer cancel()
	file, err = s.repo.Reserve(ctx, actor.UserID, file, deadline)
	if err != nil {
		return domain.PrivateFile{}, err
	}
	if err := s.putReader(ctx, &file, encoded); err != nil {
		s.discardFailedUpload(ctx, file)
		return domain.PrivateFile{}, domain.Wrap(domain.KindUnavailable, "保存文件失败", err)
	}
	published, err := s.repo.Publish(ctx, actor.UserID, file.ID, s.now(), deadline)
	if err == nil {
		return published, nil
	}
	// A transport error during COMMIT may still have published the file.
	checkCtx, cancelCheck := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancelCheck()
	if stored, lookupErr := s.repo.Owned(checkCtx, actor.UserID, file.ID); lookupErr == nil {
		return stored, nil
	}
	return domain.PrivateFile{}, err
}

func detectPrivateFileMIME(data []byte) string {
	contentType, _, err := mime.ParseMediaType(mimetype.Detect(data).String())
	if err == nil && contentType != "application/octet-stream" {
		return contentType
	}
	contentType, _, _ = mime.ParseMediaType(http.DetectContentType(data))
	return contentType
}

func requireFileAccount(actor domain.Principal) error {
	if actor.CanManage() {
		return nil
	}
	return domain.Wrap(domain.KindForbidden, "请使用账号登录后访问文件库", nil)
}

func (s *PrivateFiles) ownedFile(ctx context.Context, actor domain.Principal, id int) (domain.PrivateFile, error) {
	if err := requireFileAccount(actor); err != nil {
		return domain.PrivateFile{}, err
	}
	return s.repo.Owned(ctx, actor.UserID, id)
}

func (s *PrivateFiles) sharedFile(ctx context.Context, token string) (domain.PrivateFile, error) {
	if len(token) != 43 {
		return domain.PrivateFile{}, domain.Wrap(domain.KindNotFound, "分享链接无效或已过期", nil)
	}
	file, err := s.repo.SharedFile(ctx, s.tokens.Hash(token), s.now())
	if domain.IsKind(err, domain.KindNotFound) {
		err = domain.Wrap(domain.KindNotFound, "分享链接无效或已过期", err)
	}
	return file, err
}

func (s *PrivateFiles) OpenDownload(ctx context.Context, actor domain.Principal, id int) (domain.PrivateFile, *PrivateFileContent, error) {
	file, err := s.ownedFile(ctx, actor, id)
	if err != nil {
		return domain.PrivateFile{}, nil, err
	}
	reader, err := s.open(ctx, file)
	return file, reader, err
}

func (s *PrivateFiles) OpenSharedDownload(ctx context.Context, token string) (domain.PrivateFile, *PrivateFileContent, error) {
	file, err := s.sharedFile(ctx, token)
	if err != nil {
		return domain.PrivateFile{}, nil, err
	}
	reader, err := s.open(ctx, file)
	return file, reader, err
}

func (s *PrivateFiles) DownloadShared(ctx context.Context, token string) (domain.PrivateFile, []byte, error) {
	file, err := s.sharedFile(ctx, token)
	if err != nil {
		return domain.PrivateFile{}, nil, err
	}
	return s.read(ctx, file)
}

func (s *PrivateFiles) ListShares(ctx context.Context, actor domain.Principal, id int) ([]domain.FileShare, error) {
	if err := requireFileAccount(actor); err != nil {
		return nil, err
	}
	return s.repo.ListShares(ctx, actor.UserID, id, s.now())
}

func (s *PrivateFiles) CreateShare(ctx context.Context, actor domain.Principal, id, seconds int) (domain.FileShare, error) {
	if err := requireFileAccount(actor); err != nil {
		return domain.FileShare{}, err
	}
	if seconds < MinFileShareSeconds || seconds > MaxFileShareSeconds {
		return domain.FileShare{}, domain.Wrap(domain.KindValidation, "分享有效期须在 1 分钟至 30 天之间", nil)
	}
	token, hash, err := s.tokens.Generate()
	if err != nil {
		return domain.FileShare{}, err
	}
	now := s.now().UTC()
	share, err := s.repo.CreateShare(ctx, actor.UserID, id, hash, now, now.Add(time.Duration(seconds)*time.Second))
	if err != nil {
		return domain.FileShare{}, err
	}
	share.URL = "/api/file-shares?token=" + url.QueryEscape(token)
	return share, nil
}

func (s *PrivateFiles) RevokeShare(ctx context.Context, actor domain.Principal, fileID, shareID int) error {
	if err := requireFileAccount(actor); err != nil {
		return err
	}
	return s.repo.RevokeShare(ctx, actor.UserID, fileID, shareID)
}

func (s *PrivateFiles) Delete(ctx context.Context, actor domain.Principal, id int) error {
	if err := requireFileAccount(actor); err != nil {
		return err
	}
	file, err := s.repo.BeginDeletion(ctx, actor.UserID, id, s.now().Add(fileCleanupLease))
	if err != nil || file.ID == 0 {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, fileOperationTimeout)
	defer cancel()
	if err := s.clean(ctx, file); err != nil {
		slog.Warn("file deletion queued for retry", "file_id", file.ID, "error", err)
	}
	return nil
}

func (s *PrivateFiles) Sweep(ctx context.Context) error {
	now := s.now().UTC()
	for range 30 {
		file, claimed, err := s.repo.ClaimCleanup(ctx, now, now.Add(fileCleanupLease))
		if err != nil {
			return err
		}
		if !claimed {
			break
		}
		if err := s.clean(ctx, file); err != nil {
			slog.Warn("file storage cleanup failed", "file_id", file.ID, "error", err)
		}
	}
	return s.repo.DeleteExpiredShares(ctx, now)
}

func (s *PrivateFiles) discardFailedUpload(ctx context.Context, file domain.PrivateFile) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	if err := s.clean(ctx, file); err != nil {
		slog.Warn("file upload cleanup queued for retry", "file_id", file.ID, "error", err)
	}
}

func (s *PrivateFiles) clean(ctx context.Context, file domain.PrivateFile) error {
	var err error
	if file.BucketID == domain.LocalBucketID {
		err = s.local.Delete(ctx, file.Key)
	} else {
		var driver storage.Driver
		driver, err = s.drivers.ResolveForDelete(ctx, file.BucketID)
		if err == nil {
			if requiresDeleteMetadata(driver) {
				err = s.deletePrivateParts(ctx, driver, file)
			} else {
				err = driver.Delete(ctx, storage.Ref{Key: file.Key})
			}
		}
	}
	if err != nil && !errors.Is(err, storage.ErrNotFound) {
		return err
	}
	return s.repo.FinishCleanup(ctx, file)
}
