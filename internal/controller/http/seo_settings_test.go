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

type seoSettingsServiceFake struct {
	settings domain.SEOSettings
	err      error
	calls    int
}

func (f *seoSettingsServiceFake) SEOSettings(context.Context) (domain.SEOSettings, error) {
	f.calls++
	return f.settings, f.err
}

func seoSettingsRouter(fake *seoSettingsServiceFake) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewSEOSettingsController(fake).Register(router.Group("/api"))
	return router
}

func TestSEOSettingsControllerReturnsPublicSnapshotEnvelope(t *testing.T) {
	fake := &seoSettingsServiceFake{settings: domain.SEOSettings{
		SEOTitle:       "初春图床",
		SEODescription: "一个免费、稳定、高效的图床服务",
		SEOKeywords:    "初春图床,图床",
		SEOICP:         "京ICP备00000000号",
		PublicSecurity: "京公网安备00000000号",
		SEOIcon:        "https://cdn.example.test/favicon.ico",
	}}
	response := httptest.NewRecorder()
	seoSettingsRouter(fake).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/seo", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	var body struct {
		Code    int                `json:"code"`
		Msg     string             `json:"msg"`
		Message string             `json:"message"`
		Data    domain.SEOSettings `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != http.StatusOK || body.Msg != "ok" || body.Message != "ok" {
		t.Fatalf("envelope = %#v", body)
	}
	if body.Data != fake.settings {
		t.Fatalf("data = %#v, want %#v", body.Data, fake.settings)
	}
	if fake.calls != 1 {
		t.Fatalf("service calls = %d, want 1", fake.calls)
	}
	for _, field := range []string{"seo_title", "seo_description", "seo_keywords", "seo_icp", "public_security", "seo_icon"} {
		if _, ok := responseBodyMap(t, response)["data"].(map[string]any)[field]; !ok {
			t.Fatalf("data is missing %q: %s", field, response.Body.String())
		}
	}
}

func TestSEOSettingsControllerDoesNotRequireAuthentication(t *testing.T) {
	fake := &seoSettingsServiceFake{settings: domain.SEOSettings{SEOTitle: "初春图床"}}
	response := httptest.NewRecorder()
	seoSettingsRouter(fake).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/seo", nil))
	if response.Code != http.StatusOK || fake.calls != 1 {
		t.Fatalf("status = %d calls = %d", response.Code, fake.calls)
	}
}

func TestSEOSettingsControllerMapsRepositoryFailure(t *testing.T) {
	fake := &seoSettingsServiceFake{err: domain.Wrap(domain.KindUnavailable, "settings unavailable", nil)}
	response := httptest.NewRecorder()
	seoSettingsRouter(fake).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/seo", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", response.Code)
	}
	var body struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != http.StatusServiceUnavailable || body.Msg != "settings unavailable" {
		t.Fatalf("error envelope = %#v", body)
	}
}

func responseBodyMap(t *testing.T, response *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body
}
