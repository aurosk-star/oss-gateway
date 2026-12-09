package crypto

import (
	"encoding/base64"
	"strings"
	"testing"

	"oneimg/internal/service"
)

var _ service.SecretCipher = AESGCMCipher{}

func TestAESGCMCipherRoundTrip(t *testing.T) {
	cipher := NewAESGCMCipher("config-secret-for-tests")
	plaintext := "issuer|subject|tenant"
	encoded, err := cipher.Encrypt(plaintext)
	if err != nil {
		t.Fatalf("Encrypt() error = %v", err)
	}
	if !strings.HasPrefix(encoded, "enc:v1:") {
		t.Fatalf("ciphertext prefix = %q, want enc:v1:", encoded)
	}
	payload := strings.TrimPrefix(encoded, "enc:v1:")
	if payload == "" || strings.Contains(payload, "=") {
		t.Fatalf("ciphertext payload = %q, want non-empty raw URL base64", payload)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || len(decoded) <= 12 {
		t.Fatalf("ciphertext payload decode = %d bytes, %v; want nonce and ciphertext", len(decoded), err)
	}
	got, err := cipher.Decrypt(encoded)
	if err != nil || got != plaintext {
		t.Fatalf("Decrypt() = %q, %v; want %q", got, err, plaintext)
	}
}

func TestAESGCMCipherEncryptsWithUniqueNonce(t *testing.T) {
	cipher := NewAESGCMCipher("config-secret-for-tests")
	first, err := cipher.Encrypt("same plaintext")
	if err != nil {
		t.Fatal(err)
	}
	second, err := cipher.Encrypt("same plaintext")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("Encrypt() returned identical ciphertexts")
	}
}

func TestAESGCMCipherRejectsInvalidCiphertexts(t *testing.T) {
	cipher := NewAESGCMCipher("config-secret-for-tests")
	valid, err := cipher.Encrypt("sensitive")
	if err != nil {
		t.Fatal(err)
	}
	validPayload, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(valid, "enc:v1:"))
	if err != nil {
		t.Fatal(err)
	}
	validPayload[len(validPayload)-1] ^= 1
	tampered := "enc:v1:" + base64.RawURLEncoding.EncodeToString(validPayload)
	cases := []string{
		"enc:v2:abc",
		"enc:v1:not-base64!",
		"enc:v1:AA",
		tampered,
		"wrong-prefix:" + strings.TrimPrefix(valid, "enc:v1:"),
	}
	for _, input := range cases {
		t.Run(input, func(t *testing.T) {
			_, err := cipher.Decrypt(input)
			if err == nil {
				t.Fatal("Decrypt() unexpectedly succeeded")
			}
			if strings.Contains(err.Error(), input) {
				t.Fatalf("error contains ciphertext: %q", err)
			}
		})
	}
	wrong := NewAESGCMCipher("different-config-secret")
	if _, err := wrong.Decrypt(valid); err == nil {
		t.Fatal("Decrypt() with wrong key unexpectedly succeeded")
	}
}

func TestAESGCMCipherEmptyStringCompatibility(t *testing.T) {
	cipher := NewAESGCMCipher("config-secret-for-tests")
	encoded, err := cipher.Encrypt("")
	if err != nil || encoded != "" {
		t.Fatalf("Encrypt(\"\") = %q, %v; want empty and nil", encoded, err)
	}
	decoded, err := cipher.Decrypt("")
	if err != nil || decoded != "" {
		t.Fatalf("Decrypt(\"\") = %q, %v; want empty and nil", decoded, err)
	}
}
