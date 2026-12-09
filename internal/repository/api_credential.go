package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

// APICredentialRepository is the persistence port for the single site-wide
// API credential row.
type APICredentialRepository interface {
	Exists(context.Context) (bool, error)
	Current(context.Context) (domain.APICredential, error)
	// Rotate replaces the credential with value, invalidating the previous
	// token hash for the same owner.
	Rotate(ctx context.Context, value domain.APICredential, sessionHash string, now time.Time) error
	// FindByHash looks up the credential by its lowercase SHA256 token hash.
	FindByHash(ctx context.Context, hash string) (domain.APICredential, error)
	// UpdateExpiry changes the expiry of ownerID's credential without
	// rotating the token. now is supplied by the caller as the clock source.
	UpdateExpiry(ctx context.Context, ownerID int, expiresAt *time.Time, spec string, now time.Time) (domain.APICredential, error)
}
