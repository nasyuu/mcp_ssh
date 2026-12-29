package mcpconfig_test

import (
	"encoding/json"
	"strings"
	"testing"

	"mssh/internal/mcpconfig"
)

func TestJSONClientsProduceValidConfig(t *testing.T) {
	for _, c := range []string{mcpconfig.ClientClaudeDesktop, mcpconfig.ClientCursor, mcpconfig.ClientVSCode, mcpconfig.ClientGeneric, mcpconfig.ClientInternal} {
		text, err := mcpconfig.Generate(c, mcpconfig.Options{Env: map[string]string{"MSSH_DATA_DIR": "/srv/mssh"}, Preset: "debug"})
		if err != nil {
			t.Fatalf("%s: %v", c, err)
		}
		var cfg struct {
			MCPServers map[string]struct {
				Command string            `json:"command"`
				Args    []string          `json:"args"`
				Env     map[string]string `json:"env"`
			} `json:"mcpServers"`
		}
		if err := json.Unmarshal([]byte(text), &cfg); err != nil {
			t.Fatalf("%s: invalid JSON: %v\n%s", c, err, text)
		}
		srv, ok := cfg.MCPServers["mssh"]
		if !ok || srv.Command != "mssh" {
			t.Fatalf("%s: missing mssh server: %s", c, text)
		}
		want := "mcp serve --preset debug"
		if got := strings.Join(srv.Args, " "); got != want {
			t.Fatalf("%s: args = %q", c, got)
		}
		if srv.Env["MSSH_DATA_DIR"] != "/srv/mssh" {
			t.Fatalf("%s: env lost", c)
		}
		if mcpconfig.Hint(c) == "" {
			t.Fatalf("%s: no hint", c)
		}
	}
}

func TestCodexIsTOMLAndClaudeCodeIsACommand(t *testing.T) {
	toml, err := mcpconfig.Generate(mcpconfig.ClientCodex, mcpconfig.Options{Env: map[string]string{"A": "1", "B": "2"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"[mcp_servers.mssh]", "command = \"mssh\"", "args = [\"mcp\", \"serve\"]", "[mcp_servers.mssh.env]", "A = \"1\"", "B = \"2\""} {
		if !strings.Contains(toml, want) {
			t.Fatalf("codex config lacks %q:\n%s", want, toml)
		}
	}
	cmd, err := mcpconfig.Generate(mcpconfig.ClientClaudeCode, mcpconfig.Options{Args: []string{"mcp", "serve", "--data-dir", "/x y"}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(cmd, "claude mcp add mssh -- mssh mcp serve --data-dir '/x y'") {
		t.Fatalf("claude code command = %q", cmd)
	}
}

func TestHTTPTransportAndUnknownClients(t *testing.T) {
	text, err := mcpconfig.Generate(mcpconfig.ClientGeneric, mcpconfig.Options{URL: "http://127.0.0.1:8765/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if json.Unmarshal([]byte(text), &cfg) != nil || cfg["url"] != "http://127.0.0.1:8765/mcp" || cfg["type"] != "http" {
		t.Fatalf("http config = %s", text)
	}
	toml, err := mcpconfig.Generate(mcpconfig.ClientCodex, mcpconfig.Options{URL: "http://127.0.0.1:8765/mcp"})
	if err != nil || !strings.Contains(toml, "url = \"http://127.0.0.1:8765/mcp\"") {
		t.Fatalf("codex http = %q %v", toml, err)
	}
	if _, err := mcpconfig.Generate("editor-x", mcpconfig.Options{}); err == nil {
		t.Fatal("unknown client must be rejected")
	}
	if len(mcpconfig.Clients()) != 7 {
		t.Fatal("client list")
	}
}

func TestClaudeCodeQuotesExecutableAndShellMetacharacters(t *testing.T) {
	out, err := mcpconfig.Generate(mcpconfig.ClientClaudeCode, mcpconfig.Options{
		Command: "/opt/MSSH tools/mssh",
		Args:    []string{"mcp", "serve", "--data-dir", "/tmp/$HOME;test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "claude mcp add mssh -- '/opt/MSSH tools/mssh' mcp serve --data-dir '/tmp/$HOME;test'\n"; out != want {
		t.Fatalf("command = %q, want %q", out, want)
	}
}

func TestVSCodeHintMatchesPortableConfiguration(t *testing.T) {
	hint := mcpconfig.Hint(mcpconfig.ClientVSCode)
	if !strings.Contains(hint, "mcp-config.json") || !strings.Contains(hint, ".mcp.json") {
		t.Fatalf("portable mcpServers config is not a legacy editor mcp.json: %s", hint)
	}
}
