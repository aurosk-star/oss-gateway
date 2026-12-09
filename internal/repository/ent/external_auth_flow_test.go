//go:build integration

package ent

import (
	"context"
	"fmt"
	"testing"
	"time"

	generated "oneimg/ent"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
)

func TestExternalAuthFlowRepositorySaveAndConsume(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	repo := NewExternalAuthFlowRepository(client)
	flow := newExternalAuthFlowForTest("consume")

	if err := repo.Save(context.Background(), flow); err != nil {
		t.Fatalf("Save() error = %v", err)
	}
	got, err := repo.Consume(context.Background(), flow.StateHash, flow.Provider)
	if err != nil {
		t.Fatalf("Consume() error = %v", err)
	}
	if got.StateHash != flow.StateHash || got.Provider != flow.Provider || got.Issuer != flow.Issuer || got.ClientID != flow.ClientID || got.Nonce != flow.Nonce || got.CodeVerifier != flow.CodeVerifier || got.CallbackURL != flow.CallbackURL || got.ServiceURL != flow.ServiceURL || !got.ExpiresAt.Equal(flow.ExpiresAt) || !got.CreatedAt.Equal(flow.CreatedAt) {
		t.Fatalf("Consume() = %#v, want %#v", got, flow)
	}
	if _, err := repo.Consume(context.Background(), flow.StateHash, flow.Provider); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("second Consume() error = %v, want not found", err)
	}
}

func TestExternalAuthFlowRepositoryRejectsExpiredAndWrongProvider(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	repo := NewExternalAuthFlowRepository(client)
	ctx := context.Background()
	expired := newExternalAuthFlowForTest("expired")
	expired.ExpiresAt = time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	if err := repo.Save(ctx, expired); err != nil {
		t.Fatalf("Save(expired) error = %v", err)
	}
	if _, err := repo.Consume(ctx, expired.StateHash, expired.Provider); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("expired Consume() error = %v, want not found", err)
	}
	future := newExternalAuthFlowForTest("provider")
	if err := repo.Save(ctx, future); err != nil {
		t.Fatalf("Save(future) error = %v", err)
	}
	if _, err := repo.Consume(ctx, future.StateHash, "other"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("wrong provider Consume() error = %v, want not found", err)
	}
	if _, err := repo.Consume(ctx, future.StateHash, future.Provider); err != nil {
		t.Fatalf("correct provider Consume() after mismatch error = %v", err)
	}
}

func TestExternalAuthFlowRepositoryDeleteExpired(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	repo := NewExternalAuthFlowRepository(client)
	ctx := context.Background()
	expired := newExternalAuthFlowForTest("delete-expired")
	expired.ExpiresAt = time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	future := newExternalAuthFlowForTest("retain-future")
	if err := repo.Save(ctx, expired); err != nil {
		t.Fatalf("Save(expired) error = %v", err)
	}
	if err := repo.Save(ctx, future); err != nil {
		t.Fatalf("Save(future) error = %v", err)
	}
	if err := repo.DeleteExpired(ctx, time.Now().UTC()); err != nil {
		t.Fatalf("DeleteExpired() error = %v", err)
	}
	if _, err := repo.Consume(ctx, expired.StateHash, expired.Provider); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("deleted flow Consume() error = %v, want not found", err)
	}
	if _, err := repo.Consume(ctx, future.StateHash, future.Provider); err != nil {
		t.Fatalf("future flow Consume() error = %v", err)
	}
}

func TestExternalAuthFlowRepositoryMapsDuplicateStateConflict(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	repo := NewExternalAuthFlowRepository(client)
	ctx := context.Background()
	first := newExternalAuthFlowForTest("duplicate")
	second := first
	second.Provider = "cas"
	if err := repo.Save(ctx, first); err != nil {
		t.Fatalf("Save(first) error = %v", err)
	}
	if err := repo.Save(ctx, second); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("Save(duplicate) error = %v, want conflict", err)
	}
}

func openExternalAuthFlowIntegrationClient(t *testing.T) *generated.Client {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := postgres.NewEntClient(db)
	t.Cleanup(func() {
		client.Close()
		db.Close()
	})
	if err := postgres.EnsureSchema(context.Background(), client); err != nil {
		t.Fatal(err)
	}
	return client
}

func newExternalAuthFlowForTest(suffix string) domain.ExternalAuthFlow {
	now := time.Now().UTC().Truncate(time.Microsecond)
	return domain.ExternalAuthFlow{
		StateHash: "flow-" + suffix + "-" + fmt.Sprint(now.UnixNano()), Provider: "oidc",
		Issuer: "https://issuer.example", ClientID: "client", Nonce: "nonce", CodeVerifier: "verifier",
		CallbackURL: "https://app.example/callback", ServiceURL: "https://app.example",
		ExpiresAt: now.Add(time.Hour), CreatedAt: now,
	}
}
