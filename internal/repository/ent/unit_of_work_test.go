//go:build integration

package ent

import (
	"context"
	"fmt"
	"testing"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

func TestUnitOfWorkCommitsUserAndExternalIdentity(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	username := "unit-of-work-commit-" + suffix
	identityKey := "unit-of-work-identity-" + suffix

	err := NewUnitOfWork(client).WithinTransaction(ctx, func(repos repository.Repositories) error {
		user, err := repos.Users.Create(ctx, repository.CreateUserParams{
			Username: username, PasswordHash: "hash", Role: domain.RoleUser,
		})
		if err != nil {
			return err
		}
		_, err = repos.ExternalIdentities.Create(ctx, repository.CreateExternalIdentityParams{
			UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-" + suffix,
			IdentityKey: identityKey, Email: "person@example.com", DisplayName: "Person",
		})
		if err != nil {
			return err
		}
		return repos.Sessions.Create(ctx, repository.CreateSessionParams{
			TokenHash: "unit-of-work-session-" + suffix,
			Principal: domain.Principal{UserID: user.ID, Username: username, Role: domain.RoleUser},
			ExpiresAt: time.Now().Add(time.Hour),
		})
	})
	if err != nil {
		t.Fatalf("WithinTransaction() error = %v", err)
	}

	users := NewUserRepository(client)
	identities := NewExternalIdentityRepository(client)
	user, err := users.FindByUsername(ctx, username)
	if err != nil {
		t.Fatalf("FindByUsername() error = %v", err)
	}
	identity, err := identities.FindByKey(ctx, identityKey)
	if err != nil {
		t.Fatalf("FindByKey() error = %v", err)
	}
	if identity.UserID != user.ID {
		t.Fatalf("identity UserID = %d, want %d", identity.UserID, user.ID)
	}
	principal, err := NewSessionRepository(client).FindActiveByTokenHash(ctx, "unit-of-work-session-"+suffix, time.Now())
	if err != nil {
		t.Fatalf("FindActiveByTokenHash() error = %v", err)
	}
	if principal.UserID != user.ID || principal.Username != username || principal.Role != domain.RoleUser {
		t.Fatalf("session principal = %#v, want user %d", principal, user.ID)
	}
}

func TestUnitOfWorkRollsBackDomainError(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	username := "unit-of-work-rollback-" + suffix
	identityKey := "unit-of-work-rollback-identity-" + suffix
	wantErr := domain.Wrap(domain.KindConflict, "identity already exists", nil)

	err := NewUnitOfWork(client).WithinTransaction(ctx, func(repos repository.Repositories) error {
		user, err := repos.Users.Create(ctx, repository.CreateUserParams{
			Username: username, PasswordHash: "hash", Role: domain.RoleUser,
		})
		if err != nil {
			return err
		}
		if _, err := repos.ExternalIdentities.Create(ctx, repository.CreateExternalIdentityParams{
			UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-" + suffix,
			IdentityKey: identityKey,
		}); err != nil {
			return err
		}
		if err := repos.Sessions.Create(ctx, repository.CreateSessionParams{
			TokenHash: "unit-of-work-rollback-session-" + suffix,
			Principal: domain.Principal{UserID: user.ID, Username: username, Role: domain.RoleUser},
			ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			return err
		}
		return wantErr
	})
	if err != wantErr || !domain.IsKind(err, domain.KindConflict) || err.Error() != wantErr.Error() {
		t.Fatalf("WithinTransaction() error = %v, want original domain error %v", err, wantErr)
	}
	if _, err := NewUserRepository(client).FindByUsername(ctx, username); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("rolled back user error = %v, want not found", err)
	}
	if _, err := NewExternalIdentityRepository(client).FindByKey(ctx, identityKey); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("rolled back identity error = %v, want not found", err)
	}
	if _, err := NewSessionRepository(client).FindActiveByTokenHash(ctx, "unit-of-work-rollback-session-"+suffix, time.Now()); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("rolled back session error = %v, want not found", err)
	}
}

func TestUnitOfWorkRepositoriesShareTransaction(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("%d", time.Now().UnixNano())
	username := "unit-of-work-shared-" + suffix
	identityKey := "unit-of-work-shared-identity-" + suffix

	err := NewUnitOfWork(client).WithinTransaction(ctx, func(repos repository.Repositories) error {
		if repos.Sessions == nil {
			return fmt.Errorf("sessions repository is nil")
		}
		user, err := repos.Users.Create(ctx, repository.CreateUserParams{
			Username: username, PasswordHash: "hash", Role: domain.RoleUser,
		})
		if err != nil {
			return err
		}
		if _, err := repos.ExternalIdentities.Create(ctx, repository.CreateExternalIdentityParams{
			UserID: user.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: "subject-" + suffix,
			IdentityKey: identityKey,
		}); err != nil {
			return err
		}
		found, err := repos.ExternalIdentities.FindByKey(ctx, identityKey)
		if err != nil {
			return err
		}
		if found.UserID != user.ID {
			return fmt.Errorf("identity user id = %d, want %d", found.UserID, user.ID)
		}
		if err := repos.Sessions.Create(ctx, repository.CreateSessionParams{
			TokenHash: "unit-of-work-shared-session-" + suffix,
			Principal: domain.Principal{UserID: user.ID, Username: username, Role: domain.RoleUser},
			ExpiresAt: time.Now().Add(time.Hour),
		}); err != nil {
			return err
		}
		principal, err := repos.Sessions.FindActiveByTokenHash(ctx, "unit-of-work-shared-session-"+suffix, time.Now())
		if err != nil {
			return err
		}
		if principal.UserID != user.ID {
			return fmt.Errorf("session user id = %d, want %d", principal.UserID, user.ID)
		}
		_, err = repos.Users.FindByID(ctx, user.ID)
		return err
	})
	if err != nil {
		t.Fatalf("WithinTransaction() error = %v", err)
	}
}

func TestUnitOfWorkNilCallbackReturnsValidation(t *testing.T) {
	client := openExternalAuthFlowIntegrationClient(t)
	err := NewUnitOfWork(client).WithinTransaction(context.Background(), nil)
	if !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("WithinTransaction(nil) error = %v, want validation", err)
	}
}
