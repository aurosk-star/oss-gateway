package http

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const accountSessionTokenContextKey = "account_session_token"

// AccountSessionController serves the browser-only account session list and
// revocation routes. Credentials must arrive as the session cookie, never as an
// Authorization header.
type AccountSessionController struct {
	auth          service.AuthService
	sessions      service.SessionManagementService
	lifecycle     service.AccountLifecycleService
	lifecycleAuth *AuthController
	secure        bool
}

func NewAccountSessionController(auth service.AuthService, sessions service.SessionManagementService, secure bool) *AccountSessionController {
	return &AccountSessionController{auth: auth, sessions: sessions, secure: secure}
}

func (controller *AccountSessionController) WithLifecycle(lifecycle service.AccountLifecycleService, auth *AuthController) *AccountSessionController {
	controller.lifecycle = lifecycle
	controller.lifecycleAuth = auth
	return controller
}

func (controller *AccountSessionController) Register(routes gin.IRoutes) {
	routes.GET("/account/sessions", controller.requireBrowserSession, controller.List)
	routes.DELETE("/account/sessions/:id", controller.requireBrowserSession, controller.Revoke)
	routes.POST("/account/sessions/revoke", controller.requireBrowserSession, controller.RevokeScope)
	if controller.lifecycle != nil {
		routes.POST("/account/change", controller.requireBrowserSession, controller.changeAccount)
		routes.POST("/settings/renew_session", controller.renewSession)
		routes.POST("/sessions/clear", controller.requireBrowserSession, controller.clearSessions)
	}
}

type accountSessionItem struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Current   bool      `json:"current"`
}

type revokeSessionsRequest struct {
	Scope string `json:"scope" binding:"required,oneof=all others"`
}

func (controller *AccountSessionController) requireBrowserSession(c *gin.Context) {
	if _, present := c.Request.Header["Authorization"]; present {
		respond(c, http.StatusForbidden, "需要已登录账户会话", nil)
		c.Abort()
		return
	}
	token := controller.rawSessionToken(c)
	if token == "" {
		respond(c, http.StatusUnauthorized, "未登录", nil)
		c.Abort()
		return
	}
	principal, err := controller.auth.Authenticate(c.Request.Context(), token)
	if err != nil {
		respondError(c, err)
		c.Abort()
		return
	}
	if principal.Role == domain.RoleGuest {
		respond(c, http.StatusForbidden, "游客请使用退出登录", nil)
		c.Abort()
		return
	}
	c.Set(PrincipalContextKey, principal)
	c.Set(accountSessionTokenContextKey, token)
	c.Next()
}

func (controller *AccountSessionController) changeAccount(c *gin.Context) {
	principal, ok := principalFromContext(c)
	if !ok {
		return
	}
	var request struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
		NewUsername     string `json:"new_username"`
	}
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "请求参数错误", nil)
		return
	}
	command := service.ChangeAccountCommand{
		CurrentPassword: request.CurrentPassword, NewPassword: request.NewPassword, NewUsername: request.NewUsername,
	}
	if err := controller.lifecycle.Change(c.Request.Context(), principal, controller.sessionToken(c), command); err != nil {
		respondError(c, err)
		return
	}
	controller.clearSessionCookie(c)
	respond(c, http.StatusOK, "账户已更新，所有登录会话已撤销，请重新登录", nil)
}

func (controller *AccountSessionController) renewSession(c *gin.Context) {
	if _, present := c.Request.Header["Authorization"]; present {
		respond(c, http.StatusUnauthorized, "需要有效的登录会话", nil)
		return
	}
	if _, err := controller.lifecycleAuth.resolvePrincipal(c, "image:read"); err != nil {
		respondError(c, err)
		return
	}
	token, maxAge, err := controller.lifecycle.Renew(c.Request.Context(), controller.rawSessionToken(c))
	if err != nil {
		respondError(c, err)
		return
	}
	controller.setSessionCookie(c, token, maxAge)
	respond(c, http.StatusOK, "会话已续期", nil)
}

func (controller *AccountSessionController) clearSessions(c *gin.Context) {
	principal, ok := principalFromContext(c)
	if !ok {
		return
	}
	if err := controller.lifecycle.ClearSessions(c.Request.Context(), principal); err != nil {
		respondError(c, err)
		return
	}
	controller.clearSessionCookie(c)
	respond(c, http.StatusOK, "所有登录会话已清除；游客安全恢复凭据仍可用于重新登录", nil)
}

func (controller *AccountSessionController) List(c *gin.Context) {
	principal, ok := principalFromContext(c)
	if !ok {
		return
	}
	items, err := controller.sessions.List(c.Request.Context(), principal, controller.sessionToken(c))
	if err != nil {
		respondError(c, err)
		return
	}
	sessions := make([]accountSessionItem, 0, len(items))
	for _, item := range items {
		sessions = append(sessions, accountSessionItem{
			ID: item.ID, CreatedAt: item.CreatedAt, ExpiresAt: item.ExpiresAt, Current: item.Current,
		})
	}
	c.Header("Cache-Control", "private, no-store")
	respond(c, http.StatusOK, "ok", sessions)
}

func (controller *AccountSessionController) Revoke(c *gin.Context) {
	principal, ok := principalFromContext(c)
	if !ok {
		return
	}
	if err := controller.sessions.Revoke(c.Request.Context(), principal, controller.sessionToken(c), c.Param("id")); err != nil {
		respondError(c, err)
		return
	}
	respond(c, http.StatusOK, "会话已撤销", nil)
}

func (controller *AccountSessionController) RevokeScope(c *gin.Context) {
	principal, ok := principalFromContext(c)
	if !ok {
		return
	}
	var request revokeSessionsRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		respond(c, http.StatusBadRequest, "scope 必须为 all 或 others", nil)
		return
	}
	token, maxAge, err := controller.sessions.RevokeScope(c.Request.Context(), principal, controller.sessionToken(c), service.RevokeScope(request.Scope))
	if err != nil {
		respondError(c, err)
		return
	}
	if request.Scope == string(service.RevokeScopeAll) {
		controller.clearSessionCookie(c)
	} else {
		controller.setSessionCookie(c, token, maxAge)
	}
	respond(c, http.StatusOK, "会话已撤销", nil)
}

func (controller *AccountSessionController) setSessionCookie(c *gin.Context, token string, maxAge int) {
	c.Header("Cache-Control", "private, no-store")
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(SessionCookieName, token, maxAge, "/", "", controller.secure, true)
}

func (controller *AccountSessionController) rawSessionToken(c *gin.Context) string {
	cookie, err := c.Request.Cookie(SessionCookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func (controller *AccountSessionController) sessionToken(c *gin.Context) string {
	value, _ := c.Get(accountSessionTokenContextKey)
	token, _ := value.(string)
	return token
}

func (controller *AccountSessionController) clearSessionCookie(c *gin.Context) {
	c.SetSameSite(http.SameSiteStrictMode)
	c.SetCookie(SessionCookieName, "", -1, "/", "", controller.secure, true)
}
