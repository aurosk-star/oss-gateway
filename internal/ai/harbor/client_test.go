package harbor

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.json")
	if err := os.WriteFile(path, []byte(`{"default":{"endpoint":"https://s3.example.com","bucket":"archive","access_key":"old","secret_key":"private"}}`), 0600); err != nil {
		t.Fatal(err)
	}
	env := []string{"OBJECT_HARBOR_CONFIG=" + path, "OBJECT_HARBOR_BUCKET=override"}
	cfg, err := LoadConfig(env, dir)
	if err != nil || cfg.Bucket != "override" || cfg.Region != "us-east-1" {
		t.Fatalf("unexpected config result: %v", err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadConfig(env, dir); err == nil {
		t.Fatal("accepted readable credentials")
	}
	cfg.Endpoint = "http://s3.example.com"
	if _, err := NewClient(cfg); err == nil {
		t.Fatal("accepted plaintext remote endpoint")
	}
}

func TestClientReadTextAndErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/archive/document":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("ab你好"))
		case "/archive/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0, 1, 2})
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("<Error><Code>QuotaExceeded</Code><Message>secret-url</Message></Error>"))
		}
	}))
	defer server.Close()
	c, err := NewClient(Config{Endpoint: server.URL, Bucket: "archive", AccessKey: "key", SecretKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.ReadText(t.Context(), "document", 4)
	if err != nil || got.Text != "ab" || !got.Truncated {
		t.Fatalf("text=%+v error=%v", got, err)
	}
	if _, err = c.ReadText(t.Context(), "binary", 0); !errors.Is(err, ErrInput) {
		t.Fatalf("binary error=%v", err)
	}
	_, err = c.ReadText(t.Context(), "other", 64)
	if !errors.Is(err, ErrQuota) || strings.Contains(err.Error(), "secret-url") {
		t.Fatalf("quota error=%v", err)
	}
}

func TestValidate(t *testing.T) {
	if _, err := NewClient(Config{}); !errors.Is(err, ErrConfig) {
		t.Fatalf("missing config: %v", err)
	}
	for _, key := range []string{"", "a\x00b", "\xff", strings.Repeat("a", 1025)} {
		if !errors.Is(validateKey(key), ErrInput) {
			t.Fatal("accepted invalid key")
		}
	}
	for _, lifetime := range []time.Duration{0, time.Millisecond, MaxLinkLifetime + time.Second} {
		if !errors.Is(validateLinkLifetime(lifetime), ErrInput) {
			t.Fatal("accepted invalid lifetime")
		}
	}
	client, err := NewClient(Config{Endpoint: "https://example.org", Bucket: "archive", AccessKey: "key", SecretKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{-1, MaxPageSize + 1} {
		if _, err := client.List(t.Context(), "", "", size); !errors.Is(err, ErrInput) {
			t.Fatal("accepted invalid page size")
		}
	}
}

func TestMultipartCompletionRetry(t *testing.T) {
	for _, scenario := range []struct {
		name        string
		retryStatus int
		want        error
	}{
		{"same upload succeeds", http.StatusOK, nil},
		{"lost outcome", http.StatusNotFound, ErrUnknown},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			var completions []string
			var completionBodies []string
			var requests, parts, aborts int
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				query := r.URL.Query()
				if r.URL.Path != "/archive/report" {
					t.Error("unexpected object key")
				}
				switch {
				case r.Method == http.MethodPost && query.Has("uploads"):
					requests++
					_, _ = io.WriteString(w, "<InitiateMultipartUploadResult><UploadId>upload-1</UploadId></InitiateMultipartUploadResult>")
				case r.Method == http.MethodPut && query.Get("uploadId") == "upload-1":
					parts++
					if _, err := io.Copy(io.Discard, r.Body); err != nil {
						t.Error(err)
					}
					w.Header().Set("ETag", `"part"`)
				case r.Method == http.MethodPost && query.Get("uploadId") == "upload-1":
					completions = append(completions, r.URL.RawQuery)
					body, err := io.ReadAll(io.LimitReader(r.Body, 4096))
					if err != nil {
						t.Error(err)
					}
					completionBodies = append(completionBodies, string(body))
					if r.Header.Get("If-None-Match") != "*" {
						t.Error("completion missing write condition")
					}
					if len(completions) == 1 {
						w.WriteHeader(http.StatusServiceUnavailable)
					} else {
						w.WriteHeader(scenario.retryStatus)
						if scenario.retryStatus == http.StatusOK {
							_, _ = io.WriteString(w, `<CompleteMultipartUploadResult><ETag>"complete"</ETag></CompleteMultipartUploadResult>`)
						}
					}
				case r.Method == http.MethodDelete && query.Get("uploadId") == "upload-1":
					aborts++
					w.WriteHeader(http.StatusNoContent)
				default:
					t.Error("unexpected multipart operation")
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			client, err := NewClient(Config{Endpoint: server.URL, Bucket: "archive", AccessKey: "key", SecretKey: "secret"})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "multipart")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			if err := file.Truncate(partBytes + 1); err != nil {
				t.Fatal(err)
			}
			_, err = client.PutOpenFile(t.Context(), "report", file, false)
			server.Close()
			wantAborts := 0
			if scenario.want != nil {
				wantAborts = 1
			}
			if !errors.Is(err, scenario.want) || requests != 1 || parts != 2 || aborts != wantAborts ||
				len(completions) != 2 || completions[0] != completions[1] || completionBodies[0] != completionBodies[1] {
				t.Fatalf("completion error=%v starts=%d parts=%d completions=%d aborts=%d", err, requests, parts, len(completions), aborts)
			}
		})
	}
}
