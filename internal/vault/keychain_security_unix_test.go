//go:build !windows

package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeStandIn installs a fake `security` tool in dir that records its
// argv (one argument per line) and its stdin into files, and exits 0.
func writeStandIn(t *testing.T, dir string) {
	t.Helper()
	script := "#!/bin/sh\n" +
		"printf '%s\\n' \"$@\" > \"$MSSH_STANDIN_ARGV\"\n" +
		"cat > \"$MSSH_STANDIN_STDIN\"\n" +
		"exit 0\n"
	if err := os.WriteFile(filepath.Join(dir, "security"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
}

// standInArgs reads the recorded argv; a trailing empty line from printf
// is dropped.
func standInArgs(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return nil
	}
	return lines
}

// The real execRunner with a stand-in `security` on PATH: the process is
// started as `security -i` and the secret only travels on stdin.
func TestPOC10_SecurityPut_SecretNeverOnArgv(t *testing.T) {
	dir := t.TempDir()
	writeStandIn(t, dir)
	argvPath := filepath.Join(dir, "argv.txt")
	stdinPath := filepath.Join(dir, "stdin.txt")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("MSSH_STANDIN_ARGV", argvPath)
	t.Setenv("MSSH_STANDIN_STDIN", stdinPath)

	payload := base64.StdEncoding.EncodeToString([]byte(sentinel))
	b := &securityBackend{service: "mssh", run: execRunner}
	if err := b.put(context.Background(), "db|password|h.example.com|bob|ssh", []byte(payload)); err != nil {
		t.Fatal(err)
	}

	argv := standInArgs(t, argvPath)
	if len(argv) != 1 || argv[0] != "-i" {
		t.Errorf("security was started as %q, want [\"-i\"]", argv)
	}
	for _, a := range argv {
		if strings.Contains(a, sentinel) || strings.Contains(a, payload) {
			t.Errorf("secret found in process argv: %q", a)
		}
	}
	stdin, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(stdin, []byte(payload)) {
		t.Errorf("stdin must carry the payload, got %q", stdin)
	}
	if !bytes.HasSuffix(stdin, []byte("\n")) || bytes.Count(stdin, []byte("\n")) != 1 {
		t.Errorf("stdin must be one command line, got %q", stdin)
	}
	// Only the three values of the item appear on the command line.
	if !bytes.Contains(stdin, []byte(`-s "mssh"`)) || !bytes.Contains(stdin, []byte(`-a "db|password|h.example.com|bob|ssh"`)) {
		t.Errorf("stdin must name the service and the account, got %q", stdin)
	}

	// find and delete keep working without any secret on argv or stdin.
	if _, err := b.get(context.Background(), "db|password|h.example.com|bob|ssh"); err != nil {
		t.Errorf("get through the stand-in: %v", err)
	}
	argv = standInArgs(t, argvPath)
	if strings.Join(argv, " ") != "find-generic-password -s mssh -a db|password|h.example.com|bob|ssh -w" {
		t.Errorf("find argv = %q", argv)
	}
	if err := b.delete(context.Background(), "db|password|h.example.com|bob|ssh"); err != nil {
		t.Errorf("delete through the stand-in: %v", err)
	}
	argv = standInArgs(t, argvPath)
	if strings.Join(argv, " ") != "delete-generic-password -s mssh -a db|password|h.example.com|bob|ssh" {
		t.Errorf("delete argv = %q", argv)
	}
}

// execRunner reports the exit code and both output streams separately.
func TestPOC10_ExecRunner_CapturesOutputAndExitCode(t *testing.T) {
	ctx := context.Background()
	// stdin is delivered to the tool (cat echoes "in") before its output.
	stdout, stderr, code, err := execRunner(ctx, []byte("in"), "/bin/sh", "-c", "cat; echo out; echo err 1>&2; exit 3")
	if err != nil {
		t.Fatalf("exit 3 must be reported as a code, err = %v", err)
	}
	if code != 3 || string(stdout) != "inout\n" || string(stderr) != "err\n" {
		t.Errorf("code=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	stdout, stderr, code, err = execRunner(ctx, nil, "/bin/sh", "-c", "exit 0")
	if err != nil || code != 0 || len(stdout) != 0 || len(stderr) != 0 {
		t.Errorf("exit 0: code=%d stdout=%q stderr=%q err=%v", code, stdout, stderr, err)
	}
	if _, _, code, err = execRunner(ctx, nil, filepath.Join(t.TempDir(), "missing-tool")); err == nil || code != -1 {
		t.Errorf("missing tool: code=%d err=%v, want -1 and an error", code, err)
	}
}
