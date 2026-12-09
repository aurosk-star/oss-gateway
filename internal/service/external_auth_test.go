package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type externalAuthServiceFake struct{}

func (externalAuthServiceFake) LoginSettings(context.Context) (domain.LoginSettings, error) {
	return domain.LoginSettings{}, nil
}

func (externalAuthServiceFake) StartOIDC(context.Context, ExternalStartCommand) (ExternalStartResult, error) {
	return ExternalStartResult{}, nil
}

func (externalAuthServiceFake) CompleteOIDC(context.Context, OIDCCallbackCommand) (LoginResult, error) {
	return LoginResult{}, nil
}

func (externalAuthServiceFake) StartCAS(context.Context, ExternalStartCommand) (ExternalStartResult, error) {
	return ExternalStartResult{}, nil
}

func (externalAuthServiceFake) CompleteCAS(context.Context, CASCallbackCommand) (LoginResult, error) {
	return LoginResult{}, nil
}

var _ ExternalAuthService = externalAuthServiceFake{}

func TestExternalAuthServicePortContracts(t *testing.T) {
	settings := domain.LoginSettings{
		PowVerify:       true,
		Tourist:         true,
		StartRegister:   true,
		OIDCEnabled:     true,
		OIDCDisplayName: "OpenID Connect",
		CASEnabled:      true,
		CASDisplayName:  "CAS",
	}
	if !settings.PowVerify || !settings.Tourist || !settings.StartRegister || !settings.OIDCEnabled || settings.OIDCDisplayName == "" || !settings.CASEnabled || settings.CASDisplayName == "" {
		t.Fatalf("domain.LoginSettings fields must be available: %#v", settings)
	}

	start := ExternalStartCommand{ClientIP: "192.0.2.1"}
	if start.ClientIP == "" {
		t.Fatal("ExternalStartCommand.ClientIP must be available")
	}

	expiresAt := time.Unix(123, 0)
	result := ExternalStartResult{
		RedirectURL:         "https://issuer.example/login",
		State:               "state",
		FlowCookieSignature: "signature",
		ExpiresAt:           expiresAt,
	}
	if result.RedirectURL == "" || result.State == "" || result.FlowCookieSignature == "" || !result.ExpiresAt.Equal(expiresAt) {
		t.Fatalf("ExternalStartResult fields must be available: %#v", result)
	}

	oidc := OIDCCallbackCommand{
		State:               "state",
		Code:                "code",
		ProviderError:       "access_denied",
		FlowCookieSignature: "signature",
	}
	if oidc.State == "" || oidc.Code == "" || oidc.ProviderError == "" || oidc.FlowCookieSignature == "" {
		t.Fatalf("OIDCCallbackCommand fields must be available: %#v", oidc)
	}

	cas := CASCallbackCommand{State: "state", Ticket: "ticket", FlowCookieSignature: "signature"}
	if cas.State == "" || cas.Ticket == "" || cas.FlowCookieSignature == "" {
		t.Fatalf("CASCallbackCommand fields must be available: %#v", cas)
	}
}

func TestProviderErrorPreservesSafeOIDCTokenExchangeClass(t *testing.T) {
	for _, message := range []string{"OIDC token exchange failed", "OIDC token response did not contain an ID token", "OIDC token 交换失败"} {
		err := providerError(domain.Wrap(domain.KindUnauthorized, message, nil), "OIDC 身份验证失败")
		if err == nil || !domain.IsKind(err, domain.KindUnauthorized) || err.Error() != "OIDC token exchange failed" {
			t.Fatalf("providerError(%q) = %v, want sanitized token exchange classification", message, err)
		}
	}
	claimsErr := providerError(domain.Wrap(domain.KindUnauthorized, "OIDC claims are invalid", nil), "OIDC 身份验证失败")
	if claimsErr == nil || claimsErr.Error() != "OIDC 身份验证失败" {
		t.Fatalf("providerError(claims) = %v, want generic authentication failure", claimsErr)
	}
}

type orchestrationSettingsFake struct{ value domain.AuthSettings }

func (f *orchestrationSettingsFake) Get(context.Context) (domain.AuthSettings, error) {
	return f.value, nil
}
func (f *orchestrationSettingsFake) Save(_ context.Context, value domain.AuthSettings) error {
	f.value = value
	return nil
}

type orchestrationFlowFake struct {
	flows      map[string]domain.ExternalAuthFlow
	consumeErr error
}

func (f *orchestrationFlowFake) Save(_ context.Context, flow domain.ExternalAuthFlow) error {
	if f.flows == nil {
		f.flows = map[string]domain.ExternalAuthFlow{}
	}
	if _, exists := f.flows[flow.StateHash]; exists {
		return domain.Wrap(domain.KindConflict, "duplicate", nil)
	}
	f.flows[flow.StateHash] = flow
	return nil
}
func (f *orchestrationFlowFake) Consume(_ context.Context, hash, provider string) (domain.ExternalAuthFlow, error) {
	if f.consumeErr != nil {
		return domain.ExternalAuthFlow{}, f.consumeErr
	}
	flow, ok := f.flows[hash]
	if !ok || flow.Provider != provider || !flow.ExpiresAt.After(time.Unix(100, 0)) {
		return domain.ExternalAuthFlow{}, domain.Wrap(domain.KindNotFound, "missing", nil)
	}
	delete(f.flows, hash)
	return flow, nil
}
func (f *orchestrationFlowFake) DeleteExpired(context.Context, time.Time) error { return nil }

type orchestrationTokenFake struct{ next int }

func (f *orchestrationTokenFake) Generate(_ int) (string, error) {
	f.next++
	return strings.Repeat(string(rune('a'+f.next)), 40), nil
}

type orchestrationSignerFake struct{}

func (orchestrationSignerFake) Sign(state string) string { return "sig:" + state }
func (orchestrationSignerFake) Verify(state, signature string) bool {
	return signature == "sig:"+state
}

type orchestrationLimiterFake struct{ allowed bool }

func (f orchestrationLimiterFake) Allow(string, string) bool { return f.allowed }

type orchestrationCipherFake struct {
	secret string
	err    error
}

func (f orchestrationCipherFake) Encrypt(value string) (string, error) { return value, nil }
func (f orchestrationCipherFake) Decrypt(string) (string, error)       { return f.secret, f.err }

type orchestrationOIDCFake struct {
	config OIDCConfig
	flow   OIDCFlow
	called bool
}

func (f *orchestrationOIDCFake) AuthorizationURL(_ context.Context, config OIDCConfig, flow OIDCFlow) (string, error) {
	f.config, f.flow, f.called = config, flow, true
	return "https://issuer.example/authorize?state=" + flow.State, nil
}
func (f *orchestrationOIDCFake) Exchange(context.Context, OIDCConfig, OIDCFlow, string) (domain.ExternalIdentityProfile, error) {
	return domain.ExternalIdentityProfile{}, errors.New("not used")
}

type orchestrationCASFake struct {
	config CASConfig
	called bool
}

func (f *orchestrationCASFake) LoginURL(config CASConfig) (string, error) {
	f.config, f.called = config, true
	return "https://cas.example/login?service=" + config.ServiceURL, nil
}
func (f *orchestrationCASFake) ValidateTicket(context.Context, CASConfig, string) (domain.ExternalIdentityProfile, error) {
	return domain.ExternalIdentityProfile{}, errors.New("not used")
}

func TestExternalAuthServiceLoginSettingsAndStartOIDC(t *testing.T) {
	settings := &orchestrationSettingsFake{value: domain.AuthSettings{
		PowVerify: true, Tourist: true, StartRegister: true, OIDCEnable: true,
		OIDCIssuer: "https://issuer.example", OIDCClientID: "client", OIDCClientSecretCiphertext: "cipher",
		OIDCRedirectURL: "https://app.example/api/auth/oidc/callback", OIDCScopes: []string{"openid", "profile", "openid"}, OIDCUsernameClaim: "preferred_username",
		OIDCDisplayName: "OIDC Provider", CASEnable: true, CASServerURL: "https://cas.example", CASServiceURL: "https://app.example/api/auth/cas/callback",
	}}
	flowRepo := &orchestrationFlowFake{}
	oidc := &orchestrationOIDCFake{}
	clock := func() time.Time { return time.Unix(100, 0) }
	tokens := &orchestrationTokenFake{}
	svc := NewExternalAuthService(ExternalAuthServiceDeps{
		AuthSettingsRepository: settings, ExternalAuthFlowRepository: flowRepo, OIDCProvider: oidc,
		SecretCipher: orchestrationCipherFake{secret: "client-secret"}, ExternalTokenSource: tokens,
		FlowCookieSigner: orchestrationSignerFake{}, ExternalAuthRateLimiter: orchestrationLimiterFake{allowed: true}, Now: clock,
	})
	public, err := svc.LoginSettings(context.Background())
	if err != nil || !public.OIDCEnabled || !public.CASEnabled || public.OIDCDisplayName != "OIDC Provider" {
		t.Fatalf("LoginSettings() = %#v, %v", public, err)
	}
	started, err := svc.StartOIDC(context.Background(), ExternalStartCommand{ClientIP: "192.0.2.1"})
	if err != nil {
		t.Fatalf("StartOIDC() error = %v", err)
	}
	if len(started.State) < 32 || started.FlowCookieSignature != "sig:"+started.State || !oidc.called {
		t.Fatalf("StartOIDC() = %#v, called=%v", started, oidc.called)
	}
	sum := sha256.Sum256([]byte(started.State))
	if _, ok := flowRepo.flows[hex.EncodeToString(sum[:])]; !ok {
		t.Fatalf("flow repository does not contain state hash; keys=%v", flowRepo.flows)
	}
	for _, flow := range flowRepo.flows {
		if strings.Contains(flow.StateHash, started.State) {
			t.Fatal("flow state was persisted in plaintext")
		}
	}
}

func TestExternalAuthServiceStartCASPreservesStateInService(t *testing.T) {
	settings := &orchestrationSettingsFake{value: domain.AuthSettings{
		CASEnable: true, CASServerURL: "https://cas.example/base/", CASServiceURL: "https://app.example/api/auth/cas/callback?next=%2Fhome",
	}}
	cas := &orchestrationCASFake{}
	svc := NewExternalAuthService(ExternalAuthServiceDeps{
		AuthSettingsRepository: settings, ExternalAuthFlowRepository: &orchestrationFlowFake{}, CASProvider: cas,
		ExternalTokenSource: &orchestrationTokenFake{}, FlowCookieSigner: orchestrationSignerFake{}, ExternalAuthRateLimiter: orchestrationLimiterFake{allowed: true},
		Now: func() time.Time { return time.Unix(100, 0) },
	})
	started, err := svc.StartCAS(context.Background(), ExternalStartCommand{ClientIP: "192.0.2.1"})
	if err != nil || !cas.called {
		t.Fatalf("StartCAS() = %#v, %v called=%v", started, err, cas.called)
	}
	parsedService := cas.config.ServiceURL
	if !strings.Contains(parsedService, "state=") || !strings.Contains(started.RedirectURL, "service=") {
		t.Fatalf("CAS service URL did not retain state: %q redirect=%q", parsedService, started.RedirectURL)
	}
}

func TestExternalAuthServiceConsumePreservesRepositoryFailureKind(t *testing.T) {
	flowRepo := &orchestrationFlowFake{consumeErr: domain.Wrap(domain.KindUnavailable, "database unavailable", nil)}
	svc := NewExternalAuthService(ExternalAuthServiceDeps{ExternalAuthFlowRepository: flowRepo, FlowCookieSigner: orchestrationSignerFake{}})
	state := strings.Repeat("s", 32)
	_, err := svc.CompleteOIDC(context.Background(), OIDCCallbackCommand{State: state, Code: "code", FlowCookieSignature: "sig:" + state})
	if !domain.IsKind(err, domain.KindUnavailable) {
		t.Fatalf("CompleteOIDC() error = %v, want unavailable", err)
	}
	if strings.Contains(err.Error(), "database") {
		t.Fatalf("CompleteOIDC() leaked repository detail: %v", err)
	}
}

func TestExternalAuthServiceCallbackMustMatchAppURLAndCanBeDerived(t *testing.T) {
	base := domain.AuthSettings{
		OIDCEnable: true, OIDCIssuer: "https://issuer.example", OIDCClientID: "client", OIDCClientSecretCiphertext: "cipher",
		OIDCScopes: []string{"openid"}, OIDCUsernameClaim: "preferred_username",
	}
	newService := func(settings domain.AuthSettings) (*externalAuthService, *orchestrationOIDCFake) {
		provider := &orchestrationOIDCFake{}
		return NewExternalAuthService(ExternalAuthServiceDeps{
			AuthSettingsRepository: &orchestrationSettingsFake{value: settings}, ExternalAuthFlowRepository: &orchestrationFlowFake{}, OIDCProvider: provider,
			SecretCipher: orchestrationCipherFake{secret: "secret"}, ExternalTokenSource: &orchestrationTokenFake{}, FlowCookieSigner: orchestrationSignerFake{}, ExternalAuthRateLimiter: orchestrationLimiterFake{allowed: true},
			AppURL: "https://app.example/base", Now: func() time.Time { return time.Unix(100, 0) },
		}).(*externalAuthService), provider
	}
	derivedService, derivedProvider := newService(base)
	started, err := derivedService.StartOIDC(context.Background(), ExternalStartCommand{ClientIP: "192.0.2.1"})
	if err != nil || started.RedirectURL == "" || !derivedProvider.called || derivedProvider.config.RedirectURL != "https://app.example/base/api/auth/oidc/callback" {
		t.Fatalf("derived callback = %q, err=%v called=%v", derivedProvider.config.RedirectURL, err, derivedProvider.called)
	}
	bad := base
	bad.OIDCRedirectURL = "https://evil.example/base/api/auth/oidc/callback"
	crossOriginService, crossOriginProvider := newService(bad)
	if _, err := crossOriginService.StartOIDC(context.Background(), ExternalStartCommand{ClientIP: "192.0.2.1"}); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("cross-origin callback error = %v, want validation", err)
	}
	if crossOriginProvider.called {
		t.Fatal("cross-origin callback reached provider")
	}
}

var _ repository.AuthSettingsRepository = (*orchestrationSettingsFake)(nil)
