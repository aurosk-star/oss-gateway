package service

import (
	"strings"
	"testing"

	"oneimg/internal/domain"
)

func TestExternalIdentityKeyIsStableAndDelimited(t *testing.T) {
	if got, want := externalIdentityKey("oidc", "https://issuer", "subject"), "b1417fbad3ca2277a59a376881d41dfdadf24d5992a070200609b32d3a72bd8b"; got != want {
		t.Fatalf("externalIdentityKey() = %q, want %q", got, want)
	}
	if externalIdentityKey("ab", "c", "d") == externalIdentityKey("a", "bc", "d") {
		t.Fatal("identity key must delimit provider, issuer, and subject")
	}
	if len(externalIdentityKey("p", "i", "s")) != 64 {
		t.Fatal("identity key must be a 64-character hex digest")
	}
}

func TestSanitizeExternalUsername(t *testing.T) {
	tests := []struct {
		name, input, want string
	}{
		{"allowed characters", "Alice._@-42", "Alice._@-42"},
		{"invalid runs fold", " a/b\\c 张三!!d ", "a_b_c_d"},
		{"trim punctuation", "...@-alice_-@", "alice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeExternalUsername(tt.input); got != tt.want {
				t.Fatalf("sanitizeExternalUsername(%q) = %q, want %q", tt.input, got, tt.want)
			}
		})
	}
	long := strings.Repeat("a", 100)
	if got := sanitizeExternalUsername(long); len(got) != 50 {
		t.Fatalf("sanitized username length = %d, want 50", len(got))
	}
}

func TestSafeExternalUsernameFallbacks(t *testing.T) {
	tests := []struct {
		name, value, provider, want string
	}{
		{"empty", "", "oidc", "oidc_user"},
		{"guest", "guest", "cas", "cas_user"},
		{"guest prefix", "Guest_reader", "cas", "cas_user"},
		{"uuid", "550e8400-e29b-41d4-a716-446655440000", "oidc", "oidc_550e8400e29b41d4a716446655440000"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := safeExternalUsername(tt.value, tt.provider); got != tt.want {
				t.Fatalf("safeExternalUsername(%q, %q) = %q, want %q", tt.value, tt.provider, got, tt.want)
			}
		})
	}
	if got := safeExternalUsername(strings.Repeat("x", 80), strings.Repeat("p", 80)); len(got) > 50 || got == "" {
		t.Fatalf("safeExternalUsername() = %q, must be non-empty and <= 50", got)
	}
}

func TestExternalUsernameCandidateUsesProfileFallbacks(t *testing.T) {
	if got := externalUsernameCandidate(domain.ExternalIdentityProfile{Provider: "oidc", Username: "guest", DisplayName: "Alice"}); got != "oidc_user" {
		t.Fatalf("candidate = %q, want guest fallback", got)
	}
	if got := externalUsernameCandidate(domain.ExternalIdentityProfile{Provider: "cas"}); got != "cas_user" {
		t.Fatalf("candidate = %q, want provider fallback", got)
	}
}

func TestMatchesExternalSuperAdmin(t *testing.T) {
	if matchesExternalSuperAdmin("admin", "") {
		t.Fatal("empty configured username must not match")
	}
	if !matchesExternalSuperAdmin(" admin ", "admin") {
		t.Fatal("trimmed exact username should match")
	}
	if matchesExternalSuperAdmin("Admin", "admin") {
		t.Fatal("super-admin matching must remain case-sensitive")
	}
	if matchesExternalSuperAdmin("different", "admin") {
		t.Fatal("different usernames must not match")
	}
}
