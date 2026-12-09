package domain

import "time"

// ExternalAuthFlow tracks a short-lived external authentication handshake.
// Stable and sensitive values are represented by their hashed/encrypted forms.
type ExternalAuthFlow struct {
	StateHash, Provider, Issuer, ClientID, Nonce, CodeVerifier string
	CallbackURL, ServiceURL                                    string
	ExpiresAt, CreatedAt                                       time.Time
}

type ExternalIdentity struct {
	ID, UserID                             int
	Provider, Issuer, Subject, IdentityKey string
	Disabled                               bool
	Email, DisplayName                     string
	LastLoginAt, CreatedAt, UpdatedAt      time.Time
}

type ExternalIdentityProfile struct {
	Provider, Issuer, Subject, Username, Email, DisplayName string
}
