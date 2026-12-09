package http

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	authadapter "oneimg/internal/adapter/auth"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type APICredentialController struct {
	auth        service.AuthService
	credentials *service.APICredentialService
}

func NewAPICredentialController(auth service.AuthService, credentials *service.APICredentialService) *APICredentialController {
	return &APICredentialController{auth: auth, credentials: credentials}
}

func (controller *APICredentialController) Register(api *gin.RouterGroup) {
	settings := api.Group("/settings", RequireAuth(controller.auth, false))
	settings.POST("/regenerate", controller.issue)
	settings.POST("/api-credential/expiry", controller.updateExpiry)
}

type apiCredentialResponse struct {
	Token        string    `json:"api_token,omitempty"`
	ExpiresAt    time.Time `json:"expires_at"`
	NeverExpires bool      `json:"never_expires"`
	ExpirySpec   string    `json:"expiry_spec"`
	Scopes       string    `json:"scopes"`
}

func (controller *APICredentialController) issue(c *gin.Context) {
	owner, expiry, ok := credentialRequest(c)
	if !ok {
		return
	}
	cookie, err := c.Request.Cookie(SessionCookieName)
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		respond(c, http.StatusUnauthorized, "需要有效的登录会话", nil)
		return
	}
	sessionHash := (authadapter.RandomTokenSource{}).Hash(cookie.Value)
	raw, metadata, err := controller.credentials.Issue(c.Request.Context(), owner, sessionHash, expiry)
	if err != nil {
		respondError(c, err)
		return
	}
	writeCredential(c, "API 凭据仅显示一次，请妥善保存", raw, metadata)
}

func (controller *APICredentialController) updateExpiry(c *gin.Context) {
	owner, expiry, ok := credentialRequest(c)
	if !ok {
		return
	}
	metadata, err := controller.credentials.UpdateExpiry(c.Request.Context(), owner, expiry)
	if err != nil {
		respondError(c, err)
		return
	}
	writeCredential(c, "有效期已更新", "", metadata)
}

func credentialRequest(c *gin.Context) (int, string, bool) {
	principal, ok := principalFromContext(c)
	if !ok {
		return 0, "", false
	}
	if _, hasAuthorization := c.Request.Header["Authorization"]; hasAuthorization || !principal.CanManagePermission(domain.PermissionSettingAPI) {
		respond(c, http.StatusForbidden, "无权管理 API 凭据", nil)
		return 0, "", false
	}
	var request struct {
		Expiry string `json:"expiry"`
	}
	if err := c.ShouldBindJSON(&request); err != nil && !errors.Is(err, io.EOF) {
		respond(c, http.StatusBadRequest, "请求参数错误", nil)
		return 0, "", false
	}
	return principal.UserID, request.Expiry, true
}

func writeCredential(c *gin.Context, message, raw string, metadata domain.APICredential) {
	expires := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	if metadata.ExpiresAt != nil {
		expires = *metadata.ExpiresAt
	}
	c.Header("Cache-Control", "private, no-store")
	respond(c, http.StatusOK, message, apiCredentialResponse{
		Token: raw, ExpiresAt: expires, NeverExpires: metadata.ExpiresAt == nil,
		ExpirySpec: metadata.ExpirySpec, Scopes: metadata.Scopes,
	})
}
