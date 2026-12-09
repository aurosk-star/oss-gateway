package http

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestRequestIDGeneratesAndReturnsIdentifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestID())
	router.GET("/probe", func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString(RequestIDContextKey))
	})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/probe", nil))
	requestID := response.Header().Get(RequestIDHeader)
	if requestID == "" || response.Body.String() != requestID {
		t.Fatalf("header = %q body = %q, want matching request ID", requestID, response.Body.String())
	}
}

func TestRequestIDPreservesIncomingIdentifier(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RequestID())
	router.GET("/probe", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	request := httptest.NewRequest(http.MethodGet, "/probe", nil)
	request.Header.Set(RequestIDHeader, "request-from-proxy")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if got := response.Header().Get(RequestIDHeader); got != "request-from-proxy" {
		t.Fatalf("request ID = %q, want preserved value", got)
	}
}

func TestRequestLogsOmitCredentialsDuringRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var accessLog, recoveryLog bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&recoveryLog, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	router := gin.New()
	router.Use(RequestID(), gin.LoggerWithConfig(gin.LoggerConfig{
		Output: &accessLog, Formatter: FormatRequestLog,
	}), gin.CustomRecoveryWithWriter(nil, RecoverRequest))
	router.GET("/probe", func(c *gin.Context) { panic("panic-credential") })

	request := httptest.NewRequest(http.MethodGet, "/probe?code=query-credential", nil)
	request.Header.Set("Cookie", "session=cookie-credential")
	request.Header.Set(RequestIDHeader, "request-from-proxy")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)

	if response.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", response.Code)
	}
	for _, output := range []string{accessLog.String(), recoveryLog.String()} {
		if !strings.Contains(output, "request-from-proxy") || strings.Contains(output, "-credential") {
			t.Fatalf("expected request ID and redacted credentials, got %q", output)
		}
	}
}
