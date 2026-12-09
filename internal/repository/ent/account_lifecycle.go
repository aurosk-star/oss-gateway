package ent

import (
	"context"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/apicredential"
	"oneimg/ent/authsetting"
	"oneimg/ent/session"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type accountLifecycleRepository struct{ client *generated.Client }

func NewAccountLifecycleRepository(client *generated.Client) repository.AccountLifecycleRepository {
	return &accountLifecycleRepository{client: client}
}

func (r *accountLifecycleRepository) Change(ctx context.Context, params repository.ChangeAccountParams) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		update := client.User.UpdateOneID(params.UserID).
			Where(user.AuthVersionEQ(params.ExpectedAuthVersion)).
			AddAuthVersion(1)
		if params.Username != "" {
			update.SetUsername(params.Username)
		}
		if params.PasswordHash != "" {
			update.SetPasswordHash(params.PasswordHash)
		}
		if _, err := update.Save(ctx); err != nil {
			if generated.IsNotFound(err) {
				return sessionRevoked()
			}
			return mapEntError(err)
		}
		if err := revokeLegacyUserCredential(ctx, client, params.UserID); err != nil {
			return err
		}
		// The account row is now locked. Verify the session again so a concurrent
		// logout or revocation cannot authorize an account change.
		if err := requireCurrentSession(ctx, client, params.UserID, params.SessionHash, params.Now); err != nil {
			return err
		}
		return revokeUserCredentials(ctx, client, params.UserID)
	})
}

func (r *accountLifecycleRepository) Renew(ctx context.Context, oldHash, newHash string, now, expiresAt time.Time) error {
	return rotateSession(ctx, r.client, oldHash, newHash, now, expiresAt)
}

func rotateSession(ctx context.Context, client *generated.Client, oldHash, newHash string, now, expiresAt time.Time) error {
	count, err := client.Session.Update().
		Where(session.TokenHashEQ(oldHash), session.ExpiresAtGT(now)).
		SetTokenHash(newHash).
		SetExpiresAt(expiresAt).
		Save(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if count == 0 {
		return sessionRevoked()
	}
	return nil
}

func (r *accountLifecycleRepository) ClearSessions(ctx context.Context) error {
	if _, err := NewAuthSettingsRepository(r.client).Get(ctx); err != nil {
		return err
	}
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		if _, err := client.AuthSetting.UpdateOneID(1).AddSessionEpoch(1).Save(ctx); err != nil {
			return mapEntError(err)
		}
		_, err := client.Session.Delete().Exec(ctx)
		return mapEntError(err)
	})
}

func withinAuthTransaction(ctx context.Context, client *generated.Client, fn func(*generated.Client) error) error {
	tx, err := client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()
	if err := fn(tx.Client()); err != nil {
		return err
	}
	return mapEntError(tx.Commit())
}

func revokeUserCredentials(ctx context.Context, client *generated.Client, userID int) error {
	if err := deleteUserSessions(ctx, client, userID); err != nil {
		return err
	}
	_, err := client.APICredential.Update().Where(apicredential.OwnerIDEQ(userID)).SetRevoked(true).Save(ctx)
	return mapEntError(err)
}

func revokeLegacyUserCredential(ctx context.Context, client *generated.Client, userID int) error {
	if userID != domain.SuperAdminID {
		return nil
	}
	// The legacy credential resolves to the super admin.
	_, err := client.AuthSetting.Update().Where(authsetting.IDEQ(1)).SetAPITokenHash("").Save(ctx)
	return mapEntError(err)
}

func deleteUserSessions(ctx context.Context, client *generated.Client, userID int) error {
	_, err := client.Session.Delete().Where(session.HasUserWith(user.IDEQ(userID))).Exec(ctx)
	return mapEntError(err)
}

func requireCurrentSession(ctx context.Context, client *generated.Client, userID int, hash string, now time.Time) error {
	_, err := client.Session.Query().Unique(false).Where(
		session.HasUserWith(user.IDEQ(userID)),
		session.TokenHashEQ(hash),
		session.ExpiresAtGT(now),
		lockForShare,
	).Only(ctx)
	if generated.IsNotFound(err) {
		return sessionRevoked()
	}
	return mapEntError(err)
}

func lockForShare(selector *entsql.Selector) {
	if selector.Dialect() == dialect.Postgres {
		selector.ForShare()
	}
}

func lockForUpdate(selector *entsql.Selector) {
	if selector.Dialect() == dialect.Postgres {
		selector.ForUpdate()
	}
}

func sessionRevoked() error {
	return domain.Wrap(domain.KindUnauthorized, "会话已撤销，请重新登录", nil)
}
