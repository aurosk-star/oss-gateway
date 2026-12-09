package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"time"

	"oneimg/internal/service"
)

const (
	capChallengeCount      = 50
	capChallengeSize       = 32
	capChallengeDifficulty = 4
	capChallengeTTL        = 10 * time.Minute
	capRedeemTTL           = 20 * time.Minute
	capJWTHeader           = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9" // {"alg":"HS256","typ":"JWT"}
)

// CapPow implements the CAP widget's v1 challenge format. The random signing
// key shares the lifetime of the replay state so a restart expires old proofs.
type CapPow struct {
	key         [32]byte
	mu          sync.Mutex
	challenges  map[string]int64
	tokens      map[string]int64
	nextCleanup int64
}

func NewCapPow() *CapPow {
	cap := &CapPow{challenges: make(map[string]int64), tokens: make(map[string]int64)}
	rand.Read(cap.key[:])
	return cap
}

type capClaims struct {
	Nonce      string `json:"n"`
	Count      int    `json:"c"`
	Size       int    `json:"s"`
	Difficulty int    `json:"d"`
	Expiry     int64  `json:"exp"`
	IssuedAt   int64  `json:"iat"`
}

func (cap *CapPow) Challenge(difficulty int) service.CapChallenge {
	if difficulty < 1 || difficulty > service.MaxCappowDifficulty {
		difficulty = capChallengeDifficulty
	}
	now := time.Now()
	claims := capClaims{
		Nonce: capRandomHex(25), Count: capChallengeCount, Size: capChallengeSize, Difficulty: difficulty,
		IssuedAt: now.UnixMilli(), Expiry: now.Add(capChallengeTTL).UnixMilli(),
	}
	payload, _ := json.Marshal(claims)
	input := capJWTHeader + "." + base64.RawURLEncoding.EncodeToString(payload)
	signature := base64.RawURLEncoding.EncodeToString(cap.sign(input))
	return service.CapChallenge{
		Challenge: service.CapChallengeParameters{Count: claims.Count, Size: claims.Size, Difficulty: claims.Difficulty},
		Token:     input + "." + signature, Expires: claims.Expiry,
	}
}

func (cap *CapPow) Redeem(challengeToken string, solutions []int) (string, int64, bool) {
	if len(challengeToken) > 1024 || len(solutions) != capChallengeCount {
		return "", 0, false
	}
	input, signature, found := strings.Cut(challengeToken, ".")
	if !found || input != capJWTHeader {
		return "", 0, false
	}
	payload, signature, found := strings.Cut(signature, ".")
	if !found || !hmac.Equal([]byte(signature), []byte(base64.RawURLEncoding.EncodeToString(cap.sign(input+"."+payload)))) {
		return "", 0, false
	}
	body, err := base64.RawURLEncoding.DecodeString(payload)
	var claims capClaims
	if err != nil || json.Unmarshal(body, &claims) != nil || time.Now().UnixMilli() >= claims.Expiry {
		return "", 0, false
	}
	for index, solution := range solutions {
		if !capSolutionValid(challengeToken, claims.Size, claims.Difficulty, index+1, solution) {
			return "", 0, false
		}
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	now := time.Now().UnixMilli()
	cap.prune(now)
	if cap.challenges[signature] > now || now >= claims.Expiry {
		return "", 0, false
	}
	token := capRandomHex(32)
	expires := now + capRedeemTTL.Milliseconds()
	cap.challenges[signature] = claims.Expiry
	cap.tokens[token] = expires
	return token, expires, true
}

func (cap *CapPow) Consume(token string) bool {
	cap.mu.Lock()
	defer cap.mu.Unlock()
	now := time.Now().UnixMilli()
	cap.prune(now)
	expires := cap.tokens[token]
	delete(cap.tokens, token)
	return now < expires
}

func (cap *CapPow) prune(now int64) {
	if now < cap.nextCleanup {
		return
	}
	cap.nextCleanup = now + time.Minute.Milliseconds()
	for signature, expires := range cap.challenges {
		if now >= expires {
			delete(cap.challenges, signature)
		}
	}
	for token, expires := range cap.tokens {
		if now >= expires {
			delete(cap.tokens, token)
		}
	}
}

func (cap *CapPow) sign(input string) []byte {
	mac := hmac.New(sha256.New, cap.key[:])
	mac.Write([]byte(input))
	return mac.Sum(nil)
}

func capRandomHex(size int) string {
	b := make([]byte, size)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func capSolutionValid(token string, size, difficulty, index, nonce int) bool {
	if nonce < 0 {
		return false
	}
	// CAP v1 derives the salt and target from FNV-1a and a xorshift sequence.
	hash := fnv.New32a()
	hash.Write([]byte(token + strconv.Itoa(index)))
	salt := capExpand(hash.Sum32(), size)
	hash.Write([]byte("d"))
	target := capExpand(hash.Sum32(), difficulty)
	digest := sha256.Sum256([]byte(salt + strconv.Itoa(nonce)))
	return strings.HasPrefix(hex.EncodeToString(digest[:]), target)
}

func capExpand(seed uint32, length int) string {
	var result strings.Builder
	const digits = "0123456789abcdef"
	for result.Len() < length {
		seed ^= seed << 13
		seed ^= seed >> 17
		seed ^= seed << 5
		for shift := 28; shift >= 0; shift -= 4 {
			result.WriteByte(digits[(seed>>shift)&15])
		}
	}
	return result.String()[:length]
}
