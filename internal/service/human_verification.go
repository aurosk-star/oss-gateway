package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"oneimg/internal/domain"
)

const (
	VerifyNone          = "none"
	VerifyTurnstile     = "turnstile"
	VerifyCappow        = "cappow"
	MaxCappowDifficulty = 16

	turnstileFallbackTTL = 10 * time.Minute
)

type CapChallenge struct {
	Challenge CapChallengeParameters `json:"challenge"`
	Token     string                 `json:"token"`
	Expires   int64                  `json:"expires"`
}

type CapChallengeParameters struct {
	Count      int `json:"c"`
	Size       int `json:"s"`
	Difficulty int `json:"d"`
}

type CapVerifier interface {
	Challenge(difficulty int) CapChallenge
	Redeem(challengeToken string, solutions []int) (token string, expires int64, ok bool)
	Consume(token string) bool
}

type TurnstileVerifier interface {
	Validate(ctx context.Context, token, secret, remoteIP string) (success, invalidSecret bool)
}

type HumanVerification struct {
	cap       CapVerifier
	turnstile TurnstileVerifier
	cipher    SecretCipher

	mu                   sync.Mutex
	rejectedCiphertext   string
	turnstileUnavailable time.Time
}

func NewHumanVerification(cap CapVerifier, turnstile TurnstileVerifier, cipher SecretCipher) *HumanVerification {
	return &HumanVerification{cap: cap, turnstile: turnstile, cipher: cipher}
}

func (v *HumanVerification) PublicSettings(settings domain.AuthSettings) (method, siteKey string) {
	return v.effectiveMethod(settings), settings.TurnstileSiteKey
}

func ValidTurnstileSiteKey(siteKey string) bool {
	siteKey = strings.TrimSpace(siteKey)
	return strings.HasPrefix(siteKey, "0x") && len(siteKey) >= 16
}

func (v *HumanVerification) effectiveMethod(settings domain.AuthSettings) string {
	switch settings.VerifyMethod {
	case VerifyTurnstile:
		ciphertext := strings.TrimSpace(settings.TurnstileSecretCiphertext)
		if !ValidTurnstileSiteKey(settings.TurnstileSiteKey) || ciphertext == "" {
			return VerifyCappow
		}
		v.mu.Lock()
		rejected := v.rejectedCiphertext == ciphertext && time.Now().Before(v.turnstileUnavailable)
		v.mu.Unlock()
		if rejected {
			return VerifyCappow
		}
		return VerifyTurnstile
	case VerifyCappow:
		return VerifyCappow
	default:
		// Legacy installations may still carry the retired online POW mode.
		return VerifyNone
	}
}

func (v *HumanVerification) Verify(ctx context.Context, settings domain.AuthSettings, turnstileToken, capToken, remoteIP string) (fallback string, err error) {
	switch v.effectiveMethod(settings) {
	case VerifyTurnstile:
		if turnstileToken == "" {
			return "", domain.Wrap(domain.KindForbidden, "请完成人机验证", nil)
		}
		if v.cipher == nil || v.turnstile == nil {
			return "", domain.Wrap(domain.KindForbidden, "人机验证失败，请重试", nil)
		}
		ciphertext := strings.TrimSpace(settings.TurnstileSecretCiphertext)
		secret, err := v.cipher.Decrypt(ciphertext)
		if err != nil || strings.TrimSpace(secret) == "" {
			return v.rejectTurnstile(ciphertext)
		}
		ok, invalidSecret := v.turnstile.Validate(ctx, turnstileToken, strings.TrimSpace(secret), remoteIP)
		if invalidSecret {
			return v.rejectTurnstile(ciphertext)
		}
		if !ok {
			return "", domain.Wrap(domain.KindForbidden, "人机验证失败，请重试", nil)
		}
	case VerifyCappow:
		if capToken == "" {
			if settings.VerifyMethod == VerifyTurnstile && turnstileToken != "" {
				return VerifyCappow, domain.Wrap(domain.KindForbidden, "人机验证配置异常，请稍后重试", nil)
			}
			return "", domain.Wrap(domain.KindForbidden, "请完成人机验证", nil)
		}
		if v.cap == nil || !v.cap.Consume(capToken) {
			return "", domain.Wrap(domain.KindForbidden, "人机验证失败，请重试", nil)
		}
	}
	return "", nil
}

func (v *HumanVerification) rejectTurnstile(ciphertext string) (string, error) {
	v.mu.Lock()
	v.rejectedCiphertext = ciphertext
	v.turnstileUnavailable = time.Now().Add(turnstileFallbackTTL)
	v.mu.Unlock()
	return VerifyCappow, domain.Wrap(domain.KindForbidden, "人机验证配置异常，请稍后重试", nil)
}

func (v *HumanVerification) CapChallenge(difficulty int) (CapChallenge, error) {
	if v.cap == nil {
		return CapChallenge{}, domain.Wrap(domain.KindInternal, "生成验证挑战失败", nil)
	}
	return v.cap.Challenge(difficulty), nil
}

func (v *HumanVerification) RedeemCapChallenge(token string, solutions []int) (string, int64, bool) {
	if v.cap == nil {
		return "", 0, false
	}
	return v.cap.Redeem(token, solutions)
}
