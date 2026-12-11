package objectharbor

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v3"
)

func TestSkill(t *testing.T) {
	read := func(path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	parts := strings.SplitN(string(read("SKILL.md")), "---\n", 3)
	var frontmatter struct {
		Name        string
		Description string
	}
	if len(parts) != 3 || parts[0] != "" || yaml.Unmarshal([]byte(parts[1]), &frontmatter) != nil || frontmatter.Name != "object-harbor" || frontmatter.Description == "" {
		t.Fatal("invalid Skill frontmatter")
	}
	for _, reference := range []string{"ai-artifacts/<project>/<run-id>/<filename>", "doctor --json", "harbor_read_text", "--allow-share", "truncated", "ETag"} {
		if !strings.Contains(parts[2], reference) {
			t.Fatalf("missing Skill workflow reference %s", reference)
		}
	}
	type server struct {
		Command string
		Args    []string
		Env     map[string]string
		EnvVars []string `toml:"env_vars"`
	}
	for _, filename := range []string{"claude-code.json", "mcp.json"} {
		var example struct {
			Servers map[string]server `json:"mcpServers"`
		}
		if err := json.Unmarshal(read("examples/"+filename), &example); err != nil {
			t.Fatal(err)
		}
		entry := example.Servers["object_harbor"]
		if entry.Command != "objectharbor" || !slices.Equal(entry.Args, []string{"mcp", "serve"}) {
			t.Fatalf("invalid MCP entry in %s", filename)
		}
		if filename == "claude-code.json" &&
			(entry.Env["OBJECT_HARBOR_ACCESS_KEY"] != "${OBJECT_HARBOR_ACCESS_KEY}" || entry.Env["OBJECT_HARBOR_SECRET_KEY"] != "${OBJECT_HARBOR_SECRET_KEY}") {
			t.Fatal("Claude Code example must reference the runtime environment")
		}
	}
	var codex struct {
		Servers map[string]server `toml:"mcp_servers"`
	}
	if err := toml.Unmarshal(read("examples/codex.toml"), &codex); err != nil {
		t.Fatal(err)
	}
	entry := codex.Servers["object_harbor"]
	if entry.Command != "objectharbor" || !slices.Equal(entry.Args, []string{"mcp", "serve"}) ||
		!slices.Contains(entry.EnvVars, "OBJECT_HARBOR_ACCESS_KEY") || !slices.Contains(entry.EnvVars, "OBJECT_HARBOR_SECRET_KEY") {
		t.Fatal("invalid Codex MCP entry")
	}
}
