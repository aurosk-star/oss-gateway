package http

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"oneimg/internal/domain"
	"oneimg/internal/repository"
	"oneimg/internal/service"
)

type userManagementServiceFake struct {
	page        repository.UserPage
	created     domain.User
	password    string
	err         error
	actor       domain.Principal
	listCommand service.UserListCommand
	permissions []int
	codes       []string
	access      domain.AccessPolicy
	quota       service.UserQuotaResult
	calls       []string
}

func (f *userManagementServiceFake) List(_ context.Context, actor domain.Principal, command service.UserListCommand) (repository.UserPage, error) {
	f.actor, f.listCommand = actor, command
	f.calls = append(f.calls, "list")
	return f.page, f.err
}
func (f *userManagementServiceFake) Create(_ context.Context, actor domain.Principal, _ service.CreateUserCommand) (domain.User, error) {
	f.actor = actor
	f.calls = append(f.calls, "create")
	return f.created, f.err
}
func (f *userManagementServiceFake) Delete(_ context.Context, actor domain.Principal, _ int) error {
	f.actor = actor
	f.calls = append(f.calls, "delete")
	return f.err
}
func (f *userManagementServiceFake) UpdateRole(_ context.Context, actor domain.Principal, _, _ int) error {
	f.actor = actor
	f.calls = append(f.calls, "role")
	return f.err
}
func (f *userManagementServiceFake) ResetPassword(_ context.Context, actor domain.Principal, _ int) (string, error) {
	f.actor = actor
	f.calls = append(f.calls, "password")
	return f.password, f.err
}
func (f *userManagementServiceFake) UpdatePermissions(_ context.Context, actor domain.Principal, _ int, permissions []int, codes []string) error {
	f.actor, f.permissions, f.codes = actor, permissions, codes
	f.calls = append(f.calls, "permissions")
	return f.err
}

func (f *userManagementServiceFake) UpdateQuota(_ context.Context, actor domain.Principal, _ int, quota *int64) (service.UserQuotaResult, error) {
	f.actor = actor
	f.quota.QuotaBytes = quota
	f.calls = append(f.calls, "quota")
	return f.quota, f.err
}

func (f *userManagementServiceFake) AccessPolicy(_ context.Context, actor domain.Principal) (domain.AccessPolicy, error) {
	f.actor = actor
	f.calls = append(f.calls, "access-policy")
	return f.access, f.err
}

func userManagementRouter(management service.UserManagementService, auth *authServiceFake) *gin.Engine {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	routes := router.Group("/api")
	routes.Use(RequireAuth(auth, true))
	NewUserController(management).Register(routes)
	return router
}

func adminRequest(method, target, body string) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	request.AddCookie(&http.Cookie{Name: SessionCookieName, Value: "admin-session"})
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	return request
}

func TestUserControllerListsCompatibleUsersForAdmin(t *testing.T) {
	createdAt := time.Date(2026, 7, 21, 10, 0, 0, 0, time.UTC)
	management := &userManagementServiceFake{page: repository.UserPage{Total: 1, Users: []domain.User{{ID: 2, Username: "member", Role: domain.RoleUser, BucketPermissions: []int{3, 5}, CreatedAt: createdAt, UpdatedAt: createdAt}}}}
	auth := &authServiceFake{principal: domain.Principal{UserID: 1, Username: "admin", Role: domain.RoleAdmin}}
	response := httptest.NewRecorder()
	userManagementRouter(management, auth).ServeHTTP(response, adminRequest(http.MethodGet, "/api/users?page=2&limit=10&username=mem&role=3", ""))
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", response.Code, response.Body.String())
	}
	body := response.Body.String()
	for _, expected := range []string{`"total":1`, `"username":"member"`, `"permission":{"buckets":[3,5],"codes":[]}`, `"created_at":"2026-07-21T10:00:00Z"`, `"message":"查询成功"`} {
		if !strings.Contains(body, expected) {
			t.Fatalf("body = %s, missing %s", body, expected)
		}
	}
	if management.listCommand.Page != 2 || management.listCommand.Limit != 10 || management.listCommand.Role != 3 || management.actor.UserID != 1 {
		t.Fatalf("command=%#v actor=%#v", management.listCommand, management.actor)
	}
}

func TestUserControllerRejectsNonAdminBeforeService(t *testing.T) {
	management := &userManagementServiceFake{}
	auth := &authServiceFake{principal: domain.Principal{UserID: 2, Username: "member", Role: domain.RoleUser}}
	response := httptest.NewRecorder()
	userManagementRouter(management, auth).ServeHTTP(response, adminRequest(http.MethodGet, "/api/users", ""))
	if response.Code != http.StatusForbidden || len(management.calls) != 0 {
		t.Fatalf("status=%d calls=%v body=%s", response.Code, management.calls, response.Body.String())
	}
}

func TestUserControllerRegistersMutationContracts(t *testing.T) {
	management := &userManagementServiceFake{created: domain.User{ID: 3, Username: "new-user", Role: domain.RoleUser}, password: "test-password-generated-1"}
	auth := &authServiceFake{principal: domain.Principal{UserID: 1, Username: "admin", Role: domain.RoleAdmin}}
	router := userManagementRouter(management, auth)
	cases := []struct {
		method string
		path   string
		body   string
		want   string
	}{
		{http.MethodPost, "/api/users/Add", `{"username":"new-user","password":"secret1","role":3}`, `"username":"new-user"`},
		{http.MethodPost, "/api/users/updateRole", `{"id":3,"role":1}`, `"message":"更新成功"`},
		{http.MethodPost, "/api/users/updatePermission/3", `{"permission":[4,4,9]}`, `"message":"更新成功"`},
		{http.MethodPost, "/api/users/resetPassword/3", "", `"new_password":"test-password-generated-1"`},
		{http.MethodDelete, "/api/users/3", "", `"message":"删除成功"`},
	}
	for _, testCase := range cases {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, adminRequest(testCase.method, testCase.path, testCase.body))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), testCase.want) {
			t.Fatalf("%s %s status=%d body=%s", testCase.method, testCase.path, response.Code, response.Body.String())
		}
	}
	if len(management.permissions) != 3 || management.permissions[0] != 4 {
		t.Fatalf("permissions = %v", management.permissions)
	}
}

func TestUserControllerRejectsInvalidMutationBody(t *testing.T) {
	management := &userManagementServiceFake{}
	auth := &authServiceFake{principal: domain.Principal{UserID: 1, Role: domain.RoleAdmin}}
	response := httptest.NewRecorder()
	userManagementRouter(management, auth).ServeHTTP(response, adminRequest(http.MethodPost, "/api/users/Add", `{`))
	if response.Code != http.StatusBadRequest || len(management.calls) != 0 {
		t.Fatalf("status=%d calls=%v body=%s", response.Code, management.calls, response.Body.String())
	}
}

func TestUserControllerExposesAccessPolicyAndQuota(t *testing.T) {
	management := &userManagementServiceFake{access: domain.AccessPolicy{GuestEnabled: true, CanAssignUsers: true}}
	auth := &authServiceFake{principal: domain.Principal{UserID: 1, Role: domain.RoleAdmin}}
	router := userManagementRouter(management, auth)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, adminRequest(http.MethodGet, "/api/admin/access-policy", ""))
	if response.Code != http.StatusOK || response.Header().Get("Cache-Control") != "private, no-store" || !strings.Contains(response.Body.String(), `"can_assign_users":true`) {
		t.Fatalf("status=%d headers=%v body=%s", response.Code, response.Header(), response.Body.String())
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, adminRequest(http.MethodPost, "/api/users/quota/3", `{"quota_bytes":0}`))
	if response.Code != http.StatusOK || management.quota.QuotaBytes == nil || *management.quota.QuotaBytes != 0 {
		t.Fatalf("status=%d quota=%v body=%s", response.Code, management.quota.QuotaBytes, response.Body.String())
	}
	response = httptest.NewRecorder()
	router.ServeHTTP(response, adminRequest(http.MethodPost, "/api/users/updatePermission/3", `{"codes":["user:create"]}`))
	if response.Code != http.StatusOK || len(management.codes) != 1 || management.codes[0] != "user:create" || management.permissions != nil {
		t.Fatalf("status=%d codes=%v buckets=%v body=%s", response.Code, management.codes, management.permissions, response.Body.String())
	}
}

var _ service.UserManagementService = (*userManagementServiceFake)(nil)
