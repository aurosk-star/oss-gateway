package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"oneimg/internal/adapter/media"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/repository"
	"oneimg/internal/service"
)

type LocalImageController struct {
	images     *service.LocalImages
	fetchImage media.ImageFetcher
	appURL     *url.URL
	appOrigins []string
	uploads    chan struct{}
	urlUploads chan struct{}
	reads      chan struct{}
}

func NewLocalImageController(images *service.LocalImages, appURL string, fetch media.ImageFetcher) *LocalImageController {
	var origin *url.URL
	if config.SameAppOrigin(appURL, appURL) {
		origin, _ = url.Parse(strings.TrimSpace(appURL))
	}
	return &LocalImageController{
		images:     images,
		fetchImage: fetch,
		appURL:     origin,
		appOrigins: []string{appURL},
		uploads:    make(chan struct{}, 4),
		urlUploads: make(chan struct{}, 6),
		reads:      make(chan struct{}, 8),
	}
}

func (ctrl *LocalImageController) WithAppOrigins(origins ...string) *LocalImageController {
	if len(origins) > 0 {
		ctrl.appOrigins = append([]string(nil), origins...)
	}
	return ctrl
}

func (ctrl *LocalImageController) Register(router *gin.Engine, api *gin.RouterGroup, require func(string) gin.HandlerFunc) {
	api.GET("/uploadConfig", require("image:read"), ctrl.config)
	api.GET("/buckets/list", require("image:read"), ctrl.buckets)
	api.POST("/upload", require("upload:write"), ctrl.multipart)
	api.POST("/upload/images", require("upload:write"), ctrl.multipart)
	api.POST("/images/url", require("upload:write"), ctrl.fromURL)
	api.DELETE("/images/:id", require("image:delete"), ctrl.delete)
	api.POST("/images/batch-delete", require("image:delete"), ctrl.batchDelete)
	api.PUT("/images/access-source", require(""), ctrl.setAccessSource)
	api.PUT("/images/:id/access-source", require(""), ctrl.setAccessSource)
	// Handle every method, including methods outside Gin's Any method list,
	// consistently. The public namespace never falls back to the Web app.
	router.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/uploads/") || c.Request.URL.Path == "/uploads" {
			ctrl.serve(c)
			return
		}
		c.Status(http.StatusNotFound)
		_, _ = c.Writer.WriteString("404 page not found")
	})
}

func (ctrl *LocalImageController) config(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	policy, err := ctrl.images.UploadPolicy(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	cfg := policy.Settings
	result := gin.H{
		"tags": policy.Tags, "multi_storage_sync": cfg.MultiStorageSync,
		"max_upload_files": cfg.MaxUploadFiles, "max_file_size": media.UploadByteLimit(cfg.MaxFileSize),
		"max_image_pixels": media.MaxImagePixels, "max_image_dimension": media.MaxImageDimension,
		"allowed_types":  media.AllowedMIMEs(cfg.AllowedTypes),
		"tag_max_length": cfg.TagMaxLength, "random_image_limit": cfg.RandomImageLimit,
		"buckets": policy.Buckets, "sync_buckets": policy.SyncBuckets, "default_bucket": policy.Default, "direct_buckets": policy.DirectBuckets,
	}
	if cfg.MultiStorageSync {
		result["buckets"] = append(policy.Buckets, policy.SyncBuckets...)
		for _, bucket := range policy.Buckets {
			if bucket.ID == policy.Default {
				result["local_bucket"] = bucket
				break
			}
		}
	}
	c.Header("Cache-Control", "private, no-store")
	respond(c, http.StatusOK, "ok", result)
}

func (ctrl *LocalImageController) buckets(c *gin.Context) {
	buckets, err := ctrl.images.Buckets(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	data := make([]gin.H, 0, len(buckets))
	for _, bucket := range buckets {
		data = append(data, gin.H{"id": bucket.ID, "name": bucket.Name, "type": bucket.Type, "enabled": !bucket.Disabled, "disabled": bucket.Disabled})
	}
	respond(c, http.StatusOK, "ok", data)
}

type localUploadResult struct {
	Success       bool   `json:"success"`
	SyncTargets   int    `json:"-"`
	Message       string `json:"message,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
	ID            int    `json:"id,omitempty"`
	FolderID      int    `json:"folder_id"`
	URL           string `json:"url,omitempty"`
	AbsoluteURL   string `json:"absolute_url,omitempty"`
	ThumbnailURL  string `json:"thumbnail_url,omitempty"`
	Storage       string `json:"storage,omitempty"`
	Filename      string `json:"filename,omitempty"`
	FileSize      int64  `json:"file_size,omitempty"`
	ThumbnailSize int64  `json:"thumbnail_size,omitempty"`
	MIME          string `json:"mime_type,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	CreatedAt     string `json:"created_at,omitempty"`
}

func (ctrl *LocalImageController) localUploadSuccess(image domain.LocalImage) localUploadResult {
	var absoluteURL string
	if ctrl.appURL != nil && image.URL != "" {
		link := url.URL{Scheme: ctrl.appURL.Scheme, Host: ctrl.appURL.Host, Path: image.URL}
		absoluteURL = link.String()
	}
	return localUploadResult{
		Success: true, Message: "上传成功", ID: image.ID, FolderID: image.FolderID, URL: image.URL, AbsoluteURL: absoluteURL, ThumbnailURL: image.ThumbnailURL,
		Storage: image.StorageType, SyncTargets: image.SyncTargets, Filename: image.Filename, FileSize: image.Size, ThumbnailSize: image.ThumbnailSize,
		MIME: image.MIME, Width: image.Width, Height: image.Height, CreatedAt: image.CreatedAt.Format("2006-01-02 15:04:05"),
	}
}

func localUploadFailure(filename string, err error) localUploadResult {
	failure := localUploadResult{Filename: filename, ErrorCode: "record_failed", Message: "保存文件记录失败，请重试"}
	switch {
	case errors.Is(err, media.ErrFileTooLarge):
		failure.ErrorCode, failure.Message = "file_too_large", "文件体积超过上传限制"
	case errors.Is(err, media.ErrImageDimensions):
		failure.ErrorCode, failure.Message = "pixel_limit", "图片尺寸或像素超过限制"
	case errors.Is(err, media.ErrUnsupportedImage):
		failure.ErrorCode, failure.Message = "unsupported_format", "文件格式不在允许上传的图片类型内"
	case errors.Is(err, media.ErrInvalidImage):
		failure.ErrorCode, failure.Message = "invalid_image", "图片数据不完整或无效"
	case errors.Is(err, repository.ErrImageQuota):
		failure.ErrorCode, failure.Message = "quota_exceeded", err.Error()
	case domain.IsKind(err, domain.KindForbidden), domain.IsKind(err, domain.KindNotFound):
		failure.Message = err.Error()
	}
	return failure
}

func (ctrl *LocalImageController) multipart(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	select {
	case ctrl.uploads <- struct{}{}:
		defer func() { <-ctrl.uploads }()
	default:
		c.Header("Retry-After", "2")
		respond(c, http.StatusTooManyRequests, "上传请求较多，请稍后重试", nil)
		return
	}
	ctx := c.Request.Context()
	policy, err := ctrl.images.UploadPolicy(ctx, actor)
	if err != nil {
		respondError(c, err)
		return
	}
	maxFiles := min(max(policy.Settings.MaxUploadFiles, 1), 50)
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, int64(media.MaxUploadBytes)*int64(maxFiles)+(1<<20))
	if err := c.Request.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			respond(c, http.StatusRequestEntityTooLarge, "上传请求体积超过限制", nil)
		} else {
			respond(c, http.StatusBadRequest, "请求必须是 multipart/form-data", nil)
		}
		return
	}
	form := c.Request.MultipartForm
	defer form.RemoveAll()
	var files []*multipart.FileHeader
	for _, field := range []string{"images[]", "images", "file[]", "files[]", "file"} {
		if len(form.File[field]) > 0 {
			files = form.File[field]
			break
		}
	}
	if len(files) == 0 || len(files) > maxFiles {
		respond(c, http.StatusBadRequest, fmt.Sprintf("请选择 1 至 %d 个文件上传", maxFiles), nil)
		return
	}
	folderID, valid := optionalUploadID(c.PostForm("folder_id"), true)
	if !valid {
		respond(c, http.StatusBadRequest, "文件夹ID无效", nil)
		return
	}
	bucketID, valid := optionalUploadID(c.PostForm("bucket_id"), false)
	if !valid {
		respond(c, http.StatusBadRequest, "存储ID无效", nil)
		return
	}
	tags, err := uploadTags(c.PostForm("tags"), policy)
	if err != nil {
		respond(c, http.StatusBadRequest, err.Error(), nil)
		return
	}
	bucketID, err = ctrl.images.ValidateUpload(ctx, policy, actor, bucketID, folderID)
	if err != nil {
		respondError(c, err)
		return
	}
	results := make([]localUploadResult, 0, len(files))
	count, syncTargets := 0, 0
	for _, file := range files {
		result := ctrl.uploadFile(c, actor, policy, bucketID, folderID, tags, file)
		if result.Success {
			count++
			syncTargets = max(syncTargets, result.SyncTargets)
		}
		results = append(results, result)
	}
	status, message := http.StatusOK, "上传成功"
	if count == 0 {
		status, message = http.StatusBadRequest, "所有文件上传失败"
	} else if count < len(results) {
		message = "部分文件上传成功，请查看逐项结果"
	}
	respond(c, status, message, gin.H{"files": results, "count": count, "failed_count": len(results) - count, "sync_targets": syncTargets})
}

func (ctrl *LocalImageController) uploadFile(c *gin.Context, actor domain.Principal, policy service.LocalUploadPolicy, bucketID, folderID int, tags []int, file *multipart.FileHeader) localUploadResult {
	if file.Size > media.UploadByteLimit(policy.Settings.MaxFileSize) {
		return localUploadFailure(file.Filename, media.ErrFileTooLarge)
	}
	body, err := file.Open()
	if err != nil {
		return localUploadFailure(file.Filename, err)
	}
	defer body.Close()
	image, err := ctrl.images.Upload(c.Request.Context(), actor, policy, bucketID, folderID, tags, file.Filename, file.Header.Get("Content-Type"), body)
	if err != nil {
		return localUploadFailure(file.Filename, err)
	}
	return ctrl.localUploadSuccess(image)
}

func optionalUploadID(raw string, allowZero bool) (int, bool) {
	if raw == "" {
		return 0, true
	}
	id, err := strconv.Atoi(raw)
	return id, err == nil && (id > 0 || id == 0 && allowZero)
}

func optionalJSONUploadID(raw json.RawMessage, allowZero bool) (int, bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return 0, true
	}
	value := string(raw)
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &value); err != nil {
			return 0, false
		}
	}
	return optionalUploadID(value, allowZero)
}

func uploadTags(raw string, policy service.LocalUploadPolicy) ([]int, error) {
	if raw == "" {
		return nil, nil
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil || len(names) > 100 {
		return nil, errors.New("标签参数格式错误")
	}
	ids := make([]int, 0, len(names))
	for _, name := range names {
		if !utf8.ValidString(name) || utf8.RuneCountInString(name) > policy.Settings.TagMaxLength {
			return nil, errors.New("标签长度超过限制")
		}
		for _, tag := range policy.Tags {
			if tag.Name == name && !slices.Contains(ids, tag.ID) {
				ids = append(ids, tag.ID)
				break
			}
		}
	}
	return ids, nil
}

func (ctrl *LocalImageController) fromURL(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	var req struct {
		URL      string          `json:"url" binding:"required"`
		TagID    json.RawMessage `json:"tag_id"`
		FolderID int             `json:"folder_id"`
		BucketID json.RawMessage `json:"bucket_id"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.FolderID < 0 {
		respond(c, http.StatusBadRequest, "URL 上传参数无效", nil)
		return
	}
	bucketID, valid := optionalJSONUploadID(req.BucketID, false)
	if !valid {
		respond(c, http.StatusBadRequest, "存储ID无效", nil)
		return
	}
	tagID, valid := optionalJSONUploadID(req.TagID, true)
	if !valid {
		respond(c, http.StatusBadRequest, "标签ID无效", nil)
		return
	}
	ctx := c.Request.Context()
	policy, err := ctrl.images.UploadPolicy(ctx, actor)
	if err != nil {
		respondError(c, err)
		return
	}
	var tags []int
	if tagID > 0 {
		for _, tag := range policy.Tags {
			if tagID == tag.ID {
				tags = []int{tag.ID}
				break
			}
		}
		if len(tags) == 0 {
			respond(c, http.StatusBadRequest, "标签不存在", nil)
			return
		}
	}
	bucketID, err = ctrl.images.ValidateUpload(ctx, policy, actor, bucketID, req.FolderID)
	if err != nil {
		respondError(c, err)
		return
	}
	select {
	case ctrl.urlUploads <- struct{}{}:
		defer func() { <-ctrl.urlUploads }()
	default:
		c.Header("Retry-After", "2")
		respond(c, http.StatusTooManyRequests, "URL 上传任务较多，请稍后重试", nil)
		return
	}
	data, name, err := ctrl.fetchImage(ctx, req.URL, policy.Settings.MaxFileSize)
	if errors.Is(err, media.ErrFetchBusy) {
		c.Header("Retry-After", "2")
		respond(c, http.StatusTooManyRequests, "URL 下载任务较多，请稍后重试", nil)
		return
	}
	if err != nil {
		respond(c, http.StatusBadRequest, "图片下载失败、URL 无效或超过体积限制", nil)
		return
	}
	image, err := ctrl.images.Upload(ctx, actor, policy, bucketID, req.FolderID, tags, name, "", bytes.NewReader(data))
	if err != nil {
		if errors.Is(err, media.ErrFileTooLarge) || errors.Is(err, media.ErrInvalidImage) || errors.Is(err, media.ErrUnsupportedImage) || errors.Is(err, media.ErrImageDimensions) {
			respond(c, http.StatusBadRequest, localUploadFailure(name, err).Message, nil)
		} else {
			respondError(c, err)
		}
		return
	}
	respond(c, http.StatusOK, "URL 图片上传成功", gin.H{"file": ctrl.localUploadSuccess(image), "sync_targets": image.SyncTargets})
}
