package ent

import (
	"context"
	"database/sql"

	"oneimg/internal/repository"
)

type healthRepository struct{ db *sql.DB }

func NewHealthRepository(db *sql.DB) repository.HealthRepository {
	return &healthRepository{db: db}
}

func (r *healthRepository) Ping(ctx context.Context) error {
	return r.db.PingContext(ctx)
}
