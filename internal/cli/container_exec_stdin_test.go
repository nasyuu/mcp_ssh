package cli_test

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"

	"mssh/internal/cli"
)

// runContainerCLIWithStdin executes the CLI with an injected standard input so
// the container exec input flags can be observed as request bytes (Q102, Q103).
func runContainerCLIWithStdin(t *testing.T, f *containerShellFake, stdin string, args ...string) (string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := cli.NewRootWithBackend(strings.NewReader(stdin), &out, &errOut, f)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), err
}

// TestContainerExecCLIInput proves the container exec command can carry
// literal, base64 (binary-safe) and piped standard input into the
// container.exec request, and rejects malformed base64 locally (Q102, Q103).
func TestContainerExecCLIInput(t *testing.T) {
	f := &containerShellFake{}
	out, err := runContainerCLIWithStdin(t, f, "", "container", "exec", "web", "--text", "hello", "--", "cat")
	if err != nil {
		t.Fatalf("exec --text: %v (output %q)", err, out)
	}
	if f.last.Action != "container.exec" || f.last.ID != "web" || f.last.Exec == nil {
		t.Fatalf("exec request = %+v", f.last)
	}
	if string(f.last.Exec.Input) != "hello" {
		t.Fatalf("exec --text input = %q, want hello", f.last.Exec.Input)
	}
	if len(f.last.Command) != 1 || f.last.Command[0] != "cat" {
		t.Fatalf("exec command = %#v, want [cat]", f.last.Command)
	}

	binary := []byte{0x00, 0xff, 0x10, '\n', 'h', 'i'}
	if _, err := runContainerCLIWithStdin(t, f, "", "container", "exec", "web",
		"--base64", base64.StdEncoding.EncodeToString(binary), "--", "cat"); err != nil {
		t.Fatalf("exec --base64: %v", err)
	}
	if f.last.Exec == nil || !bytes.Equal(f.last.Exec.Input, binary) {
		t.Fatalf("exec --base64 input = %v, want binary %v", f.last.Exec, binary)
	}

	piped := "piped\x00input\n"
	if _, err := runContainerCLIWithStdin(t, f, piped, "container", "exec", "web", "--stdin", "--", "cat"); err != nil {
		t.Fatalf("exec --stdin: %v", err)
	}
	if f.last.Exec == nil || string(f.last.Exec.Input) != piped {
		t.Fatalf("exec --stdin input = %q, want %q", f.last.Exec.Input, piped)
	}

	// Without an input flag nothing is sent, preserving the existing behaviour.
	if _, err := runContainerCLIWithStdin(t, f, "ignored", "container", "exec", "web", "--", "cat"); err != nil {
		t.Fatalf("exec without input: %v", err)
	}
	if f.last.Exec == nil || f.last.Exec.Input != nil {
		t.Fatalf("exec without input supplied %q", f.last.Exec.Input)
	}

	if _, err := runContainerCLIWithStdin(t, f, "", "container", "exec", "web", "--base64", "%%%", "--", "cat"); err == nil {
		t.Fatal("exec with malformed base64 succeeded")
	} else if !strings.Contains(err.Error(), "base64") {
		t.Fatalf("malformed base64 error = %v", err)
	}
}
