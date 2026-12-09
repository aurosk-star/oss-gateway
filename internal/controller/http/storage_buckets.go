package http

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type StorageBucketController struct {
	service service.StorageManagementService
}

func NewStorageBucketController(storageService service.StorageManagementService) *StorageBucketController {
	return &StorageBucketController{service: storageService}
}

func (controller *StorageBucketController) Register(routes gin.IRoutes) {
	routes.GET("/buckets", controller.List)
	routes.POST("/buckets", controller.Create)
	routes.POST("/buckets/test", controller.Test)
	routes.POST("/buckets/update/:id", controller.Update)
	routes.PUT("/buckets/:id/enabled", controller.SetEnabled)
	routes.DELETE("/buckets/:id", controller.Delete)
	routes.GET("/admin/storage-assignments", controller.RolePolicies)
	routes.PUT("/admin/storage-assignments/:role", controller.SaveRolePolicy)
}

func (controller *StorageBucketController) List(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	result, err := controller.service.List(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	response := make([]storageBucketResponse, 0, len(result))
	for _, bucket := range result {
		response = append(response, bucketResponse(bucket))
	}
	respond(c, http.StatusOK, "ok", response)
}

func (controller *StorageBucketController) Create(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request storageBucketRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	command, err := request.command(true)
	if err != nil {
		respondError(c, err)
		return
	}
	result, err := controller.service.Create(c.Request.Context(), actor, command)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "添加成功", bucketResponse(result))
}

func (controller *StorageBucketController) Test(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request storageBucketRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	command, err := request.command(false)
	if err != nil {
		respondError(c, err)
		return
	}
	if err := controller.service.Test(c.Request.Context(), actor, command); err != nil {
		if domain.IsKind(err, domain.KindUnavailable) {
			respond(c, http.StatusBadGateway, err.Error(), nil)
			return
		}
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "连接测试成功", gin.H{"type": command.Type, "detail": "连接正常"})
}

func (controller *StorageBucketController) Update(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		respond(c, http.StatusBadRequest, "存储源ID无效", nil)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
	var request storageBucketRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	command, err := request.command(true)
	if err != nil {
		respondError(c, err)
		return
	}
	result, err := controller.service.Update(c.Request.Context(), actor, id, command)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "更新成功", bucketResponse(result))
}

func (controller *StorageBucketController) SetEnabled(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		respond(c, http.StatusBadRequest, "存储源ID无效", nil)
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || request.Enabled == nil {
		respond(c, http.StatusBadRequest, "启用状态参数无效", nil)
		return
	}
	if err := controller.service.SetEnabled(c.Request.Context(), actor, id, *request.Enabled); err != nil {
		respondError(c, err)
		return
	}
	message := "存储源已启用"
	if !*request.Enabled {
		message = "存储源已临时停用"
	}
	respond(c, http.StatusOK, message, gin.H{"id": id, "enabled": *request.Enabled, "disabled": !*request.Enabled})
}

func (controller *StorageBucketController) Delete(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		respond(c, http.StatusBadRequest, "存储源ID无效", nil)
		return
	}
	if err := controller.service.Delete(c.Request.Context(), actor, id); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "删除成功", nil)
}

func (controller *StorageBucketController) RolePolicies(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	result, err := controller.service.RolePolicies(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", result)
}

func (controller *StorageBucketController) SaveRolePolicy(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	role, err := strconv.Atoi(c.Param("role"))
	if err != nil {
		respond(c, http.StatusBadRequest, "角色无效", nil)
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var request struct {
		Mode      string `json:"mode"`
		BucketIDs []int  `json:"bucket_ids"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	if err := controller.service.SaveRolePolicy(c.Request.Context(), actor, domain.RoleStoragePolicy{Role: role, Mode: request.Mode, BucketIDs: request.BucketIDs}); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "更新成功", nil)
}
