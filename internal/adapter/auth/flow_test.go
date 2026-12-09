package auth

import (
	"encoding/base64"
	"testing"
)

func TestRandomExternalTokenSourceGeneratesSizedURLSafeToken(t *testing.T) {
	source := RandomExternalTokenSource{}
	first, err := source.Generate(32)
	if err != nil {
		t.Fatalf("Generate() error = %v", err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(first)
	if err != nil {
		t.Fatalf("token is not raw URL-safe base64: %v", err)
	}
	if len(decoded) != 32 {
		t.Fatalf("decoded token length = %d, want 32", len(decoded))
	}
	if first == "" || containsPadding(first) {
		t.Fatalf("token = %q, want non-empty without padding", first)
	}
	second, err := source.Generate(32)
	if err != nil {
		t.Fatalf("second Generate() error = %v", err)
	}
	if first == second {
		t.Fatal("two generated tokens are identical")
	}
}

func TestRandomExternalTokenSourceRejectsNonPositiveSize(t *testing.T) {
	source := RandomExternalTokenSource{}
	for _, size := range []int{0, -1} {
		if token, err := source.Generate(size); err == nil || token != "" {
			t.Fatalf("Generate(%d) = %q, %v; want error and empty token", size, token, err)
		}
	}
}

func TestHMACFlowSignerVerifiesAndRejectsTampering(t *testing.T) {
	signer := HMACFlowSigner{Key: []byte("flow-cookie-signing-key")}
	state := "opaque-state"
	signature := signer.Sign(state)
	if signature == "" || containsPadding(signature) {
		t.Fatalf("signature = %q, want non-empty raw URL-safe encoding", signature)
	}
	if !signer.Verify(state, signature) {
		t.Fatal("Verify() rejected valid signature")
	}
	if signer.Verify("tampered-state", signature) {
		t.Fatal("Verify() accepted tampered state")
	}
	if signer.Verify(state, signature+"x") {
		t.Fatal("Verify() accepted tampered signature")
	}
	if (HMACFlowSigner{}).Verify(state, signature) {
		t.Fatal("Verify() accepted signature with empty key")
	}
	if signer.Verify("", signature) {
		t.Fatal("Verify() accepted empty state")
	}
	if signer.Verify(state, "not-base64!!!") {
		t.Fatal("Verify() accepted invalid signature encoding")
	}
}

func TestHMACFlowSignerSignWithEmptyKeyIsDeterministic(t *testing.T) {
	signer := HMACFlowSigner{}
	if got, want := signer.Sign("state"), signer.Sign("state"); got != want {
		t.Fatalf("Sign() is not deterministic: %q != %q", got, want)
	}
}

func containsPadding(value string) bool {
	for _, r := range value {
		if r == '=' {
			return true
		}
	}
	return false
}
