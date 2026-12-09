package http

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type DirectUploadController struct {
	service *service.DirectUploadService
}

func NewDirectUploadController(uploadService *service.DirectUploadService) *DirectUploadController {
	return &DirectUploadController{service: uploadService}
}

func (controller *DirectUploadController) Register(routes *gin.RouterGroup, requireUploadScope gin.HandlerFunc) {
	direct := routes.Group("/uploads/direct", requireUploadScope)
	direct.POST("", controller.Create)
	direct.GET("", controller.List)
	direct.GET("/:id", controller.Get)
	direct.POST("/:id/sign", controller.Sign)
	direct.POST("/:id/complete", controller.Complete)
	direct.POST("/:id/fallback", controller.Fallback)
	direct.POST("/:id/retry", controller.Retry)
	direct.DELETE("/:id", controller.Cancel)
}

func (controller *DirectUploadController) Create(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	var request service.CreateDirectUploadRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Create(c.Request.Context(), actor, request)
	})
}

func (controller *DirectUploadController) List(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.List(c.Request.Context(), actor)
	})
}

func (controller *DirectUploadController) Get(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Get(c.Request.Context(), actor, c.Param("id"))
	})
}

func (controller *DirectUploadController) Sign(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Sign(c.Request.Context(), actor, c.Param("id"))
	})
}

func (controller *DirectUploadController) Complete(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Complete(c.Request.Context(), actor, c.Param("id"))
	})
}

func (controller *DirectUploadController) Fallback(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, service.DirectUploadMaxBytes+(64<<10))
	file, err := c.FormFile("file")
	if c.Request.MultipartForm != nil {
		defer c.Request.MultipartForm.RemoveAll()
	}
	if err != nil {
		respond(c, http.StatusBadRequest, "缺少上传文件", nil)
		return
	}
	reader, err := file.Open()
	if err != nil {
		respond(c, http.StatusBadRequest, "无法读取上传文件", nil)
		return
	}
	defer reader.Close()
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Fallback(c.Request.Context(), actor, c.Param("id"), reader)
	})
}

func (controller *DirectUploadController) Retry(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Retry(c.Request.Context(), actor, c.Param("id"))
	})
}

func (controller *DirectUploadController) Cancel(c *gin.Context) {
	controller.run(c, func(actor domain.Principal) (any, error) {
		return controller.service.Cancel(c.Request.Context(), actor, c.Param("id"))
	})
}

func (controller *DirectUploadController) run(c *gin.Context, action func(domain.Principal) (any, error)) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	result, err := action(actor)
	if err != nil {
		var uploadError *service.DirectUploadError
		if errors.As(err, &uploadError) {
			respond(c, uploadError.Status, uploadError.Message, gin.H{"code": uploadError.Code, "retryable": uploadError.Retryable})
			return
		}
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", result)
}
