package http

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"oneimg/internal/service"
)

// SEOSettingsController exposes the public SEO snapshot.
type SEOSettingsController struct {
	service service.SEOSettingsService
}

func NewSEOSettingsController(seoSettingsService service.SEOSettingsService) *SEOSettingsController {
	return &SEOSettingsController{service: seoSettingsService}
}

func (controller *SEOSettingsController) Register(routes gin.IRoutes) {
	routes.GET("/settings/seo", controller.Get)
}

func (controller *SEOSettingsController) Get(c *gin.Context) {
	settings, err := controller.service.SEOSettings(c.Request.Context())
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", settings)
}
