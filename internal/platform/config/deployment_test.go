package config

import (
	"reflect"
	"strings"
	"testing"
)

func TestLoadDeploymentConfiguration(t *testing.T) {
	setValidConfigSecret(t)
	t.Setenv("APP_URL", "http://localhost:14327")
	t.Setenv("APP_URLS", "https://IMAGE.example.test:443/; https://secondary.example.test:9443,https://image.example.test")
	t.Setenv("TRUSTED_PROXIES", "127.0.0.1, 192.0.2.0/24, ::1")
	t.Setenv("DEMO_MODE", "true")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AppURL != "https://image.example.test" || !cfg.CookieSecure() {
		t.Fatalf("canonical app URL = %q, secure cookie = %t", cfg.AppURL, cfg.CookieSecure())
	}
	if got, want := cfg.TrustedAppOrigins(), []string{"https://image.example.test", "https://secondary.example.test:9443"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trusted origins = %v, want %v", got, want)
	}
	if got, want := cfg.TrustedProxies, []string{"127.0.0.1", "192.0.2.0/24", "::1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("trusted proxies = %v, want %v", got, want)
	}
	if !cfg.DemoMode {
		t.Fatal("demo mode was not enabled")
	}
}

func TestLoadRejectsInvalidDeploymentSettings(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"APP_URL", "http://example.test/?"},
		{"APP_URL", "https://example.test:65536"},
		{"APP_URLS", "https://valid.example.test,https://invalid.example.test/private"},
		{"APP_URLS", "https://valid.example.test,http://legacy.example.test"},
		{"TRUSTED_PROXIES", "127.0.0.1,proxy.example.test"},
		{"DEMO_MODE", "maybe"},
	} {
		t.Run(tc.key+"="+tc.value, func(t *testing.T) {
			setValidConfigSecret(t)
			t.Setenv("APP_URL", "http://localhost:14327")
			t.Setenv("APP_URLS", "")
			t.Setenv("TRUSTED_PROXIES", "")
			t.Setenv("DEMO_MODE", "")
			t.Setenv(tc.key, tc.value)
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Fatalf("Load() error = %v, want %s validation error", err, tc.key)
			}
		})
	}
}
