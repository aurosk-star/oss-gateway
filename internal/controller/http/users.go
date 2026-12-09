package http

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type UserController struct {
	service service.UserManagementService
}

func NewUserController(userService service.UserManagementService) *UserController {
	return &UserController{service: userService}
}

func (controller *UserController) Register(routes gin.IRoutes) {
	routes.GET("/users", controller.List)
	routes.POST("/users/Add", controller.Create)
	routes.DELETE("/users/:id", controller.Delete)
	routes.POST("/users/updateRole", controller.UpdateRole)
	routes.POST("/users/resetPassword/:id", controller.ResetPassword)
	routes.POST("/users/updatePermission/:id", controller.UpdatePermissions)
	routes.POST("/users/quota/:id", controller.UpdateQuota)
	routes.GET("/admin/access-policy", controller.AccessPolicy)
}

type createManagedUserRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     int    `json:"role"`
}

type updateUserRoleRequest struct {
	ID   int `json:"id"`
	Role int `json:"role"`
}

type updateUserPermissionRequest struct {
	Permission []int    `json:"permission"`
	Codes      []string `json:"codes"`
}

type userPermissionResponse struct {
	Buckets []int    `json:"buckets"`
	Codes   []string `json:"codes"`
}

type managedUserResponse struct {
	ID            int                       `json:"id"`
	Role          int                       `json:"role"`
	Username      string                    `json:"username"`
	Permission    userPermissionResponse    `json:"permission"`
	QuotaBytes    *int64                    `json:"quota_bytes"`
	AccessSummary *domain.UserAccessSummary `json:"access_summary,omitempty"`
	Quota         *domain.UserQuotaSummary  `json:"quota,omitempty"`
	CreatedAt     time.Time                 `json:"created_at"`
	UpdatedAt     time.Time                 `json:"updated_at"`
}

func (controller *UserController) List(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	page, err := controller.service.List(c.Request.Context(), actor, service.UserListCommand{
		Page:     queryInt(c, "page"),
		Limit:    queryInt(c, "limit"),
		ID:       queryInt(c, "id"),
		Username: c.Query("username"),
		Role:     queryInt(c, "role"),
	})
	if err != nil {
		respondError(c, err)
		return
	}
	users := make([]managedUserResponse, 0, len(page.Users))
	for _, user := range page.Users {
		response := managedUser(user)
		if summary, ok := page.AccessByUserID[user.ID]; ok {
			response.AccessSummary = &summary
		}
		if quota, ok := page.QuotaByUserID[user.ID]; ok {
			response.Quota = &quota
		}
		users = append(users, response)
	}
	respond(c, http.StatusOK, "查询成功", gin.H{"total": page.Total, "list": users, "multi_storage_sync": page.MultiStorageSync, "default_user_quota": page.DefaultUserQuota, "can_manage_quota": page.CanManageQuota})
}

func (controller *UserController) Create(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	var request createManagedUserRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	created, err := controller.service.Create(c.Request.Context(), actor, service.CreateUserCommand{Username: request.Username, Password: request.Password, Role: request.Role})
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "创建成功", gin.H{"id": created.ID, "username": created.Username, "role": created.Role})
}

func (controller *UserController) Delete(c *gin.Context) {
	actor, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	if err := controller.service.Delete(c.Request.Context(), actor, targetID); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "删除成功", nil)
}

func (controller *UserController) UpdateRole(c *gin.Context) {
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	var request updateUserRoleRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	if err := controller.service.UpdateRole(c.Request.Context(), actor, request.ID, request.Role); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "更新成功", nil)
}

func (controller *UserController) ResetPassword(c *gin.Context) {
	actor, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	password, err := controller.service.ResetPassword(c.Request.Context(), actor, targetID)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "密码重置成功", gin.H{"new_password": password})
}

func (controller *UserController) UpdatePermissions(c *gin.Context) {
	actor, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	var request updateUserPermissionRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	if err := controller.service.UpdatePermissions(c.Request.Context(), actor, targetID, request.Permission, request.Codes); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "更新成功", nil)
}

func (controller *UserController) UpdateQuota(c *gin.Context) {
	actor, targetID, ok := actorAndTarget(c)
	if !ok {
		return
	}
	var request struct {
		QuotaBytes *int64 `json:"quota_bytes"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "参数校验失败", nil)
		return
	}
	result, err := controller.service.UpdateQuota(c.Request.Context(), actor, targetID, request.QuotaBytes)
	if err != nil {
		respondError(c, err)
		return
	}
	message := "配额已更新"
	if request.QuotaBytes == nil {
		message = "已恢复为跟随系统默认配额"
	}
	respond(c, http.StatusOK, message, result)
}

func (controller *UserController) AccessPolicy(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	actor, ok := principalFromContext(c)
	if !ok {
		return
	}
	policy, err := controller.service.AccessPolicy(c.Request.Context(), actor)
	if err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "ok", policy)
}

func managedUser(user domain.User) managedUserResponse {
	permissions := user.BucketPermissions
	if permissions == nil {
		permissions = []int{}
	}
	codes := user.PermissionCodes
	if codes == nil {
		codes = []string{}
	}
	return managedUserResponse{
		ID: user.ID, Role: user.Role, Username: user.Username,
		Permission: userPermissionResponse{Buckets: permissions, Codes: codes},
		QuotaBytes: user.QuotaBytes,
		CreatedAt:  user.CreatedAt, UpdatedAt: user.UpdatedAt,
	}
}

func principalFromContext(c *gin.Context) (domain.Principal, bool) {
	value, exists := c.Get(PrincipalContextKey)
	principal, ok := value.(domain.Principal)
	if !exists || !ok {
		respond(c, http.StatusUnauthorized, "用户未登录", nil)
		return domain.Principal{}, false
	}
	return principal, true
}

func actorAndTarget(c *gin.Context) (domain.Principal, int, bool) {
	actor, ok := principalFromContext(c)
	if !ok {
		return domain.Principal{}, 0, false
	}
	targetID, err := strconv.Atoi(c.Param("id"))
	if err != nil || targetID < 1 {
		respond(c, http.StatusBadRequest, "用户ID参数错误", nil)
		return domain.Principal{}, 0, false
	}
	return actor, targetID, true
}

func queryInt(c *gin.Context, key string) int {
	value, _ := strconv.Atoi(c.Query(key))
	return value
}
