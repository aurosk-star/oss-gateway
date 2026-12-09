package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// RandomExternalTokenSource generates cryptographically random opaque values
// for external authentication flows.
type RandomExternalTokenSource struct{}

func (RandomExternalTokenSource) Generate(size int) (string, error) {
	if size <= 0 {
		return "", errors.New("external token size must be positive")
	}
	raw := make([]byte, size)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// HMACFlowSigner signs and verifies the state carried by an external auth
// flow cookie.
type HMACFlowSigner struct {
	Key []byte
}

func (s HMACFlowSigner) Sign(state string) string {
	mac := hmac.New(sha256.New, s.Key)
	_, _ = mac.Write([]byte(state))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s HMACFlowSigner) Verify(state, signature string) bool {
	if len(s.Key) == 0 || state == "" || signature == "" {
		return false
	}
	provided, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || len(provided) != sha256.Size {
		return false
	}
	mac := hmac.New(sha256.New, s.Key)
	_, _ = mac.Write([]byte(state))
	return hmac.Equal(provided, mac.Sum(nil))
}
