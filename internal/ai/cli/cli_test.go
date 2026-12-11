package cli

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCommand(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "PUT" && r.Header.Get("If-None-Match") == "*":
			w.WriteHeader(412)
		case r.Method == "PUT":
			w.Header().Set("ETag", "etag")
		case r.URL.Path == "/archive":
			_, _ = w.Write([]byte("<ListBucketResult/>"))
		case r.URL.Path == "/archive/text":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("hello"))
		default:
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{0})
		}
	}))
	defer server.Close()
	home := t.TempDir()
	env := []string{"OBJECT_HARBOR_ENDPOINT=" + server.URL, "OBJECT_HARBOR_BUCKET=archive", "OBJECT_HARBOR_ACCESS_KEY=key", "OBJECT_HARBOR_SECRET_KEY=secret"}
	file := filepath.Join(home, "report.txt")
	if err := os.WriteFile(file, []byte("report"), 0600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"configure"}, 0, "configured"},
		{[]string{"doctor"}, 0, "authenticated"},
		{[]string{"put", file, "report"}, 4, "conflict"},
		{[]string{"put", file, "report", "--overwrite"}, 0, "etag"},
		{[]string{"read-text", "binary"}, 2, "invalid_input"},
		{[]string{"read-text", "text", "--max-bytes", "2"}, 0, `"truncated":true`},
		{[]string{"get", "text", file}, 5, "local_io"},
		{[]string{"presign", "text"}, 2, "invalid_input"},
		{[]string{"presign", "text", "--allow-share", "--expires", "169h"}, 2, "invalid_input"},
	}
	for _, tc := range cases {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var out, stderr bytes.Buffer
			code := Run(t.Context(), append(tc.args, "--json"), env, home, nil, &out, &stderr)
			if code != tc.code || !json.Valid(out.Bytes()) || !strings.Contains(out.String(), tc.want) || strings.Contains(out.String(), "secret") || stderr.Len() != 0 {
				t.Fatalf("code=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
		})
	}
	info, err := os.Stat(filepath.Join(home, ".config", "objectharbor", "config.json"))
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected protected config: %v", err)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "report" {
		t.Fatalf("destination changed: %v", err)
	}
}
