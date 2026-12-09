package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	cryptoadapter "oneimg/internal/adapter/crypto"
	"oneimg/internal/domain"
	"oneimg/internal/service"
)

type capVerifierStub struct {
	proofIssued bool
	proofUsed   bool
}

func (stub *capVerifierStub) Challenge(difficulty int) service.CapChallenge {
	return service.CapChallenge{
		Challenge: service.CapChallengeParameters{Count: 50, Size: 32, Difficulty: difficulty},
		Token:     "challenge", Expires: 1000,
	}
}

func (stub *capVerifierStub) Redeem(token string, solutions []int) (string, int64, bool) {
	if stub.proofIssued || token != "challenge" || len(solutions) != 1 || solutions[0] != 42 {
		return "", 0, false
	}
	stub.proofIssued = true
	return "cap-proof", 2000, true
}

func (stub *capVerifierStub) Consume(token string) bool {
	if !stub.proofIssued || stub.proofUsed || token != "cap-proof" {
		return false
	}
	stub.proofUsed = true
	return true
}

type turnstileVerifierFunc func(context.Context, string, string, string) (bool, bool)

func (verify turnstileVerifierFunc) Validate(ctx context.Context, token, secret, remoteIP string) (bool, bool) {
	return verify(ctx, token, secret, remoteIP)
}

func TestHumanVerificationFallsBackToCapAfterTurnstileRejectsSecret(t *testing.T) {
	cipher := cryptoadapter.NewAESGCMCipher("test config secret")
	ciphertext, err := cipher.Encrypt("turnstile-secret")
	if err != nil {
		t.Fatal(err)
	}
	auth := &authServiceFake{settings: domain.AuthSettings{
		VerifyMethod: service.VerifyTurnstile, TurnstileSiteKey: "0x0000000000000000", TurnstileSecretCiphertext: ciphertext,
		CappowDifficulty: 3, StartRegister: true,
	}}
	verify := turnstileVerifierFunc(func(_ context.Context, token, secret, remoteIP string) (bool, bool) {
		if secret != "turnstile-secret" || remoteIP != "192.0.2.1" {
			t.Error("Turnstile verification did not receive the decrypted secret and client IP")
		}
		switch token {
		case "valid-response":
			return true, false
		case "invalid-response":
			return false, false
		case "bad-secret":
			return false, true
		default:
			t.Errorf("unexpected Turnstile token %q", token)
			return false, false
		}
	})
	router := gin.New()
	controller := NewAuthController(auth, time.Hour, false).WithHumanVerification(service.NewHumanVerification(&capVerifierStub{}, verify, cipher))
	controller.Register(router.Group("/api"))
	request := func(method, path, body string, status int) string {
		t.Helper()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, "/api"+path, strings.NewReader(body)))
		if response.Code != status {
			t.Fatalf("%s %s = %d %s, want %d", method, path, response.Code, response.Body, status)
		}
		return response.Body.String()
	}
	assertVerifyMethod := func(method string) {
		t.Helper()
		body := request(http.MethodGet, "/settings/login", "", http.StatusOK)
		if !strings.Contains(body, `"verify_method":"`+method+`"`) || !strings.Contains(body, `"turnstile_site_key":"0x0000000000000000"`) || strings.Contains(body, "turnstile-secret") || strings.Contains(body, ciphertext) {
			t.Fatalf("unexpected public settings: %s", body)
		}
	}
	assertVerifyMethod(service.VerifyTurnstile)
	request(http.MethodPost, "/login", `{"action":"guest","turnstileToken":"valid-response"}`, http.StatusOK)
	failed := request(http.MethodPost, "/login", `{"action":"guest","turnstileToken":"invalid-response","capToken":"cap-proof"}`, http.StatusForbidden)
	if strings.Contains(failed, "verify_fallback") {
		t.Fatalf("bad token unexpectedly changed the verification method: %s", failed)
	}
	assertVerifyMethod(service.VerifyTurnstile)
	failed = request(http.MethodPost, "/register", `{"username":"new-user","password":"password","turnstileToken":"bad-secret"}`, http.StatusForbidden)
	if !strings.Contains(failed, `"verify_fallback":"cappow"`) {
		t.Fatalf("registration did not advertise CAP fallback: %s", failed)
	}
	assertVerifyMethod(service.VerifyCappow)
	failed = request(http.MethodPost, "/login", `{"action":"guest","turnstileToken":"valid-response"}`, http.StatusForbidden)
	if !strings.Contains(failed, `"verify_fallback":"cappow"`) {
		t.Fatalf("login page with stale settings did not receive CAP fallback: %s", failed)
	}
	var challenge service.CapChallenge
	challengeResponse := request(http.MethodPost, "/verify/cappow/challenge", "", http.StatusOK)
	if err := json.Unmarshal([]byte(challengeResponse), &challenge); err != nil || challenge.Challenge.Difficulty != 3 || challenge.Token != "challenge" || challenge.Expires != 1000 {
		t.Fatalf("unexpected challenge payload: %s, error = %v", challengeResponse, err)
	}
	const capRedeemBody = `{"token":"challenge","solutions":[42]}`
	proof := request(http.MethodPost, "/verify/cappow/redeem", capRedeemBody, http.StatusOK)
	if !strings.Contains(proof, `"success":true`) || !strings.Contains(proof, `"token":"cap-proof"`) || !strings.Contains(proof, `"expires":2000`) {
		t.Fatalf("unexpected redeem payload: %s", proof)
	}
	request(http.MethodPost, "/verify/cappow/redeem", capRedeemBody, http.StatusForbidden)
	invalid := request(http.MethodPost, "/verify/cappow/redeem", `{"solutions":"invalid"}`, http.StatusBadRequest)
	if !strings.Contains(invalid, `"error":"invalid_body"`) {
		t.Fatalf("unexpected malformed payload response: %s", invalid)
	}
	auth.settings.StartRegister = false
	failed = request(http.MethodPost, "/register", `{"username":"new-user","password":"password","capToken":"cap-proof"}`, http.StatusForbidden)
	if !strings.Contains(failed, "暂未开放注册") {
		t.Fatalf("unexpected registration gate: %s", failed)
	}
	auth.settings.StartRegister = true
	request(http.MethodPost, "/register", `{"username":"new-user","password":"password","capToken":"cap-proof"}`, http.StatusOK)
	request(http.MethodPost, "/login", `{"action":"guest","capToken":"cap-proof"}`, http.StatusForbidden)
}
