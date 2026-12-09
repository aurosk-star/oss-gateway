package http

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

func RegisterS3Management(api *gin.RouterGroup, auth gin.HandlerFunc, objects *service.S3Objects, credentials *service.S3Credentials, enabled bool) {
	routes := api.Group("/s3", auth)
	routes.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
	})
	routes.GET("/config", func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		respond(c, http.StatusOK, "ok", gin.H{"enabled": enabled, "region": "us-east-1",
			"can_issue":         actor.CanManagePermission(domain.PermissionSettingAPI),
			"can_create_bucket": actor.CanManagePermission("storage:create"),
			"can_update_bucket": actor.CanManagePermission("storage:update"),
			"can_delete_bucket": actor.CanManagePermission("storage:delete")})
	})
	routes.GET("/buckets", func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		if !actor.CanManagePermission(domain.PermissionSettingAPI) && !actor.CanManagePermission("storage:create") &&
			!actor.CanManagePermission("storage:update") && !actor.CanManagePermission("storage:delete") {
			respond(c, http.StatusForbidden, "无权管理 S3 桶", nil)
			return
		}
		buckets, err := objects.ListManagedBuckets(c.Request.Context(), actor.UserID)
		if err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", buckets)
	})
	routes.GET("/bucket-sources", func(c *gin.Context) {
		if !enabled {
			c.Status(http.StatusNotFound)
			return
		}
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		sources, err := objects.ListBucketSources(c.Request.Context(), actor)
		if err != nil {
			respondError(c, err)
			return
		}
		type item struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
		}
		result := make([]item, 0, len(sources))
		for _, source := range sources {
			result = append(result, item{ID: source.ID, Name: source.Name})
		}
		respond(c, http.StatusOK, "ok", result)
	})
	routes.POST("/buckets", func(c *gin.Context) {
		if !enabled {
			c.Status(http.StatusNotFound)
			return
		}
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		var request struct {
			Name      string `json:"name"`
			StorageID int    `json:"storage_bucket_id"`
		}
		if !bindS3Management(c, &request) {
			return
		}
		bucket, err := objects.CreateBucket(c.Request.Context(), actor, request.Name, request.StorageID)
		if err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "S3 桶已创建", bucket)
	})
	routes.PUT("/buckets/:id/enabled", func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		id, err := strconv.Atoi(c.Param("id"))
		var request struct {
			Enabled *bool `json:"enabled" binding:"required"`
		}
		if err != nil || id <= 0 {
			respond(c, http.StatusBadRequest, "S3 桶 ID 无效", nil)
			return
		}
		if !bindS3Management(c, &request) {
			return
		}
		if err := objects.SetBucketEnabled(c.Request.Context(), actor, id, *request.Enabled); err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "S3 桶已更新", nil)
	})
	routes.DELETE("/buckets/:id", func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			respond(c, http.StatusBadRequest, "S3 桶 ID 无效", nil)
			return
		}
		if err := objects.DeleteBucket(c.Request.Context(), actor, id); err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "S3 桶已删除", nil)
	})
	keys := routes.Group("/credentials", func(c *gin.Context) {
		actor, ok := principalFromContext(c)
		if !ok || !actor.CanManagePermission(domain.PermissionSettingAPI) {
			respond(c, http.StatusForbidden, "无权管理 S3 凭据", nil)
			c.Abort()
		}
	})
	keys.GET("", func(c *gin.Context) {
		actor, _ := principalFromContext(c)
		items, err := credentials.List(c.Request.Context(), actor.UserID)
		if err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", items)
	})
	keys.POST("", func(c *gin.Context) {
		if !enabled {
			c.Status(http.StatusNotFound)
			return
		}
		actor, _ := principalFromContext(c)
		var request struct {
			BucketID  int        `json:"bucket_id"`
			ReplaceID int        `json:"replace_id"`
			Label     string     `json:"label"`
			Read      bool       `json:"read"`
			Write     bool       `json:"write"`
			Delete    bool       `json:"delete"`
			ExpiresAt *time.Time `json:"expires_at"`
		}
		if !bindS3Management(c, &request) {
			return
		}
		key, err := credentials.Issue(c.Request.Context(), actor.UserID, request.BucketID, request.Label, request.Read, request.Write, request.Delete, request.ExpiresAt, request.ReplaceID)
		if err != nil {
			respondError(c, err)
			return
		}
		message := "S3 凭据已签发"
		if request.ReplaceID != 0 {
			message = "S3 凭据已轮转"
		}
		respond(c, http.StatusOK, message, struct {
			domain.S3Credential
			SecretKey string `json:"secret_key"`
		}{key, key.Secret})
	})
	keys.DELETE("/:id", func(c *gin.Context) {
		actor, _ := principalFromContext(c)
		id, err := strconv.Atoi(c.Param("id"))
		if err != nil || id <= 0 {
			respond(c, http.StatusBadRequest, "S3 凭据 ID 无效", nil)
			return
		}
		if err := credentials.Revoke(c.Request.Context(), actor.UserID, id); err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "S3 凭据已撤销", nil)
	})
}

func bindS3Management(c *gin.Context, value any) bool {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ShouldBindJSON(value) != nil {
		respond(c, http.StatusBadRequest, "S3 管理参数无效", nil)
		return false
	}
	return true
}
