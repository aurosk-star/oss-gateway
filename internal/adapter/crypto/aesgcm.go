package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
)

const encryptedSecretPrefix = "enc:v1:"

var (
	errInvalidCiphertext  = errors.New("invalid encrypted secret")
	errCiphertextEncoding = errors.New("invalid encrypted secret encoding")
)

// AESGCMCipher encrypts sensitive configuration values using a key derived from
// the application configuration secret. The original secret is never retained.
type AESGCMCipher struct {
	key [32]byte
}

func NewAESGCMCipher(configSecret string) AESGCMCipher {
	return AESGCMCipher{key: sha256.Sum256([]byte(configSecret))}
}

func (c AESGCMCipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	aead, err := c.aead()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", errors.New("unable to generate encryption nonce")
	}
	sealed := aead.Seal(nil, nonce, []byte(plaintext), nil)
	payload := make([]byte, 0, len(nonce)+len(sealed))
	payload = append(payload, nonce...)
	payload = append(payload, sealed...)
	return encryptedSecretPrefix + base64.RawURLEncoding.EncodeToString(payload), nil
}

func (c AESGCMCipher) Decrypt(ciphertext string) (string, error) {
	if ciphertext == "" {
		return "", nil
	}
	if !strings.HasPrefix(ciphertext, encryptedSecretPrefix) {
		return "", errInvalidCiphertext
	}
	aead, err := c.aead()
	if err != nil {
		return "", err
	}
	payload, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(ciphertext, encryptedSecretPrefix))
	if err != nil {
		return "", errCiphertextEncoding
	}
	minimum := aead.NonceSize() + aead.Overhead()
	if len(payload) < minimum {
		return "", errInvalidCiphertext
	}
	plaintext, err := aead.Open(nil, payload[:aead.NonceSize()], payload[aead.NonceSize():], nil)
	if err != nil {
		return "", errInvalidCiphertext
	}
	return string(plaintext), nil
}

func (c AESGCMCipher) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(c.key[:])
	if err != nil {
		return nil, errors.New("unable to initialize encryption")
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("unable to initialize encryption")
	}
	return aead, nil
}
