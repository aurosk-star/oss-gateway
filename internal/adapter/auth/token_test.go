package auth

import (
	"regexp"
	"testing"
)

func TestTokenSourceGeneratesHashableOpaqueTokens(t *testing.T) {
	source := RandomTokenSource{}
	raw, hash, err := source.Generate()
	if err != nil || raw == "" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(hash) {
		t.Fatalf("Generate() = %q, %q, %v", raw, hash, err)
	}
	if source.Hash(raw) != hash {
		t.Fatal("Hash(raw) does not match generated hash")
	}
	second, _, err := source.Generate()
	if err != nil || second == raw {
		t.Fatal("token source returned duplicate token")
	}
}
