package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
)

type healthServiceFake struct{ err error }

func (f healthServiceFake) Check(context.Context) (domain.Health, error) {
	if f.err != nil {
		return domain.Health{}, f.err
	}
	return domain.Health{Status: "ok", Database: "ok"}, nil
}

func TestHealthControllerReturnsCompatibleSuccessEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewHealthController(healthServiceFake{}).Register(router)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	var body struct {
		Code int           `json:"code"`
		Msg  string        `json:"msg"`
		Data domain.Health `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != 200 || body.Msg != "ok" || body.Data.Database != "ok" {
		t.Fatalf("body = %#v", body)
	}
}

func TestHealthControllerReturns503ForUnavailableDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	err := domain.Wrap(domain.KindUnavailable, "database unavailable", nil)
	NewHealthController(healthServiceFake{err: err}).Register(router)
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
}
