// Package alias resolves the CLI shortcut forms (Q162): a bare host name,
// user@host, an IP, and optional -J/--jump, -l/--user and -p/--port overrides.
// If the first word is a built-in command, no shortcut applies; connecting to
// a host with the same name as a command therefore requires an explicit
// `mssh connect <name>`.
package alias

import (
	"fmt"
	"strings"
)

// Kind is the action a shortcut resolves to.
type Kind string

const (
	// Connect opens an interactive session to Target.
	Connect Kind = "connect"
	// Exec runs Command on Target.
	Exec Kind = "exec"
)

// Shortcut is a resolved command-line shortcut.
type Shortcut struct {
	Kind    Kind
	Target  string
	User    string
	Port    int
	Jump    []string
	Command string
}

// BuiltinNames lists CLI command words that take precedence over shortcuts.
var BuiltinNames = map[string]bool{
	"init": true, "version": true, "help": true, "doctor": true, "completion": true,
	"config": true, "daemon": true, "mcp": true, "host": true, "group": true,
	"credential": true, "vault": true, "fingerprint": true, "profile": true,
	"connect": true, "shell": true, "exec": true, "run": true, "session": true,
	"task": true, "batch": true, "workflow": true, "plan": true, "log": true,
	"capture": true, "diagnose": true, "file": true, "upload": true, "download": true,
	"transfer": true, "sync": true, "diff": true, "archive": true, "service": true,
	"container": true, "compose": true, "k8s": true, "helm": true, "tunnel": true,
	"client": true, "policy": true, "approval": true, "audit": true, "emergency": true,
	"tui": true, "interactive": true, "use": true, "command": true, "commands": true,
	"audit-verify": true, "share": true, "repl": true,
	"backup": true, "migrate": true, "update": true,
}

// Resolve parses args and returns a shortcut, or nil when the invocation is a
// regular command (or empty / global-flag-only).
func Resolve(args []string) (*Shortcut, error) {
	if len(args) == 0 {
		return nil, nil
	}
	idx := 0
	sc := &Shortcut{Kind: Connect}
	consumedFlag := false
	for idx < len(args) {
		tok := args[idx]
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		consumed, err := parseOption(sc, args, idx)
		if err != nil {
			if strings.HasPrefix(tok, "--") {
				return nil, nil
			}
			return nil, err
		}
		consumedFlag = true
		idx += consumed
	}
	if idx >= len(args) {
		if consumedFlag {
			return nil, nil
		}
		return nil, nil
	}
	first := args[idx]
	if BuiltinNames[first] {
		return nil, nil
	}
	target := first
	if i := strings.LastIndex(first, "@"); i > 0 {
		sc.User = first[:i]
		target = first[i+1:]
	}
	if target == "" {
		return nil, fmt.Errorf("shortcut %q: target is empty", first)
	}
	sc.Target = target
	rest := args[idx+1:]
	i := 0
	for i < len(rest) {
		tok := rest[i]
		if tok == "--" {
			i++
			break
		}
		if !strings.HasPrefix(tok, "-") || tok == "-" {
			break
		}
		consumed, err := parseOption(sc, rest, i)
		if err != nil {
			return nil, err
		}
		i += consumed
	}
	if i < len(rest) {
		sc.Kind = Exec
		parts := make([]string, len(rest)-i)
		for j := range parts {
			parts[j] = shellToken(rest[i+j])
		}
		sc.Command = strings.Join(parts, " ")
	}
	return sc, nil
}

// parseOption parses one option starting at args[i] and returns how many
// arguments it consumed.
func parseOption(sc *Shortcut, args []string, i int) (int, error) {
	tok := args[i]
	var name, val string
	hasEq := false
	if eq := strings.Index(tok, "="); eq >= 0 {
		name, val = tok[:eq], tok[eq+1:]
		hasEq = true
	} else {
		name = tok
	}
	value := func() (string, int, error) {
		if hasEq {
			return val, 1, nil
		}
		if i+1 >= len(args) {
			return "", 0, fmt.Errorf("flag %s needs a value", name)
		}
		return args[i+1], 2, nil
	}
	switch name {
	case "-J", "--jump":
		v, n, err := value()
		if err != nil {
			return 0, err
		}
		for _, j := range strings.Split(v, ",") {
			if j = strings.TrimSpace(j); j != "" {
				sc.Jump = append(sc.Jump, j)
			}
		}
		return n, nil
	case "-l", "--user":
		v, n, err := value()
		if err != nil {
			return 0, err
		}
		sc.User = v
		return n, nil
	case "-p", "--port":
		v, n, err := value()
		if err != nil {
			return 0, err
		}
		var port int
		if _, err := fmt.Sscanf(v, "%d", &port); err != nil || port <= 0 || port > 65535 {
			return 0, fmt.Errorf("invalid port %q", v)
		}
		sc.Port = port
		return n, nil
	default:
		return 0, fmt.Errorf("unknown option %s (use `mssh exec` for remote flags)", name)
	}
}

// shellToken keeps one already-parsed argv element intact inside the remote
// command string.
func shellToken(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("_-./:=@%+,", r):
		default:
			safe = false
		}
		if !safe {
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
