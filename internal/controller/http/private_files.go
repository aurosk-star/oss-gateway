package http

import (
	"errors"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type PrivateFileController struct {
	files   *service.PrivateFiles
	uploads chan struct{}
	reads   chan struct{}
}

func NewPrivateFileController(files *service.PrivateFiles) *PrivateFileController {
	return &PrivateFileController{files: files, uploads: make(chan struct{}, 2), reads: make(chan struct{}, 2)}
}

func (ctrl *PrivateFileController) Register(api *gin.RouterGroup, auth gin.HandlerFunc) {
	routes := api.Group("/files", privateFileResponse, auth)
	routes.GET("/config", ctrl.config)
	routes.GET("", ctrl.list)
	routes.POST("", ctrl.upload)
	routes.GET("/:id/download", ctrl.download)
	routes.HEAD("/:id/download", ctrl.download)
	routes.DELETE("/:id", ctrl.delete)
	routes.GET("/:id/shares", ctrl.listShares)
	routes.POST("/:id/shares", ctrl.createShare)
	routes.DELETE("/:id/shares/:share_id", ctrl.revoke)
	api.GET("/file-shares", privateFileResponse, ctrl.downloadShared)
	api.HEAD("/file-shares", privateFileResponse, ctrl.downloadShared)
}

func privateFileResponse(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Next()
}

func (ctrl *PrivateFileController) config(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	policy, err := ctrl.files.UploadPolicy(c.Request.Context(), actor)
	if c.GetBool(demoReadOnlyContext) {
		policy.CanUpload = false
	}
	respondPrivateFile(c, policy, err)
}

func (ctrl *PrivateFileController) list(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	page, pageErr := strconv.Atoi(c.DefaultQuery("page", "1"))
	size, sizeErr := strconv.Atoi(c.DefaultQuery("page_size", "30"))
	if pageErr != nil || sizeErr != nil || page < 1 || page > 1_000_000 || size < 1 || size > 100 {
		respond(c, http.StatusBadRequest, "分页参数无效", nil)
		return
	}
	data, err := ctrl.files.List(c.Request.Context(), actor, page, size)
	respondPrivateFile(c, data, err)
}

func (ctrl *PrivateFileController) upload(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	if !holdPrivateFileSlot(c, ctrl.uploads) {
		return
	}
	defer func() { <-ctrl.uploads }()
	connection := http.NewResponseController(c.Writer)
	now := time.Now()
	_ = connection.SetReadDeadline(now.Add(2 * time.Minute))
	_ = connection.SetWriteDeadline(now.Add(4 * time.Minute))
	policy, err := ctrl.files.UploadPolicy(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	if !policy.CanUpload {
		respond(c, http.StatusForbidden, "没有上传文件权限", nil)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, policy.MaxFileSize+(1<<20))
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
	files := form.File["file"]
	if len(files) != 1 || len(form.File) != 1 {
		respond(c, http.StatusBadRequest, "每次请选择一个文件上传", nil)
		return
	}
	bucket, valid := optionalUploadID(c.Request.PostFormValue("bucket_id"), false)
	if !valid {
		respond(c, http.StatusBadRequest, "存储源 ID 无效", nil)
		return
	}
	input := files[0]
	if input.Size > policy.MaxFileSize {
		respond(c, http.StatusRequestEntityTooLarge, "文件体积超过上传限制", nil)
		return
	}
	body, err := input.Open()
	if err != nil {
		respond(c, http.StatusBadRequest, "无法读取上传文件", nil)
		return
	}
	defer body.Close()
	file, err := ctrl.files.Upload(c.Request.Context(), actor, policy, bucket, input.Filename, input.Size, body)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusCreated, "上传成功", file)
}

func (ctrl *PrivateFileController) download(c *gin.Context) {
	actor, id, ok := privateFileActor(c)
	if !ok || !holdPrivateFileSlot(c, ctrl.reads) {
		return
	}
	defer func() { <-ctrl.reads }()
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	file, data, err := ctrl.files.OpenDownload(c.Request.Context(), actor, id)
	servePrivateFile(c, file, data, err)
}

func (ctrl *PrivateFileController) downloadShared(c *gin.Context) {
	if !holdPrivateFileSlot(c, ctrl.reads) {
		return
	}
	defer func() { <-ctrl.reads }()
	_ = http.NewResponseController(c.Writer).SetWriteDeadline(time.Now().Add(4 * time.Minute))
	file, data, err := ctrl.files.OpenSharedDownload(c.Request.Context(), c.Query("token"))
	servePrivateFile(c, file, data, err)
}

func servePrivateFile(c *gin.Context, file domain.PrivateFile, data *service.PrivateFileContent, err error) {
	if err != nil {
		respondError(c, err)
		return
	}
	defer data.Close()
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": file.Filename}))
	http.ServeContent(c.Writer, c.Request, file.Filename, time.Time{}, data)
}

func (ctrl *PrivateFileController) delete(c *gin.Context) {
	actor, id, ok := privateFileActor(c)
	if ok {
		respondPrivateFile(c, nil, ctrl.files.Delete(c.Request.Context(), actor, id))
	}
}

func (ctrl *PrivateFileController) listShares(c *gin.Context) {
	actor, id, ok := privateFileActor(c)
	if ok {
		shares, err := ctrl.files.ListShares(c.Request.Context(), actor, id)
		respondPrivateFile(c, shares, err)
	}
}

func (ctrl *PrivateFileController) createShare(c *gin.Context) {
	actor, id, ok := privateFileActor(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input struct {
		ExpiresIn int `json:"expires_in"`
	}
	if err := c.ShouldBindJSON(&input); err != nil {
		respond(c, http.StatusBadRequest, "分享参数无效", nil)
		return
	}
	share, err := ctrl.files.CreateShare(c.Request.Context(), actor, id, input.ExpiresIn)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusCreated, "分享链接已创建", share)
}

func (ctrl *PrivateFileController) revoke(c *gin.Context) {
	actor, id, ok := privateFileActor(c)
	if !ok {
		return
	}
	shareID, err := strconv.Atoi(c.Param("share_id"))
	if err != nil || shareID < 1 {
		respond(c, http.StatusBadRequest, "分享 ID 无效", nil)
		return
	}
	respondPrivateFile(c, nil, ctrl.files.RevokeShare(c.Request.Context(), actor, id, shareID))
}

func privateFileActor(c *gin.Context) (domain.Principal, int, bool) {
	actor, ok := principalFromContext(c)
	if !ok {
		return domain.Principal{}, 0, false
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id < 1 {
		respond(c, http.StatusBadRequest, "文件 ID 无效", nil)
		return domain.Principal{}, 0, false
	}
	return actor, id, true
}

func respondPrivateFile(c *gin.Context, data any, err error) {
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", data)
}

func holdPrivateFileSlot(c *gin.Context, slots chan struct{}) bool {
	select {
	case slots <- struct{}{}:
		return true
	default:
		c.Header("Retry-After", "2")
		respond(c, http.StatusTooManyRequests, "文件操作较多，请稍后重试", nil)
		return false
	}
}
