//go:build integration

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"oneimg/ent/user"
	"oneimg/internal/domain"
	"oneimg/internal/platform/config"
)

func TestAppSettingsPersistAndHideSecrets(t *testing.T) {
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	original, err := app.entClient.AuthSetting.Get(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := app.entClient.AuthSetting.UpdateOneID(1).SetOidcClientSecretCiphertext(original.OidcClientSecretCiphertext).Exec(ctx); err != nil {
			t.Error(err)
		}
	}()
	for _, body := range []string{
		`{"key":"oidc_client_secret","value":"integration-only-secret"}`,
		`{"key":"oidc_client_secret","value":""}`,
	} {
		response := performAppRequest(t, handler, http.MethodPost, "/api/settings/update", body, admin)
		if response.Code != http.StatusOK {
			t.Fatalf("settings update status = %d", response.Code)
		}
	}
	stored, err := app.entClient.AuthSetting.Get(ctx, 1)
	if err != nil || stored.OidcClientSecretCiphertext == "" || stored.OidcClientSecretCiphertext == "integration-only-secret" {
		t.Fatalf("expected a preserved encrypted settings field, error = %v", err)
	}
	response := performAppRequest(t, handler, http.MethodGet, "/api/settings/get?keys=oidc_client_secret&keys=oidc_client_secret_configured", "", admin)
	var snapshot struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &snapshot); err != nil || response.Code != http.StatusOK {
		t.Fatalf("settings read status = %d, error = %v", response.Code, err)
	}
	if len(snapshot.Data) != 1 || snapshot.Data["oidc_client_secret_configured"] != true {
		t.Fatal("settings read must expose only the configuration flag")
	}
	response = performAppRequest(t, handler, http.MethodGet, "/api/account/login-history", "", admin)
	var history struct {
		Data []struct {
			Method string `json:"method"`
		} `json:"data"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil || response.Code != http.StatusOK || len(history.Data) == 0 || history.Data[0].Method != "password" {
		t.Fatalf("login history status = %d, error = %v", response.Code, err)
	}
}

func TestAppSettingsStorageDefaultsAndWritePermissions(t *testing.T) {
	t.Setenv("LOCAL_STORAGE_ROOT", t.TempDir())
	ctx := context.Background()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	app, err := New(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	handler := app.Handler()
	admin := loginCookie(t, handler, cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	client := app.entClient
	settings := client.AuthSetting.GetX(ctx, 1)
	defer client.AuthSetting.UpdateOneID(1).SetMaxUploadFiles(settings.MaxUploadFiles).SetTagMaxLength(settings.TagMaxLength).ExecX(ctx)
	update := func(body string, cookie *http.Cookie) int {
		return performAppRequest(t, handler, http.MethodPost, "/api/settings/update", body, cookie).Code
	}
	if status := update(`{"changes":{"max_upload_files":7,"tag_max_length":16}}`, admin); status != http.StatusOK {
		t.Fatalf("batch update status = %d", status)
	}
	if status := update(`{"changes":{"max_upload_files":8,"tag_max_length":51}}`, admin); status != http.StatusBadRequest {
		t.Fatalf("invalid batch status = %d", status)
	}
	persisted := client.AuthSetting.GetX(ctx, 1)
	if persisted.MaxUploadFiles != 7 || persisted.TagMaxLength != 16 {
		t.Fatal("batch settings were not saved together")
	}
	bucket := client.StorageBucket.Create().SetName("Settings test").SetType("s3").SaveX(ctx)
	defer func() {
		client.AuthSetting.UpdateOneID(1).SetDefaultStorageID(settings.DefaultStorageID).SetGuestStorageID(settings.GuestStorageID).ExecX(ctx)
		client.StorageBucket.DeleteOneID(bucket.ID).ExecX(ctx)
	}()
	for _, key := range []string{"default_storage", "guest_storage"} {
		body := fmt.Sprintf(`{"key":%q,"value":%d}`, key, bucket.ID)
		response := performAppRequest(t, handler, http.MethodPost, "/api/settings/update", body, admin)
		if response.Code != http.StatusOK {
			t.Fatalf("save %s: %d %s", key, response.Code, response.Body)
		}
	}
	blocked := performAppRequest(t, handler, http.MethodDelete, fmt.Sprintf("/api/buckets/%d", bucket.ID), "", admin)
	if blocked.Code != http.StatusConflict {
		t.Fatalf("delete referenced bucket: %d %s", blocked.Code, blocked.Body)
	}
	invalid := performAppRequest(t, handler, http.MethodPost, "/api/settings/update", `{"key":"default_storage","value":2147483647}`, admin)
	if invalid.Code != http.StatusBadRequest {
		t.Fatalf("save missing bucket: %d %s", invalid.Code, invalid.Body)
	}
	const username = "settings-viewer"
	accountBody := fmt.Sprintf(`{"username":%q,"password":"phase-five-settings-password","role":%d}`, username, domain.RoleAdmin)
	created := performAppRequest(t, handler, http.MethodPost, "/api/users/Add", accountBody, admin)
	if created.Code != http.StatusOK {
		t.Fatalf("create delegated admin: %d %s", created.Code, created.Body)
	}
	account := client.User.Query().Where(user.UsernameEQ(username)).OnlyX(ctx)
	defer client.User.DeleteOneID(account.ID).Exec(ctx)
	client.User.UpdateOneID(account.ID).SetPermissionCodes([]string{"setting:list"}).ExecX(ctx)
	viewer := loginCookie(t, handler, username, "phase-five-settings-password")
	if status := update(`{"changes":{"max_upload_files":8}}`, viewer); status != http.StatusForbidden {
		t.Fatalf("read-only account batch status = %d", status)
	}
	response := performAppRequest(t, handler, http.MethodGet, "/api/settings/get?keys=start_register", "", viewer)
	var snapshot struct {
		Data     map[string]any `json:"data"`
		Writable []string       `json:"writable_fields"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &snapshot) != nil ||
		snapshot.Data["start_register"] == nil || slices.Contains(snapshot.Writable, "start_register") {
		t.Fatalf("delegated settings snapshot: %d %s", response.Code, response.Body)
	}
	rejected := performAppRequest(t, handler, http.MethodPost, "/api/settings/update", `{"key":"start_register","value":true}`, viewer)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("delegated setting write: %d %s", rejected.Code, rejected.Body)
	}
}
