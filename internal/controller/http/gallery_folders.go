package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func (g *GalleryController) listFolders(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	folders, err := g.gallery.Folders(c.Request.Context(), actor)
	if err != nil {
		respondGalleryError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", folders)
}

func (g *GalleryController) writeFolder(update bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		var id int
		if update {
			var err error
			id, err = parseGalleryID(c.Param("id"), false)
			if err != nil {
				respondGalleryError(c, invalidGalleryFolderID())
				return
			}
		}
		var request struct {
			Name        string  `json:"name"`
			Description *string `json:"description"`
		}
		if !bindGalleryJSON(c, &request, false) {
			return
		}
		folder, err := g.gallery.WriteFolder(c.Request.Context(), actor, id, request.Name, request.Description)
		if err != nil {
			respondGalleryError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", folder)
	}
}

func (g *GalleryController) deleteFolder(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := parseGalleryID(c.Param("id"), false)
	if err != nil {
		respondGalleryError(c, invalidGalleryFolderID())
		return
	}
	var request struct {
		DeleteImages bool   `json:"delete_images"`
		ConfirmName  string `json:"confirm_name"`
	}
	if !bindGalleryJSON(c, &request, true) {
		return
	}
	if !request.DeleteImages {
		if err := g.gallery.RemoveFolder(c.Request.Context(), actor, id); err != nil {
			respondGalleryError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", gin.H{})
		return
	}
	result, err := g.gallery.DeleteFolderWithImages(c.Request.Context(), actor, id, request.ConfirmName)
	if err != nil {
		respondGalleryError(c, err)
		return
	}
	if result.Deleted {
		respond(c, http.StatusOK, "ok", result)
		return
	}
	status, code, message := http.StatusConflict, "folder_delete_incomplete", "删除尚未完成，请继续删除剩余图片"
	if result.FailedCount > 0 {
		status, code, message = http.StatusBadGateway, "folder_delete_failed", "部分图片删除失败，已保留记录，请重试"
	}
	c.JSON(status, gin.H{"code": status, "msg": message, "message": message, "error_code": code, "data": result})
}

func (g *GalleryController) moveImages(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	var request struct {
		ImageIDs []int `json:"image_ids"`
		FolderID *int  `json:"folder_id"`
	}
	if !bindGalleryJSON(c, &request, false) {
		return
	}
	if request.FolderID == nil {
		respond(c, http.StatusBadRequest, "图片或文件夹参数格式错误", nil)
		return
	}
	moved, err := g.gallery.MoveImages(c.Request.Context(), actor, request.ImageIDs, *request.FolderID)
	if err != nil {
		respondGalleryError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", gin.H{"moved_count": moved})
}
