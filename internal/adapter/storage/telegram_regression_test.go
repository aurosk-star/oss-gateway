package storage

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestTelegramProbeRejectsInaccessibleChat(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/botsecret/getMe":
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":1}}`)
		case "/botsecret/getChat":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["chat_id"] != "inaccessible" {
				t.Errorf("getChat payload = %v, %v", body, err)
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`)
		default:
			t.Errorf("unexpected Telegram request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	driver, err := NewTelegram(Config{Type: "telegram", Endpoint: server.URL, Token: "secret", ChatID: "inaccessible"})
	if err != nil {
		t.Fatal(err)
	}
	if err := driver.Probe(t.Context()); err == nil {
		t.Fatal("Probe accepted a chat that the bot cannot access")
	}
}

func TestTelegramDeleteResponse(t *testing.T) {
	for _, tc := range []struct {
		name, description string
		wantError         bool
	}{
		{name: "already deleted", description: "Bad Request: message to delete not found"},
		{name: "permission denied", description: "Bad Request: message can't be deleted", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/botsecret/deleteMessage" {
					t.Errorf("unexpected Telegram request %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": 400, "description": tc.description})
			}))
			defer server.Close()

			driver, err := NewTelegram(Config{Type: "telegram", Endpoint: server.URL, Token: "secret", ChatID: "chat"})
			if err != nil {
				t.Fatal(err)
			}
			ref := Ref{Key: "object.txt", Metadata: map[string]string{"file_id": "file-1", "message_id": "42"}}
			if err := driver.Delete(t.Context(), ref); (err != nil) != tc.wantError {
				t.Fatalf("Delete() = %v, want error %t", err, tc.wantError)
			}
		})
	}
}

func TestTelegramPutRetriesExplicitRateLimit(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(body, []byte("ciphertext")) {
			t.Errorf("invalid upload body: %v", err)
		}
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"ok":false,"error_code":429,"parameters":{"retry_after":1}}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1,"document":{"file_id":"document"}}}`)
	}))
	defer server.Close()
	driver, err := NewTelegram(Config{Type: "telegram", Endpoint: server.URL, Token: "secret", ChatID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	info, err := driver.Put(ctx, Ref{Key: "part-1"}, strings.NewReader("ciphertext"), PutOptions{Size: 10})
	if err != nil || info.Metadata["file_id"] != "document" || attempts.Load() != 2 {
		t.Fatalf("upload got %d attempts, reference %v, error %v", attempts.Load(), info.Metadata, err)
	}
}
