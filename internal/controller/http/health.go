package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/service"
)

type HealthController struct{ service service.HealthService }

func NewHealthController(service service.HealthService) *HealthController {
	return &HealthController{service: service}
}

func (controller *HealthController) Register(routes gin.IRoutes) {
	routes.GET("/healthz", controller.Get)
}

func (controller *HealthController) Get(c *gin.Context) {
	health, err := controller.service.Check(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", health)
}
