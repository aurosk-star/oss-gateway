package identity

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"oneimg/internal/domain"
	"oneimg/internal/service"
)

func TestOIDCProviderAuthorizationURLUsesDiscoveryAndS256PKCE(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()

	config := service.OIDCConfig{
		Issuer:       provider.URL(),
		ClientID:     "client-id",
		ClientSecret: "do-not-put-this-in-url",
		RedirectURL:  "https://app.example.test/callback",
		Scopes:       "openid profile email",
	}
	flow := service.OIDCFlow{State: "state-value", Nonce: "nonce-value", CodeVerifier: "verifier-value"}
	authorizationURL, err := NewOIDCProvider().AuthorizationURL(context.Background(), config, flow)
	if err != nil {
		t.Fatalf("AuthorizationURL() error = %v", err)
	}
	parsed, err := url.Parse(authorizationURL)
	if err != nil {
		t.Fatalf("parse authorization URL: %v", err)
	}
	query := parsed.Query()
	if query.Get("response_type") != "code" || query.Get("client_id") != config.ClientID || query.Get("redirect_uri") != config.RedirectURL {
		t.Fatalf("unexpected authorization parameters: %v", query)
	}
	if query.Get("scope") != config.Scopes || query.Get("state") != flow.State || query.Get("nonce") != flow.Nonce {
		t.Fatalf("unexpected scope/state/nonce: %v", query)
	}
	wantChallenge := s256Challenge(flow.CodeVerifier)
	if query.Get("code_challenge") != wantChallenge || query.Get("code_challenge_method") != "S256" {
		t.Fatalf("unexpected PKCE parameters: %v", query)
	}
	if strings.Contains(authorizationURL, config.ClientSecret) {
		t.Fatal("authorization URL contains client secret")
	}
}

func TestOIDCProviderExchangeUsesPOSTPKCEAndReturnsProfile(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.mu.Lock()
	provider.nonce = "flow-nonce"
	provider.mu.Unlock()

	config := service.OIDCConfig{
		Issuer:        provider.URL(),
		ClientID:      "client-id",
		ClientSecret:  "client-secret",
		RedirectURL:   "https://app.example.test/callback",
		Scopes:        "openid profile email",
		UsernameClaim: "login",
	}
	flow := service.OIDCFlow{State: "state", Nonce: "flow-nonce", CodeVerifier: "persisted-verifier"}
	profile, err := NewOIDCProvider().Exchange(context.Background(), config, flow, "authorization-code")
	if err != nil {
		provider.mu.Lock()
		method, id, secret, form := provider.tokenMethod, provider.tokenClientID, provider.tokenSecret, provider.tokenForm
		provider.mu.Unlock()
		t.Fatalf("Exchange() error = %v method=%s id=%q secret=%q form=%v", err, method, id, secret, form)
	}
	if profile != (domain.ExternalIdentityProfile{
		Provider: "oidc", Issuer: config.Issuer, Subject: "subject-123", Username: "configured-user",
		Email: "user@example.test", DisplayName: "OIDC User",
	}) {
		t.Fatalf("profile = %+v", profile)
	}
	provider.mu.Lock()
	gotMethod, gotForm, gotClientID, gotSecret := provider.tokenMethod, provider.tokenForm, provider.tokenClientID, provider.tokenSecret
	provider.mu.Unlock()
	if gotMethod != http.MethodPost || gotForm.Get("code") != "authorization-code" || gotForm.Get("code_verifier") != flow.CodeVerifier || gotForm.Get("redirect_uri") != config.RedirectURL {
		t.Fatalf("unexpected token request: method=%s form=%v", gotMethod, gotForm)
	}
	if gotClientID != config.ClientID || gotSecret != config.ClientSecret {
		t.Fatalf("token credentials = %q/%q", gotClientID, gotSecret)
	}
}

func TestOIDCProviderRejectsInvalidFlowAsValidationWithoutSecrets(t *testing.T) {
	secret := "super-secret-value"
	code := "authorization-code-secret"
	provider := NewOIDCProvider()
	config := service.OIDCConfig{Issuer: "https://issuer.example.test", ClientID: "client", ClientSecret: secret, RedirectURL: "https://app.example.test/callback", Scopes: "openid"}
	_, err := provider.Exchange(context.Background(), config, service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, code)
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("Exchange() error = %v, want unavailable discovery failure", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), code) {
		t.Fatalf("error leaks sensitive values: %v", err)
	}
	_, err = provider.Exchange(context.Background(), config, service.OIDCFlow{State: "", Nonce: "nonce", CodeVerifier: "verifier"}, code)
	if err == nil || !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("missing state error = %v, want validation", err)
	}
}

func TestOIDCProviderRejectsUnsafeURLs(t *testing.T) {
	base := service.OIDCConfig{Issuer: "https://issuer.example.test", ClientID: "client", ClientSecret: "secret", RedirectURL: "https://app.example.test/callback", Scopes: "openid"}
	for _, tc := range []struct {
		name   string
		issuer string
		redir  string
	}{
		{name: "http remote issuer", issuer: "http://issuer.example.test"},
		{name: "issuer userinfo", issuer: "https://user:pass@issuer.example.test"},
		{name: "issuer query", issuer: "https://issuer.example.test?x=1"},
		{name: "issuer empty hostname", issuer: "https://:443"},
		{name: "issuer leading whitespace", issuer: " https://issuer.example.test"},
		{name: "redirect fragment", redir: "https://app.example.test/callback#fragment"},
		{name: "redirect empty fragment", redir: "https://app.example.test/callback#"},
		{name: "redirect query", redir: "https://app.example.test/callback?x=1"},
		{name: "redirect userinfo", redir: "https://user@app.example.test/callback"},
		{name: "redirect trailing whitespace", redir: "https://app.example.test/callback "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			if tc.issuer != "" {
				config.Issuer = tc.issuer
			}
			if tc.redir != "" {
				config.RedirectURL = tc.redir
			}
			_, err := NewOIDCProvider().AuthorizationURL(context.Background(), config, service.OIDCFlow{State: "s", Nonce: "n", CodeVerifier: "v"})
			if err == nil || !domain.IsKind(err, domain.KindValidation) {
				t.Fatalf("AuthorizationURL() error = %v, want validation", err)
			}
		})
	}
}

func TestOIDCProviderRejectsMissingIDTokenAsUnauthorized(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.missingIDToken = true
	config := service.OIDCConfig{Issuer: provider.URL(), ClientID: "client-id", ClientSecret: "client-secret", RedirectURL: "https://app.example.test/callback", Scopes: "openid"}
	flow := service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}
	_, err := NewOIDCProvider().Exchange(context.Background(), config, flow, "code")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("Exchange() error = %v, want unauthorized", err)
	}
	if strings.Contains(err.Error(), "code") || strings.Contains(err.Error(), "client-secret") {
		t.Fatalf("error contains sensitive value: %v", err)
	}
}

func TestOIDCProviderRejectsJWTValidationFailures(t *testing.T) {
	checks := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{name: "signature", mutate: func(claims map[string]any) { claims["__invalid_signature"] = true }},
		{name: "issuer", mutate: func(claims map[string]any) { claims["iss"] = "https://other-issuer.example.test" }},
		{name: "audience", mutate: func(claims map[string]any) { claims["aud"] = "other-client" }},
		{name: "nonce", mutate: func(claims map[string]any) { claims["nonce"] = "tampered" }},
		{name: "iat", mutate: func(claims map[string]any) { claims["iat"] = time.Now().Add(6 * time.Minute).Unix() }},
		{name: "nbf", mutate: func(claims map[string]any) { claims["nbf"] = time.Now().Add(6 * time.Minute).Unix() }},
		{name: "azp", mutate: func(claims map[string]any) { claims["aud"] = []string{"client-id", "another-client"} }},
		{name: "at_hash", mutate: func(claims map[string]any) { claims["at_hash"] = "not-the-access-token-hash" }},
	}
	for _, tc := range checks {
		t.Run(tc.name, func(t *testing.T) {
			provider := newOIDCTestServer(t)
			defer provider.Close()
			provider.claimMutator = tc.mutate
			provider.mu.Lock()
			provider.nonce = "nonce"
			provider.mu.Unlock()
			_, err := NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
			if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
				t.Fatalf("Exchange() error = %v, want unauthorized", err)
			}
		})
	}
}

func TestOIDCProviderRejectsDiscoveryAndTokenRedirects(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	config := configForIssuer(provider.URL())
	provider.discoveryStatus = http.StatusFound
	provider.discoveryLocation = provider.URL() + "/redirected"
	_, err := NewOIDCProvider().AuthorizationURL(context.Background(), config, service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"})
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("discovery redirect error = %v, want unavailable", err)
	}

	provider = newOIDCTestServer(t)
	defer provider.Close()
	provider.tokenStatus = http.StatusFound
	provider.tokenLocation = provider.URL() + "/redirected"
	provider.mu.Lock()
	provider.nonce = "nonce"
	provider.mu.Unlock()
	_, err = NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("token redirect error = %v, want unauthorized", err)
	}
}

func TestOIDCProviderRejectsOversizedDiscoveryBodyWithoutEchoingBody(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.discoveryBody = strings.Repeat("x", maxResponseBody+1)
	_, err := NewOIDCProvider().AuthorizationURL(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"})
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("oversized discovery error = %v, want unavailable", err)
	}
	if strings.Contains(err.Error(), "xxxxxxxx") {
		t.Fatalf("oversized body leaked in error: %v", err)
	}
}

func TestOIDCProviderRejectsJWKSRedirectAndNonSuccess(t *testing.T) {
	for _, status := range []int{http.StatusFound, http.StatusBadGateway} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			provider := newOIDCTestServer(t)
			defer provider.Close()
			provider.jwksStatus = status
			provider.jwksLocation = provider.URL() + "/redirected"
			provider.mu.Lock()
			provider.nonce = "nonce"
			provider.mu.Unlock()
			_, err := NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
			if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
				t.Fatalf("Exchange() error = %v, want unauthorized", err)
			}
		})
	}
}

func TestOIDCProviderClassifiesConnectionRefusedAsUnavailable(t *testing.T) {
	client := &http.Client{Transport: roundTripperFunc(func(*http.Request) (*http.Response, error) {
		return nil, &url.Error{Op: "Get", URL: "https://issuer.example.test/.well-known/openid-configuration", Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
	})}
	_, err := NewOIDCProvider(client).AuthorizationURL(context.Background(), configForIssuer("https://issuer.example.test"), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"})
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("AuthorizationURL() error = %v, want unavailable", err)
	}
}

func TestOIDCProviderClassifiesJWKSTransportFailureAsUnavailable(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.mu.Lock()
	provider.nonce = "nonce"
	provider.mu.Unlock()
	client := &http.Client{Transport: roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Path == "/jwks" {
			return nil, &url.Error{Op: "Get", URL: request.URL.String(), Err: &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}}
		}
		return http.DefaultTransport.RoundTrip(request)
	})}
	_, err := NewOIDCProvider(client).Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err == nil || !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("Exchange() error = %v, want unavailable", err)
	}
}

func TestOIDCProviderKeepsJWKSErrorBodyProtocolFailureUnauthorized(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.jwksStatus = http.StatusBadGateway
	provider.jwksBody = "connection refused"
	provider.mu.Lock()
	provider.nonce = "nonce"
	provider.mu.Unlock()
	_, err := NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("Exchange() error = %v, want unauthorized protocol failure", err)
	}
}

func TestOIDCProviderKeepsOAuth2MalformedBodyMarkerUnauthorized(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.tokenBody = "connection refused"
	_, err := NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err == nil || !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("Exchange() error = %v, want unauthorized malformed token response", err)
	}
	if isUnavailable(errors.New("oauth2: cannot parse response: connection refused")) {
		t.Fatal("oauth2 malformed-response error was classified as unavailable")
	}
}

func TestOIDCProviderCountsUnicodeProfileLengthByRunes(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.claimMutator = func(claims map[string]any) {
		claims["login"] = strings.Repeat("界", 320)
	}
	provider.mu.Lock()
	provider.nonce = "nonce"
	provider.mu.Unlock()
	config := configForIssuer(provider.URL())
	config.UsernameClaim = "login"
	profile, err := NewOIDCProvider().Exchange(context.Background(), config, service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err != nil {
		t.Fatalf("Exchange() error = %v, want valid 320-rune username", err)
	}
	if got := profile.Username; got != strings.Repeat("界", 320) {
		t.Fatalf("Username = %q, want 320-rune value", got)
	}
}

func TestOIDCProviderCountsUnicodeSubjectLengthByRunes(t *testing.T) {
	provider := newOIDCTestServer(t)
	defer provider.Close()
	provider.claimMutator = func(claims map[string]any) {
		claims["sub"] = strings.Repeat("界", 2048)
	}
	provider.mu.Lock()
	provider.nonce = "nonce"
	provider.mu.Unlock()
	profile, err := NewOIDCProvider().Exchange(context.Background(), configForIssuer(provider.URL()), service.OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}, "authorization-code")
	if err != nil {
		t.Fatalf("Exchange() error = %v, want valid 2048-rune subject", err)
	}
	if got := profile.Subject; got != strings.Repeat("界", 2048) {
		t.Fatalf("Subject rune length = %d, want 2048", utf8.RuneCountInString(got))
	}
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	if f == nil {
		return nil, errors.New("nil round tripper")
	}
	return f(request)
}

func configForIssuer(issuer string) service.OIDCConfig {
	return service.OIDCConfig{Issuer: issuer, ClientID: "client-id", ClientSecret: "client-secret", RedirectURL: "https://app.example.test/callback", Scopes: "openid"}
}

func s256Challenge(value string) string {
	sum := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

type oidcTestServer struct {
	server                                  *httptest.Server
	key                                     *rsa.PrivateKey
	mu                                      sync.Mutex
	nonce                                   string
	tokenMethod, tokenClientID, tokenSecret string
	tokenForm                               url.Values
	missingIDToken                          bool
	discoveryStatus                         int
	discoveryLocation                       string
	discoveryBody                           string
	discoveryHeader                         http.Header
	tokenStatus                             int
	tokenLocation                           string
	tokenBody                               string
	jwksStatus                              int
	jwksLocation                            string
	jwksBody                                string
	claimMutator                            func(map[string]any)
}

func newOIDCTestServer(t *testing.T) *oidcTestServer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	p := &oidcTestServer{key: key}
	p.server = httptest.NewServer(http.HandlerFunc(p.handle))
	return p
}

func (p *oidcTestServer) URL() string { return p.server.URL }
func (p *oidcTestServer) Close()      { p.server.Close() }

func (p *oidcTestServer) handle(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		for key, values := range p.discoveryHeader {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		if p.discoveryStatus != 0 {
			if p.discoveryLocation != "" {
				w.Header().Set("Location", p.discoveryLocation)
			}
			w.WriteHeader(p.discoveryStatus)
			if p.discoveryBody != "" {
				_, _ = w.Write([]byte(p.discoveryBody))
			}
			return
		}
		if p.discoveryBody != "" {
			_, _ = w.Write([]byte(p.discoveryBody))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": p.URL(), "authorization_endpoint": p.URL() + "/authorize", "token_endpoint": p.URL() + "/token", "jwks_uri": p.URL() + "/jwks"})
	case "/token":
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = r.ParseForm()
		id, secret, _ := r.BasicAuth()
		p.mu.Lock()
		p.tokenMethod, p.tokenClientID, p.tokenSecret, p.tokenForm = r.Method, id, secret, r.PostForm
		nonce, missing := p.nonce, p.missingIDToken
		p.mu.Unlock()
		if p.tokenStatus != 0 {
			if p.tokenLocation != "" {
				w.Header().Set("Location", p.tokenLocation)
			}
			w.WriteHeader(p.tokenStatus)
			return
		}
		if p.tokenBody != "" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(p.tokenBody))
			return
		}
		if missing {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "access-token"})
			return
		}
		raw, err := p.signToken(nonce)
		if err != nil {
			http.Error(w, "signing failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"access_token": "access-token", "id_token": raw, "token_type": "Bearer"})
	case "/jwks":
		if p.jwksStatus != 0 {
			if p.jwksLocation != "" {
				w.Header().Set("Location", p.jwksLocation)
			}
			w.WriteHeader(p.jwksStatus)
			if p.jwksBody != "" {
				_, _ = w.Write([]byte(p.jwksBody))
			}
			return
		}
		n := p.key.PublicKey.N.Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "test-key", "use": "sig", "alg": "RS256", "n": base64.RawURLEncoding.EncodeToString(n), "e": "AQAB"}}})
	default:
		http.NotFound(w, r)
	}
}

func (p *oidcTestServer) signToken(nonce string) (string, error) {
	claims := map[string]any{"iss": p.URL(), "sub": "subject-123", "aud": "client-id", "exp": time.Now().Add(5 * time.Minute).Unix(), "iat": time.Now().Unix(), "nonce": nonce, "login": "configured-user", "email": "user@example.test", "name": "OIDC User"}
	p.mu.Lock()
	mutator := p.claimMutator
	p.mu.Unlock()
	if mutator != nil {
		mutator(claims)
	}
	header := map[string]string{"alg": "RS256", "kid": "test-key", "typ": "JWT"}
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	unsigned := base64.RawURLEncoding.EncodeToString(h) + "." + base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(unsigned))
	signer := p.key
	if invalid, _ := claims["__invalid_signature"].(bool); invalid {
		signer, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return "", err
		}
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, signer, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

var _ service.OIDCProvider = (*OIDCProvider)(nil)
