package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/service"
)

type authServiceFake struct {
	loginResult service.LoginResult
	loginErr    error
	principal   domain.Principal
	authErr     error
	logoutToken string
	settings    domain.AuthSettings
}

type externalAuthSettingsFake struct {
	settings domain.LoginSettings
	err      error
	calls    int
}

func (f *externalAuthSettingsFake) LoginSettings(context.Context) (domain.LoginSettings, error) {
	f.calls++
	return f.settings, f.err
}
func (f *externalAuthSettingsFake) StartOIDC(context.Context, service.ExternalStartCommand) (service.ExternalStartResult, error) {
	return service.ExternalStartResult{}, nil
}
func (f *externalAuthSettingsFake) CompleteOIDC(context.Context, service.OIDCCallbackCommand) (service.LoginResult, error) {
	return service.LoginResult{}, nil
}
func (f *externalAuthSettingsFake) StartCAS(context.Context, service.ExternalStartCommand) (service.ExternalStartResult, error) {
	return service.ExternalStartResult{}, nil
}
func (f *externalAuthSettingsFake) CompleteCAS(context.Context, service.CASCallbackCommand) (service.LoginResult, error) {
	return service.LoginResult{}, nil
}

var _ service.ExternalAuthService = (*externalAuthSettingsFake)(nil)

func (f *authServiceFake) EnsureDefaultAdmin(context.Context, string, string) error { return nil }
func (f *authServiceFake) Login(context.Context, service.LoginCommand) (service.LoginResult, error) {
	return f.loginResult, f.loginErr
}
func (f *authServiceFake) LoginGuest(context.Context, string) (service.LoginResult, error) {
	return f.loginResult, f.loginErr
}
func (f *authServiceFake) Register(context.Context, service.RegisterCommand) (domain.User, error) {
	return f.loginResult.User, f.loginErr
}
func (f *authServiceFake) LoginSettings(context.Context) (domain.AuthSettings, error) {
	return f.settings, nil
}
func (f *authServiceFake) AuthenticateAPI(context.Context, string) (domain.Principal, error) {
	return f.principal, f.authErr
}
func (f *authServiceFake) Authenticate(context.Context, string) (domain.Principal, error) {
	return f.principal, f.authErr
}
func (f *authServiceFake) Logout(_ context.Context, token string) error {
	f.logoutToken = token
	return nil
}

func authRouter(fake *authServiceFake) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	NewAuthController(fake, time.Hour, false).Register(router.Group("/api"))
	return router
}

func TestAuthControllerLoginSetsCookieAndCompatibleUser(t *testing.T) {
	fake := &authServiceFake{loginResult: service.LoginResult{Token: "raw-token", User: domain.User{ID: 1, Username: "admin", Role: domain.RoleAdmin}}}
	request := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"admin","password":"secret"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	authRouter(fake).ServeHTTP(response, request)
	if response.Code != http.StatusOK || len(response.Result().Cookies()) != 1 {
		t.Fatalf("status=%d cookies=%v", response.Code, response.Result().Cookies())
	}
	if cookie := response.Result().Cookies()[0]; cookie.Name != SessionCookieName || cookie.Value != "raw-token" || !cookie.HttpOnly {
		t.Fatalf("cookie = %#v", cookie)
	}
	var body struct {
		Code int `json:"code"`
		Data struct {
			Token json.RawMessage `json:"token"`
			User  struct {
				ID       int    `json:"id"`
				Role     int    `json:"role"`
				Username string `json:"username"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Code != 200 || body.Data.User.Username != "admin" || body.Data.Token != nil || strings.Contains(response.Body.String(), "raw-token") {
		t.Fatalf("body=%s err=%v", response.Body.String(), err)
	}
}

func TestAuthControllerStatusAndLogout(t *testing.T) {
	fake := &authServiceFake{principal: domain.Principal{UserID: 1, Username: "admin", Role: domain.RoleAdmin}}
	statusRequest := httptest.NewRequest(http.MethodGet, "/api/user/status", nil)
	statusRequest.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "raw-token"})
	statusResponse := httptest.NewRecorder()
	authRouter(fake).ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"logged_in":true`) || !strings.Contains(statusResponse.Body.String(), `"user_role":1`) {
		t.Fatalf("status response = %d %s", statusResponse.Code, statusResponse.Body.String())
	}
	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	logoutRequest.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "raw-token"})
	logoutResponse := httptest.NewRecorder()
	authRouter(fake).ServeHTTP(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusOK || fake.logoutToken != "raw-token" || logoutResponse.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("logout = %d token=%q cookies=%v", logoutResponse.Code, fake.logoutToken, logoutResponse.Result().Cookies())
	}
}

func TestAuthControllerStatusRejectsMissingCookie(t *testing.T) {
	response := httptest.NewRecorder()
	authRouter(&authServiceFake{authErr: domain.Wrap(domain.KindUnauthorized, "用户未登录", nil)}).ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/user/status", nil))
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", response.Code)
	}
}

func TestAuthControllerRegisterAndLoginSettings(t *testing.T) {
	fake := &authServiceFake{settings: domain.AuthSettings{Tourist: true, StartRegister: true}}
	router := authRouter(fake)
	registerRequest := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(`{"username":"new-user","password":"secret1"}`))
	registerRequest.Header.Set("Content-Type", "application/json")
	registerResponse := httptest.NewRecorder()
	router.ServeHTTP(registerResponse, registerRequest)
	if registerResponse.Code != http.StatusOK {
		t.Fatalf("register status = %d", registerResponse.Code)
	}
	settingsResponse := httptest.NewRecorder()
	router.ServeHTTP(settingsResponse, httptest.NewRequest(http.MethodGet, "/api/settings/login", nil))
	if settingsResponse.Code != http.StatusOK || !strings.Contains(settingsResponse.Body.String(), `"tourist":true`) || !strings.Contains(settingsResponse.Body.String(), `"start_register":true`) {
		t.Fatalf("settings = %d %s", settingsResponse.Code, settingsResponse.Body.String())
	}
}

func TestAuthControllerRequiresConfiguredVerification(t *testing.T) {
	fake := &authServiceFake{settings: domain.AuthSettings{VerifyMethod: "cappow", Tourist: true, StartRegister: true}}
	router := authRouter(fake)
	for _, request := range []struct{ path, body string }{
		{"/api/login", `{"username":"admin","password":"secret","capToken":"unverified"}`},
		{"/api/login", `{"action":"guest"}`},
		{"/api/register", `{"username":"new-user","password":"password"}`},
	} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodPost, request.path, strings.NewReader(request.body)))
		if response.Code != http.StatusForbidden || len(response.Result().Cookies()) != 0 {
			t.Errorf("%s = %d %s, cookies=%v", request.path, response.Code, response.Body, response.Result().Cookies())
		}
	}
}

func TestAuthControllerGuestLoginUsesFingerprint(t *testing.T) {
	fake := &authServiceFake{loginResult: service.LoginResult{Token: "guest-token", User: domain.User{ID: 99, Role: domain.RoleGuest, Username: "fingerprint"}}, settings: domain.AuthSettings{Tourist: true}}
	request := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"username":"guest","password":"ignored","touristFingerprint":"fingerprint"}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	authRouter(fake).ServeHTTP(response, request)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"role":2`) {
		t.Fatalf("guest = %d %s", response.Code, response.Body.String())
	}
	if cookies := response.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != SessionCookieName || cookies[0].Value != "guest-token" || !cookies[0].HttpOnly {
		t.Fatalf("guest cookies = %v", cookies)
	}
	if strings.Contains(response.Body.String(), `"token"`) || strings.Contains(response.Body.String(), "guest-token") {
		t.Fatalf("guest response exposes session token: %s", response.Body.String())
	}
}

func TestAuthControllerLoginSettingsUsesExternalAuthService(t *testing.T) {
	fake := &authServiceFake{settings: domain.AuthSettings{Tourist: false, StartRegister: false}}
	external := &externalAuthSettingsFake{settings: domain.LoginSettings{
		PowVerify: true, Tourist: true, StartRegister: true,
		OIDCEnabled: true, OIDCDisplayName: "企业 OIDC",
		CASEnabled: true, CASDisplayName: "企业 CAS",
	}}
	router := gin.New()
	NewAuthControllerWithExternalAuth(fake, external, time.Hour, false).Register(router.Group("/api"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/login", nil))
	if response.Code != http.StatusOK || external.calls != 1 {
		t.Fatalf("settings status=%d calls=%d body=%s", response.Code, external.calls, response.Body.String())
	}
	for _, want := range []string{`"pow_verify":true`, `"tourist":true`, `"start_register":true`, `"oidc_enabled":true`, `"oidc_display_name":"企业 OIDC"`, `"cas_enabled":true`, `"cas_display_name":"企业 CAS"`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Fatalf("settings missing %s: %s", want, response.Body.String())
		}
	}
}

func TestDemoLoginSettingsHideUnavailableRegistrationAndExternalLogin(t *testing.T) {
	fake := &authServiceFake{settings: domain.AuthSettings{StartRegister: true, Tourist: true}}
	external := &externalAuthSettingsFake{settings: domain.LoginSettings{
		StartRegister: true, Tourist: true, OIDCEnabled: true, CASEnabled: true,
	}}
	router := gin.New()
	if err := ConfigureDeployment(router, config.Config{DemoMode: true}); err != nil {
		t.Fatal(err)
	}
	NewAuthControllerWithExternalAuth(fake, external, time.Hour, false).Register(router.Group("/api"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/login", nil))
	if response.Code != http.StatusOK {
		t.Fatalf("login settings = %d %s", response.Code, response.Body.String())
	}
	for _, want := range []string{`"demo_read_only":true`, `"start_register":false`, `"oidc_enabled":false`, `"cas_enabled":false`, `"tourist":true`} {
		if !strings.Contains(response.Body.String(), want) {
			t.Fatalf("settings missing %s: %s", want, response.Body.String())
		}
	}
}

func TestAuthControllerLoginSettingsExternalErrorUsesRespondError(t *testing.T) {
	fake := &authServiceFake{}
	external := &externalAuthSettingsFake{err: domain.Wrap(domain.KindUnavailable, "external settings unavailable", nil)}
	router := gin.New()
	NewAuthControllerWithExternalAuth(fake, external, time.Hour, false).Register(router.Group("/api"))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/settings/login", nil))
	if response.Code != http.StatusServiceUnavailable || external.calls != 1 {
		t.Fatalf("settings status=%d calls=%d body=%s", response.Code, external.calls, response.Body.String())
	}
}
