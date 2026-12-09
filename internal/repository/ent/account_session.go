package ent

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"
	generated "oneimg/ent"
	"oneimg/ent/session"
	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type accountSessionRepository struct{ client *generated.Client }

// NewAccountSessionRepository adapts the generated Ent session table to the
// standalone account-session port. It never exposes token material; the public
// row handle is the stored SHA-256 token hash.
func NewAccountSessionRepository(client *generated.Client) repository.AccountSessionRepository {
	return &accountSessionRepository{client: client}
}

func (r *accountSessionRepository) ListActiveByUser(ctx context.Context, userID int, now time.Time, limit int) ([]domain.AccountSession, error) {
	if userID <= 0 {
		return []domain.AccountSession{}, nil
	}
	query := r.client.Session.Query().
		Where(
			session.HasUserWith(user.IDEQ(userID)),
			session.ExpiresAtGT(now),
		).
		Order(
			session.ByCreatedAt(entsql.OrderDesc()),
			session.ByID(entsql.OrderDesc()),
		)
	if limit > 0 {
		query = query.Limit(limit)
	}
	rows, err := query.All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	items := make([]domain.AccountSession, 0, len(rows))
	for _, row := range rows {
		items = append(items, domain.AccountSession{
			ID:        row.TokenHash,
			CreatedAt: row.CreatedAt,
			ExpiresAt: row.ExpiresAt,
		})
	}
	return items, nil
}

func (r *accountSessionRepository) DeleteByIDForUser(ctx context.Context, id string, userID int) (bool, error) {
	if id == "" || userID <= 0 {
		return false, nil
	}
	affected, err := r.client.Session.Delete().
		Where(
			session.TokenHashEQ(id),
			session.HasUserWith(user.IDEQ(userID)),
		).
		Exec(ctx)
	if err != nil {
		return false, mapEntError(err)
	}
	return affected > 0, nil
}

func (r *accountSessionRepository) RevokeByUser(ctx context.Context, userID int, currentID string, now time.Time, replacementID string, replacementExpiry time.Time) error {
	return withinAuthTransaction(ctx, r.client, func(client *generated.Client) error {
		if _, err := client.User.UpdateOneID(userID).AddAuthVersion(1).Save(ctx); err != nil {
			return mapEntError(err)
		}
		if err := requireCurrentSession(ctx, client, userID, currentID, now); err != nil {
			return err
		}
		deletion := client.Session.Delete().Where(session.HasUserWith(user.IDEQ(userID)))
		if replacementID != "" {
			if err := rotateSession(ctx, client, currentID, replacementID, now, replacementExpiry); err != nil {
				return err
			}
			deletion.Where(session.TokenHashNEQ(replacementID))
		}
		_, err := deletion.Exec(ctx)
		return mapEntError(err)
	})
}
