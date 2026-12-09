package domain

import "time"

// APICredential is the site-wide API credential. TokenHash is the lowercase
// SHA256 digest of the raw token; the raw token is never stored. A nil
// ExpiresAt means the credential does not expire.
type APICredential struct {
	OwnerID    int
	TokenHash  string
	Scopes     string
	ExpiresAt  *time.Time
	ExpirySpec string
	CreatedAt  time.Time
}
