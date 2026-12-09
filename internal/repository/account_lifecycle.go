package repository

import (
	"context"
	"time"
)

type ChangeAccountParams struct {
	UserID              int
	ExpectedAuthVersion int
	SessionHash         string
	Username            string
	PasswordHash        string
	Now                 time.Time
}

type AccountLifecycleRepository interface {
	Change(ctx context.Context, params ChangeAccountParams) error
	Renew(ctx context.Context, oldHash, newHash string, now, expiresAt time.Time) error
	ClearSessions(ctx context.Context) error
}
