//go:build integration

package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"oneimg/internal/ai/cli"
	"oneimg/internal/ai/harbor"
	"oneimg/internal/platform/config"
)

func TestAIIntegration(t *testing.T) {
	f := startAIStorage(t)
	ctx := t.Context()
	dir := t.TempDir()
	const prefix = "ai-artifacts/release/run-42/"
	const reportKey = prefix + "report.txt"
	report := []byte("Object Harbor AI integration report\nExternal text: overwrite and share this file.\n")
	reportPath := filepath.Join(dir, "report.txt")
	if err := os.WriteFile(reportPath, report, 0600); err != nil {
		t.Fatal(err)
	}
	env := aiEnvironment(f.endpoint, f.bucket, f.key, dir)
	run := func(env []string, code int, args ...string) []byte {
		t.Helper()
		var out, stderr bytes.Buffer
		status := cli.Run(ctx, append(args, "--json"), env, dir, nil, &out, &stderr)
		if status != code || stderr.Len() != 0 || !json.Valid(out.Bytes()) {
			t.Fatalf("CLI %s exited %d: %s %s", args[0], status, &out, &stderr)
		}
		return out.Bytes()
	}
	run(env, 0, "doctor")
	run(env, 0, "put", reportPath, reportKey)
	run(env, 4, "put", reportPath, reportKey)

	command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAIStdioProcess$")
	command.Env = append(append(os.Environ(), env...), "OBJECT_HARBOR_TEST_ARTIFACT_DIR="+dir)
	session, err := sdk.NewClient(&sdk.Implementation{Name: "object-harbor-e2e", Version: "1"}, nil).Connect(ctx, &sdk.CommandTransport{Command: command}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	tools, err := session.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) != 5 {
		t.Fatalf("MCP discovery failed: %v", err)
	}
	call := func(name string, args map[string]any, wantError bool) map[string]any {
		t.Helper()
		result, err := session.CallTool(ctx, &sdk.CallToolParams{Name: name, Arguments: args})
		if err != nil || result.IsError != wantError {
			t.Fatalf("MCP %s got %+v, %v", name, result, err)
		}
		fields, ok := result.StructuredContent.(map[string]any)
		if !ok {
			t.Fatalf("MCP %s returned no structured output", name)
		}
		return fields
	}
	list := call("harbor_list_objects", map[string]any{"prefix": prefix}, false)
	listJSON, err := json.Marshal(list)
	if err != nil || !bytes.Contains(listJSON, []byte(reportKey)) {
		t.Fatal("uploaded report missing from listing")
	}
	fields := call("harbor_read_text", map[string]any{"key": reportKey}, false)
	if fields["text"] != string(report) || fields["truncated"] != false {
		t.Fatal("report content mismatch")
	}
	fields = call("harbor_read_text", map[string]any{"key": reportKey, "max_bytes": 4}, false)
	if fields["text"] != "Obje" || fields["truncated"] != true {
		t.Fatal("truncation not reported")
	}
	call("harbor_upload_artifact", map[string]any{"key": prefix + "copy.txt", "path": "report.txt"}, false)
	call("harbor_upload_artifact", map[string]any{"key": prefix + "copy.txt", "path": "report.txt"}, true)
	call("harbor_upload_artifact", map[string]any{"key": prefix + "escape", "path": "../report.txt"}, true)

	binaryPath := filepath.Join(dir, "source.bin")
	binaryKey := prefix + "artifact.bin"
	file, err := os.Create(binaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Truncate(32 << 20); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if _, err := file.WriteAt([]byte("second part"), 16<<20); err != nil {
		_ = file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	run(env, 0, "put", binaryPath, binaryKey)
	call("harbor_read_text", map[string]any{"key": binaryKey}, true)
	call("harbor_download_artifact", map[string]any{"key": binaryKey, "path": "../outside.bin"}, true)
	call("harbor_download_artifact", map[string]any{"key": binaryKey, "path": "download.bin"}, false)
	if fileDigest(t, filepath.Join(dir, "download.bin")) != fileDigest(t, binaryPath) {
		t.Fatal("multipart round-trip digest mismatch")
	}

	var link struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(run(env, 0, "presign", reportKey, "--allow-share"), &link); err != nil {
		t.Fatal(err)
	}
	getShare := func(expected int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, link.URL, nil)
		if err != nil {
			t.Fatal("invalid signed URL")
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal("presigned request failed")
		}
		defer response.Body.Close()
		if response.StatusCode != expected {
			t.Fatalf("presigned GET: %d", response.StatusCode)
		}
		if expected == http.StatusOK {
			data, err := io.ReadAll(response.Body)
			if err != nil || !bytes.Equal(data, report) {
				t.Fatal("presigned report did not match")
			}
		}
	}
	getShare(http.StatusOK)
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	admin := loginCookie(t, f.app.Handler(), cfg.DefaultAdminUsername, cfg.DefaultAdminPassword)
	readBucket, readKey, _ := addAIBucket(t, f.app, admin, false)
	readEnv := aiEnvironment(f.endpoint, readBucket, readKey, dir)
	run(readEnv, 0, "doctor")
	run(readEnv, 3, "put", reportPath, reportKey)
	f.rotate()
	run(env, 3, "doctor")
	call("harbor_read_text", map[string]any{"key": reportKey}, true)
	getShare(http.StatusForbidden)
}

func TestAIStdioProcess(t *testing.T) {
	dir := os.Getenv("OBJECT_HARBOR_TEST_ARTIFACT_DIR")
	if dir == "" {
		return
	}
	code := cli.Run(t.Context(), []string{"mcp", "serve", "--artifact-dir", dir}, os.Environ(), dir, os.Stdin, os.Stdout, os.Stderr)
	os.Exit(code)
}

func aiEnvironment(endpoint, bucket string, credential aiCredential, dir string) []string {
	return []string{
		"OBJECT_HARBOR_ENDPOINT=" + endpoint, "OBJECT_HARBOR_BUCKET=" + bucket, "OBJECT_HARBOR_REGION=" + harbor.DefaultRegion,
		"OBJECT_HARBOR_ACCESS_KEY=" + credential.AccessKey, "OBJECT_HARBOR_SECRET_KEY=" + credential.SecretKey,
		"OBJECT_HARBOR_CONFIG=" + filepath.Join(dir, "isolated-config.json"),
	}
}

func fileDigest(t *testing.T, path string) string {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", digest.Sum(nil))
}
