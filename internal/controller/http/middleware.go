package http

import (
	"fmt"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func FormatRequestLog(entry gin.LogFormatterParams) string {
	path, _, _ := strings.Cut(entry.Path, "?")
	return fmt.Sprintf("time=%s request_id=%q method=%s path=%q status=%d duration=%s\n",
		entry.TimeStamp.UTC().Format(time.RFC3339Nano), entry.Keys[RequestIDContextKey],
		entry.Method, path, entry.StatusCode, entry.Latency)
}

func RecoverRequest(c *gin.Context, recovered any) {
	slog.ErrorContext(c.Request.Context(), "HTTP handler panic",
		"request_id", c.GetString(RequestIDContextKey), "route", c.FullPath(),
		"panic_type", fmt.Sprintf("%T", recovered), "stack", string(debug.Stack()))
	c.AbortWithStatus(http.StatusInternalServerError)
}

const (
	RequestIDHeader     = "X-Request-ID"
	RequestIDContextKey = "request_id"
)

func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		requestID := strings.TrimSpace(c.GetHeader(RequestIDHeader))
		if requestID == "" {
			requestID = uuid.NewString()
		}
		c.Set(RequestIDContextKey, requestID)
		c.Header(RequestIDHeader, requestID)
		c.Next()
	}
}
