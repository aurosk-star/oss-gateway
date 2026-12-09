//go:build integration

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"oneimg/internal/platform/config"
)

func TestAppEnforcesDelegatedUserPermissions(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	application, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	handler := application.Handler()
	admin := loginCookie(t, handler, "admin", "123456")
	name := "delegated_" + time.Now().Format("150405000000000")
	createUser := func(username string, actor *http.Cookie) int {
		t.Helper()
		body := fmt.Sprintf(`{"username":%q,"password":"secret123","role":3}`, username)
		response := performAppRequest(t, handler, http.MethodPost, "/api/users/Add", body, actor)
		var result struct {
			Data struct{ ID int }
		}
		if err := json.Unmarshal(response.Body.Bytes(), &result); response.Code != http.StatusOK || err != nil || result.Data.ID < 2 {
			t.Fatalf("create %q: %d %s (%v)", username, response.Code, response.Body, err)
		}
		return result.Data.ID
	}
	delegatedID := createUser(name, admin)
	beforeGrant := loginCookie(t, handler, name, "secret123")
	grantPath := fmt.Sprintf("/api/users/updatePermission/%d", delegatedID)
	grant := performAppRequest(t, handler, http.MethodPost, grantPath, `{"codes":["user:create","user:permission:update","setting:upload"]}`, admin)
	if grant.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", grant.Code, grant.Body)
	}
	if response := performAppRequest(t, handler, http.MethodGet, "/api/user/status", "", beforeGrant); response.Code != http.StatusUnauthorized {
		t.Fatalf("old session after grant: %d %s", response.Code, response.Body)
	}
	delegated := loginCookie(t, handler, name, "secret123")
	newID := createUser(name+"_child", delegated)
	for _, check := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/api/users", ""},
		{http.MethodGet, "/api/admin/access-policy", ""},
		{http.MethodDelete, fmt.Sprintf("/api/users/%d", newID), ""},
		{http.MethodPost, fmt.Sprintf("/api/users/updatePermission/%d", newID), `{"codes":["setting:security"]}`},
	} {
		response := performAppRequest(t, handler, check.method, check.path, check.body, delegated)
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s %s: %d %s", check.method, check.path, response.Code, response.Body)
		}
	}
	quota := performAppRequest(t, handler, http.MethodPost, fmt.Sprintf("/api/users/quota/%d", newID), `{"quota_bytes":0}`, delegated)
	if quota.Code != http.StatusOK || !strings.Contains(quota.Body.String(), `"effective_quota":0`) {
		t.Fatalf("quota: %d %s", quota.Code, quota.Body)
	}
	list := performAppRequest(t, handler, http.MethodGet, "/api/users?username="+name, "", admin)
	if list.Code != http.StatusOK || !strings.Contains(list.Body.String(), `"codes":["user:create","user:permission:update","setting:upload"]`) {
		t.Fatalf("users: %d %s", list.Code, list.Body)
	}
	policy := performAppRequest(t, handler, http.MethodGet, "/api/admin/access-policy", "", admin)
	if policy.Code != http.StatusOK || policy.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("access policy: %d %v %s", policy.Code, policy.Header(), policy.Body)
	}
}
