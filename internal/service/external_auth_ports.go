package service

import (
	"context"

	"oneimg/internal/domain"
)

// OIDCConfig contains the provider configuration required for an OIDC flow.
type OIDCConfig struct {
	Issuer, ClientID, ClientSecret, RedirectURL, Scopes, UsernameClaim string
}

// OIDCFlow carries per-request state used during an OIDC authorization flow.
type OIDCFlow struct {
	State, Nonce, CodeVerifier string
}

// OIDCProvider abstracts OIDC authorization and code exchange from the service
// layer. Implementations belong in the adapter layer.
type OIDCProvider interface {
	AuthorizationURL(context.Context, OIDCConfig, OIDCFlow) (string, error)
	Exchange(context.Context, OIDCConfig, OIDCFlow, string) (domain.ExternalIdentityProfile, error)
}

// CASConfig contains the provider configuration required for a CAS flow.
type CASConfig struct {
	ServerURL, ServiceURL string
}

// CASProvider abstracts CAS authorization and ticket validation from the
// service layer. Implementations belong in the adapter layer.
type CASProvider interface {
	LoginURL(CASConfig) (string, error)
	ValidateTicket(context.Context, CASConfig, string) (domain.ExternalIdentityProfile, error)
}

type ExternalAuthRateLimiter interface {
	Allow(provider, clientIP string) bool
}

type ExternalTokenSource interface {
	Generate(size int) (string, error)
}

type FlowCookieSigner interface {
	Sign(state string) string
	Verify(state, signature string) bool
}

type SecretCipher interface {
	Encrypt(plaintext string) (string, error)
	Decrypt(ciphertext string) (string, error)
}
