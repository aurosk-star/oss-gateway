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

func TestDeleteUserKeepsDisabledExternalIdentity(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	identities := NewExternalIdentityRepository(client)
	name := "deleted-account-" + time.Now().Format("150405.000000000")
	account, err := users.Create(ctx, repository.CreateUserParams{Username: name, PasswordHash: "original", Role: domain.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	identity := repository.CreateExternalIdentityParams{UserID: account.ID, Provider: "oidc", Issuer: "https://issuer.example", Subject: name, IdentityKey: name}
	if _, err := identities.Create(ctx, identity); err != nil {
		t.Fatal(err)
	}
	if err := users.Delete(ctx, account.ID); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := users.FindByID(ctx, account.ID); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("deleted user lookup error = %v", err)
	}
	row, err := identities.FindByKey(ctx, identity.IdentityKey)
	if err != nil || !row.Disabled || row.UserID != 0 {
		t.Fatalf("deleted user's identity = %#v, %v", row, err)
	}
}

func TestAPICredentialIssueRejectsRevokedSession(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	sessions := NewSessionRepository(client)
	credentials := NewAPICredentialRepository(client)
	now := time.Now()
	name := "credential-account-" + now.Format("150405.000000000")
	account, err := users.Create(ctx, repository.CreateUserParams{Username: name, PasswordHash: "original", Role: domain.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.Create(ctx, repository.CreateSessionParams{
		TokenHash: name, ExpiresAt: now.Add(time.Hour),
		Principal: domain.Principal{UserID: account.ID, Username: account.Username, Role: account.Role},
	}); err != nil {
		t.Fatal(err)
	}
	if err := users.UpdatePassword(ctx, account.ID, "changed"); err != nil {
		t.Fatal(err)
	}
	credential := domain.APICredential{OwnerID: account.ID, TokenHash: strings.Repeat("a", 64)}
	if err := credentials.Rotate(ctx, credential, name, now); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("credential issuance after revocation = %v", err)
	}
}

func TestResetPasswordRevokesExistingSession(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	sessions := NewSessionRepository(client)
	name := "reset-account-" + time.Now().Format("150405.000000000")
	account, err := users.Create(ctx, repository.CreateUserParams{Username: name, PasswordHash: "original", Role: domain.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	params := repository.CreateSessionParams{
		TokenHash: name, ExpiresAt: time.Now().Add(time.Hour), ExpectedAuthVersion: &account.AuthVersion,
		Principal: domain.Principal{UserID: account.ID, Username: account.Username, Role: account.Role},
	}
	if err := sessions.Create(ctx, params); err != nil {
		t.Fatal(err)
	}
	if err := users.UpdatePassword(ctx, account.ID, "changed"); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindActiveByTokenHash(ctx, params.TokenHash, time.Now()); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("revoked session lookup error = %v", err)
	}
	if err := sessions.Create(ctx, params); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("session creation with stale password verification = %v", err)
	}
}

func TestAccountChangeAndRenewalRequireActiveBrowserSession(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	sessions := NewSessionRepository(client)
	lifecycle := NewAccountLifecycleRepository(client)
	name := "change-account-" + time.Now().Format("150405.000000000")
	account, err := users.Create(ctx, repository.CreateUserParams{Username: name, PasswordHash: "original", Role: domain.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	params := repository.CreateSessionParams{
		TokenHash: name, ExpiresAt: now.Add(time.Hour), ExpectedAuthVersion: &account.AuthVersion,
		Principal: domain.Principal{UserID: account.ID, Username: account.Username, Role: account.Role},
	}
	if err := sessions.Create(ctx, params); err != nil {
		t.Fatal(err)
	}
	renewed := name + "-renewed"
	if err := lifecycle.Renew(ctx, name, renewed, now, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := lifecycle.Renew(ctx, name, name+"-unused", now, now.Add(time.Hour)); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("renewal with previous token = %v", err)
	}
	change := repository.ChangeAccountParams{
		UserID: account.ID, ExpectedAuthVersion: account.AuthVersion, SessionHash: name,
		Username: name + "-changed", PasswordHash: "new-secret", Now: now,
	}
	if err := lifecycle.Change(ctx, change); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("account change with old token = %v", err)
	}
	change.SessionHash = renewed
	if err := lifecycle.Change(ctx, change); err != nil {
		t.Fatal(err)
	}
	updated, err := users.FindByID(ctx, account.ID)
	if err != nil || updated.Username != change.Username || updated.PasswordHash != change.PasswordHash {
		t.Fatalf("updated user = %#v, %v", updated, err)
	}
	if _, err := sessions.FindActiveByTokenHash(ctx, renewed, now); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("account change kept its session = %v", err)
	}
}

func TestRevokeOtherSessionsReplacesCurrentSession(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	users := NewUserRepository(client)
	sessions := NewSessionRepository(client)
	accountSessions := NewAccountSessionRepository(client)
	name := "revoke-account-" + time.Now().Format("150405.000000000")
	account, err := users.Create(ctx, repository.CreateUserParams{Username: name, PasswordHash: "original", Role: domain.RoleUser})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	params := repository.CreateSessionParams{
		ExpiresAt: now.Add(time.Hour), ExpectedAuthVersion: &account.AuthVersion,
		Principal: domain.Principal{UserID: account.ID, Username: account.Username, Role: account.Role},
	}
	for _, hash := range []string{name + "-current", name + "-other"} {
		params.TokenHash = hash
		if err := sessions.Create(ctx, params); err != nil {
			t.Fatal(err)
		}
	}
	replacement := name + "-replacement"
	if err := accountSessions.RevokeByUser(ctx, account.ID, name+"-current", now, replacement, now.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	active, err := accountSessions.ListActiveByUser(ctx, account.ID, now.Add(time.Hour), 100)
	if err != nil || len(active) != 1 || active[0].ID != replacement {
		t.Fatalf("active sessions after revocation = %#v, %v", active, err)
	}
	params.TokenHash = name + "-stale"
	if err := sessions.Create(ctx, params); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("session creation with stale account version = %v", err)
	}
	if err := accountSessions.RevokeByUser(ctx, account.ID, replacement, now, "", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindActiveByTokenHash(ctx, replacement, now); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("lookup after revoking every session = %v", err)
	}
}

func TestGlobalSessionClearRejectsEarlierLogin(t *testing.T) {
	ctx := context.Background()
	client := openExternalAuthFlowIntegrationClient(t)
	sessions := NewSessionRepository(client)
	lifecycle := NewAccountLifecycleRepository(client)
	now := time.Now()
	name := "global-clear-" + now.Format("150405.000000000")
	guest := domain.Principal{UserID: -200, Username: name, Role: domain.RoleGuest}
	epoch, err := sessions.SessionEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	previous := repository.WithSessionEpoch(ctx, epoch)
	params := repository.CreateSessionParams{TokenHash: name, Principal: guest, ExpiresAt: now.Add(time.Hour)}
	if err := sessions.Create(previous, params); err != nil {
		t.Fatal(err)
	}
	if err := lifecycle.ClearSessions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := sessions.FindActiveByTokenHash(ctx, name, now); !domain.IsKind(err, domain.KindNotFound) {
		t.Fatalf("session before clear = %v", err)
	}
	if err := sessions.Create(previous, params); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("in-flight login after clear = %v", err)
	}
	latest, err := sessions.SessionEpoch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := sessions.Create(repository.WithSessionEpoch(ctx, latest), params); err != nil {
		t.Fatalf("new login after clear = %v", err)
	}
}
