package http

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"oneimg/internal/service"
)

func RegisterLoginHistory(api *gin.RouterGroup, auth service.AuthService, history *service.LoginHistory) {
	api.GET("/account/login-history", RequireAuth(auth, false), func(c *gin.Context) {
		principal, ok := principalFromContext(c)
		if !ok {
			return
		}
		if _, supplied := c.Request.Header["Authorization"]; supplied {
			respond(c, http.StatusForbidden, "需要账户登录会话", nil)
			return
		}
		events, err := history.List(c.Request.Context(), principal)
		if err != nil {
			respondError(c, err)
			return
		}
		c.Header("Cache-Control", "private, no-store")
		respond(c, http.StatusOK, "ok", events)
	})
}
