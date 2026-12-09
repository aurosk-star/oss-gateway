package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type externalAuthControllerFake struct {
	startOIDC   service.ExternalStartResult
	startCAS    service.ExternalStartResult
	startErr    error
	complete    service.LoginResult
	completeErr error
	lastIP      string
	lastOIDC    service.OIDCCallbackCommand
	lastCAS     service.CASCallbackCommand
}

func (f *externalAuthControllerFake) LoginSettings(context.Context) (domain.LoginSettings, error) {
	return domain.LoginSettings{}, nil
}
func (f *externalAuthControllerFake) StartOIDC(_ context.Context, command service.ExternalStartCommand) (service.ExternalStartResult, error) {
	f.lastIP = command.ClientIP
	return f.startOIDC, f.startErr
}
func (f *externalAuthControllerFake) CompleteOIDC(_ context.Context, command service.OIDCCallbackCommand) (service.LoginResult, error) {
	f.lastOIDC = command
	return f.complete, f.completeErr
}
func (f *externalAuthControllerFake) StartCAS(_ context.Context, command service.ExternalStartCommand) (service.ExternalStartResult, error) {
	f.lastIP = command.ClientIP
	return f.startCAS, f.startErr
}
func (f *externalAuthControllerFake) CompleteCAS(_ context.Context, command service.CASCallbackCommand) (service.LoginResult, error) {
	f.lastCAS = command
	return f.complete, f.completeErr
}

var _ service.ExternalAuthService = (*externalAuthControllerFake)(nil)

func newExternalRouter(fake service.ExternalAuthService, secure bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	controller := NewExternalAuthController(fake, time.Hour, secure)
	controller.Register(router)
	return router
}

func TestExternalAuthStartRedirectsAndSetsFlowCookie(t *testing.T) {
	now := time.Now().Add(5 * time.Minute)
	fake := &externalAuthControllerFake{startOIDC: service.ExternalStartResult{
		RedirectURL: "https://idp.example/authorize", State: "state-123", FlowCookieSignature: "sig value", ExpiresAt: now,
	}}
	router := newExternalRouter(fake, true)
	req := httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil)
	req.RemoteAddr = "203.0.113.9:4321"
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusFound || res.Header().Get("Location") != "https://idp.example/authorize" {
		t.Fatalf("start response = %d %q", res.Code, res.Header().Get("Location"))
	}
	if fake.lastIP != "203.0.113.9" {
		t.Fatalf("client IP = %q", fake.lastIP)
	}
	cookies := res.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %#v", cookies)
	}
	cookie := cookies[0]
	if cookie.Name != externalAuthCookieName("state-123") || cookie.Value != "sig value" || cookie.Path != "/api/auth" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("flow cookie = %#v", cookie)
	}
	if cookie.MaxAge < 290 || cookie.MaxAge > 310 {
		t.Fatalf("flow cookie max age = %d", cookie.MaxAge)
	}
}

func TestExternalAuthOIDCCallbackClearsQueryAndSetsSession(t *testing.T) {
	fake := &externalAuthControllerFake{complete: service.LoginResult{Token: "session-secret"}}
	router := newExternalRouter(fake, false)
	state := strings.Repeat("s", 32)
	req := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?state="+state+"&code=code-value", nil)
	req.AddCookie(&http.Cookie{Name: externalAuthCookieName(state), Value: "flow-signature"})
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusFound || res.Header().Get("Location") != "/login?external_login=success&provider=oidc" {
		t.Fatalf("callback response = %d %q", res.Code, res.Header().Get("Location"))
	}
	if req.URL.RawQuery != "" {
		t.Fatalf("callback query was not cleared: %q", req.URL.RawQuery)
	}
	if fake.lastOIDC.State != state || fake.lastOIDC.Code != "code-value" || fake.lastOIDC.FlowCookieSignature != "flow-signature" {
		t.Fatalf("callback command = %#v", fake.lastOIDC)
	}
	cookies := res.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("callback cookies = %#v", cookies)
	}
	var session, cleared *http.Cookie
	for _, cookie := range cookies {
		if cookie.Name == SessionCookieName {
			session = cookie
		}
		if cookie.Name == externalAuthCookieName(state) {
			cleared = cookie
		}
	}
	if session == nil || session.Value != "session-secret" || session.Path != "/" || !session.HttpOnly || session.SameSite != http.SameSiteStrictMode || session.MaxAge != 3600 {
		t.Fatalf("session cookie = %#v", session)
	}
	if cleared == nil || cleared.MaxAge >= 0 || cleared.Path != "/api/auth" || cleared.SameSite != http.SameSiteLaxMode {
		t.Fatalf("cleared flow cookie = %#v", cleared)
	}
}

func TestExternalAuthCallbackRejectsDuplicateAndOverlongQuery(t *testing.T) {
	for _, tc := range []struct{ name, query string }{
		{"duplicate state", "state=one&state=two&code=ok"},
		{"overlong state", "state=" + strings.Repeat("s", 513) + "&code=ok"},
		{"duplicate code", "state=" + strings.Repeat("s", 32) + "&code=a&code=b"},
		{"overlong code", "state=" + strings.Repeat("s", 32) + "&code=" + strings.Repeat("c", 16385)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &externalAuthControllerFake{}
			router := newExternalRouter(fake, false)
			req := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?"+tc.query, nil)
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != http.StatusFound || !strings.Contains(res.Header().Get("Location"), "error_code=invalid_state") {
				t.Fatalf("response = %d %q", res.Code, res.Header().Get("Location"))
			}
			if req.URL.RawQuery != "" {
				t.Fatalf("query = %q", req.URL.RawQuery)
			}
		})
	}
}

func TestExternalAuthFailureUsesWhitelistAndAccessDenied(t *testing.T) {
	fake := &externalAuthControllerFake{startErr: domain.Wrap(domain.KindUnavailable, "secret code must never leak", errors.New("transport detail"))}
	router := newExternalRouter(fake, false)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/auth/oidc/login", nil))
	location := res.Header().Get("Location")
	if strings.Contains(location, "secret") || !strings.Contains(location, "error_code=provider_error") {
		t.Fatalf("failure location = %q", location)
	}

	fake = &externalAuthControllerFake{}
	router = newExternalRouter(fake, false)
	state := strings.Repeat("s", 32)
	res = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/auth/oidc/callback?state="+url.QueryEscape(state)+"&error=access_denied", nil)
	req.AddCookie(&http.Cookie{Name: externalAuthCookieName(state), Value: "sig"})
	router.ServeHTTP(res, req)
	if !strings.Contains(res.Header().Get("Location"), "error_code=access_denied") {
		t.Fatalf("access denied location = %q", res.Header().Get("Location"))
	}
}

func TestExternalAuthCallbackMissingCookieDoesNotCallService(t *testing.T) {
	fake := &externalAuthControllerFake{}
	router := newExternalRouter(fake, false)
	state := strings.Repeat("s", 32)
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/auth/cas/callback?state="+state+"&ticket=ticket", nil))
	if !strings.Contains(res.Header().Get("Location"), "error_code=invalid_state") {
		t.Fatalf("location = %q", res.Header().Get("Location"))
	}
	if fake.lastCAS.State != "" {
		t.Fatalf("service called with %#v", fake.lastCAS)
	}
	if cookies := res.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != externalAuthCookieName(state) || cookies[0].MaxAge >= 0 {
		t.Fatalf("cleanup cookie = %#v", cookies)
	}
}

func TestExternalAuthControllerHelpers(t *testing.T) {
	if got, ok := singleQueryValue(ginTestContext("?x=a&x=b"), "x", 10); ok || got != "" {
		t.Fatalf("duplicate helper = %q, %v", got, ok)
	}
	if len(externalAuthCookieName(strings.Repeat("s", 32))) != len("oneimg-auth-flow-")+16 {
		t.Fatal("cookie name length")
	}
}

func TestExternalAuthFailureWhitelistIncludesTokenExchange(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	externalAuthFailure(c, "oidc", "token_exchange_failed")
	if recorder.Code != http.StatusFound || !strings.Contains(recorder.Header().Get("Location"), "error_code=token_exchange_failed") {
		t.Fatalf("failure redirect = %d %q", recorder.Code, recorder.Header().Get("Location"))
	}
}

func TestExternalAuthErrorMapping(t *testing.T) {
	controller := NewExternalAuthController(&externalAuthControllerFake{}, time.Hour, false)
	tests := []struct {
		name, provider, stage, message string
		kind                           domain.Kind
		want                           string
	}{
		{name: "oidc token exchange", provider: "oidc", stage: "callback", kind: domain.KindUnauthorized, message: "token exchange failed", want: "token_exchange_failed"},
		{name: "oidc claims", provider: "oidc", stage: "callback", kind: domain.KindUnauthorized, message: "claims invalid", want: "authentication_failed"},
		{name: "forbidden auto provision", provider: "oidc", stage: "callback", kind: domain.KindForbidden, message: "自动创建用户未启用", want: "account_error"},
		{name: "disabled account", provider: "oidc", stage: "callback", kind: domain.KindUnauthorized, message: "该账户已禁用", want: "account_error"},
		{name: "config changed", provider: "oidc", stage: "callback", kind: domain.KindUnauthorized, message: "OIDC 配置已变更", want: "not_configured"},
		{name: "cas ticket", provider: "cas", stage: "callback", kind: domain.KindUnauthorized, message: "CAS 票据无效", want: "invalid_ticket"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := controller.externalErrorCode(tt.provider, tt.stage, domain.Wrap(tt.kind, tt.message, nil))
			if got != tt.want {
				t.Fatalf("externalErrorCode() = %q, want %q", got, tt.want)
			}
		})
	}
}

func ginTestContext(raw string) *gin.Context {
	req := httptest.NewRequest(http.MethodGet, "/"+raw, nil)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = req
	return c
}
