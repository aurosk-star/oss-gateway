package http

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/gin-gonic/gin"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

func RegisterSettings(api *gin.RouterGroup, auth service.AuthService, settings *service.SettingsService) {
	group := api.Group("/settings", RequireAuth(auth, false))
	get := func(c *gin.Context) {
		principal, ok := principalFromContext(c)
		if !ok {
			return
		}
		var request struct {
			Keys []string `json:"keys"`
		}
		if c.Request.Method == http.MethodPost {
			if err := c.ShouldBindJSON(&request); err != nil && !errors.Is(err, io.EOF) {
				respond(c, http.StatusBadRequest, "请求参数错误", nil)
				return
			}
		} else {
			request.Keys = c.QueryArray("keys")
		}
		snapshot, err := settings.Get(c.Request.Context(), principal, request.Keys)
		if err != nil {
			respondError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		c.JSON(http.StatusOK, gin.H{"code": 200, "message": "ok", "data": snapshot.Data, "setting_permissions": snapshot.Permissions, "setting_field_metadata": snapshot.Metadata, "writable_fields": snapshot.Writable})
	}
	group.GET("/get", get)
	group.POST("/get", get)
	group.POST("/update", func(c *gin.Context) {
		principal, ok := principalFromContext(c)
		if !ok {
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128<<10)
		var request struct {
			Key     string                     `json:"key"`
			Value   json.RawMessage            `json:"value"`
			Changes map[string]json.RawMessage `json:"changes"`
		}
		if err := c.ShouldBindJSON(&request); err != nil {
			respond(c, http.StatusBadRequest, "请求参数错误", nil)
			return
		}
		var err error
		switch {
		case request.Changes == nil:
			err = settings.Update(c.Request.Context(), principal, request.Key, request.Value)
		case request.Key != "" || len(request.Value) > 0:
			err = domain.Wrap(domain.KindValidation, "请求参数错误", nil)
		default:
			err = settings.UpdateBatch(c.Request.Context(), principal, request.Changes)
		}
		if err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "设置已更新", nil)
	})
}
