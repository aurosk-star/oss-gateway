//go:build integration

package ent

import (
	"context"
	"strings"
	"testing"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func TestExternalIdentityRepositoryCreateAndFindByKey(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	identities := NewExternalIdentityRepository(client)
	ctx := context.Background()

	user, err := users.Create(ctx, repository.CreateUserParams{
		Username: "external-identity-create-" + time.Now().Format("20060102150405.000000000"), PasswordHash: "hash", Role: domain.RoleUser,
	})
	if err != nil {
		t.Fatalf("Create user error = %v", err)
	}
	suffix := time.Now().Format("150405.000000000")
	params := repository.CreateExternalIdentityParams{
		UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-create-" + suffix, IdentityKey: "identity-key-create-" + suffix, Email: "person@example.com", DisplayName: "Person",
	}
	created, err := identities.Create(ctx, params)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if created.ID == 0 || created.UserID != user.ID || created.Provider != params.Provider || created.Issuer != params.Issuer || created.Subject != params.Subject || created.IdentityKey != params.IdentityKey || created.Email != params.Email || created.DisplayName != params.DisplayName || created.Disabled {
		t.Fatalf("Create() = %#v, want fields from %#v", created, params)
	}
	if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
		t.Fatalf("Create() timestamps = %#v", created)
	}

	found, err := identities.FindByKey(ctx, params.IdentityKey)
	if err != nil {
		t.Fatalf("FindByKey() error = %v", err)
	}
	if found.ID != created.ID || found.UserID != user.ID || found.Provider != created.Provider || found.Issuer != created.Issuer || found.Subject != created.Subject || found.IdentityKey != created.IdentityKey || found.Email != created.Email || found.DisplayName != created.DisplayName || found.Disabled != created.Disabled {
		t.Fatalf("FindByKey() = %#v, want fields from %#v", found, created)
	}
	if found.CreatedAt.IsZero() || found.UpdatedAt.IsZero() {
		t.Fatalf("FindByKey() timestamps = %#v", found)
	}
}

func TestExternalIdentityRepositoryFindByKeyMissing(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	_, err := NewExternalIdentityRepository(client).FindByKey(context.Background(), "identity-key-missing")
	if !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("FindByKey() error = %v, want not found", err)
	}
}

func TestExternalIdentityRepositoryRejectsDuplicateIdentityKeysAndSubjects(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	identities := NewExternalIdentityRepository(client)
	ctx := context.Background()
	user, err := users.Create(ctx, repository.CreateUserParams{
		Username: "external-identity-duplicate-" + time.Now().Format("20060102150405.000000000"), PasswordHash: "hash", Role: domain.RoleUser,
	})
	if err != nil {
		t.Fatalf("Create user error = %v", err)
	}
	base := repository.CreateExternalIdentityParams{UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-duplicate-" + time.Now().Format("150405.000000000"), IdentityKey: "identity-key-duplicate-" + time.Now().Format("150405.000000000")}
	if _, err := identities.Create(ctx, base); err != nil {
		t.Fatalf("Create(base) error = %v", err)
	}
	duplicateKey := base
	duplicateKey.Provider = "cas"
	duplicateKey.Subject = "subject-other"
	if _, err := identities.Create(ctx, duplicateKey); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("Create(duplicate identity key) error = %v, want conflict", err)
	}
	duplicateSubject := base
	duplicateSubject.IdentityKey = base.IdentityKey + "-other"
	if _, err := identities.Create(ctx, duplicateSubject); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("Create(duplicate provider/issuer/subject) error = %v, want conflict", err)
	}
}

func TestExternalIdentityRepositoryTouchOnlyUpdatesProfileFields(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	identities := NewExternalIdentityRepository(client)
	ctx := context.Background()
	user, err := users.Create(ctx, repository.CreateUserParams{
		Username: "external-identity-touch-" + time.Now().Format("20060102150405.000000000"), PasswordHash: "hash", Role: domain.RoleUser,
	})
	if err != nil {
		t.Fatalf("Create user error = %v", err)
	}
	params := repository.CreateExternalIdentityParams{UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-touch-" + time.Now().Format("150405.000000000"), IdentityKey: "identity-key-touch-" + time.Now().Format("150405.000000000"), Email: "old@example.com", DisplayName: "Old"}
	created, err := identities.Create(ctx, params)
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	lastLogin := time.Now().UTC().Truncate(time.Microsecond)
	if err := identities.Touch(ctx, created.ID, "new@example.com", "New", lastLogin); err != nil {
		t.Fatalf("Touch() error = %v", err)
	}
	updated, err := identities.FindByKey(ctx, params.IdentityKey)
	if err != nil {
		t.Fatalf("FindByKey() after Touch error = %v", err)
	}
	if updated.Email != "new@example.com" || updated.DisplayName != "New" || !updated.LastLoginAt.Equal(lastLogin) {
		t.Fatalf("Touch() profile = %#v", updated)
	}
	if updated.UserID != created.UserID || updated.Provider != created.Provider || updated.Issuer != created.Issuer || updated.Subject != created.Subject || updated.IdentityKey != created.IdentityKey || updated.Disabled != created.Disabled {
		t.Fatalf("Touch() changed stable identity fields: before %#v after %#v", created, updated)
	}
}

func TestExternalIdentityRepositoryCreateMissingUserDoesNotLeakDatabaseDetails(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	params := repository.CreateExternalIdentityParams{UserID: 987654321, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-missing-user", IdentityKey: "identity-key-missing-user", Email: "person@example.com", DisplayName: "Person"}
	_, err := NewExternalIdentityRepository(client).Create(context.Background(), params)
	if !domain.IsKind(err, domain.KindConflict) && !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("Create(missing user) error = %v, want conflict or not found", err)
	}
	if strings.Contains(err.Error(), params.IdentityKey) || strings.Contains(err.Error(), "external_identities") || strings.Contains(err.Error(), "foreign key") {
		t.Fatalf("Create(missing user) leaked database details: %v", err)
	}
}

func TestExternalIdentityRepositoryTouchMissing(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	if err := NewExternalIdentityRepository(client).Touch(context.Background(), 987654321, "", "", time.Now()); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("Touch(missing) error = %v, want not found", err)
	}
}
