// Package mcpconfig generates MCP client configuration for the supported
// clients (Q168). The generator only prints configuration text; it never
// edits the user's files, so the operator stays in control of where the
// text goes.
package mcpconfig

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// Supported clients.
const (
	ClientCodex         = "codex"
	ClientClaudeCode    = "claude-code"
	ClientClaudeDesktop = "claude-desktop"
	ClientCursor        = "cursor"
	ClientVSCode        = "vscode"
	ClientGeneric       = "generic"
	ClientInternal      = "internal"
)

// ServerName is the key used in mcpServers tables.
const ServerName = "mssh"

// Options describe how the MSSH server is reached.
type Options struct {
	// Command and Args start the server over stdio (default: mssh mcp serve).
	Command string
	Args    []string
	// Env is passed to the server process.
	Env map[string]string
	// URL switches to Streamable HTTP when non-empty (Q170: off by default).
	URL string
	// Preset selects the tool preset and is passed as an argument when set.
	Preset string
}

// Clients lists the supported client identifiers.
func Clients() []string {
	return []string{ClientClaudeCode, ClientClaudeDesktop, ClientCodex, ClientCursor, ClientGeneric, ClientInternal, ClientVSCode}
}

// Generate returns the configuration text for the client. Unknown clients
// are rejected so a typo never writes a bogus configuration.
func Generate(client string, opts Options) (string, error) {
	if opts.Command == "" {
		opts.Command = "mssh"
	}
	if len(opts.Args) == 0 {
		opts.Args = []string{"mcp", "serve"}
	}
	if opts.Preset != "" {
		opts.Args = append(append([]string(nil), opts.Args...), "--preset", opts.Preset)
	}
	env := map[string]string{}
	for k, v := range opts.Env {
		env[k] = v
	}
	if opts.URL != "" {
		switch client {
		case ClientClaudeDesktop, ClientCursor, ClientVSCode, ClientGeneric, ClientInternal:
			return jsonConfig(map[string]any{"type": "http", "url": opts.URL, "headers": map[string]string{}}), nil
		case ClientCodex:
			return fmt.Sprintf("[mcp_servers.%s]\nurl = %q\n", ServerName, opts.URL), nil
		case ClientClaudeCode:
			return fmt.Sprintf("claude mcp add --transport http %s %s\n", ServerName, shellQuote(opts.URL)), nil
		}
		return "", fmt.Errorf("mcpconfig: unknown client %q", client)
	}
	switch client {
	case ClientClaudeDesktop, ClientCursor, ClientVSCode, ClientGeneric, ClientInternal:
		server := map[string]any{"command": opts.Command, "args": opts.Args}
		if len(env) > 0 {
			server["env"] = env
		}
		return jsonConfig(map[string]any{"mcpServers": map[string]any{ServerName: server}}), nil
	case ClientCodex:
		var sb strings.Builder
		fmt.Fprintf(&sb, "[mcp_servers.%s]\ncommand = %q\nargs = [%s]\n", ServerName, opts.Command, quoteList(opts.Args))
		if len(env) > 0 {
			sb.WriteString("[mcp_servers.mssh.env]\n")
			for _, k := range sortedKeys(env) {
				fmt.Fprintf(&sb, "%s = %q\n", k, env[k])
			}
		}
		return sb.String(), nil
	case ClientClaudeCode:
		var sb strings.Builder
		fmt.Fprintf(&sb, "claude mcp add %s -- %s", ServerName, shellQuote(opts.Command))
		for _, a := range opts.Args {
			sb.WriteString(" ")
			sb.WriteString(shellQuote(a))
		}
		sb.WriteString("\n")
		if len(env) > 0 {
			sb.WriteString("# environment: ")
			for _, k := range sortedKeys(env) {
				fmt.Fprintf(&sb, "%s=%s ", k, env[k])
			}
			sb.WriteString("\n")
		}
		return sb.String(), nil
	}
	return "", fmt.Errorf("mcpconfig: unknown client %q", client)
}

// Hint tells the operator where the configuration usually goes.
func Hint(client string) string {
	switch client {
	case ClientClaudeDesktop:
		return "Claude Desktop: ~/Library/Application Support/Claude/claude_desktop_config.json (macOS) or %APPDATA%\\Claude\\claude_desktop_config.json (Windows)"
	case ClientCursor:
		return "Cursor: .cursor/mcp.json in the project or ~/.cursor/mcp.json"
	case ClientVSCode:
		return "VS Code Copilot: workspace-root .mcp.json or user mcp-config.json (portable mcpServers)"
	case ClientCodex:
		return "Codex: ~/.codex/config.toml"
	case ClientClaudeCode:
		return "Claude Code: run the printed command once; it registers the server"
	case ClientGeneric:
		return "Generic: merge the mcpServers entry into the client's MCP configuration"
	case ClientInternal:
		return "Internal clients: read the mcpServers entry from your configuration service"
	}
	return ""
}

func jsonConfig(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b) + "\n"
}

func quoteList(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(quoted, ", ")
}

func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		allowed := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_@%+=:,./-", r)
		return !allowed
	}) == -1 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
