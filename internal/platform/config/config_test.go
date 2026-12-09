package config

import (
	"strings"
	"testing"
	"time"
)

func TestLoadUsesLocalDefaults(t *testing.T) {
	setValidConfigSecret(t)
	t.Setenv("HTTP_PORT", "")
	t.Setenv("DATABASE_URL", "")
	t.Setenv("DATABASE_MAX_OPEN_CONNS", "")
	t.Setenv("DATABASE_MAX_IDLE_CONNS", "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got, want := cfg.HTTPPort, 18473; got != want {
		t.Fatalf("HTTPPort = %d, want %d", got, want)
	}
	if got, want := cfg.HTTPAddress(), ":18473"; got != want {
		t.Fatalf("HTTPAddress() = %q, want %q", got, want)
	}
	if !strings.Contains(cfg.DatabaseURL, "localhost:55439/oneimg") {
		t.Fatalf("DatabaseURL = %q, want local PostgreSQL URL", cfg.DatabaseURL)
	}
	if cfg.DatabaseMaxOpenConns != 20 || cfg.DatabaseMaxIdleConns != 5 {
		t.Fatalf("pool = (%d,%d), want (20,5)", cfg.DatabaseMaxOpenConns, cfg.DatabaseMaxIdleConns)
	}
	if got, want := cfg.AppURL, "http://localhost:14327"; got != want {
		t.Fatalf("AppURL = %q, want %q", got, want)
	}
	if cfg.DefaultAdminUsername != "admin" || cfg.DefaultAdminPassword != "123456" {
		t.Fatalf("default admin = %q/%q", cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	}
	if got, want := cfg.SessionTTL, 24*time.Hour; got != want {
		t.Fatalf("SessionTTL = %s, want %s", got, want)
	}
	if cfg.CookieSecure() {
		t.Fatal("CookieSecure() = true for local HTTP URL")
	}
}

func TestLoadRejectsNonPositiveSessionTTL(t *testing.T) {
	setValidConfigSecret(t)
	t.Setenv("SESSION_TTL", "0s")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "SESSION_TTL") {
		t.Fatalf("Load() error = %v, want SESSION_TTL validation error", err)
	}
}

func TestLoadRejectsInvalidHTTPPort(t *testing.T) {
	setValidConfigSecret(t)
	t.Setenv("HTTP_PORT", "70000")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "HTTP_PORT") {
		t.Fatalf("Load() error = %v, want HTTP_PORT validation error", err)
	}
}

func TestLoadRejectsInvalidPool(t *testing.T) {
	setValidConfigSecret(t)
	t.Setenv("DATABASE_MAX_OPEN_CONNS", "2")
	t.Setenv("DATABASE_MAX_IDLE_CONNS", "3")
	_, err := Load()
	if err == nil || !strings.Contains(err.Error(), "DATABASE_MAX_IDLE_CONNS") {
		t.Fatalf("Load() error = %v, want pool validation error", err)
	}
}

func TestLoadRequiresConfigSecret(t *testing.T) {
	t.Setenv("CONFIG_SECRET", "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONFIG_SECRET") {
		t.Fatalf("Load() error = %v, want CONFIG_SECRET validation error", err)
	}

	t.Setenv("CONFIG_SECRET", "short")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CONFIG_SECRET") {
		t.Fatalf("Load() error = %v, want short CONFIG_SECRET validation error", err)
	}

	const valid = "test-config-key-with-more-than-thirty-two-characters"
	t.Setenv("CONFIG_SECRET", valid)
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error = %v, want success", err)
	}
	if cfg.ConfigSecret != valid {
		t.Fatalf("ConfigSecret = %q, want %q", cfg.ConfigSecret, valid)
	}
}

func setValidConfigSecret(t *testing.T) {
	t.Helper()
	t.Setenv("CONFIG_SECRET", "test-config-key-with-more-than-thirty-two-characters")
}
