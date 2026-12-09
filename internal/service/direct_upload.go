package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"oneimg/internal/adapter/media"
	"oneimg/internal/adapter/storage"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const (
	DirectUploadMaxBytes = int64(media.MaxUploadBytes)
	directTaskTTL        = 24 * time.Hour
	directPutTTL         = 15 * time.Minute
	DirectUploadScope    = "upload:write"
)

type DirectStorageProvider interface {
	Sign(context.Context, DirectStorageSignRequest) (DirectStorageSignResult, error)
	Head(context.Context, DirectStorageObjectRequest) (DirectStorageObject, error)
	Delete(context.Context, DirectStorageObjectRequest) error
}

type DirectUploadWorkerProvider interface {
	DirectStorageProvider
	Get(context.Context, DirectStorageObjectRequest) (io.ReadCloser, error)
	Put(context.Context, DirectStorageObjectRequest, []byte, string) error
}

type DirectStorageSignRequest struct {
	BucketID int
	Key      string
	Size     int64
	MIME     string
	TTL      time.Duration
}
type DirectStorageSignResult struct {
	UploadURL        string
	ProviderUploadID string
	ExpiresAt        time.Time
}
type DirectStorageObjectRequest struct {
	BucketID         int
	Key              string
	ProviderUploadID string
}
type DirectStorageObject struct {
	Size     int64
	Checksum string
	URL      string
}
type DirectUploadError struct {
	Status    int
	Code      string
	Message   string
	Retryable bool
}

func (e *DirectUploadError) Error() string { return e.Message }
func directError(status int, code, message string, retryable bool) error {
	return &DirectUploadError{Status: status, Code: code, Message: message, Retryable: retryable}
}

type CreateDirectUploadRequest struct {
	ClientID    string   `json:"client_id"`
	BucketID    int      `json:"bucket_id"`
	Filename    string   `json:"filename"`
	Size        int64    `json:"size"`
	ContentType string   `json:"content_type"`
	SHA256      string   `json:"sha256"`
	Tags        []string `json:"tags"`
	FolderID    int      `json:"folder_id"`
}
type DirectUploadInstruction struct {
	URL       string            `json:"url"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresAt time.Time         `json:"expires_at"`
}
type DirectUploadResponse struct {
	ID        string                   `json:"id"`
	ClientID  string                   `json:"client_id"`
	BucketID  int                      `json:"bucket_id"`
	ImageID   int                      `json:"image_id,omitempty"`
	URL       string                   `json:"url,omitempty"`
	Thumbnail string                   `json:"thumbnail,omitempty"`
	Filename  string                   `json:"filename"`
	Status    string                   `json:"status"`
	Transport string                   `json:"transport"`
	ErrorCode string                   `json:"error_code,omitempty"`
	Retryable bool                     `json:"retryable"`
	Attempts  int                      `json:"attempts"`
	CreatedAt time.Time                `json:"created_at"`
	UpdatedAt time.Time                `json:"updated_at"`
	Upload    *DirectUploadInstruction `json:"upload,omitempty"`
}

type DirectUploadService struct {
	tasks    repository.DirectUploadTasks
	provider DirectStorageProvider
	now      func() time.Time
}

func NewDirectUploadService(tasks repository.DirectUploadTasks, provider DirectStorageProvider, now func() time.Time) *DirectUploadService {
	if now == nil {
		now = time.Now
	}
	return &DirectUploadService{tasks, provider, now}
}

func (s *DirectUploadService) Create(ctx context.Context, actor domain.Principal, request CreateDirectUploadRequest) (DirectUploadResponse, error) {
	if actor.UserID <= 0 || actor.Role == domain.RoleGuest || (actor.APIToken && !actor.HasPermissionCode(DirectUploadScope)) {
		return DirectUploadResponse{}, directError(403, "direct_upload_unavailable", "当前身份不能使用直传", false)
	}
	if request.Size <= 0 || request.Size > DirectUploadMaxBytes {
		return DirectUploadResponse{}, directError(400, "invalid_size", "上传大小无效或超过限制", false)
	}
	filename := path.Base(strings.ReplaceAll(strings.TrimSpace(request.Filename), "\\", "/"))
	if filename == "." || filename == ".." || filename == "/" || len(filename) > 255 || strings.ContainsAny(filename, "\x00\r\n") {
		return DirectUploadResponse{}, directError(400, "invalid_filename", "文件名无效", false)
	}
	if request.FolderID < 0 || len(request.ClientID) > 128 || len(request.Tags) > 50 {
		return DirectUploadResponse{}, directError(400, "invalid_metadata", "上传参数无效", false)
	}
	checksum := strings.TrimSpace(request.SHA256)
	if checksum != "" {
		if value, err := hex.DecodeString(checksum); err != nil || len(value) != 32 {
			return DirectUploadResponse{}, directError(400, "invalid_checksum", "文件校验值无效", false)
		}
	}
	mediaType, _, err := mime.ParseMediaType(defaultMIME(request.ContentType))
	if err != nil {
		return DirectUploadResponse{}, directError(400, "invalid_type", "文件类型无效", false)
	}
	if s.tasks == nil {
		return DirectUploadResponse{}, directError(503, "database_unavailable", "上传任务暂时不可用，请重试", true)
	}
	if s.provider == nil {
		return DirectUploadResponse{}, directError(503, "provider_unavailable", "直传存储暂不可用", true)
	}
	now, id := s.now(), uuid.NewString()
	task, err := s.tasks.Reserve(ctx, repository.DirectUploadReservation{
		UserID: actor.UserID, BucketID: request.BucketID, TaskID: id,
		ObjectKey: fmt.Sprintf("direct/%d/%s", actor.UserID, id), Filename: filename,
		MIME: mediaType, Checksum: checksum, Size: request.Size, ExpiresAt: now.Add(directTaskTTL),
		APIToken: actor.APIToken, FolderID: request.FolderID, Tags: request.Tags, ClientID: request.ClientID,
	})
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	response, err := s.signTask(ctx, task)
	if uploadErr, ok := err.(*DirectUploadError); ok && uploadErr.Code == "sign_failed" {
		task.ErrorCode = uploadErr.Code
		return s.mapTask(task)
	}
	return response, err
}

func (s *DirectUploadService) Get(ctx context.Context, actor domain.Principal, id string) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	return s.mapTask(task)
}

func (s *DirectUploadService) List(ctx context.Context, actor domain.Principal) ([]DirectUploadResponse, error) {
	tasks, err := s.tasks.List(ctx, actor.UserID, 100)
	if err != nil {
		return nil, mapDirectRepositoryError(err)
	}
	result := make([]DirectUploadResponse, 0, len(tasks))
	for _, task := range tasks {
		mapped, mapErr := s.mapTask(task)
		if mapErr != nil {
			return nil, mapErr
		}
		result = append(result, mapped)
	}
	return result, nil
}

func (s *DirectUploadService) Sign(ctx context.Context, actor domain.Principal, id string) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	if task.Status == "signed" || task.Status == "uploading" {
		return s.mapTask(task)
	}
	if task.Status != "created" || !task.ExpiresAt.After(s.now()) {
		return DirectUploadResponse{}, directError(409, "invalid_state", "上传任务当前状态不能签名", false)
	}
	return s.signTask(ctx, task)
}

func (s *DirectUploadService) signTask(ctx context.Context, task domain.DirectUploadTask) (DirectUploadResponse, error) {
	if s.provider == nil {
		return DirectUploadResponse{}, directError(503, "provider_unavailable", "直传存储暂不可用", true)
	}
	signed, err := s.provider.Sign(ctx, DirectStorageSignRequest{task.BucketID, task.ObjectKey, task.DeclaredSize, task.MimeType, directPutTTL})
	if err != nil || validateSignedURL(signed.UploadURL) != nil {
		return DirectUploadResponse{}, directError(503, "sign_failed", "无法创建上传地址，请稍后重试", true)
	}
	if signed.ExpiresAt.IsZero() {
		signed.ExpiresAt = s.now().Add(directPutTTL)
	}
	updated, err := s.tasks.SetSigned(ctx, task.UserID, task.ID, task.Status, signed.UploadURL, signed.ProviderUploadID, signed.ExpiresAt, false)
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	return s.mapTask(updated)
}

func (s *DirectUploadService) Complete(ctx context.Context, actor domain.Principal, id string) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	switch task.Status {
	case "queued", "processing", "cleanup_pending", "completed":
		return s.mapTask(task)
	}
	if task.Status != "signed" && task.Status != "uploading" {
		return DirectUploadResponse{}, directError(409, "invalid_state", "上传任务当前状态不能确认", false)
	}
	if !task.ExpiresAt.After(s.now()) {
		return s.expire(ctx, task)
	}
	if s.provider == nil {
		return DirectUploadResponse{}, directError(503, "provider_unavailable", "直传存储暂不可用", true)
	}
	object, err := s.provider.Head(ctx, DirectStorageObjectRequest{task.BucketID, task.ObjectKey, task.ProviderUploadID})
	if err != nil {
		return DirectUploadResponse{}, directError(409, "object_not_ready", "尚未检测到上传对象，请稍后重试", true)
	}
	if object.Size != task.DeclaredSize {
		return DirectUploadResponse{}, directError(422, "size_mismatch", "上传对象大小不匹配", false)
	}
	updated, err := s.tasks.Queue(ctx, actor.UserID, id, s.now())
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	return s.mapTask(updated)
}

func (s *DirectUploadService) Cancel(ctx context.Context, actor domain.Principal, id string) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	return s.cleanupTask(ctx, task, "cancelling")
}

func (s *DirectUploadService) Retry(ctx context.Context, actor domain.Principal, id string) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	if task.Status == "created" {
		return s.Sign(ctx, actor, id)
	}
	if task.Attempts >= repository.DirectUploadMaxAttempts {
		return DirectUploadResponse{}, directError(409, "retry_exhausted", "上传任务重试次数已用完", false)
	}
	if task.Status == "failed" && task.Retryable {
		updated, err := s.tasks.Retry(ctx, actor.UserID, id)
		if err != nil {
			return DirectUploadResponse{}, mapDirectRepositoryError(err)
		}
		return s.mapTask(updated)
	}
	return DirectUploadResponse{}, directError(409, "invalid_state", "当前任务不能重试", false)
}

func (s *DirectUploadService) Fallback(ctx context.Context, actor domain.Principal, id string, content io.Reader) (DirectUploadResponse, error) {
	task, err := s.tasks.Get(ctx, actor.UserID, id)
	if err != nil {
		return DirectUploadResponse{}, mapDirectTaskError(err)
	}
	if task.Status != "created" && task.Status != "signed" && task.Status != "uploading" {
		return DirectUploadResponse{}, directError(409, "invalid_state", "当前任务不能中转上传", false)
	}
	data, err := io.ReadAll(io.LimitReader(content, task.DeclaredSize+1))
	if err != nil || int64(len(data)) != task.DeclaredSize {
		return DirectUploadResponse{}, directError(400, "size_mismatch", "中转文件大小不匹配", false)
	}
	if !matchesDirectChecksum(task.Checksum, data) {
		return DirectUploadResponse{}, directError(422, "checksum_mismatch", "中转文件校验失败", false)
	}
	uploader, ok := s.provider.(interface {
		Put(context.Context, DirectStorageObjectRequest, []byte, string) error
	})
	if !ok {
		return DirectUploadResponse{}, directError(503, "fallback_unavailable", "中转上传暂不可用，请重试", true)
	}
	const fallbackLease = 2 * time.Minute
	task, err = s.tasks.BeginFallback(ctx, actor.UserID, id, s.now(), fallbackLease)
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	putCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	if err := uploader.Put(putCtx, directObject(task, task.ObjectKey), data, task.MimeType); err != nil {
		recoveryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		_, _ = s.tasks.EndFallback(recoveryCtx, task, "uploading")
		return DirectUploadResponse{}, directError(503, "fallback_failed", "中转上传失败，请重试", true)
	}
	updated, err := s.tasks.EndFallback(ctx, task, "queued")
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	return s.mapTask(updated)
}

func (s *DirectUploadService) expire(ctx context.Context, task domain.DirectUploadTask) (DirectUploadResponse, error) {
	return s.cleanupTask(ctx, task, "expiring")
}

func (s *DirectUploadService) cleanupTask(ctx context.Context, task domain.DirectUploadTask, transition string) (DirectUploadResponse, error) {
	now := s.now()
	task, err := s.tasks.BeginCleanup(ctx, task.UserID, task.ID, transition, now)
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	if (task.Status != "cancelling" && task.Status != "expiring") || task.ExpiresAt.After(now.Add(-repository.DirectUploadCleanupGrace)) {
		return s.mapTask(task)
	}
	if err := s.deleteObject(ctx, task); err != nil {
		return DirectUploadResponse{}, err
	}
	updated, err := s.tasks.Expire(ctx, task.UserID, task.ID, now)
	if err != nil {
		return DirectUploadResponse{}, mapDirectRepositoryError(err)
	}
	return s.mapTask(updated)
}

func (s *DirectUploadService) SweepExpired(ctx context.Context) (int, error) {
	const batchSize = 100
	tasks, err := s.tasks.Expired(ctx, s.now(), batchSize)
	if err != nil {
		return 0, mapDirectRepositoryError(err)
	}
	completed := 0
	var cleanupErrors []error
	for _, task := range tasks {
		if ctx.Err() != nil {
			cleanupErrors = append(cleanupErrors, ctx.Err())
			break
		}
		cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		updated, err := s.expire(cleanupCtx, task)
		cancel()
		var uploadErr *DirectUploadError
		if errors.As(err, &uploadErr) && uploadErr.Code == "task_conflict" {
			continue
		}
		if err != nil {
			retryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			retryErr := s.tasks.DeferCleanup(retryCtx, task.ID, s.now().Add(5*time.Minute))
			cancel()
			cleanupErrors = append(cleanupErrors, fmt.Errorf("expire task %s: %w", task.ID, errors.Join(err, retryErr)))
			continue
		}
		if updated.Status == "expired" || updated.Status == "cancelled" {
			completed++
		}
	}
	return completed, errors.Join(cleanupErrors...)
}

func (s *DirectUploadService) deleteObject(ctx context.Context, task domain.DirectUploadTask) error {
	if s.provider == nil {
		return directError(503, "object_cleanup_failed", "无法清理远端上传对象，请稍后重试", true)
	}
	if err := deleteDirectArtifacts(ctx, s.provider, task); err != nil {
		return directError(503, "object_cleanup_failed", "无法清理远端上传对象，请稍后重试", true)
	}
	return nil
}

func deleteDirectArtifacts(ctx context.Context, provider DirectStorageProvider, task domain.DirectUploadTask) error {
	keys := append([]string{task.ObjectKey}, slices.Sorted(maps.Keys(task.CleanupArtifacts))...)
	for _, key := range keys {
		err := provider.Delete(ctx, directObject(task, key))
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			return err
		}
	}
	return nil
}

func (s *DirectUploadService) mapTask(task domain.DirectUploadTask) (DirectUploadResponse, error) {
	var instruction *DirectUploadInstruction
	if task.UploadURL != "" && task.ExpiresAt.After(s.now()) && (task.Status == "signed" || task.Status == "uploading") {
		instruction = &DirectUploadInstruction{task.UploadURL, "PUT", map[string]string{"Content-Type": task.MimeType}, task.ExpiresAt}
	}
	return mapDirectUpload(task, instruction)
}

func mapDirectUpload(task domain.DirectUploadTask, instruction *DirectUploadInstruction) (DirectUploadResponse, error) {
	if task.ID == "" {
		return DirectUploadResponse{}, directError(500, "invalid_task", "上传任务无效", false)
	}
	if task.ImageID > 0 {
		task.Status, task.ErrorCode, task.Retryable = "completed", "", false
	}
	return DirectUploadResponse{
		ID: task.ID, ClientID: task.ClientID, BucketID: task.BucketID, ImageID: task.ImageID, URL: task.URL, Thumbnail: task.Thumbnail,
		Filename: task.Filename, Status: task.Status, Transport: "direct", ErrorCode: task.ErrorCode,
		Retryable: task.Retryable, Attempts: task.Attempts, CreatedAt: task.CreatedAt, UpdatedAt: task.UpdatedAt, Upload: instruction,
	}, nil
}

func mapDirectTaskError(err error) error {
	if domain.IsKind(err, domain.KindNotFound) || domain.IsKind(err, domain.KindUnauthorized) {
		return directError(404, "task_not_found", "上传任务不存在", false)
	}
	return mapDirectRepositoryError(err)
}

func mapDirectRepositoryError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, repository.ErrImageQuota) {
		return directError(403, "quota_exceeded", "账号存储配额已用完", false)
	}
	if errors.Is(err, repository.ErrBucketCapacity) {
		return directError(403, "capacity_exceeded", "存储桶容量不足", false)
	}
	if errors.Is(err, repository.ErrDirectUploadSize) {
		return directError(413, "invalid_size", "上传大小超过站点限制", false)
	}
	if errors.Is(err, repository.ErrDirectUploadType) {
		return directError(415, "invalid_type", "不支持该文件类型", false)
	}
	if domain.IsKind(err, domain.KindNotFound) {
		return directError(404, "bucket_not_found", "存储桶不存在", false)
	}
	if domain.IsKind(err, domain.KindForbidden) {
		return directError(403, "bucket_unavailable", err.Error(), false)
	}
	if domain.IsKind(err, domain.KindConflict) {
		return directError(409, "task_conflict", err.Error(), true)
	}
	if domain.IsKind(err, domain.KindUnauthorized) {
		return directError(401, "user_not_found", "用户不存在", false)
	}
	return directError(503, "database_unavailable", "上传任务暂时不可用，请重试", true)
}

func validateSignedURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Fragment != "" {
		return errors.New("invalid signed URL")
	}
	return nil
}

func defaultMIME(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "application/octet-stream"
	}
	return value
}
