package http

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

const PrincipalContextKey = "principal"

func RequireAuth(auth service.AuthService, adminOnly bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var principal domain.Principal
		var err error
		if _, supplied := c.Request.Header["Authorization"]; supplied {
			respond(c, http.StatusForbidden, "需要浏览器登录会话", nil)
			c.Abort()
			return
		}
		cookie, cookieErr := c.Request.Cookie(SessionCookieName)
		if cookieErr != nil || strings.TrimSpace(cookie.Value) == "" {
			respond(c, http.StatusUnauthorized, "用户未登录", nil)
			c.Abort()
			return
		}
		principal, err = auth.Authenticate(c.Request.Context(), cookie.Value)
		if err != nil {
			respondError(c, err)
			c.Abort()
			return
		}
		if adminOnly && principal.Role != domain.RoleAdmin {
			respond(c, http.StatusForbidden, "无权访问", nil)
			c.Abort()
			return
		}
		c.Set(PrincipalContextKey, principal)
		c.Next()
	}
}
