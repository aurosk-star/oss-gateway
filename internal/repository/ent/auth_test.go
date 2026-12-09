//go:build integration

package ent

import (
	"context"
	"testing"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
	"oneimg/internal/repository"
)

func TestAuthRepositoriesPersistUsersAndSessions(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := postgres.Open(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	client := postgres.NewEntClient(db)
	defer client.Close()
	if err := postgres.EnsureSchema(context.Background(), client); err != nil {
		t.Fatal(err)
	}

	users := NewUserRepository(client)
	sessions := NewSessionRepository(client)
	username := "repo_auth_" + time.Now().Format("20060102150405.000000000")
	user, err := users.Create(context.Background(), repository.CreateUserParams{
		Username: username, PasswordHash: "hash", Role: domain.RoleAdmin,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	byName, err := users.FindByUsername(context.Background(), username)
	if err != nil || byName.ID != user.ID || byName.PasswordHash != "hash" {
		t.Fatalf("FindByUsername() = %#v, %v", byName, err)
	}
	byID, err := users.FindByID(context.Background(), user.ID)
	if err != nil || byID.Username != username {
		t.Fatalf("FindByID() = %#v, %v", byID, err)
	}
	second, err := users.Create(context.Background(), repository.CreateUserParams{
		Username: username + "_member", PasswordHash: "second-hash", Role: domain.RoleUser,
	})
	if err != nil {
		t.Fatalf("second Create() error = %v", err)
	}
	page, err := users.List(context.Background(), repository.UserListFilter{Page: 1, Limit: 10, Username: username, Role: domain.RoleUser})
	if err != nil || page.Total != 1 || len(page.Users) != 1 || page.Users[0].ID != second.ID {
		t.Fatalf("List() = %#v, %v", page, err)
	}
	if page.Users[0].CreatedAt.IsZero() || page.Users[0].UpdatedAt.IsZero() {
		t.Fatalf("timestamps = %#v", page.Users[0])
	}
	if err := users.UpdateRole(context.Background(), second.ID, domain.RoleAdmin); err != nil {
		t.Fatalf("UpdateRole() error = %v", err)
	}
	if err := users.UpdatePassword(context.Background(), second.ID, "changed-hash"); err != nil {
		t.Fatalf("UpdatePassword() error = %v", err)
	}
	if err := users.UpdateBucketPermissions(context.Background(), second.ID, []int{7, 9}); err != nil {
		t.Fatalf("UpdateBucketPermissions() error = %v", err)
	}
	updated, err := users.FindByID(context.Background(), second.ID)
	if err != nil || updated.Role != domain.RoleAdmin || updated.PasswordHash != "changed-hash" || len(updated.BucketPermissions) != 2 {
		t.Fatalf("updated user = %#v, %v", updated, err)
	}
	byIDPage, err := users.List(context.Background(), repository.UserListFilter{Page: 1, Limit: 1, ID: second.ID})
	if err != nil || byIDPage.Total != 1 || len(byIDPage.Users) != 1 {
		t.Fatalf("ID List() = %#v, %v", byIDPage, err)
	}
	if err := users.Delete(context.Background(), second.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := users.FindByID(context.Background(), second.ID); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("deleted user error = %v, want not found", err)
	}

	tokenHash := "repo-session-" + username
	expiresAt := time.Now().Add(time.Hour)
	if err := sessions.Create(context.Background(), repository.CreateSessionParams{
		TokenHash: tokenHash, Principal: domain.Principal{UserID: user.ID, Username: username, Role: domain.RoleAdmin}, ExpiresAt: expiresAt,
	}); err != nil {
		t.Fatalf("session Create() error = %v", err)
	}
	principal, err := sessions.FindActiveByTokenHash(context.Background(), tokenHash, time.Now())
	if err != nil || principal.UserID != user.ID || principal.Username != username {
		t.Fatalf("FindActiveByTokenHash() = %#v, %v", principal, err)
	}
	if err := sessions.DeleteByTokenHash(context.Background(), tokenHash); err != nil {
		t.Fatalf("DeleteByTokenHash() error = %v", err)
	}
	if _, err := sessions.FindActiveByTokenHash(context.Background(), tokenHash, time.Now()); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("deleted session error = %v, want not found", err)
	}
	if _, err := users.FindByUsername(context.Background(), "missing-user"); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("missing user error = %v, want not found", err)
	}
	if _, err := users.Create(context.Background(), repository.CreateUserParams{Username: username, PasswordHash: "hash", Role: domain.RoleUser}); !domain.IsKind(err, domain.KindConflict) {
		t.Fatalf("duplicate user error = %v, want conflict", err)
	}
	if err := sessions.Create(context.Background(), repository.CreateSessionParams{TokenHash: "expired-" + username, Principal: domain.Principal{UserID: user.ID, Username: username, Role: domain.RoleAdmin}, ExpiresAt: time.Now().Add(-time.Minute)}); err != nil {
		t.Fatalf("expired session create error = %v", err)
	}
	if _, err := sessions.FindActiveByTokenHash(context.Background(), "expired-"+username, time.Now()); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("expired session error = %v, want not found", err)
	}
	guestHash := "guest-" + username
	guest := domain.Principal{UserID: 987654, Username: "guest-fingerprint", Role: domain.RoleGuest}
	if err := sessions.Create(context.Background(), repository.CreateSessionParams{TokenHash: guestHash, Principal: guest, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatalf("guest session create error = %v", err)
	}
	loadedGuest, err := sessions.FindActiveByTokenHash(context.Background(), guestHash, time.Now())
	if err != nil || loadedGuest.UserID != guest.UserID || loadedGuest.Username != guest.Username || loadedGuest.Role != guest.Role {
		t.Fatalf("guest = %#v, %v", loadedGuest, err)
	}
}
