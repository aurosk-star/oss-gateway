//go:build integration

package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"oneimg/ent/externalauthflow"
	"oneimg/ent/externalidentity"
	"oneimg/ent/session"
	cryptoadapter "oneimg/internal/adapter/crypto"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	entrepository "oneimg/internal/repository/ent"
)

func TestAppExternalLoginRejectsCallbackReplay(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.AppURL = "https://gateway.example.test"
	application, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := application.Close(); err != nil {
			t.Error(err)
		}
	})
	client := application.entClient
	repo := entrepository.NewAuthSettingsRepository(client)
	original, err := repo.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := repo.Save(ctx, original); err != nil {
			t.Errorf("restore authentication settings: %v", err)
		}
	})

	for _, provider := range []string{"oidc", "cas"} {
		t.Run(provider, func(t *testing.T) {
			startPath := "/api/auth/" + provider + "/login"
			callbackPath := "/api/auth/" + provider + "/callback"
			callbackURL := cfg.AppURL + callbackPath
			username := "app-" + provider + "-" + strconv.FormatInt(time.Now().UnixNano(), 36)
			settings := original
			var issuer, subject, credentialName, credentialValue string
			var providerCalls *atomic.Int32
			var callbackQuery func(*url.URL) url.Values
			if provider == "oidc" {
				const clientID = "gateway-client"
				const secret = "test-gateway-client-secret"
				credentialName, credentialValue = "code", "local-authorization-code"
				subject = "oidc-test-subject"
				server, authorize, calls := appOIDCTestProvider(t, callbackURL, clientID, secret, credentialValue, subject, username)
				issuer, providerCalls, callbackQuery = server.URL, calls, authorize
				settings.OIDCEnable = true
				settings.OIDCIssuer = issuer
				settings.OIDCClientID = clientID
				settings.OIDCClientSecretCiphertext, err = cryptoadapter.NewAESGCMCipher(cfg.ConfigSecret).Encrypt(secret)
				if err != nil {
					t.Fatal(err)
				}
				settings.OIDCRedirectURL = callbackURL
				settings.OIDCScopes = []string{"openid", "profile"}
				settings.OIDCUsernameClaim = "preferred_username"
				settings.OIDCAutoProvision = true
				settings.OIDCSuperAdminUsername = ""
			} else {
				credentialName, credentialValue = "ticket", "ST-local-service-ticket"
				subject = username
				server, authorize, calls := appCASTestProvider(t, callbackURL, credentialValue, username)
				issuer, providerCalls, callbackQuery = server.URL+"/cas", calls, authorize
				settings.CASEnable = true
				settings.CASServerURL = issuer
				settings.CASServiceURL = callbackURL
				settings.CASAutoProvision = true
				settings.CASSuperAdminUsername = ""
			}
			if err := repo.Save(ctx, settings); err != nil {
				t.Fatal(err)
			}

			binding := client.ExternalIdentity.Query().Where(externalidentity.ProviderEQ(provider), externalidentity.IssuerEQ(issuer), externalidentity.SubjectEQ(subject))
			t.Cleanup(func() {
				identity, err := binding.Clone().Only(ctx)
				if err != nil {
					return // An incomplete login has no persisted binding to clean up.
				}
				user, err := identity.QueryUser().Only(ctx)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := client.Session.Delete().Where(session.PrincipalIDEQ(user.ID)).Exec(ctx); err != nil {
					t.Error(err)
				}
				if err := client.ExternalIdentity.DeleteOne(identity).Exec(ctx); err != nil {
					t.Error(err)
				}
				if err := client.User.DeleteOne(user).Exec(ctx); err != nil {
					t.Error(err)
				}
			})

			handler := application.Handler()
			start := performAppRequest(t, handler, http.MethodGet, startPath, "", nil)
			location := appExternalRedirect(t, start)
			if !strings.HasPrefix(location.String(), issuer+"/") {
				t.Fatalf("provider redirect = %q, want %s", location, issuer)
			}
			cookies := start.Result().Cookies()
			if len(cookies) != 1 || !strings.HasPrefix(cookies[0].Name, "oneimg-auth-flow-") || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteLaxMode || cookies[0].Path != "/api/auth" {
				t.Fatalf("unexpected flow cookies: %v", cookies)
			}
			flowCookie := cookies[0]
			query := callbackQuery(location)
			state := query.Get("state")
			if state == "" || query.Get(credentialName) != credentialValue {
				t.Fatal("callback URL lacks state or provider credential")
			}
			stateHash := sha256.Sum256([]byte(state))
			flow := externalauthflow.StateHashEQ(hex.EncodeToString(stateHash[:]))
			t.Cleanup(func() {
				if _, err := client.ExternalAuthFlow.Delete().Where(flow).Exec(ctx); err != nil {
					t.Error(err)
				}
			})
			callbackRequest := callbackPath + "?" + query.Encode()
			callback := performAppRequest(t, handler, http.MethodGet, callbackRequest, "", flowCookie)
			location = appExternalRedirect(t, callback)
			if location.String() != "/login?external_login=success&provider="+provider {
				t.Fatalf("success redirect = %q", location)
			}
			var sessionCookie *http.Cookie
			var flowCookieCleared bool
			for _, cookie := range callback.Result().Cookies() {
				switch cookie.Name {
				case "oneimg-session":
					sessionCookie = cookie
				case flowCookie.Name:
					flowCookieCleared = cookie.MaxAge < 0
				}
			}
			if sessionCookie == nil || sessionCookie.Value == "" || !sessionCookie.HttpOnly || !sessionCookie.Secure || !flowCookieCleared {
				t.Fatal("successful callback did not replace the flow cookie with a secure session")
			}
			status := performAppRequest(t, handler, http.MethodGet, "/api/user/status", "", sessionCookie)
			var body struct {
				Data struct {
					UserID   int    `json:"user_id"`
					Username string `json:"username"`
					Role     int    `json:"user_role"`
				} `json:"data"`
			}
			if err := json.Unmarshal(status.Body.Bytes(), &body); err != nil || status.Code != http.StatusOK || body.Data.Username != username || body.Data.Role != domain.RoleUser || body.Data.UserID <= 0 {
				t.Fatalf("authenticated status = %d %s, error = %v", status.Code, status.Body, err)
			}
			identity, err := binding.WithUser().Only(ctx)
			if err != nil || identity.Edges.User == nil || identity.Edges.User.ID != body.Data.UserID {
				t.Fatalf("external identity was not bound to the authenticated user: %v", err)
			}

			// Submit the original signed cookie with the same provider credential.
			// The stored flow must prevent a second provider request and session.
			replay := performAppRequest(t, handler, http.MethodGet, callbackRequest, "", flowCookie)
			location = appExternalRedirect(t, replay)
			if location.String() != "/login?error_code=invalid_state&external_login=error&provider="+provider {
				t.Fatalf("replay redirect = %q", location)
			}
			for _, cookie := range replay.Result().Cookies() {
				if cookie.Name == sessionCookie.Name {
					t.Fatal("callback replay wrote a session cookie")
				}
			}
			if calls := providerCalls.Load(); calls != 1 {
				t.Fatalf("provider received %d credential requests, want 1", calls)
			}
			if count, err := client.Session.Query().Where(session.PrincipalIDEQ(body.Data.UserID)).Count(ctx); err != nil || count != 1 {
				t.Fatalf("persisted session count = %d, want 1, error = %v", count, err)
			}
			if exists, err := client.ExternalAuthFlow.Query().Where(flow).Exist(ctx); err != nil || exists {
				t.Fatalf("callback flow remains in PostgreSQL: exists = %v, error = %v", exists, err)
			}
		})
	}
}

func appExternalRedirect(t *testing.T, response *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	location, err := response.Result().Location()
	if response.Code != http.StatusFound || err != nil {
		t.Fatalf("redirect = %d %s, error = %v", response.Code, response.Body, err)
	}
	return location
}

func appOIDCTestProvider(t *testing.T, callbackURL, clientID, secret, code, subject, username string) (*httptest.Server, func(*url.URL) url.Values, *atomic.Int32) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithHeader("kid", "gateway-test"))
	if err != nil {
		t.Fatal(err)
	}
	type authorization struct{ nonce, challenge string }
	var started atomic.Pointer[authorization]
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		issuer := "http://" + r.Host
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/authorize", "token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys"})
		case "/keys":
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "gateway-test", Algorithm: string(jose.RS256), Use: "sig"}}})
		case "/token":
			calls.Add(1)
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid token request", http.StatusBadRequest)
				return
			}
			id, password, authenticated := r.BasicAuth()
			flow := started.Load()
			verifierHash := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
			if r.Method != http.MethodPost || !authenticated || id != clientID || password != secret || r.PostForm.Get("code") != code || r.PostForm.Get("redirect_uri") != callbackURL || flow == nil || base64.RawURLEncoding.EncodeToString(verifierHash[:]) != flow.challenge {
				t.Error("OIDC provider received invalid token request")
				http.Error(w, "invalid token request", http.StatusBadRequest)
				return
			}
			now := time.Now()
			claims, _ := json.Marshal(map[string]any{"iss": issuer, "sub": subject, "aud": clientID, "nonce": flow.nonce, "iat": now.Unix(), "exp": now.Add(time.Minute).Unix(), "preferred_username": username})
			signed, err := signer.Sign(claims)
			if err != nil {
				t.Error(err)
				http.Error(w, "signing failed", http.StatusInternalServerError)
				return
			}
			idToken, err := signed.CompactSerialize()
			if err != nil {
				t.Error(err)
				http.Error(w, "serialization failed", http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "local-access-token", "token_type": "Bearer", "id_token": idToken})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, func(location *url.URL) url.Values {
		query := location.Query()
		flow := &authorization{nonce: query.Get("nonce"), challenge: query.Get("code_challenge")}
		if location.Path != "/authorize" || query.Get("redirect_uri") != callbackURL || query.Get("client_id") != clientID || query.Get("code_challenge_method") != "S256" || flow.nonce == "" || flow.challenge == "" {
			t.Fatalf("invalid OIDC authorization redirect: %q", location)
		}
		started.Store(flow)
		return url.Values{"state": {query.Get("state")}, "code": {code}}
	}, &calls
}

func appCASTestProvider(t *testing.T, callbackURL, ticket, username string) (*httptest.Server, func(*url.URL) url.Values, *atomic.Int32) {
	t.Helper()
	var serviceURL atomic.Pointer[string]
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		service := serviceURL.Load()
		if r.Method != http.MethodGet || r.URL.Path != "/cas/p3/serviceValidate" || service == nil || r.URL.Query().Get("service") != *service || r.URL.Query().Get("ticket") != ticket {
			t.Error("CAS server received invalid service validation request")
			http.Error(w, "invalid validation request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		_, _ = io.WriteString(w, `<cas:serviceResponse xmlns:cas="http://www.yale.edu/tp/cas"><cas:authenticationSuccess><cas:user>`+username+`</cas:user></cas:authenticationSuccess></cas:serviceResponse>`)
	}))
	t.Cleanup(server.Close)
	return server, func(location *url.URL) url.Values {
		service := location.Query().Get("service")
		callback, err := url.Parse(service)
		if location.Path != "/cas/login" || err != nil || !strings.HasPrefix(service, callbackURL+"?state=") {
			t.Fatalf("invalid CAS login redirect: %q", location)
		}
		serviceURL.Store(&service)
		query := callback.Query()
		query.Set("ticket", ticket)
		return query
	}, &calls
}
