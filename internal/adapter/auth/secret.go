package auth

import (
	"crypto/rand"
	"math/big"
)

const passwordSecretAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"

type RandomSecretSource struct{}

func (RandomSecretSource) Generate(length int) (string, error) {
	if length < 1 {
		return "", nil
	}
	secret := make([]byte, length)
	for index := range secret {
		value, err := rand.Int(rand.Reader, big.NewInt(int64(len(passwordSecretAlphabet))))
		if err != nil {
			return "", err
		}
		secret[index] = passwordSecretAlphabet[value.Int64()]
	}
	return string(secret), nil
}
