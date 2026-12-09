//go:build integration

package ent

import (
	"context"
	"reflect"
	"testing"

	generated "oneimg/ent"
	"oneimg/internal/platform/config"
	"oneimg/internal/platform/postgres"
)

func TestAuthSettingsRepositoryCreatesAndUpdatesSingleton(t *testing.T) {
	cfg, _ := config.Load()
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
	ctx := t.Context()
	original, err := client.AuthSetting.Get(ctx, 1)
	if err != nil && !generated.IsNotFound(err) {
		t.Fatal(err)
	}
	if _, err := client.AuthSetting.Delete().Exec(ctx); err != nil {
		t.Fatal(err)
	}
	repository := NewAuthSettingsRepository(client)
	defer func() {
		if original == nil {
			_, err = client.AuthSetting.Delete().Exec(ctx)
		} else {
			err = repository.Save(ctx, mapAuthSettings(original))
		}
		if err != nil {
			t.Errorf("restore auth settings: %v", err)
		}
	}()
	settings, err := repository.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defaults := settings
	if !reflect.DeepEqual(defaults.OIDCScopes, []string{"openid", "profile", "email"}) ||
		defaults.OIDCEnable || defaults.CASEnable || !defaults.OIDCAutoProvision || !defaults.CASAutoProvision ||
		defaults.OIDCUsernameClaim != "preferred_username" || defaults.OIDCDisplayName != "OIDC 登录" ||
		defaults.CASDisplayName != "CAS 登录" {
		t.Fatalf("defaults = %#v, %v", settings, err)
	}
	settings.Tourist = true
	settings.StartRegister = true
	settings.StartAPI = true
	settings.APITokenHash = "hash"
	settings.VerifyMethod = "turnstile"
	settings.TurnstileSiteKey = "0x0000000000000000"
	settings.TurnstileSecretCiphertext = "enc:v1:fake-turnstile-secret-ciphertext"
	settings.CappowDifficulty = 2
	settings.OIDCEnable = true
	settings.OIDCIssuer = "https://issuer.example.test"
	settings.OIDCClientID = "client-id"
	settings.OIDCClientSecretCiphertext = "enc:v1:fake-client-secret-ciphertext"
	settings.OIDCRedirectURL = "https://app.example.test/auth/callback"
	settings.OIDCScopes = []string{"openid", "profile", "groups"}
	settings.OIDCUsernameClaim = "email"
	settings.OIDCDisplayName = "企业登录"
	settings.OIDCAutoProvision = false
	settings.OIDCSuperAdminUsername = "admin@example.test"
	settings.CASEnable = true
	settings.CASServerURL = "https://cas.example.test/cas"
	settings.CASServiceURL = "https://app.example.test/cas/callback"
	settings.CASDisplayName = "统一认证"
	settings.CASAutoProvision = false
	settings.CASSuperAdminUsername = "cas-admin"
	if err := repository.Save(context.Background(), settings); err != nil {
		t.Fatal(err)
	}
	loaded, err := repository.Get(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(loaded, settings) {
		t.Fatalf("loaded = %#v, %v", loaded, err)
	}
	if loaded.OIDCClientSecretCiphertext != "enc:v1:fake-client-secret-ciphertext" {
		t.Fatalf("client secret ciphertext was not persisted: %#v", loaded.OIDCClientSecretCiphertext)
	}
	if count, err := client.AuthSetting.Query().Count(context.Background()); err != nil || count != 1 {
		t.Fatalf("singleton count = %d, %v", count, err)
	}
	if err := repository.Save(context.Background(), loaded); err != nil {
		t.Fatal(err)
	}
	if count, err := client.AuthSetting.Query().Count(context.Background()); err != nil || count != 1 {
		t.Fatalf("singleton count after repeated save = %d, %v", count, err)
	}
}
