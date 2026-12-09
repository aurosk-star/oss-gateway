package ent

import (
	"context"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/externalidentity"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type externalIdentityRepository struct{ client *generated.Client }

// NewExternalIdentityRepository creates an Ent-backed external identity repository.
func NewExternalIdentityRepository(client *generated.Client) repository.ExternalIdentityRepository {
	return &externalIdentityRepository{client: client}
}

func (r *externalIdentityRepository) FindByKey(ctx context.Context, identityKey string) (domain.ExternalIdentity, error) {
	value, err := r.client.ExternalIdentity.Query().
		Where(externalidentity.IdentityKeyEQ(identityKey)).
		WithUser().
		Only(ctx)
	if err != nil {
		return domain.ExternalIdentity{}, mapEntError(err)
	}
	if value.Edges.User == nil {
		if value.Disabled {
			return mapExternalIdentity(value, 0), nil
		}
		return domain.ExternalIdentity{}, domain.Wrap(domain.KindInternal, "external identity user is missing", nil)
	}
	return mapExternalIdentity(value, value.Edges.User.ID), nil
}

func (r *externalIdentityRepository) Create(ctx context.Context, params repository.CreateExternalIdentityParams) (domain.ExternalIdentity, error) {
	value, err := r.client.ExternalIdentity.Create().
		SetUserID(params.UserID).
		SetProvider(params.Provider).
		SetIssuer(params.Issuer).
		SetSubject(params.Subject).
		SetIdentityKey(params.IdentityKey).
		SetEmail(params.Email).
		SetDisplayName(params.DisplayName).
		Save(ctx)
	if err != nil {
		return domain.ExternalIdentity{}, mapEntError(err)
	}
	return mapExternalIdentity(value, params.UserID), nil
}

func (r *externalIdentityRepository) Touch(ctx context.Context, id int, email, displayName string, lastLoginAt time.Time) error {
	_, err := r.client.ExternalIdentity.UpdateOneID(id).
		Where(externalidentity.DisabledEQ(false)).
		SetEmail(email).
		SetDisplayName(displayName).
		SetLastLoginAt(lastLoginAt).
		Save(ctx)
	return mapEntError(err)
}

func mapExternalIdentity(value *generated.ExternalIdentity, userID int) domain.ExternalIdentity {
	return domain.ExternalIdentity{
		ID: value.ID, UserID: userID,
		Provider: value.Provider, Issuer: value.Issuer, Subject: value.Subject, IdentityKey: value.IdentityKey,
		Disabled: value.Disabled, Email: value.Email, DisplayName: value.DisplayName,
		LastLoginAt: value.LastLoginAt, CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}
