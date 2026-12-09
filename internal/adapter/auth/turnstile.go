package auth

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const turnstileSiteVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

type TurnstileVerifier struct {
	client   *http.Client
	endpoint string
}

func NewTurnstileVerifier() *TurnstileVerifier {
	return &TurnstileVerifier{
		endpoint: turnstileSiteVerifyURL,
		client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (v *TurnstileVerifier) Validate(ctx context.Context, token, secret, remoteIP string) (success, invalidSecret bool) {
	if token == "" || len(token) > 2048 || secret == "" {
		return false, false
	}
	form := url.Values{"secret": {secret}, "response": {token}}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, v.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false, false
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := v.client.Do(request)
	if err != nil {
		return false, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return false, false
	}
	const maxResponseBytes = 64 << 10
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	var result struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err != nil || len(body) > maxResponseBytes || json.Unmarshal(body, &result) != nil {
		return false, false
	}
	for _, code := range result.ErrorCodes {
		if code == "invalid-input-secret" || code == "missing-input-secret" {
			return false, true
		}
	}
	return result.Success, false
}
