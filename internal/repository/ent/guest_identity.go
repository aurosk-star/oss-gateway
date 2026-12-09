package ent

import (
	"context"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/guestidentity"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type guestIdentityRepository struct{ client *generated.Client }

// NewGuestIdentityRepository creates an Ent-backed guest identity repository.
func NewGuestIdentityRepository(client *generated.Client) repository.GuestIdentityRepository {
	return &guestIdentityRepository{client: client}
}

func (r *guestIdentityRepository) Create(ctx context.Context, ownerKey, credentialHash string, expiresAt time.Time) (domain.GuestIdentity, error) {
	value, err := r.client.GuestIdentity.Create().
		SetOwnerKey(ownerKey).
		SetCredentialHash(credentialHash).
		SetExpiresAt(expiresAt).
		Save(ctx)
	if err != nil {
		return domain.GuestIdentity{}, mapEntError(err)
	}
	return mapGuestIdentity(value), nil
}

func (r *guestIdentityRepository) FindActive(ctx context.Context, credentialHash string, now time.Time) (domain.GuestIdentity, error) {
	value, err := r.client.GuestIdentity.Query().
		Where(
			guestidentity.CredentialHashEQ(credentialHash),
			guestidentity.ExpiresAtGT(now),
		).
		Only(ctx)
	if err != nil {
		return domain.GuestIdentity{}, mapEntError(err)
	}
	return mapGuestIdentity(value), nil
}

func (r *guestIdentityRepository) Extend(ctx context.Context, id int, now, expiresAt time.Time) error {
	_, err := r.client.GuestIdentity.UpdateOneID(id).
		Where(guestidentity.ExpiresAtGT(now)).
		SetExpiresAt(expiresAt).
		Save(ctx)
	return mapEntError(err)
}

func mapGuestIdentity(value *generated.GuestIdentity) domain.GuestIdentity {
	return domain.GuestIdentity{
		ID:        value.ID,
		OwnerKey:  value.OwnerKey,
		ExpiresAt: value.ExpiresAt,
	}
}
