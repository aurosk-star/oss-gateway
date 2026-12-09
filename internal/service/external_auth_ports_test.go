package service

import (
	"context"
	"testing"

	"oneimg/internal/domain"
)

type oidcProviderFake struct{}

func (oidcProviderFake) AuthorizationURL(context.Context, OIDCConfig, OIDCFlow) (string, error) {
	return "https://issuer.example/authorize", nil
}

func (oidcProviderFake) Exchange(context.Context, OIDCConfig, OIDCFlow, string) (domain.ExternalIdentityProfile, error) {
	return domain.ExternalIdentityProfile{Provider: "oidc", Subject: "subject"}, nil
}

var _ OIDCProvider = oidcProviderFake{}

func TestOIDCPortDTOsAndProviderContract(t *testing.T) {
	config := OIDCConfig{
		Issuer:        "https://issuer.example",
		ClientID:      "client-id",
		ClientSecret:  "client-secret",
		RedirectURL:   "https://app.example/callback",
		Scopes:        "openid profile email",
		UsernameClaim: "preferred_username",
	}
	if config.Issuer == "" || config.ClientID == "" || config.ClientSecret == "" || config.RedirectURL == "" || config.Scopes == "" || config.UsernameClaim == "" {
		t.Fatal("OIDCConfig fields must be available")
	}

	flow := OIDCFlow{State: "state", Nonce: "nonce", CodeVerifier: "verifier"}
	if flow.State == "" || flow.Nonce == "" || flow.CodeVerifier == "" {
		t.Fatal("OIDCFlow fields must be available")
	}

	provider := oidcProviderFake{}
	url, err := provider.AuthorizationURL(context.Background(), config, flow)
	if err != nil || url == "" {
		t.Fatalf("AuthorizationURL() = %q, %v", url, err)
	}
	profile, err := provider.Exchange(context.Background(), config, flow, "code")
	if err != nil {
		t.Fatalf("Exchange() error = %v", err)
	}
	if profile.Provider != "oidc" || profile.Subject != "subject" {
		t.Fatalf("Exchange() profile = %+v", profile)
	}
}
