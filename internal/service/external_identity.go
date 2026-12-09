package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"strings"

	"github.com/google/uuid"
	"oneimg/internal/domain"
)

const externalUsernameMaxLength = 50

// externalIdentityKey is the stable, provider-scoped key for an external
// subject. NUL separators prevent ambiguous concatenations such as
// ("ab", "c", "d") and ("a", "bc", "d").
func externalIdentityKey(provider, issuer, subject string) string {
	sum := sha256.Sum256([]byte(provider + "\x00" + issuer + "\x00" + subject))
	return hex.EncodeToString(sum[:])
}

// sanitizeExternalUsername keeps the deliberately small local username
// alphabet. Invalid runs collapse to one underscore, and punctuation at the
// edges is removed before applying the 50-character limit.
func sanitizeExternalUsername(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	b.Grow(len(value))
	lastUnderscore := false
	for _, r := range value {
		allowed := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || strings.ContainsRune("._@-", r)
		if allowed {
			b.WriteByte(byte(r))
			lastUnderscore = false
			continue
		}
		if !lastUnderscore {
			b.WriteByte('_')
			lastUnderscore = true
		}
	}
	return truncateExternalUsername(strings.Trim(b.String(), "._-@"))
}

// safeExternalUsername applies fallback rules for values that are unsuitable
// as local account names. UUID subjects get a provider-prefixed safe form so
// they remain recognizable without exposing punctuation outside the allowed
// alphabet.
func safeExternalUsername(value, provider string) string {
	provider = sanitizeExternalUsername(provider)
	if provider == "" {
		provider = "external"
	}
	provider = truncateExternalUsername(provider)

	value = sanitizeExternalUsername(value)
	lower := strings.ToLower(value)
	if value == "" || lower == "guest" || strings.HasPrefix(lower, "guest_") {
		return truncateExternalUsername(provider + "_user")
	}
	if parsed, err := uuid.Parse(value); err == nil {
		// UUID.String is canonical; removing dashes leaves only ASCII hex.
		compact := strings.ReplaceAll(parsed.String(), "-", "")
		return truncateExternalUsername(provider + "_" + compact)
	}
	return truncateExternalUsername(value)
}

// externalUsernameCandidate selects a stable source value and applies the
// provider-aware fallback policy. Collision suffixes are intentionally left to
// the transaction orchestration layer, which has repository visibility.
func externalUsernameCandidate(profile domain.ExternalIdentityProfile) string {
	base := sanitizeExternalUsername(profile.Username)
	if base == "" {
		base = sanitizeExternalUsername(profile.DisplayName)
	}
	return safeExternalUsername(base, profile.Provider)
}

func truncateExternalUsername(value string) string {
	if externalUsernameMaxLength <= 0 {
		return ""
	}
	if len(value) <= externalUsernameMaxLength {
		return value
	}
	return value[:externalUsernameMaxLength]
}

// matchesExternalSuperAdmin compares only an explicitly configured username.
// Hashing both operands before ConstantTimeCompare avoids the length shortcut
// in subtle.ConstantTimeCompare while keeping the configuration-empty case a
// deliberate non-match.
func matchesExternalSuperAdmin(candidate, configured string) bool {
	candidate = strings.TrimSpace(candidate)
	configured = strings.TrimSpace(configured)
	if configured == "" {
		return false
	}
	candidateHash := sha256.Sum256([]byte(candidate))
	configuredHash := sha256.Sum256([]byte(configured))
	return subtle.ConstantTimeCompare(candidateHash[:], configuredHash[:]) == 1
}
