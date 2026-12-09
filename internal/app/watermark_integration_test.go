//go:build integration

package app

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"oneimg/internal/platform/config"
)

func TestSiteWatermarkDelivery(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	upload := uploadTestPNG(t, handler, admin)
	defer performAppRequest(t, handler, http.MethodDelete, fmt.Sprintf("/api/images/%d", upload.ID), "", admin)
	original := performAppRequest(t, handler, http.MethodGet, upload.URL, "", nil)
	if original.Code != http.StatusOK {
		t.Fatalf("original image status = %d", original.Code)
	}
	disabled := performAppRequest(t, handler, http.MethodGet, upload.URL+"?watermark=true&wm_text=X", "", nil)
	if !bytes.Equal(disabled.Body.Bytes(), original.Body.Bytes()) {
		t.Fatal("query enabled watermark while the site switch was off")
	}
	update := func(changes string) *httptest.ResponseRecorder {
		return performAppRequest(t, handler, http.MethodPost, "/api/settings/update", changes, admin)
	}
	if reply := update(`{"changes":{"watermark_enable":true,"watermark_text":"A","watermark_color":"#ff0000","watermark_opac":0.75,"watermark_pos":"center","watermark_size":10}}`); reply.Code != http.StatusOK {
		t.Fatalf("settings update = %d %s", reply.Code, reply.Body)
	}
	defer update(`{"changes":{"watermark_enable":false,"watermark_text":"OSS Gateway","watermark_color":"#000000","watermark_opac":0.5,"watermark_pos":"bottom-right","watermark_size":10}}`)
	if reply := update(`{"changes":{"watermark_color":"#zzzzzz"}}`); reply.Code != http.StatusBadRequest {
		t.Fatalf("invalid color update status = %d", reply.Code)
	}
	reply := performAppRequest(t, handler, http.MethodGet, "/api/settings/get?keys=watermark_text&keys=watermark_opac", "", admin)
	if reply.Code != http.StatusOK || !strings.Contains(reply.Body.String(), `"watermark_opac":0.75`) || !strings.Contains(reply.Body.String(), `"watermark_text":"A"`) {
		t.Fatalf("saved settings = %d %s", reply.Code, reply.Body)
	}
	request := httptest.NewRequest(http.MethodGet, upload.URL, nil)
	request.Header.Set("If-Modified-Since", time.Now().UTC().Format(http.TimeFormat))
	rendered := httptest.NewRecorder()
	handler.ServeHTTP(rendered, request)
	if rendered.Code != http.StatusOK || rendered.Header().Get("Cache-Control") != "private, no-store" ||
		!strings.HasPrefix(rendered.Header().Get("Content-Type"), "image/") || bytes.Equal(rendered.Body.Bytes(), original.Body.Bytes()) {
		t.Fatalf("rendered image status = %d, headers = %v", rendered.Code, rendered.Header())
	}
	for _, query := range []string{"?watermark=false", "?watermark=true&wm_color=invalid"} {
		response := performAppRequest(t, handler, http.MethodGet, upload.URL+query, "", nil)
		if response.Code != http.StatusOK || !bytes.Equal(response.Body.Bytes(), rendered.Body.Bytes()) {
			t.Fatalf("query %q changed the saved watermark, status = %d", query, response.Code)
		}
	}
	override := performAppRequest(t, handler, http.MethodGet, upload.URL+"?watermark=1&wm_color=00ff00", "", nil)
	if override.Code != http.StatusOK || bytes.Equal(override.Body.Bytes(), rendered.Body.Bytes()) {
		t.Fatalf("valid watermark override status = %d", override.Code)
	}
}
