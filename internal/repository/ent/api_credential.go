package ent

import (
	"context"
	"time"

	generated "oneimg/ent"
	"oneimg/ent/apicredential"
	"oneimg/ent/authsetting"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

// apiCredentialRowID is the primary key of the single site-wide credential row.
const apiCredentialRowID = 1

type apiCredentialRepository struct{ client *generated.Client }

// NewAPICredentialRepository creates an Ent-backed API credential repository.
func NewAPICredentialRepository(client *generated.Client) repository.APICredentialRepository {
	return &apiCredentialRepository{client: client}
}

func (r *apiCredentialRepository) Exists(ctx context.Context) (bool, error) {
	exists, err := r.client.APICredential.Query().Where(apicredential.IDEQ(apiCredentialRowID)).Exist(ctx)
	return exists, mapEntError(err)
}

func (r *apiCredentialRepository) Current(ctx context.Context) (domain.APICredential, error) {
	value, err := r.client.APICredential.Query().Where(apicredential.IDEQ(apiCredentialRowID), apicredential.RevokedEQ(false)).Only(ctx)
	if err != nil {
		return domain.APICredential{}, mapEntError(err)
	}
	return mapAPICredential(value), nil
}

func (r *apiCredentialRepository) Rotate(ctx context.Context, value domain.APICredential, sessionHash string, now time.Time) error {
	if _, err := NewAuthSettingsRepository(r.client).Get(ctx); err != nil {
		return err
	}
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		owner, err := client.User.Query().Unique(false).Where(user.IDEQ(value.OwnerID), lockForShare).Only(ctx)
		if generated.IsNotFound(err) {
			return sessionRevoked()
		}
		if err != nil {
			return mapEntError(err)
		}
		// Lock the singleton before the session, matching global revocation.
		// This also serializes the first creation of the credential row.
		if _, err := client.AuthSetting.Query().Unique(false).Where(authsetting.IDEQ(1), lockForUpdate).Only(ctx); err != nil {
			return mapEntError(err)
		}
		if err := requireCurrentSession(ctx, client, owner.ID, sessionHash, now); err != nil {
			return err
		}
		principal := domain.Principal{UserID: owner.ID, Role: owner.Role, PermissionCodes: owner.PermissionCodes}
		if !principal.CanManagePermission(domain.PermissionSettingAPI) {
			return domain.Wrap(domain.KindForbidden, "无权管理 API 凭据", nil)
		}
		return rotateAPICredential(ctx, client, value)
	})
}

func rotateAPICredential(ctx context.Context, client *generated.Client, value domain.APICredential) error {
	_, err := setAPICredentialRotation(client.APICredential.UpdateOneID(apiCredentialRowID), value).Save(ctx)
	if err == nil {
		return nil
	}
	if !generated.IsNotFound(err) {
		return mapEntError(err)
	}

	// The single row does not exist yet (first issue). Create it explicitly
	// with ID 1 so subsequent rotations keep updating the same row.
	_, err = client.APICredential.Create().
		SetID(apiCredentialRowID).
		SetOwnerID(value.OwnerID).
		SetTokenHash(value.TokenHash).
		SetScopes(value.Scopes).
		SetExpirySpec(value.ExpirySpec).
		SetRevoked(false).
		SetNillableExpiresAt(value.ExpiresAt).
		Save(ctx)
	return mapEntError(err)
}

func (r *apiCredentialRepository) FindByHash(ctx context.Context, hash string) (domain.APICredential, error) {
	value, err := r.client.APICredential.Query().
		Where(apicredential.TokenHashEQ(hash), apicredential.RevokedEQ(false)).
		Only(ctx)
	if err != nil {
		return domain.APICredential{}, mapEntError(err)
	}
	return mapAPICredential(value), nil
}

func (r *apiCredentialRepository) UpdateExpiry(ctx context.Context, ownerID int, expiresAt *time.Time, spec string, now time.Time) (domain.APICredential, error) {
	update := r.client.APICredential.UpdateOneID(apiCredentialRowID).
		Where(
			apicredential.OwnerIDEQ(ownerID),
			apicredential.RevokedEQ(false),
			apicredential.Or(
				apicredential.ExpiresAtIsNil(),
				apicredential.ExpiresAtGT(now),
			),
		).
		SetExpirySpec(spec)
	update = setAPICredentialExpiresAt(update, expiresAt)

	value, err := update.Save(ctx)
	if err == nil {
		return mapAPICredential(value), nil
	}
	if !generated.IsNotFound(err) {
		return domain.APICredential{}, mapEntError(err)
	}

	// The conditional update matched no row. Distinguish an expired
	// credential owned by the caller from a credential owned by someone else.
	current, findErr := r.client.APICredential.Query().
		Where(apicredential.OwnerIDEQ(ownerID), apicredential.RevokedEQ(false)).
		Only(ctx)
	if findErr != nil {
		return domain.APICredential{}, mapEntError(findErr)
	}
	if current.ExpiresAt != nil && !current.ExpiresAt.After(now) {
		return domain.APICredential{}, domain.Wrap(domain.KindConflict, "API credential has expired", nil)
	}
	return domain.APICredential{}, domain.Wrap(domain.KindNotFound, "API credential not found", nil)
}

func setAPICredentialRotation(update *generated.APICredentialUpdateOne, value domain.APICredential) *generated.APICredentialUpdateOne {
	update = update.
		SetOwnerID(value.OwnerID).
		SetTokenHash(value.TokenHash).
		SetScopes(value.Scopes).
		SetRevoked(false).
		SetExpirySpec(value.ExpirySpec)
	return setAPICredentialExpiresAt(update, value.ExpiresAt)
}

func setAPICredentialExpiresAt(update *generated.APICredentialUpdateOne, expiresAt *time.Time) *generated.APICredentialUpdateOne {
	if expiresAt == nil {
		return update.ClearExpiresAt()
	}
	return update.SetExpiresAt(*expiresAt)
}

func mapAPICredential(value *generated.APICredential) domain.APICredential {
	return domain.APICredential{
		OwnerID:    value.OwnerID,
		TokenHash:  value.TokenHash,
		Scopes:     value.Scopes,
		ExpiresAt:  value.ExpiresAt,
		ExpirySpec: value.ExpirySpec, CreatedAt: value.CreatedAt,
	}
}
