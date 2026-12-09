package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTurnstileVerifierDistinguishesInvalidSecret(t *testing.T) {
	for _, test := range []struct {
		name, body    string
		status        int
		ok, badSecret bool
	}{
		{"success", `{"success":true}`, http.StatusOK, true, false},
		{"bad token", `{"success":false,"error-codes":["invalid-input-response"]}`, http.StatusOK, false, false},
		{"bad secret", `{"success":false,"error-codes":["invalid-input-secret"]}`, http.StatusOK, false, true},
		{"provider out", `{"success":false,"error-codes":["missing-input-secret"]}`, http.StatusBadGateway, false, false},
		{"unparseable", `invalid`, http.StatusOK, false, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.ParseForm() != nil || r.PostForm.Get("secret") != "private" || r.PostForm.Get("response") != "user-token" || r.PostForm.Get("remoteip") != "192.0.2.1" {
					t.Errorf("invalid Turnstile request method or payload")
				}
				w.WriteHeader(test.status)
				io.WriteString(w, test.body)
			}))
			defer server.Close()
			verifier := NewTurnstileVerifier()
			verifier.endpoint = server.URL
			ok, badSecret := verifier.Validate(context.Background(), "user-token", "private", "192.0.2.1")
			if ok != test.ok || badSecret != test.badSecret {
				t.Fatalf("Validate = (%v, %v), want (%v, %v)", ok, badSecret, test.ok, test.badSecret)
			}
		})
	}
}
