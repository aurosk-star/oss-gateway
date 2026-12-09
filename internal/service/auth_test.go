package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type authUsersFake struct {
	users   []domain.User
	created []repository.CreateUserParams
}

func (f *authUsersFake) Count(context.Context) (int, error) { return len(f.users), nil }
func (f *authUsersFake) Create(_ context.Context, params repository.CreateUserParams) (domain.User, error) {
	f.created = append(f.created, params)
	user := domain.User{ID: len(f.users) + 1, Username: params.Username, PasswordHash: params.PasswordHash, Role: params.Role}
	f.users = append(f.users, user)
	return user, nil
}
func (f *authUsersFake) FindByUsername(_ context.Context, username string) (domain.User, error) {
	for _, user := range f.users {
		if user.Username == username {
			return user, nil
		}
	}
	return domain.User{}, domain.Wrap(domain.KindNotFound, "record not found", nil)
}
func (f *authUsersFake) UsernameExistsFold(_ context.Context, username string) (bool, error) {
	for _, user := range f.users {
		if strings.EqualFold(user.Username, username) {
			return true, nil
		}
	}
	return false, nil
}
func (f *authUsersFake) FindByID(_ context.Context, id int) (domain.User, error) {
	for _, user := range f.users {
		if user.ID == id {
			return user, nil
		}
	}
	return domain.User{}, domain.Wrap(domain.KindNotFound, "record not found", nil)
}
func (f *authUsersFake) List(context.Context, repository.UserListFilter) (repository.UserPage, error) {
	return repository.UserPage{Total: len(f.users), Users: f.users}, nil
}
func (f *authUsersFake) Delete(context.Context, int) error                         { return nil }
func (f *authUsersFake) UpdateRole(context.Context, int, int) error                { return nil }
func (f *authUsersFake) UpdatePassword(context.Context, int, string) error         { return nil }
func (f *authUsersFake) UpdateBucketPermissions(context.Context, int, []int) error { return nil }

type authSessionsFake struct {
	created []repository.CreateSessionParams
	active  map[string]domain.Principal
	deleted []string
}

func (f *authSessionsFake) Create(_ context.Context, params repository.CreateSessionParams) error {
	f.created = append(f.created, params)
	return nil
}
func (f *authSessionsFake) FindActiveByTokenHash(_ context.Context, tokenHash string, _ time.Time) (domain.Principal, error) {
	principal, ok := f.active[tokenHash]
	if !ok {
		return domain.Principal{}, domain.Wrap(domain.KindNotFound, "record not found", nil)
	}
	return principal, nil
}
func (f *authSessionsFake) DeleteByTokenHash(_ context.Context, tokenHash string) error {
	f.deleted = append(f.deleted, tokenHash)
	return nil
}

type authHasherFake struct{}

func (authHasherFake) Hash(value string) (string, error) { return "hash:" + value, nil }
func (authHasherFake) Compare(hash, value string) error {
	if hash != "hash:"+value {
		return errors.New("wrong password")
	}
	return nil
}

type authTokenFake struct{ next string }

func (f authTokenFake) Generate() (string, string, error) { return f.next, "hash:" + f.next, nil }
func (f authTokenFake) Hash(raw string) string            { return "hash:" + raw }

type authSettingsFake struct{ value domain.AuthSettings }

func (f *authSettingsFake) Get(context.Context) (domain.AuthSettings, error) { return f.value, nil }
func (f *authSettingsFake) Save(_ context.Context, value domain.AuthSettings) error {
	f.value = value
	return nil
}

func newAuthServiceForTest(users *authUsersFake, sessions *authSessionsFake) AuthService {
	return NewAuthService(users, sessions, &authSettingsFake{}, authHasherFake{}, authTokenFake{next: "raw-token"}, 24*time.Hour, func() time.Time { return time.Unix(100, 0) })
}

func TestAuthServiceRegistrationGuestAndAPIToken(t *testing.T) {
	users := &authUsersFake{users: []domain.User{{ID: 1, Username: "admin", PasswordHash: "hash:secret", Role: domain.RoleAdmin}}}
	sessions := &authSessionsFake{active: map[string]domain.Principal{}}
	settings := &authSettingsFake{value: domain.AuthSettings{StartRegister: true, Tourist: true, StartAPI: true, APITokenHash: "hash:api-secret"}}
	service := NewAuthService(users, sessions, settings, authHasherFake{}, authTokenFake{next: "guest-token"}, time.Hour, func() time.Time { return time.Unix(100, 0) })
	registered, err := service.Register(context.Background(), RegisterCommand{Username: "new-user", Password: "secret12"})
	if err != nil || registered.Role != domain.RoleUser {
		t.Fatalf("Register() = %#v, %v", registered, err)
	}
	guest, err := service.LoginGuest(context.Background(), "guest-fingerprint")
	if err != nil || guest.User.Role != domain.RoleGuest || sessions.created[len(sessions.created)-1].Principal.Role != domain.RoleGuest {
		t.Fatalf("LoginGuest() = %#v, %v", guest, err)
	}
	principal, err := service.AuthenticateAPI(context.Background(), "api-secret")
	if err != nil || principal.UserID != 1 {
		t.Fatalf("AuthenticateAPI() = %#v, %v", principal, err)
	}
}

func TestAuthServiceCompatibilityFeaturesDefaultToDisabled(t *testing.T) {
	service := newAuthServiceForTest(&authUsersFake{}, &authSessionsFake{active: map[string]domain.Principal{}})
	if _, err := service.Register(context.Background(), RegisterCommand{Username: "new-user", Password: "secret1"}); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("register error = %v", err)
	}
	if _, err := service.LoginGuest(context.Background(), "fingerprint"); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("guest error = %v", err)
	}
	if _, err := service.AuthenticateAPI(context.Background(), "token"); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("api error = %v", err)
	}
}

func TestAuthServiceCreatesDefaultAdminOnce(t *testing.T) {
	users := &authUsersFake{}
	sessions := &authSessionsFake{active: map[string]domain.Principal{}}
	service := newAuthServiceForTest(users, sessions)
	if err := service.EnsureDefaultAdmin(context.Background(), "admin", "123456"); err != nil {
		t.Fatal(err)
	}
	if err := service.EnsureDefaultAdmin(context.Background(), "admin", "123456"); err != nil {
		t.Fatal(err)
	}
	if len(users.created) != 1 || users.created[0].Role != domain.RoleAdmin {
		t.Fatalf("created = %#v, want one admin", users.created)
	}
}

func TestAuthServiceLoginAuthenticateAndLogout(t *testing.T) {
	users := &authUsersFake{users: []domain.User{{ID: 7, Username: "admin", PasswordHash: "hash:secret", Role: domain.RoleAdmin}}}
	sessions := &authSessionsFake{active: map[string]domain.Principal{"hash:raw-token": {UserID: 7, Username: "admin", Role: domain.RoleAdmin}}}
	service := newAuthServiceForTest(users, sessions)
	result, err := service.Login(context.Background(), LoginCommand{Username: "admin", Password: "secret"})
	if err != nil || result.Token != "raw-token" || result.User.ID != 7 {
		t.Fatalf("Login() = %#v, %v", result, err)
	}
	if len(sessions.created) != 1 || sessions.created[0].TokenHash != "hash:raw-token" || sessions.created[0].Principal.UserID != 7 {
		t.Fatalf("sessions = %#v", sessions.created)
	}
	principal, err := service.Authenticate(context.Background(), "raw-token")
	if err != nil || principal.UserID != 7 {
		t.Fatalf("Authenticate() = %#v, %v", principal, err)
	}
	if err := service.Logout(context.Background(), "raw-token"); err != nil || len(sessions.deleted) != 1 {
		t.Fatalf("Logout() = %v, deleted = %#v", err, sessions.deleted)
	}
}

func TestAuthServiceRejectsWrongPassword(t *testing.T) {
	users := &authUsersFake{users: []domain.User{{ID: 7, Username: "admin", PasswordHash: "hash:secret", Role: domain.RoleAdmin}}}
	service := newAuthServiceForTest(users, &authSessionsFake{active: map[string]domain.Principal{}})
	if _, err := service.Login(context.Background(), LoginCommand{Username: "admin", Password: "wrong"}); !domain.IsKind(err, domain.KindUnauthorized) {
		t.Fatalf("error = %v, want unauthorized", err)
	}
}
