package storage

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestValidateKeyRejectsTraversal(t *testing.T) {
	for _, key := range []string{"", "../secret", "a/../../secret", "a\\b", "a?b", "a//b", "/"} {
		if _, err := ValidateKey(key); !errors.Is(err, ErrInvalidKey) {
			t.Fatalf("ValidateKey(%q) error = %v, want ErrInvalidKey", key, err)
		}
	}
	key, err := ValidateKey("/folder/object.jpg")
	if err != nil || key != "folder/object.jpg" {
		t.Fatalf("ValidateKey normalized key = %q, err = %v", key, err)
	}
}

func TestLocalEncryptedRoundTrip(t *testing.T) {
	driver, err := NewLocal(t.TempDir(), "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	defer driver.(interface{ Close() error }).Close()

	ctx := context.Background()
	if err := driver.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	want := []byte("encrypted object")
	ref := Ref{Key: "folder/object.txt"}
	info, err := driver.Put(ctx, ref, strings.NewReader(string(want)), PutOptions{Size: int64(len(want)), ContentType: "text/plain", Encrypted: true})
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(want)) {
		t.Fatalf("Put size = %d, want %d", info.Size, len(want))
	}
	stat, err := driver.Stat(ctx, ref)
	if err != nil || stat.Size != int64(len(want)) {
		t.Fatalf("Stat = %#v, err = %v", stat, err)
	}
	reader, err := driver.Get(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("Get = %q, want %q", got, want)
	}
	if err := driver.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if err := driver.Delete(ctx, ref); err != nil {
		t.Fatalf("second Delete = %v", err)
	}
	if _, err := driver.Stat(ctx, ref); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Stat after Delete error = %v", err)
	}
}

func TestTelegramDriverLifecycle(t *testing.T) {
	const content = "telegram object"
	var mu sync.Mutex
	var document []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost && r.URL.Path != "/file/botsecret/docs/object.txt" {
			t.Errorf("unexpected method %s for %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		switch r.URL.Path {
		case "/botsecret/getMe":
			_, _ = w.Write([]byte(`{"ok":true,"result":{"id":1}}`))
		case "/botsecret/getChat":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["chat_id"] != "chat" {
				t.Errorf("getChat payload = %v, %v", body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = io.WriteString(w, `{"ok":true,"result":{"id":12}}`)
		case "/botsecret/sendDocument":
			if err := r.ParseMultipartForm(4 << 10); err != nil {
				t.Errorf("invalid sendDocument multipart body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer r.MultipartForm.RemoveAll()
			file, header, err := r.FormFile("document")
			if err != nil {
				t.Errorf("missing sendDocument document: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			defer file.Close()
			document, err = io.ReadAll(file)
			if err != nil || header.Filename != "object.txt" || r.FormValue("chat_id") != "chat" {
				t.Errorf("unexpected sendDocument file = %q, chat_id = %q, read error = %v", header.Filename, r.FormValue("chat_id"), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":42,"document":{"file_id":"file-1","file_size":15,"mime_type":"text/plain"}}}`))
		case "/botsecret/getFile":
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["file_id"] != "file-1" {
				t.Errorf("getFile payload = %v, %v", body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"result":{"file_id":"file-1","file_size":15,"file_path":"docs/object.txt"}}`))
		case "/file/botsecret/docs/object.txt":
			if r.Method != http.MethodGet {
				t.Errorf("download method = %s, want GET", r.Method)
			}
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write(document)
		case "/botsecret/deleteMessage":
			var body struct {
				ChatID    string `json:"chat_id"`
				MessageID int    `json:"message_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ChatID != "chat" || body.MessageID != 42 {
				t.Errorf("deleteMessage payload = %+v, %v", body, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if document == nil {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to delete not found"}`)
				return
			}
			document = nil
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	driver, err := NewTelegram(Config{Type: "telegram", Endpoint: server.URL, Token: "secret", ChatID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := driver.Probe(ctx); err != nil {
		t.Fatal(err)
	}
	info, err := driver.Put(ctx, Ref{Key: "object.txt"}, strings.NewReader(content), PutOptions{Size: int64(len(content)), FileName: "object.txt", ContentType: "text/plain"})
	if err != nil {
		t.Fatal(err)
	}
	if info.Metadata["file_id"] != "file-1" || info.Metadata["message_id"] != "42" {
		t.Fatalf("Put metadata = %#v", info.Metadata)
	}
	reader, err := driver.Get(ctx, Ref{Key: "object.txt", Metadata: info.Metadata})
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(reader)
	reader.Close()
	if err != nil || string(got) != content {
		t.Fatalf("Get = %q, err = %v", got, err)
	}
	stat, err := driver.Stat(ctx, Ref{Key: "object.txt", Metadata: info.Metadata})
	if err != nil || stat.Size != int64(len(content)) {
		t.Fatalf("Stat = %#v, err = %v", stat, err)
	}
	if err := driver.Delete(ctx, Ref{Key: "object.txt", Metadata: info.Metadata}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Delete(ctx, Ref{Key: "object.txt", Metadata: info.Metadata}); err != nil {
		t.Fatalf("second Delete = %v", err)
	}
}
