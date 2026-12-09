package service

import (
	"context"
	"testing"

	"oneimg/internal/domain"
)

type casProviderFake struct{}

func (casProviderFake) LoginURL(config CASConfig) (string, error) {
	return config.ServerURL + "/login?service=" + config.ServiceURL, nil
}

func (casProviderFake) ValidateTicket(context.Context, CASConfig, string) (domain.ExternalIdentityProfile, error) {
	return domain.ExternalIdentityProfile{Provider: "cas", Subject: "subject"}, nil
}

var _ CASProvider = casProviderFake{}

func TestCASPortDTOsAndProviderContract(t *testing.T) {
	config := CASConfig{
		ServerURL:  "https://cas.example",
		ServiceURL: "https://app.example/callback",
	}
	if config.ServerURL == "" || config.ServiceURL == "" {
		t.Fatal("CASConfig fields must be available")
	}

	provider := casProviderFake{}
	url, err := provider.LoginURL(config)
	if err != nil || url == "" {
		t.Fatalf("LoginURL() = %q, %v", url, err)
	}
	profile, err := provider.ValidateTicket(context.Background(), config, "ST-ticket")
	if err != nil {
		t.Fatalf("ValidateTicket() error = %v", err)
	}
	if profile.Provider != "cas" || profile.Subject != "subject" {
		t.Fatalf("ValidateTicket() profile = %+v", profile)
	}
}
