package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type GuestIdentityRepository interface {
	Create(ctx context.Context, ownerKey, credentialHash string, expiresAt time.Time) (domain.GuestIdentity, error)
	FindActive(ctx context.Context, credentialHash string, now time.Time) (domain.GuestIdentity, error)
	Extend(ctx context.Context, id int, now, expiresAt time.Time) error
}
