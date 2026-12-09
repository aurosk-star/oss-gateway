package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCapPowRejectsChallengeAndTokenReplay(t *testing.T) {
	cap := NewCapPow()
	challenge := cap.Challenge(1)
	if challenge.Challenge.Count != 50 || challenge.Challenge.Size != 32 || challenge.Challenge.Difficulty != 1 || challenge.Expires <= time.Now().UnixMilli() {
		t.Fatalf("challenge = %#v", challenge)
	}
	solutions := solveCapTestChallenge(challenge.Token, 50, 32, 1)
	if _, _, ok := cap.Redeem(challenge.Token+"x", solutions); ok {
		t.Fatal("CAP redeemed an invalid signature")
	}
	token, expires, ok := cap.Redeem(challenge.Token, solutions)
	if !ok || token == "" || expires <= challenge.Expires {
		t.Fatalf("redemption token = %q, expires = %d, ok = %v", token, expires, ok)
	}
	if _, _, ok := cap.Redeem(challenge.Token, solutions); ok {
		t.Fatal("CAP redeemed the same challenge twice")
	}
	if !cap.Consume(token) || cap.Consume(token) {
		t.Fatal("CAP credential must only be accepted once")
	}
}

// Mirrors the solver's CAP v1 algorithm with deliberately cheap test parameters.
func solveCapTestChallenge(token string, count, size, difficulty int) []int {
	fnv := func(text string) uint32 {
		hash := uint32(0x811c9dc5)
		for _, char := range text {
			hash = (hash ^ uint32(char)) * 16777619
		}
		return hash
	}
	expand := func(seed uint32, length int) string {
		var result strings.Builder
		for result.Len() < length {
			seed ^= seed << 13
			seed ^= seed >> 17
			seed ^= seed << 5
			fmt.Fprintf(&result, "%08x", seed)
		}
		return result.String()[:length]
	}
	solutions := make([]int, count)
	for i := range solutions {
		raw := token + strconv.Itoa(i+1)
		salt := expand(fnv(raw), size)
		target := expand(fnv(raw+"d"), difficulty)
		for nonce := 0; ; nonce++ {
			digest := sha256.Sum256([]byte(salt + strconv.Itoa(nonce)))
			if strings.HasPrefix(hex.EncodeToString(digest[:]), target) {
				solutions[i] = nonce
				break
			}
		}
	}
	return solutions
}
