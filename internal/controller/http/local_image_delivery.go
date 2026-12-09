package http

import (
	"bytes"
	"mime"
	"net/http"
	"path"
	"slices"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
)

func (ctrl *LocalImageController) serve(c *gin.Context) {
	ctx := c.Request.Context()
	file, err := ctrl.images.FindPublic(ctx, c.Request.URL.Path)
	if err != nil {
		respondError(c, err)
		return
	}
	if file.Deleting {
		c.Header("Cache-Control", "no-store")
		respond(c, http.StatusGone, "图片正在删除", nil)
		return
	}
	if c.Request.Method != http.MethodGet && c.Request.Method != http.MethodHead {
		c.Header("Allow", "GET, HEAD")
		c.Status(http.StatusMethodNotAllowed)
		return
	}
	policy, err := ctrl.images.PublicDeliveryPolicy(ctx, c.GetHeader("Referer"), ctrl.appOrigins...)
	if err != nil {
		respondError(c, err)
		return
	}
	if policy.RefererRestricted {
		c.Writer.Header().Add("Vary", "Referer")
	}
	if !policy.RefererAllowed {
		c.Header("Cache-Control", "no-store")
		respond(c, http.StatusForbidden, "不允许从该来源访问图片", nil)
		return
	}
	watermark, err := imageWatermarkConfig(policy.Watermark, c.Request.URL.Query())
	if err != nil {
		c.Header("Cache-Control", "private, no-store")
		respondError(c, err)
		return
	}
	if policy.Watermark.Enabled {
		c.Header("Cache-Control", "private, no-store")
		select {
		case watermarkSlots <- struct{}{}:
			defer func() { <-watermarkSlots }()
		default:
			c.Header("Retry-After", "2")
			respond(c, http.StatusServiceUnavailable, "图片水印处理繁忙，请重试", nil)
			return
		}
	}
	select {
	case ctrl.reads <- struct{}{}:
		defer func() { <-ctrl.reads }()
	default:
		c.Header("Retry-After", "2")
		respond(c, http.StatusServiceUnavailable, "图片读取繁忙，请重试", nil)
		return
	}
	redirectMethod := ""
	if policy.CanRedirect && c.Request.URL.RawQuery == "" {
		redirectMethod = c.Request.Method
	}
	data, location, err := ctrl.images.ReadPublicWithCDN(ctx, file, c.Request.URL.Path, redirectMethod, c.Request.Host)
	if err != nil {
		respondError(c, err)
		return
	}
	if location != "" {
		c.Header("Cache-Control", "no-store")
		c.Header("Referrer-Policy", "no-referrer")
		c.Header("Location", location)
		c.Status(http.StatusFound)
		return
	}
	var mediaType string
	switch actual := http.DetectContentType(data); actual {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		mediaType = actual
	default:
		respond(c, http.StatusNotFound, "图片文件不可用", nil)
		return
	}
	modifiedAt := file.CreatedAt
	if policy.Watermark.Enabled {
		data, err = renderImageWatermark(data, watermark)
		if err != nil {
			respond(c, http.StatusServiceUnavailable, "无法生成图片水印，请重试", nil)
			return
		}
		mediaType = http.DetectContentType(data)
		// Stored object timestamps do not track changes to the watermark settings.
		modifiedAt = time.Time{}
	}
	c.Header("Content-Type", mediaType)
	c.Header("X-Content-Type-Options", "nosniff")
	if c.Writer.Header().Get("Access-Control-Allow-Origin") == "" {
		c.Header("Access-Control-Allow-Origin", "*")
	}
	if policy.RefererRestricted || policy.Watermark.Enabled || c.FullPath() == "/api/images/random" {
		c.Header("Cache-Control", "private, no-store")
	} else {
		c.Header("Cache-Control", "public, no-cache")
	}
	if c.Query("download") == "1" || c.Query("download") == "true" {
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(c.Request.URL.Path)}))
		c.Header("Cache-Control", "private, no-store")
	}
	http.ServeContent(c.Writer, c.Request, path.Base(c.Request.URL.Path), modifiedAt, bytes.NewReader(data))
	c.Writer.WriteHeaderNow()
}

func (ctrl *LocalImageController) setAccessSource(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var request struct {
		ImageIDs []int `json:"image_ids"`
		BucketID int   `json:"bucket_id"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "图片或存储源参数无效", nil)
		return
	}
	if value := c.Param("id"); value != "" {
		id, valid := optionalUploadID(value, false)
		if !valid || id == 0 {
			respond(c, http.StatusBadRequest, "图片ID无效", nil)
			return
		}
		request.ImageIDs = []int{id}
	}
	ids, bucket, err := ctrl.images.SetAccessSource(c.Request.Context(), actor, request.ImageIDs, request.BucketID)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "图片访问源已更新", gin.H{
		"image_ids": ids,
		"source":    gin.H{"bucket_id": bucket.ID, "bucket_name": bucket.Name, "bucket_type": bucket.Type, "enabled": !bucket.Disabled},
	})
}

func (ctrl *LocalImageController) delete(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, valid := optionalUploadID(c.Param("id"), false)
	if !valid || id == 0 {
		respond(c, http.StatusBadRequest, "图片ID无效", nil)
		return
	}
	if err := ctrl.images.Delete(c.Request.Context(), actor, id); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "删除成功", nil)
}

func (ctrl *LocalImageController) batchDelete(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	var req struct {
		IDs []int `json:"ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		respond(c, http.StatusBadRequest, "请求参数格式不正确，需要提供图片 ids", nil)
		return
	}
	slices.Sort(req.IDs)
	ids := slices.DeleteFunc(slices.Compact(req.IDs), func(id int) bool { return id <= 0 })
	if len(ids) == 0 || len(ids) > 200 {
		respond(c, http.StatusBadRequest, "请选择 1 至 200 张图片", nil)
		return
	}
	deleted := make([]int, 0, len(ids))
	failed := make([]gin.H, 0)
	for _, id := range ids {
		err := ctrl.images.Delete(c.Request.Context(), actor, id)
		if err == nil || domain.IsKind(err, domain.KindNotFound) {
			deleted = append(deleted, id)
			continue
		}
		message := "删除失败，请重试"
		if domain.IsKind(err, domain.KindForbidden) {
			message = err.Error()
		}
		failed = append(failed, gin.H{"id": id, "message": message})
	}
	respond(c, http.StatusOK, "批量删除已处理", gin.H{
		"requested": len(ids), "deleted": deleted, "failed": failed,
		"deleted_count": len(deleted), "failed_count": len(failed),
	})
}
