package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"oneimg/internal/ai/harbor"
)

func TestMCP(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(strings.Repeat("<", harbor.MaxTextBytes+1)))
	}))
	defer upstream.Close()
	client, err := harbor.NewClient(harbor.Config{Endpoint: upstream.URL, Bucket: "archive", AccessKey: "key", SecretKey: "secret"})
	if err != nil {
		t.Fatal(err)
	}

	for _, transfers := range []bool{false, true} {
		dir := ""
		if transfers {
			dir = t.TempDir()
			outside := t.TempDir()
			if err := os.WriteFile(filepath.Join(outside, "file"), []byte("outside"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(dir, "outside")); err != nil {
				t.Fatal(err)
			}
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		server, closeServer, err := NewServer(client, dir)
		if err != nil {
			t.Fatal(err)
		}
		defer closeServer()
		a, b := sdk.NewInMemoryTransports()
		ss, err := server.Connect(ctx, a, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer ss.Close()
		session, err := sdk.NewClient(&sdk.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, b, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		list, err := session.ListTools(ctx, nil)
		count := 3
		if transfers {
			count = 5
		}
		if err != nil || len(list.Tools) != count {
			t.Fatalf("unexpected tools: %+v %v", list, err)
		}
		result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "harbor_read_text", Arguments: map[string]any{"key": "report"}})
		if err != nil || result.IsError {
			t.Fatalf("read failed: %v", err)
		}
		checkBoundedText(t, result)
		if !transfers {
			continue
		}
		for _, path := range []string{"/tmp/outside", "../outside", "dir/../outside", "outside/file"} {
			call := &sdk.CallToolParams{Name: "harbor_download_artifact", Arguments: map[string]any{"key": "report", "path": path}}
			result, err := session.CallTool(ctx, call)
			if err != nil || !result.IsError {
				t.Fatalf("accepted unsafe path %q: %v", path, err)
			}
		}
		result, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "harbor_upload_artifact", Arguments: map[string]any{"key": "report", "path": "outside/file"}})
		if err != nil || !result.IsError {
			t.Fatalf("accepted upload from an external symlink: %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		result, err = session.CallTool(ctx, &sdk.CallToolParams{Name: "harbor_download_artifact", Arguments: map[string]any{"key": "report", "path": "report"}})
		if err != nil || !result.IsError {
			t.Fatalf("accepted replacement: %v", err)
		}
	}
}

func checkBoundedText(t *testing.T, result *sdk.CallToolResult) {
	t.Helper()
	payload, err := json.Marshal(result)
	if err != nil || len(payload) > 512<<10 {
		t.Fatalf("tool result has %d bytes: %v", len(payload), err)
	}
	content, ok := result.StructuredContent.(map[string]any)
	if !ok || content["truncated"] != true || content["text"] == "" {
		t.Fatal("expected nonempty truncated text")
	}
}
