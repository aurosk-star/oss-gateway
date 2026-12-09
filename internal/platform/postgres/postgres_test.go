//go:build integration

package postgres

import (
	"context"
	"testing"
	"time"

	"oneimg/internal/platform/config"
)

func TestOpenAndCreateEntClient(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, cfg)
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer db.Close()
	client := NewEntClient(db)
	defer client.Close()
	if err := EnsureSchema(ctx, client); err != nil {
		t.Fatalf("EnsureSchema() error = %v", err)
	}
	if _, err := client.User.Query().Count(ctx); err != nil {
		t.Fatalf("User.Query().Count() error = %v", err)
	}
}
