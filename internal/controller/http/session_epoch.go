package http

import (
	"strings"

	"github.com/gin-gonic/gin"
	"oneimg/internal/repository"
)

// CaptureSessionEpoch records the global session generation before credential
// verification starts. Session creation validates it in the same transaction
// that inserts the session.
func CaptureSessionEpoch(source repository.SessionEpochSource) gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		if (strings.HasSuffix(path, "/login") && c.Request.Method == "POST") || strings.HasSuffix(path, "/auth/oidc/callback") || strings.HasSuffix(path, "/auth/cas/callback") {
			epoch, err := source.SessionEpoch(c.Request.Context())
			if err != nil {
				respondError(c, err)
				c.Abort()
				return
			}
			c.Request = c.Request.WithContext(repository.WithSessionEpoch(c.Request.Context(), epoch))
		}
		c.Next()
	}
}
