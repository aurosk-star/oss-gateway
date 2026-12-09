//go:build integration

package ent

import (
	"context"
	"testing"

	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
)

func TestHealthRepositoryPing(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := NewHealthRepository(db).Ping(context.Background()); err != nil {
		t.Fatalf("Ping() error = %v", err)
	}
}
