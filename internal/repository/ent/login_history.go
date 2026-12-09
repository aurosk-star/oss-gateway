package ent

import (
	"context"
	"time"

	entsql "entgo.io/ent/dialect/sql"

	generated "oneimg/ent"
	"oneimg/ent/loginevent"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

const loginHistoryLimit = 100
const loginHistoryRetention = 30 * 24 * time.Hour

type loginHistoryRepository struct{ client *generated.Client }

func NewLoginHistoryRepository(client *generated.Client) repository.LoginHistoryRepository {
	return &loginHistoryRepository{client: client}
}

func (r *loginHistoryRepository) Record(ctx context.Context, userID int, method string, now time.Time) error {
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return mapEntError(err)
	}
	defer tx.Rollback()

	// Serialize writes for one account so insert and pruning keep a stable cap.
	if _, err := tx.User.Query().Where(func(s *entsql.Selector) {
		s.Where(entsql.EQ(s.C("id"), userID))
		s.ForUpdate()
	}).Only(ctx); err != nil {
		return mapEntError(err)
	}
	if _, err := tx.LoginEvent.Delete().Where(loginevent.CreatedAtLTE(now.Add(-loginHistoryRetention))).Exec(ctx); err != nil {
		return mapEntError(err)
	}
	if _, err := tx.LoginEvent.Create().SetUserID(userID).SetMethod(loginevent.Method(method)).SetCreatedAt(now).Save(ctx); err != nil {
		return mapEntError(err)
	}
	extra, err := tx.LoginEvent.Query().Where(loginevent.UserIDEQ(userID)).
		Order(loginevent.ByCreatedAt(entsql.OrderDesc()), loginevent.ByID(entsql.OrderDesc())).
		Offset(loginHistoryLimit).IDs(ctx)
	if err != nil {
		return mapEntError(err)
	}
	if len(extra) > 0 {
		if _, err := tx.LoginEvent.Delete().Where(loginevent.IDIn(extra...)).Exec(ctx); err != nil {
			return mapEntError(err)
		}
	}
	return mapEntError(tx.Commit())
}

func (r *loginHistoryRepository) List(ctx context.Context, userID int, now time.Time) ([]domain.LoginEvent, error) {
	rows, err := r.client.LoginEvent.Query().
		Where(loginevent.UserIDEQ(userID), loginevent.CreatedAtGT(now.Add(-loginHistoryRetention))).
		Order(loginevent.ByCreatedAt(entsql.OrderDesc()), loginevent.ByID(entsql.OrderDesc())).
		Limit(loginHistoryLimit).All(ctx)
	if err != nil {
		return nil, mapEntError(err)
	}
	events := make([]domain.LoginEvent, 0, len(rows))
	for _, event := range rows {
		events = append(events, domain.LoginEvent{Method: string(event.Method), CreatedAt: event.CreatedAt})
	}
	return events, nil
}
