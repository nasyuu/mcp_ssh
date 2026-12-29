// Package skills ships the six generic MSSH agent skills (Q160) inside the
// binary and installs them into the data directory so MCP clients can load
// them. Skills are documentation for agents: they never grant permissions
// and only describe the tools and the operating rules.
package skills

import (
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed mssh mssh-debug mssh-log-analysis mssh-deployment mssh-k8s-diagnosis mssh-environment-check
var files embed.FS

// Names lists the shipped skills in stable order.
func Names() []string {
	entries, err := fs.ReadDir(files, ".")
	if err != nil {
		return nil
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// Read returns the SKILL.md text of one skill.
func Read(name string) (string, error) {
	b, err := fs.ReadFile(files, name+"/SKILL.md")
	if err != nil {
		return "", fmt.Errorf("skills: unknown skill %q", name)
	}
	return string(b), nil
}

// Install writes every skill below dir (<dir>/<name>/SKILL.md) and returns
// the written paths. Existing files are overwritten only when their content
// differs.
func Install(dir string) ([]string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var written []string
	for _, name := range Names() {
		text, err := Read(name)
		if err != nil {
			return nil, err
		}
		target := filepath.Join(dir, name, "SKILL.md")
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return nil, err
		}
		if cur, err := os.ReadFile(target); err == nil && string(cur) == text {
			continue
		}
		if err := os.WriteFile(target, []byte(text), 0o644); err != nil {
			return nil, err
		}
		written = append(written, target)
	}
	return written, nil
}

// Describe returns a one-line summary of each skill (first non-heading
// paragraph of its SKILL.md).
func Describe(name string) (string, error) {
	text, err := Read(name)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "---") {
			continue
		}
		return line, nil
	}
	return "", nil
}
