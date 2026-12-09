package service

import (
	"context"
	"slices"
	"strings"
	"testing"

	"oneimg/internal/domain"
	"oneimg/internal/repository"
)

type userManagementUsersFake struct {
	users       []domain.User
	created     []repository.CreateUserParams
	deleted     []int
	roles       map[int]int
	passwords   map[int]string
	permissions map[int][]int
	codes       map[int][]string
	quotas      map[int]*int64
	listed      []repository.UserListFilter
}

func (f *userManagementUsersFake) Count(context.Context) (int, error) { return len(f.users), nil }
func (f *userManagementUsersFake) Create(_ context.Context, params repository.CreateUserParams) (domain.User, error) {
	for _, user := range f.users {
		if user.Username == params.Username {
			return domain.User{}, domain.Wrap(domain.KindConflict, "record conflicts", nil)
		}
	}
	user := domain.User{ID: len(f.users) + 1, Username: params.Username, PasswordHash: params.PasswordHash, Role: params.Role}
	f.users = append(f.users, user)
	f.created = append(f.created, params)
	return user, nil
}
func (f *userManagementUsersFake) FindByUsername(_ context.Context, username string) (domain.User, error) {
	for _, user := range f.users {
		if user.Username == username {
			return user, nil
		}
	}
	return domain.User{}, domain.Wrap(domain.KindNotFound, "record not found", nil)
}
func (f *userManagementUsersFake) UsernameExistsFold(_ context.Context, username string) (bool, error) {
	for _, user := range f.users {
		if strings.EqualFold(user.Username, username) {
			return true, nil
		}
	}
	return false, nil
}
func (f *userManagementUsersFake) FindByID(_ context.Context, id int) (domain.User, error) {
	for _, user := range f.users {
		if user.ID == id {
			return user, nil
		}
	}
	return domain.User{}, domain.Wrap(domain.KindNotFound, "record not found", nil)
}

func (f *userManagementUsersFake) List(_ context.Context, filter repository.UserListFilter) (repository.UserPage, error) {
	f.listed = append(f.listed, filter)
	return repository.UserPage{Total: len(f.users), Users: f.users}, nil
}
func (f *userManagementUsersFake) Delete(_ context.Context, id int) error {
	f.deleted = append(f.deleted, id)
	return nil
}
func (f *userManagementUsersFake) UpdateRole(_ context.Context, id, role int) error {
	if f.roles == nil {
		f.roles = map[int]int{}
	}
	f.roles[id] = role
	return nil
}
func (f *userManagementUsersFake) UpdatePassword(_ context.Context, id int, hash string) error {
	if f.passwords == nil {
		f.passwords = map[int]string{}
	}
	f.passwords[id] = hash
	return nil
}
func (f *userManagementUsersFake) UpdateBucketPermissions(_ context.Context, id int, permissions []int) error {
	if f.permissions == nil {
		f.permissions = map[int][]int{}
	}
	f.permissions[id] = permissions
	return nil
}

func (f *userManagementUsersFake) UpdateUserPermissions(ctx context.Context, id int, buckets []int, codes []string) error {
	if codes != nil {
		if f.codes == nil {
			f.codes = map[int][]string{}
		}
		f.codes[id] = codes
	}
	if buckets != nil {
		return f.UpdateBucketPermissions(ctx, id, buckets)
	}
	return nil
}

func (f *userManagementUsersFake) ResetUserPassword(ctx context.Context, id int, hash string, allowAdmin bool) error {
	user, err := f.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if user.Role == domain.RoleAdmin && !allowAdmin {
		return domain.Wrap(domain.KindForbidden, "不能重置管理员密码", nil)
	}
	return f.UpdatePassword(ctx, id, hash)
}

func (f *userManagementUsersFake) UpdateUserQuota(ctx context.Context, id int, quota *int64, allowAdmin bool) error {
	user, err := f.FindByID(ctx, id)
	if err != nil {
		return err
	}
	if user.Role == domain.RoleAdmin && !allowAdmin {
		return domain.Wrap(domain.KindForbidden, "不能修改管理员的配额", nil)
	}
	if f.quotas == nil {
		f.quotas = map[int]*int64{}
	}
	f.quotas[id] = quota
	return nil
}

type userManagementSecretFake struct{}

func (userManagementSecretFake) Generate(int) (string, error) {
	return "test-password-generated-1", nil
}

func TestUserManagementServiceRejectsNonAdminAndNormalizesList(t *testing.T) {
	users := &userManagementUsersFake{}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	if _, err := management.List(context.Background(), domain.Principal{UserID: 7, Role: domain.RoleUser}, UserListCommand{Page: 0, Limit: 1000}); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("List() error = %v, want forbidden", err)
	}
	page, err := management.List(context.Background(), domain.Principal{UserID: 1, Role: domain.RoleAdmin}, UserListCommand{Page: 0, Limit: 1000})
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if page.Total != 0 {
		t.Fatalf("List() total = %d, want 0", page.Total)
	}
	if got := users.listed[0]; got.Page != 1 || got.Limit != 20 || got.Username != "" {
		t.Fatalf("normalized filter = %#v", got)
	}
}

func TestUserManagementServiceProtectsSuperAdminAndNormalizesPermissions(t *testing.T) {
	users := &userManagementUsersFake{users: []domain.User{{ID: 1, Username: "admin", Role: domain.RoleAdmin}, {ID: 2, Username: "user", Role: domain.RoleUser}}}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	admin := domain.Principal{UserID: 1, Username: "admin", Role: domain.RoleAdmin}
	if err := management.UpdateRole(context.Background(), admin, 1, domain.RoleUser); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("UpdateRole() error = %v, want validation", err)
	}
	if err := management.UpdatePermissions(context.Background(), admin, 2, []int{4, 4, 9}, nil); err != nil {
		t.Fatalf("UpdatePermissions() error = %v", err)
	}
	if got := users.permissions[2]; len(got) != 2 || got[0] != 4 || got[1] != 9 {
		t.Fatalf("permissions = %v, want [4 9]", got)
	}
	if _, err := management.ResetPassword(context.Background(), admin, 1); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("ResetPassword() error = %v, want validation", err)
	}
	if _, err := management.Create(context.Background(), admin, CreateUserCommand{Username: "new-user", Password: "secret12", Role: domain.RoleUser}); err != nil {
		t.Fatalf("Create() error = %v", err)
	}
	if len(users.created) != 1 || users.created[0].PasswordHash != "hash:secret12" {
		t.Fatalf("created = %#v", users.created)
	}
	if err := management.UpdatePermissions(context.Background(), admin, 2, []int{4, -1}, nil); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("invalid permission error = %v, want validation", err)
	}
}

func TestUserManagementServiceValidatesCreateAndProtectsSelf(t *testing.T) {
	users := &userManagementUsersFake{users: []domain.User{{ID: 1, Username: "admin", Role: domain.RoleAdmin}, {ID: 2, Username: "user", Role: domain.RoleUser}}}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	admin := domain.Principal{UserID: 1, Role: domain.RoleAdmin}
	for _, command := range []CreateUserCommand{
		{Username: "ab", Password: "secret12", Role: domain.RoleUser},
		{Username: "valid-user", Password: "short", Role: domain.RoleUser},
		{Username: "valid-user", Password: "secret12", Role: domain.RoleGuest},
	} {
		if _, err := management.Create(context.Background(), admin, command); !domain.IsKind(err, domain.KindValidation) {
			t.Fatalf("Create(%#v) error = %v, want validation", command, err)
		}
	}
	if err := management.Delete(context.Background(), admin, 1); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("Delete(super admin) error = %v, want validation", err)
	}
	if err := management.Delete(context.Background(), admin, 1); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("Delete(self) error = %v, want validation", err)
	}
	if err := management.UpdateRole(context.Background(), admin, 1, domain.RoleUser); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("UpdateRole(super admin) error = %v, want validation", err)
	}
	if err := management.Delete(context.Background(), domain.Principal{UserID: 2, Role: domain.RoleUser}, 1); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("Delete(non-admin) error = %v, want forbidden", err)
	}
}

func TestNewAccountValidationForRegistrationAndManagement(t *testing.T) {
	ctx := context.Background()
	admin := domain.Principal{UserID: 1, Role: domain.RoleAdmin}
	registeredUsers := &userManagementUsersFake{}
	managedUsers := &userManagementUsersFake{}
	settings := &authSettingsFake{value: domain.AuthSettings{StartRegister: true}}
	registration := NewAuthService(registeredUsers, nil, settings, authHasherFake{}, nil, 0, nil)
	management := NewUserManagementService(managedUsers, settings, authHasherFake{}, userManagementSecretFake{})
	invalid := []struct {
		name, username, password string
	}{
		{"short username", "ab", "secret12"},
		{"long username", strings.Repeat("名", 51), "secret12"},
		{"padded username", " member ", "secret12"},
		{"guest name", "guest", "secret12"},
		{"guest prefix", "guest_member", "secret12"},
		{"guest UUID", "927770B2-0436-40AC-B18E-C1DE97024702", "secret12"},
		{"short password", "member1", "secret1"},
		{"short Unicode password", "member2", strings.Repeat("密", 7)},
		{"long password", "member3", strings.Repeat("a", 73)},
		{"long Unicode password", "member4", strings.Repeat("密", 25)},
	}
	for _, test := range invalid {
		t.Run(test.name, func(t *testing.T) {
			if _, err := registration.Register(ctx, RegisterCommand{Username: test.username, Password: test.password}); !domain.IsKind(err, domain.KindValidation) {
				t.Errorf("Register() error = %v, want validation", err)
			}
			if _, err := management.Create(ctx, admin, CreateUserCommand{Username: test.username, Password: test.password, Role: domain.RoleUser}); !domain.IsKind(err, domain.KindValidation) {
				t.Errorf("Create() error = %v, want validation", err)
			}
		})
	}
	if len(registeredUsers.created) != 0 || len(managedUsers.created) != 0 {
		t.Fatal("invalid accounts reached storage")
	}
	if _, err := registration.Register(ctx, RegisterCommand{Username: "Guest", Password: strings.Repeat("密", 24)}); err != nil {
		t.Fatalf("Register() rejected a 72-byte password or a case-sensitive guest name: %v", err)
	}
	if _, err := management.Create(ctx, admin, CreateUserCommand{Username: strings.Repeat("名", 50), Password: "secret12", Role: domain.RoleUser}); err != nil {
		t.Fatalf("Create() rejected the supported username or password length: %v", err)
	}
}

func TestUserManagementServiceDoesNotGrantMutationsByAdminRole(t *testing.T) {
	users := &userManagementUsersFake{}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	admin := domain.Principal{UserID: 3, Role: domain.RoleAdmin}
	if err := management.Delete(context.Background(), admin, 2); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("Delete() error = %v, want forbidden", err)
	}
	if len(users.deleted) != 0 {
		t.Fatalf("deleted user IDs = %v", users.deleted)
	}
}

func TestUserManagementServiceEnforcesDelegatedOperations(t *testing.T) {
	ctx := context.Background()
	users := &userManagementUsersFake{users: []domain.User{{ID: 2, Role: domain.RoleUser}, {ID: 4, Role: domain.RoleAdmin}}}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	actor := domain.Principal{UserID: 3, Role: domain.RoleUser, PermissionCodes: []string{"user:create", "user:delete", "user:password:reset", "user:role:update"}}
	if err := management.Delete(ctx, actor, 2); err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if _, err := management.Create(ctx, actor, CreateUserCommand{Username: "new-admin", Password: "secret123", Role: domain.RoleAdmin}); err != nil {
		t.Fatalf("Create(admin) error = %v", err)
	}
	if err := management.UpdateRole(ctx, actor, 2, domain.RoleAdmin); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("UpdateRole(admin) error = %v, want forbidden", err)
	}
	if _, err := management.ResetPassword(ctx, actor, 4); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("ResetPassword(admin) error = %v, want forbidden", err)
	}
	if _, err := management.ResetPassword(ctx, actor, 2); err != nil {
		t.Fatalf("ResetPassword(user) error = %v", err)
	}
	if _, err := management.List(ctx, actor, UserListCommand{}); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("List() error = %v, want forbidden", err)
	}
	actor = domain.Principal{UserID: 1, Role: domain.RoleAdmin, APIToken: true, PermissionCodes: []string{"*"}}
	if err := management.Delete(ctx, actor, 2); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("Delete(API token) error = %v, want forbidden", err)
	}
}

func TestUserManagementServiceSeparatesAssignmentsAndRejectsEscalation(t *testing.T) {
	ctx := context.Background()
	users := &userManagementUsersFake{users: []domain.User{{ID: 2, Role: domain.RoleUser}}}
	management := NewUserManagementService(users, &authSettingsFake{}, authHasherFake{}, userManagementSecretFake{})
	actor := domain.Principal{UserID: 3, Role: domain.RoleUser, PermissionCodes: []string{"user:permission:update", "user:create"}}
	if err := management.UpdatePermissions(ctx, actor, 2, nil, []string{"setting:security"}); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("UpdatePermissions(unowned) error = %v, want forbidden", err)
	}
	if err := management.UpdatePermissions(ctx, actor, 2, []int{7}, nil); err != nil {
		t.Fatalf("UpdatePermissions(buckets) error = %v", err)
	}
	if err := management.UpdatePermissions(ctx, actor, 2, nil, []string{"user:create", "*", "unknown"}); err != nil {
		t.Fatalf("UpdatePermissions(codes) error = %v", err)
	}
	if !slices.Equal(users.codes[2], []string{"user:create"}) || !slices.Equal(users.permissions[2], []int{7}) {
		t.Fatalf("stored codes = %v and buckets = %v", users.codes[2], users.permissions[2])
	}
	if err := management.UpdatePermissions(ctx, actor, actor.UserID, nil, []string{}); !domain.IsKind(err, domain.KindValidation) {
		t.Fatalf("UpdatePermissions(self) error = %v, want validation", err)
	}
}

func TestUserManagementServiceQuotaAndAccessPolicy(t *testing.T) {
	ctx := context.Background()
	users := &userManagementUsersFake{users: []domain.User{{ID: 2, Role: domain.RoleUser}, {ID: 4, Role: domain.RoleAdmin}}}
	settings := &authSettingsFake{value: domain.AuthSettings{Tourist: true, DefaultStorageID: 7, DefaultUserQuota: 1234}}
	management := NewUserManagementService(users, settings, authHasherFake{}, userManagementSecretFake{})
	actor := domain.Principal{UserID: 3, Role: domain.RoleUser, PermissionCodes: []string{"setting:upload"}}
	zero := int64(0)
	result, err := management.UpdateQuota(ctx, actor, 2, &zero)
	if err != nil || result.EffectiveQuota != 0 || result.QuotaBytes == nil || users.quotas[2] == nil {
		t.Fatalf("explicit quota = %#v, err = %v", result, err)
	}
	result, err = management.UpdateQuota(ctx, actor, 2, nil)
	if err != nil || result.EffectiveQuota != 1234 || users.quotas[2] != nil {
		t.Fatalf("inherited quota = %#v, err = %v", result, err)
	}
	if _, err := management.UpdateQuota(ctx, actor, 4, &zero); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("UpdateQuota(admin) error = %v, want forbidden", err)
	}
	if _, err := management.AccessPolicy(ctx, actor); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("AccessPolicy(user) error = %v, want forbidden", err)
	}
	actor.Role = domain.RoleAdmin
	policy, err := management.AccessPolicy(ctx, actor)
	if err != nil || !policy.GuestEnabled || policy.EffectiveGuestStorageID != 7 || !policy.CanEditGuestStorage || policy.CanAssignUsers || len(policy.Roles) != 3 {
		t.Fatalf("AccessPolicy() = %#v, err = %v", policy, err)
	}
	actor.APIToken = true
	if _, err := management.UpdateQuota(ctx, actor, 2, &zero); !domain.IsKind(err, domain.KindForbidden) {
		t.Fatalf("UpdateQuota(API token) error = %v, want forbidden", err)
	}
}

var _ repository.UserRepository = (*userManagementUsersFake)(nil)
