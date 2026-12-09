package http

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"oneimg/internal/platform/config"
)

func TestDeploymentOriginPolicy(t *testing.T) {
	const primary = "https://images.example.test"
	const alias = "https://old.example.test:8443"
	cfg := config.Config{AppURL: primary, AppURLs: []string{primary, alias}}
	router := gin.New()
	if err := ConfigureDeployment(router, cfg); err != nil {
		t.Fatal(err)
	}
	router.POST("/api/upload", func(c *gin.Context) { c.Status(http.StatusCreated) })
	router.GET("/api/images", func(c *gin.Context) { c.Status(http.StatusOK) })
	router.GET("/uploads/image.png", func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Status(http.StatusOK)
	})

	for _, tc := range []struct {
		name, method, path, origin, fetchSite, preflightMethod, preflightHeaders, allowOrigin string
		code                                                                                  int
	}{
		{name: "regular client", method: "POST", path: "/api/upload", code: 201},
		{name: "primary write", method: "POST", path: "/api/upload", origin: primary, fetchSite: "same-origin", allowOrigin: primary, code: 201},
		{name: "alias write", method: "POST", path: "/api/upload", origin: alias, fetchSite: "same-origin", allowOrigin: alias, code: 201},
		{name: "cross-site read from configured origin", method: "GET", path: "/api/images", origin: alias, fetchSite: "cross-site", allowOrigin: alias, code: 200},
		{name: "cross-site write from configured origin", method: "POST", path: "/api/upload", origin: alias, fetchSite: "cross-site", allowOrigin: alias, code: 403},
		{name: "different port", method: "POST", path: "/api/upload", origin: "https://images.example.test:444", code: 403},
		{name: "different scheme", method: "POST", path: "/api/upload", origin: "http://images.example.test", code: 403},
		{name: "different host", method: "GET", path: "/api/images", origin: "https://elsewhere.example.test", code: 403},
		{name: "malformed origin", method: "POST", path: "/api/upload", origin: primary + "/path", code: 403},
		{name: "preflight", method: "OPTIONS", path: "/api/upload", origin: alias, preflightMethod: "POST", preflightHeaders: "Content-Type, Authorization", allowOrigin: alias, code: 204},
		{name: "unavailable preflight request header", method: "OPTIONS", path: "/api/upload", origin: alias, preflightMethod: "POST", preflightHeaders: "X-Internal", code: 403},
		{name: "public image keeps own CORS", method: "GET", path: "/uploads/image.png", origin: "https://elsewhere.example.test", allowOrigin: "*", code: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(tc.method, "https://internal.example.test"+tc.path, nil)
			request.Header.Set("Origin", tc.origin)
			request.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			request.Header.Set("Access-Control-Request-Method", tc.preflightMethod)
			request.Header.Set("Access-Control-Request-Headers", tc.preflightHeaders)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.code || response.Header().Get("Access-Control-Allow-Origin") != tc.allowOrigin {
				t.Fatalf("got HTTP %d, headers %v, body %s", response.Code, response.Header(), response.Body.String())
			}
			if tc.allowOrigin != "" && tc.allowOrigin != "*" {
				if response.Header().Get("Access-Control-Allow-Credentials") != "true" || !strings.Contains(strings.Join(response.Header().Values("Vary"), ", "), "Origin") {
					t.Fatalf("credentialed response lacks CORS cache headers: %v", response.Header())
				}
			}
		})
	}
}

func TestDeploymentRequiresMatchingBrowserWriteTarget(t *testing.T) {
	const primary = "https://images.example.test"
	const alias = "https://old.example.test"
	cfg := config.Config{AppURL: primary, AppURLs: []string{primary, alias}, TrustedProxies: []string{"192.0.2.10"}}
	router := gin.New()
	if err := ConfigureDeployment(router, cfg); err != nil {
		t.Fatal(err)
	}
	router.POST("/api/write", func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		name, target, origin, peer, forwardedHost, forwardedProto, fetchSite string
		status                                                               int
	}{
		{name: "direct alias", target: alias, origin: alias, peer: "192.0.2.11", status: 204},
		{name: "another configured origin", target: primary, origin: alias, peer: "192.0.2.11", status: 403},
		{name: "trusted alias proxy", target: "http://backend.internal", origin: alias, peer: "192.0.2.10", forwardedHost: "old.example.test", forwardedProto: "https", status: 204},
		{name: "trusted proxy target mismatch", target: "http://backend.internal", origin: alias, peer: "192.0.2.10", forwardedHost: "images.example.test", forwardedProto: "https", status: 403},
		{name: "untrusted forwarding headers ignored", target: primary, origin: alias, peer: "192.0.2.11", forwardedHost: "old.example.test", forwardedProto: "https", status: 403},
		{name: "same-site cross-origin write", target: "http://backend.internal", origin: alias, peer: "192.0.2.11", fetchSite: "same-site", status: 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, tc.target+"/api/write", nil)
			request.RemoteAddr = tc.peer + ":12345"
			request.Header.Set("Origin", tc.origin)
			request.Header.Set("Sec-Fetch-Site", tc.fetchSite)
			request.Header.Set("X-Forwarded-Host", tc.forwardedHost)
			request.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.status {
				t.Fatalf("HTTP %d, want %d", response.Code, tc.status)
			}
		})
	}
}

func TestDeploymentTrustsOnlyConfiguredForwardingPeer(t *testing.T) {
	for _, tc := range []struct {
		name    string
		proxies []string
		want    string
	}{
		{"direct", nil, "192.0.2.10"},
		{"forwarded", []string{"192.0.2.10"}, "198.51.100.10"},
		{"different peer", []string{"192.0.2.11"}, "192.0.2.10"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			if err := ConfigureDeployment(router, config.Config{TrustedProxies: tc.proxies}); err != nil {
				t.Fatal(err)
			}
			router.GET("/api/client", func(c *gin.Context) { c.String(200, "%s", c.ClientIP()) })
			request := httptest.NewRequest(http.MethodGet, "/api/client", nil)
			request.RemoteAddr = "192.0.2.10:1234"
			request.Header.Set("X-Forwarded-For", "198.51.100.10")
			request.Header.Set("X-Real-IP", "203.0.113.10")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if got := response.Body.String(); got != tc.want {
				t.Fatalf("ClientIP = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDeploymentDemoModeProtectsBusinessWrites(t *testing.T) {
	router := gin.New()
	if err := ConfigureDeployment(router, config.Config{DemoMode: true}); err != nil {
		t.Fatal(err)
	}
	router.Any("/api/*path", func(c *gin.Context) { c.Status(http.StatusOK) })
	for _, tc := range []struct {
		method, path string
		code         int
	}{
		{"GET", "/api/settings/get", 200},
		{"GET", "/api/auth/oidc/login", 403},
		{"GET", "/api/auth/oidc/callback", 403},
		{"GET", "/api/auth/cas/login", 403},
		{"GET", "/api/auth/cas/callback", 403},
		{"POST", "/api/login", 200},
		{"POST", "/api/logout", 200},
		{"POST", "/api/verify/cappow/challenge", 200},
		{"POST", "/api/verify/cappow/redeem", 200},
		{"POST", "/api/register", 403},
		{"POST", "/api/upload", 403},
		{"POST", "/api/settings/update", 403},
		{"PUT", "/api/buckets/1/enabled", 403},
		{"DELETE", "/api/images/1", 403},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(tc.method, tc.path, nil))
		if response.Code != tc.code {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, response.Code, tc.code)
		}
	}
}

func TestDeploymentStartsExternalLoginOnCanonicalOrigin(t *testing.T) {
	const primary = "https://images.example.test"
	const alias = "https://mirror.example.test"
	const path = "/api/auth/oidc/login"
	router := gin.New()
	if err := ConfigureDeployment(router, config.Config{AppURL: primary, AppURLs: []string{primary, alias}, TrustedProxies: []string{"192.0.2.10"}}); err != nil {
		t.Fatal(err)
	}
	router.GET(path, func(c *gin.Context) { c.Status(http.StatusNoContent) })
	for _, tc := range []struct {
		target   string
		viaProxy bool
		status   int
		location string
	}{
		{target: primary, status: 204},
		{target: alias, status: 302, location: primary + path},
		{target: "http://backend.internal", viaProxy: true, status: 302, location: primary + path},
	} {
		request := httptest.NewRequest(http.MethodGet, tc.target+path, nil)
		if tc.viaProxy {
			request.RemoteAddr = "192.0.2.10:8080"
			request.Header.Set("X-Forwarded-Host", "mirror.example.test")
			request.Header.Set("X-Forwarded-Proto", "https")
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != tc.status || response.Header().Get("Location") != tc.location {
			t.Fatalf("origin %s returned %d %s", tc.target, response.Code, response.Header().Get("Location"))
		}
	}
}
