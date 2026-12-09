package http

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"oneimg/internal/repository"
	"oneimg/internal/service"
)

type OperationsController struct {
	operations *service.OperationsService
	images     *LocalImageController
	appURL     *url.URL
}

func NewOperationsController(operations *service.OperationsService, images *LocalImageController, appURL string) *OperationsController {
	origin, err := url.Parse(appURL)
	if err != nil || (origin.Scheme != "http" && origin.Scheme != "https") || origin.Hostname() == "" || origin.User != nil {
		origin = nil
	}
	return &OperationsController{operations: operations, images: images, appURL: origin}
}

func (ctrl *OperationsController) Register(api *gin.RouterGroup, requireSession gin.HandlerFunc) {
	api.GET("/images/random", ctrl.randomImages)
	browser := api.Group("", requireSession, func(c *gin.Context) {
		c.Header("Cache-Control", "private, no-store")
	})
	browser.GET("/stats/dashboard", ctrl.dashboard)
	browser.GET("/stats/images", ctrl.imageTrend)
	browser.GET("/stats/overview", ctrl.gatewayOverview)
	browser.GET("/stats/uploads", ctrl.gatewayUploadTrend)
	browser.GET("/system/version", ctrl.systemVersion)
	browser.GET("/settings/randomGraph", ctrl.getRandomGraph)
	browser.POST("/settings/randomGraph", ctrl.setRandomGraph)
}

func (ctrl *OperationsController) dashboard(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	stats, err := ctrl.operations.Dashboard(c.Request.Context(), actor)
	writeStats(c, stats, err)
}

func (ctrl *OperationsController) imageTrend(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	stats, err := ctrl.operations.ImageTrend(c.Request.Context(), actor, c.Query("period"))
	writeStats(c, stats, err)
}

func (ctrl *OperationsController) gatewayOverview(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	stats, err := ctrl.operations.GatewayOverview(c.Request.Context(), actor)
	writeStats(c, stats, err)
}

func (ctrl *OperationsController) gatewayUploadTrend(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	stats, err := ctrl.operations.GatewayUploadTrend(c.Request.Context(), actor, c.Query("period"))
	writeStats(c, stats, err)
}

func writeStats(c *gin.Context, data any, err error) {
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"code": http.StatusOK, "msg": "ok", "message": "ok", "success": true, "data": data})
}

func (ctrl *OperationsController) systemVersion(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	version, err := ctrl.operations.SystemVersion(c.Request.Context(), actor, c.Query("check") == "1")
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", version)
}

func (ctrl *OperationsController) randomImages(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	model := c.DefaultQuery("model", "json")
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "1"))
	if err != nil {
		respond(c, http.StatusBadRequest, "limit 参数必须是整数", nil)
		return
	}
	items, err := ctrl.operations.RandomImages(c.Request.Context(), limit, model, c.Query("tag"))
	if err != nil {
		respondError(c, err)
		return
	}
	if model == "image" {
		ctrl.deliverRandomImage(c, items[0].URL)
		return
	}
	for i := range items {
		if ctrl.appURL == nil {
			break
		}
		link := url.URL{Scheme: ctrl.appURL.Scheme, Host: ctrl.appURL.Host, Path: items[i].URL}
		items[i].URL = link.String()
	}
	respond(c, http.StatusOK, "ok", items)
}

func (ctrl *OperationsController) deliverRandomImage(c *gin.Context, path string) {
	// Delegate through the stable image path to reuse access policy and
	// storage delivery. Keep watermark and download parameters intact.
	if ctrl.images == nil || !strings.HasPrefix(path, "/uploads/") {
		respond(c, http.StatusNotFound, "暂无图片", nil)
		return
	}
	original := c.Request
	request := original.Clone(original.Context())
	request.URL.Path, request.URL.RawPath = path, ""
	query := request.URL.Query()
	query.Del("model")
	query.Del("tag")
	query.Del("limit")
	request.URL.RawQuery = query.Encode()
	c.Request = request
	defer func() { c.Request = original }()
	ctrl.images.serve(c)
}

func (ctrl *OperationsController) getRandomGraph(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	settings, err := ctrl.operations.RandomGraph(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", settings)
}

func (ctrl *OperationsController) setRandomGraph(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	var graph repository.RandomGraph
	if !bindGalleryJSON(c, &graph, false) {
		return
	}
	if err := ctrl.operations.SaveRandomGraph(c.Request.Context(), actor, graph); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", nil)
}
