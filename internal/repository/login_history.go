package repository

import (
	"context"
	"time"

	"oneimg/internal/domain"
)

type LoginHistoryRepository interface {
	Record(context.Context, int, string, time.Time) error
	List(context.Context, int, time.Time) ([]domain.LoginEvent, error)
}
