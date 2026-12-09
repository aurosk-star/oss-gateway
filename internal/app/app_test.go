//go:build integration

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	authadapter "oneimg/internal/adapter/auth"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	entrepository "oneimg/internal/repository/ent"
)

func TestAppComposesHealthEndpoint(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	defer application.Close()
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	application.Handler().ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	var body struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Code != 200 {
		t.Fatalf("code = %d, want 200", body.Code)
	}
}

func TestAppServesPublicSEOSettings(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	responses := make(chan *httptest.ResponseRecorder, 8)
	for range cap(responses) {
		go func() {
			responses <- performAppRequest(t, application.Handler(), http.MethodGet, "/api/settings/seo", "", nil)
		}()
	}
	for range cap(responses) {
		response := <-responses
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"seo_title":"对象港"`) {
			t.Errorf("SEO settings response = %d %s", response.Code, response.Body.String())
		}
	}
	count, err := application.entClient.SiteSetting.Query().Count(context.Background())
	if err != nil || count != 1 {
		t.Fatalf("SEO settings rows = %d, want 1, error = %v", count, err)
	}
}

func TestAppManagesBrowserSessions(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	handler := application.Handler()
	current := loginCookie(t, handler, "admin", "123456")
	other := loginCookie(t, handler, "admin", "123456")
	list := performAppRequest(t, handler, http.MethodGet, "/api/account/sessions", "", current)
	if list.Code != http.StatusOK || list.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("list sessions = %d %s", list.Code, list.Body)
	}
	var envelope struct {
		Data []struct {
			ID      string `json:"id"`
			Current bool   `json:"current"`
		} `json:"data"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	tokenSource := authadapter.RandomTokenSource{}
	currentID, otherID := tokenSource.Hash(current.Value), tokenSource.Hash(other.Value)
	foundCurrent, foundOther := false, false
	for _, item := range envelope.Data {
		foundCurrent = foundCurrent || item.ID == currentID && item.Current
		foundOther = foundOther || item.ID == otherID && !item.Current
	}
	if !foundCurrent || !foundOther || bytes.Contains(list.Body.Bytes(), []byte(current.Value)) {
		t.Fatal("session list must expose handles and mark the current session without exposing its token")
	}
	bulkTarget := loginCookie(t, handler, "admin", "123456")
	for _, check := range []struct {
		method, path, body string
		cookie             *http.Cookie
		status             int
	}{
		{http.MethodDelete, "/api/account/sessions/" + currentID, "", current, http.StatusBadRequest},
		{http.MethodDelete, "/api/account/sessions/" + otherID, "", current, http.StatusOK},
		{http.MethodGet, "/api/user/status", "", other, http.StatusUnauthorized},
		{http.MethodPost, "/api/account/sessions/revoke", `{"scope":"others"}`, current, http.StatusOK},
		{http.MethodGet, "/api/user/status", "", bulkTarget, http.StatusUnauthorized},
	} {
		response := performAppRequest(t, handler, check.method, check.path, check.body, check.cookie)
		if response.Code != check.status {
			t.Fatalf("%s %s = %d, want %d: %s", check.method, check.path, response.Code, check.status, response.Body)
		}
		if check.body == `{"scope":"others"}` {
			cookies := response.Result().Cookies()
			if len(cookies) != 1 || cookies[0].Value == "" || cookies[0].Value == current.Value {
				t.Fatal("revoke others must rotate the current session")
			}
			rotated := cookies[0]
			for _, status := range []struct {
				cookie *http.Cookie
				want   int
			}{{current, http.StatusUnauthorized}, {rotated, http.StatusOK}} {
				got := performAppRequest(t, handler, http.MethodGet, "/api/user/status", "", status.cookie)
				if got.Code != status.want {
					t.Fatalf("session status = %d, want %d", got.Code, status.want)
				}
			}
			revoked := performAppRequest(t, handler, http.MethodPost, "/api/account/sessions/revoke", `{"scope":"all"}`, rotated)
			if revoked.Code != http.StatusOK {
				t.Fatalf("revoke all = %d", revoked.Code)
			}
			status := performAppRequest(t, handler, http.MethodGet, "/api/user/status", "", rotated)
			if status.Code != http.StatusUnauthorized {
				t.Fatalf("revoked session status = %d", status.Code)
			}
		}
	}
}

func TestAppComposesPasswordSessionFlow(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	loginResponse := httptest.NewRecorder()
	loginRequest := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"admin","password":"123456"}`))
	loginRequest.Header.Set("Content-Type", "application/json")
	application.Handler().ServeHTTP(loginResponse, loginRequest)
	if loginResponse.Code != http.StatusOK {
		t.Fatalf("login status = %d body=%s", loginResponse.Code, loginResponse.Body.String())
	}
	cookies := loginResponse.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value == "" {
		t.Fatalf("login cookies = %#v", cookies)
	}

	statusRequest := httptest.NewRequest(http.MethodGet, "/api/user/status", nil)
	statusRequest.AddCookie(cookies[0])
	statusResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(statusResponse, statusRequest)
	if statusResponse.Code != http.StatusOK || !strings.Contains(statusResponse.Body.String(), `"username":"admin"`) {
		t.Fatalf("status = %d body=%s", statusResponse.Code, statusResponse.Body.String())
	}

	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/logout", nil)
	logoutRequest.AddCookie(cookies[0])
	logoutResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusOK {
		t.Fatalf("logout status = %d body=%s", logoutResponse.Code, logoutResponse.Body.String())
	}

	afterLogoutRequest := httptest.NewRequest(http.MethodGet, "/api/user/status", nil)
	afterLogoutRequest.AddCookie(cookies[0])
	afterLogoutResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(afterLogoutResponse, afterLogoutRequest)
	if afterLogoutResponse.Code != http.StatusUnauthorized {
		t.Fatalf("after logout status = %d, want 401", afterLogoutResponse.Code)
	}
}

func TestAppComposesRegistrationGuestAndAPIToken(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	if err := postgres.EnsureSchema(context.Background(), client); err != nil {
		t.Fatal(err)
	}
	settingsRepository := entrepository.NewAuthSettingsRepository(client)
	settings, err := settingsRepository.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	settings.StartRegister = true
	settings.Tourist = true
	settings.StartAPI = true
	settings.APITokenHash, err = (&authadapter.BcryptHasher{}).Hash("api-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := settingsRepository.Save(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	client.Close()
	db.Close()

	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	registeredUsername := "compat-user-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	registerRequest := httptest.NewRequest(http.MethodPost, "/api/register", bytes.NewBufferString(`{"username":"`+registeredUsername+`","password":"secret123"}`))
	registerRequest.Header.Set("Content-Type", "application/json")
	registerResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(registerResponse, registerRequest)
	if registerResponse.Code != http.StatusOK {
		t.Fatalf("register = %d %s", registerResponse.Code, registerResponse.Body.String())
	}

	guestRequest := httptest.NewRequest(http.MethodPost, "/api/login", bytes.NewBufferString(`{"username":"guest","password":"ignored","touristFingerprint":"compat-fingerprint"}`))
	guestRequest.Header.Set("Content-Type", "application/json")
	guestResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(guestResponse, guestRequest)
	if guestResponse.Code != http.StatusOK || !strings.Contains(guestResponse.Body.String(), `"role":2`) {
		t.Fatalf("guest = %d %s", guestResponse.Code, guestResponse.Body.String())
	}
	guestCookies := guestResponse.Result().Cookies()
	if len(guestCookies) != 2 || guestCookies[0].Name != "oneimg-session" || guestCookies[1].Name != "oneimg-guest" || !guestCookies[1].HttpOnly || guestCookies[1].SameSite != http.SameSiteLaxMode {
		t.Fatal("guest sign-in must issue independent HTTP-only identity and session cookies")
	}
	if status := performAppRequest(t, application.Handler(), http.MethodGet, "/api/user/status", "", guestCookies[0]); status.Code != http.StatusUnauthorized {
		t.Fatalf("guest without recovery cookie status = %d", status.Code)
	}
	recovered := performAppRequest(t, application.Handler(), http.MethodPost, "/api/login", `{"action":"guest"}`, guestCookies[1])
	if recovered.Code != http.StatusOK || !strings.Contains(recovered.Body.String(), `"guest_recovered":true`) || recovered.Body.String() == guestResponse.Body.String() {
		t.Fatalf("guest recovery = %d %s", recovered.Code, recovered.Body.String())
	}
	var oldGuest, recoveredGuest struct {
		Data struct {
			User struct {
				ID       int    `json:"id"`
				Username string `json:"username"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(guestResponse.Body.Bytes(), &oldGuest); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(recovered.Body.Bytes(), &recoveredGuest); err != nil {
		t.Fatal(err)
	}
	if oldGuest.Data.User.ID >= 0 || oldGuest.Data.User.Username == "compat-fingerprint" || recoveredGuest != oldGuest {
		t.Fatal("guest recovery must preserve the persisted owner and ignore the public fingerprint")
	}

	apiStatusRequest := httptest.NewRequest(http.MethodGet, "/api/user/status", nil)
	apiStatusRequest.Header.Set("Authorization", "oneimg_token=api-secret")
	apiStatusResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(apiStatusResponse, apiStatusRequest)
	if apiStatusResponse.Code != http.StatusOK || !strings.Contains(apiStatusResponse.Body.String(), `"user_role":3`) {
		t.Fatalf("api status = %d %s", apiStatusResponse.Code, apiStatusResponse.Body.String())
	}
	admin := loginCookie(t, application.Handler(), "admin", "123456")
	issue := performAppRequest(t, application.Handler(), http.MethodPost, "/api/settings/regenerate", `{"expiry":"5m"}`, admin)
	var issued struct {
		Data struct {
			Token string `json:"api_token"`
		} `json:"data"`
	}
	if err := json.Unmarshal(issue.Body.Bytes(), &issued); issue.Code != http.StatusOK || err != nil || !strings.HasPrefix(issued.Data.Token, "oi_") {
		t.Fatalf("issue API credentials returned status %d and decode error %v", issue.Code, err)
	}
	requestWithToken := func(path string) int {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+issued.Data.Token)
		response := httptest.NewRecorder()
		application.Handler().ServeHTTP(response, req)
		return response.Code
	}
	if code := requestWithToken("/api/user/status"); code != 200 {
		t.Fatalf("new credential status = %d", code)
	}
	legacyResponse := httptest.NewRecorder()
	application.Handler().ServeHTTP(legacyResponse, apiStatusRequest.Clone(context.Background()))
	if legacyResponse.Code != http.StatusUnauthorized {
		t.Fatalf("legacy credential remained active after issuance: %d", legacyResponse.Code)
	}
	if code := requestWithToken("/api/users"); code == 200 {
		t.Fatal("API credentials must not grant browser administrator access")
	}
	updated := performAppRequest(t, application.Handler(), http.MethodPost, "/api/settings/api-credential/expiry", `{"expiry":"permanent"}`, admin)
	if updated.Code != 200 || !strings.Contains(updated.Body.String(), `"never_expires":true`) || strings.Contains(updated.Body.String(), `"api_token"`) {
		t.Fatalf("API credential update returned status %d or unexpected metadata", updated.Code)
	}
	if code := requestWithToken("/api/user/status"); code != 200 {
		t.Fatalf("credential failed after expiry change: %d", code)
	}
	rotated := performAppRequest(t, application.Handler(), http.MethodPost, "/api/settings/regenerate", "", admin)
	if rotated.Code != 200 {
		t.Fatalf("credential rotation status = %d", rotated.Code)
	}
	if code := requestWithToken("/api/user/status"); code != 401 {
		t.Fatalf("old credential remained usable: %d", code)
	}
}

func TestAppComposesUserManagementFlow(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()

	adminCookie := loginCookie(t, application.Handler(), "admin", "123456")
	username := "managed_" + time.Now().Format("150405000000000")
	createResponse := performAppRequest(t, application.Handler(), http.MethodPost, "/api/users/Add", `{"username":"`+username+`","password":"secret123","role":3}`, adminCookie)
	if createResponse.Code != http.StatusOK {
		t.Fatalf("create = %d %s", createResponse.Code, createResponse.Body.String())
	}
	var created struct {
		Data struct {
			ID int `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(createResponse.Body.Bytes(), &created); err != nil || created.Data.ID < 2 {
		t.Fatalf("create body = %s err=%v", createResponse.Body.String(), err)
	}

	memberCookie := loginCookie(t, application.Handler(), username, "secret123")
	forbidden := performAppRequest(t, application.Handler(), http.MethodGet, "/api/users", "", memberCookie)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("member users status = %d body=%s", forbidden.Code, forbidden.Body.String())
	}
	logout := performAppRequest(t, application.Handler(), http.MethodPost, "/api/logout", "", memberCookie)
	if logout.Code != http.StatusOK {
		t.Fatalf("member logout = %d %s", logout.Code, logout.Body.String())
	}

	list := performAppRequest(t, application.Handler(), http.MethodGet, "/api/users?username="+username, "", adminCookie)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), username) {
		t.Fatalf("list = %d %s", list.Code, list.Body.String())
	}
	role := performAppRequest(t, application.Handler(), http.MethodPost, "/api/users/updateRole", `{"id":`+strconv.Itoa(created.Data.ID)+`,"role":1}`, adminCookie)
	if role.Code != http.StatusOK {
		t.Fatalf("role = %d %s", role.Code, role.Body.String())
	}
	permission := performAppRequest(t, application.Handler(), http.MethodPost, "/api/users/updatePermission/"+strconv.Itoa(created.Data.ID), `{"permission":[4,4,9]}`, adminCookie)
	if permission.Code != http.StatusOK {
		t.Fatalf("permission = %d %s", permission.Code, permission.Body.String())
	}
	reset := performAppRequest(t, application.Handler(), http.MethodPost, "/api/users/resetPassword/"+strconv.Itoa(created.Data.ID), "", adminCookie)
	if reset.Code != http.StatusOK || !strings.Contains(reset.Body.String(), `"new_password":"`) {
		t.Fatalf("reset = %d %s", reset.Code, reset.Body.String())
	}
	deleted := performAppRequest(t, application.Handler(), http.MethodDelete, "/api/users/"+strconv.Itoa(created.Data.ID), "", adminCookie)
	if deleted.Code != http.StatusOK {
		t.Fatalf("delete = %d %s", deleted.Code, deleted.Body.String())
	}
}

func TestAppComposesExternalAuthSettingsAndSafeRoutes(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}

	// Keep the shared integration database isolated by restoring the singleton
	// settings after this test. Only provider fields are changed.
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	if err := postgres.EnsureSchema(context.Background(), client); err != nil {
		client.Close()
		db.Close()
		t.Fatal(err)
	}
	settingsRepository := entrepository.NewAuthSettingsRepository(client)
	original, err := settingsRepository.Get(context.Background())
	if err != nil {
		client.Close()
		db.Close()
		t.Fatal(err)
	}
	defer func() {
		_ = settingsRepository.Save(context.Background(), original)
		_ = client.Close()
		_ = db.Close()
	}()

	// Start with a fully disabled configuration and verify the public settings
	// plus all four routes are present and fail with bounded redirects.
	disabled := original
	disabled.OIDCEnable = false
	disabled.OIDCIssuer = ""
	disabled.OIDCClientID = ""
	disabled.OIDCClientSecretCiphertext = ""
	disabled.OIDCRedirectURL = ""
	disabled.OIDCScopes = nil
	disabled.OIDCUsernameClaim = ""
	disabled.OIDCDisplayName = ""
	disabled.CASEnable = false
	disabled.CASServerURL = ""
	disabled.CASServiceURL = ""
	disabled.CASDisplayName = ""
	if err := settingsRepository.Save(context.Background(), disabled); err != nil {
		t.Fatal(err)
	}

	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}

	settingsResponse := performAppRequest(t, application.Handler(), http.MethodGet, "/api/settings/login", "", nil)
	if settingsResponse.Code != http.StatusOK {
		t.Fatalf("login settings = %d %s", settingsResponse.Code, settingsResponse.Body.String())
	}
	for _, want := range []string{`"oidc_enabled":false`, `"cas_enabled":false`} {
		if !strings.Contains(settingsResponse.Body.String(), want) {
			t.Fatalf("login settings missing %s: %s", want, settingsResponse.Body.String())
		}
	}

	assertExternalRedirect := func(path, provider, code string) {
		t.Helper()
		response := performAppRequest(t, application.Handler(), http.MethodGet, path, "", nil)
		if response.Code != http.StatusFound {
			t.Fatalf("%s status = %d body=%s", path, response.Code, response.Body.String())
		}
		location := response.Header().Get("Location")
		if !strings.HasPrefix(location, "/login?") || !strings.Contains(location, "external_login=error") || !strings.Contains(location, "provider="+provider) || !strings.Contains(location, "error_code="+code) {
			t.Fatalf("%s location = %q", path, location)
		}
		query, err := url.Parse(location)
		if err != nil {
			t.Fatalf("%s invalid location %q: %v", path, location, err)
		}
		if strings.Contains(location, cfg.ConfigSecret) || query.Query().Get("ticket") != "" || query.Query().Get("code") != "" {
			t.Fatalf("%s leaked sensitive query data: %q", path, location)
		}
	}
	assertExternalRedirect("/api/auth/oidc/login", "oidc", "not_configured")
	assertExternalRedirect("/api/auth/oidc/callback", "oidc", "invalid_state")
	assertExternalRedirect("/api/auth/cas/login", "cas", "not_configured")
	assertExternalRedirect("/api/auth/cas/callback", "cas", "invalid_state")
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}

	// Enabled-but-incomplete settings must still short-circuit before any
	// provider network call and expose only the same safe redirect error.
	incomplete := disabled
	incomplete.OIDCEnable = true
	incomplete.OIDCClientID = "client-id"
	incomplete.OIDCUsernameClaim = "sub"
	incomplete.CASEnable = true
	if err := settingsRepository.Save(context.Background(), incomplete); err != nil {
		t.Fatal(err)
	}
	application, err = New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	assertExternalRedirect = func(path, provider, code string) {
		t.Helper()
		response := performAppRequest(t, application.Handler(), http.MethodGet, path, "", nil)
		if response.Code != http.StatusFound {
			t.Fatalf("%s status = %d body=%s", path, response.Code, response.Body.String())
		}
		location := response.Header().Get("Location")
		if !strings.HasPrefix(location, "/login?") || !strings.Contains(location, "external_login=error") || !strings.Contains(location, "provider="+provider) || !strings.Contains(location, "error_code="+code) {
			t.Fatalf("%s location = %q", path, location)
		}
		if strings.Contains(location, cfg.ConfigSecret) || strings.Contains(location, "client-id") {
			t.Fatalf("%s leaked configuration data: %q", path, location)
		}
	}
	assertExternalRedirect("/api/auth/oidc/login", "oidc", "not_configured")
	assertExternalRedirect("/api/auth/cas/login", "cas", "not_configured")
	if err := application.Close(); err != nil {
		t.Fatal(err)
	}
}

func loginCookie(t *testing.T, handler http.Handler, username, password string) *http.Cookie {
	t.Helper()
	response := performAppRequest(t, handler, http.MethodPost, "/api/login", `{"username":"`+username+`","password":"`+password+`"}`, nil)
	if response.Code != http.StatusOK || len(response.Result().Cookies()) == 0 {
		t.Fatalf("login %q = %d %s", username, response.Code, response.Body.String())
	}
	return response.Result().Cookies()[0]
}

func performAppRequest(t *testing.T, handler http.Handler, method, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
