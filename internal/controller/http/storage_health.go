package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/service"
)

func RegisterStorageHealth(routes gin.IRoutes, monitor *service.StorageHealth) {
	routes.GET("/buckets/health", func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
		actor, ok := principalFromContext(c)
		if !ok {
			return
		}
		view, err := monitor.View(c.Request.Context(), actor)
		if err != nil {
			respondError(c, err)
			return
		}
		respond(c, http.StatusOK, "ok", view)
	})
}
