package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

// AccountSessionRepository is a standalone persistence port for the browser
// account-session list and revocation flows. It intentionally stays separate
// from SessionRepository so the authentication service contracts do not grow.
type AccountSessionRepository interface {
	// ListActiveByUser returns at most limit unexpired sessions owned by userID,
	// newest first.
	ListActiveByUser(ctx context.Context, userID int, now time.Time, limit int) ([]domain.AccountSession, error)
	// DeleteByIDForUser deletes one owned session. It reports whether a row was
	// removed; expired rows are still revocable.
	DeleteByIDForUser(ctx context.Context, id string, userID int) (bool, error)
	// RevokeByUser invalidates the account's sessions and optionally rotates
	// the active current session using replacementID and replacementExpiry.
	RevokeByUser(ctx context.Context, userID int, currentID string, now time.Time, replacementID string, replacementExpiry time.Time) error
}
