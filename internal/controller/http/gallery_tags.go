package http

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
)

func (g *GalleryController) listTags(c *gin.Context) {
	tags, err := g.gallery.Tags(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", tags)
}

func (g *GalleryController) writeTag(update bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		var id int
		if update {
			var err error
			id, err = parseGalleryID(c.Param("id"), true)
			if err != nil {
				respond(c, http.StatusBadRequest, "标签ID无效", nil)
				return
			}
		}
		var request struct {
			Name string `json:"name"`
		}
		if !bindGalleryJSON(c, &request, false) {
			return
		}
		tag, err := g.gallery.WriteTag(c.Request.Context(), actor, id, request.Name, update)
		if err != nil {
			respondError(c, err)
			return
		}
		if update {
			respond(c, http.StatusOK, "ok", nil)
			return
		}
		respond(c, http.StatusOK, "ok", tag)
	}
}

func (g *GalleryController) deleteTag(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := parseGalleryID(c.Param("id"), true)
	if err != nil {
		respond(c, http.StatusBadRequest, "标签ID无效", nil)
		return
	}
	if err := g.gallery.DeleteTag(c.Request.Context(), actor, id); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", nil)
}

func (g *GalleryController) updateImageTags(add, single bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		var request struct {
			ID       int             `json:"id"`
			Tag      json.RawMessage `json:"tag"`
			ImageIDs []int           `json:"image_ids"`
			TagID    json.RawMessage `json:"tag_id"`
		}
		if !bindGalleryJSON(c, &request, false) {
			return
		}
		ids, rawTagID := request.ImageIDs, request.TagID
		if single {
			ids, rawTagID = []int{request.ID}, request.Tag
		}
		var rawID string
		if json.Unmarshal(rawTagID, &rawID) != nil {
			rawID = string(rawTagID)
		}
		tagID, err := parseGalleryID(rawID, false)
		if err != nil {
			respond(c, http.StatusBadRequest, "标签ID无效", nil)
			return
		}
		if err := g.gallery.UpdateImageTags(c.Request.Context(), actor, ids, tagID, add, single); err != nil {
			respondError(c, err)
			return
		}
		message := "标签删除成功"
		if add {
			message = "标签添加成功"
		}
		if !single {
			message = "批量" + message
		}
		respond(c, http.StatusOK, message, nil)
	}
}
