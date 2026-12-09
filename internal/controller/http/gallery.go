package http

import (
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
	"oneimg/internal/service"
)

type GalleryController struct {
	gallery *service.GalleryService
}

func NewGalleryController(gallery *service.GalleryService) *GalleryController {
	return &GalleryController{gallery: gallery}
}

func (g *GalleryController) Register(api *gin.RouterGroup, requireScope func(string) gin.HandlerFunc) {
	routes := api.Group("", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
	})
	read := requireScope("image:read")
	session := requireScope("")
	routes.GET("/images", read, g.listImages(false))
	routes.GET("/admin/images", session, g.listImages(true))
	routes.GET("/images/:id", read, g.imageDetail)
	routes.GET("/folders", session, g.listFolders)
	routes.POST("/folders", session, g.writeFolder(false))
	routes.PUT("/folders/:id", session, g.writeFolder(true))
	routes.DELETE("/folders/:id", session, g.deleteFolder)
	routes.PUT("/images/folder", session, g.moveImages)
	routes.GET("/tags", read, g.listTags)
	routes.POST("/tags", session, g.writeTag(false))
	routes.PUT("/tags/:id", session, g.writeTag(true))
	routes.DELETE("/tags/:id", session, g.deleteTag)
	routes.POST("/images/tag", session, g.updateImageTags(true, true))
	routes.DELETE("/images/tag", session, g.updateImageTags(false, true))
	routes.POST("/images/tags", session, g.updateImageTags(true, false))
	routes.DELETE("/images/tags", session, g.updateImageTags(false, false))
}

func (g *GalleryController) listImages(managed bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		command := service.GalleryListCommand{
			Page: queryInt(c, "page"), Limit: queryInt(c, "limit"),
			Scope: c.Query("scope"), Role: c.Query("role"), Deletion: c.Query("deletion"),
			Search: c.Query("search"), Tags: c.Query("tags"), Bucket: c.Query("bucket"),
			SortBy: c.Query("sort_by"), SortOrder: c.Query("sort_order"), Managed: managed,
		}
		if values, present := c.GetQueryArray("folder_id"); present {
			if len(values) != 1 {
				respondGalleryError(c, invalidGalleryFolderID())
				return
			}
			id, err := parseGalleryID(values[0], true)
			if err != nil {
				respondGalleryError(c, invalidGalleryFolderID())
				return
			}
			command.FolderID = &id
		}
		page, err := g.gallery.List(c.Request.Context(), actor, command)
		if err != nil {
			respondGalleryError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", page)
	}
}

func (g *GalleryController) imageDetail(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := parseGalleryID(c.Param("id"), false)
	if err != nil {
		respond(c, http.StatusBadRequest, "无效的图片ID", nil)
		return
	}
	image, err := g.gallery.Detail(c.Request.Context(), actor, id)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "获取图片详情成功", image)
}

func parseGalleryID(raw string, allowZero bool) (int, error) {
	for _, ch := range raw {
		if ch < '0' || ch > '9' {
			return 0, domain.Wrap(domain.KindValidation, "ID无效", nil)
		}
	}
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || (!allowZero && id == 0) {
		return 0, domain.Wrap(domain.KindValidation, "ID无效", err)
	}
	return int(id), nil
}

func invalidGalleryFolderID() error {
	return repository.FolderError(domain.KindValidation, "invalid_folder_id", "文件夹ID无效", nil)
}

func respondGalleryError(c *gin.Context, err error) {
	var folderError *repository.GalleryFolderError
	if !errors.As(err, &folderError) {
		respondError(c, err)
		return
	}
	status := http.StatusInternalServerError
	switch {
	case domain.IsKind(err, domain.KindValidation):
		status = http.StatusBadRequest
	case domain.IsKind(err, domain.KindForbidden):
		status = http.StatusForbidden
	case domain.IsKind(err, domain.KindNotFound):
		status = http.StatusNotFound
	case domain.IsKind(err, domain.KindConflict):
		status = http.StatusConflict
	}
	c.JSON(status, gin.H{"code": status, "msg": err.Error(), "message": err.Error(), "error_code": folderError.Code})
}

func bindGalleryJSON(c *gin.Context, request any, allowEmpty bool) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32<<10)
	err := c.ShouldBindJSON(request)
	if err == nil || (allowEmpty && errors.Is(err, io.EOF)) {
		return true
	}
	respond(c, http.StatusBadRequest, "请求参数格式不正确", nil)
	return false
}
