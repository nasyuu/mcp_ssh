package vault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestExecRunnerHelperProcess is the child of the cancellation tests: it
// sleeps until the parent's context kills it. It does nothing when run as
// a normal test.
func TestExecRunnerHelperProcess(_ *testing.T) {
	if os.Getenv("MSSH_VAULT_TEST_HELPER_SLEEP") == "" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

// A context that is already done must surface as the context error, not
// as an anonymous "exit code -1".
func TestPOC10_ExecRunner_CancelledBeforeStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	t.Setenv("MSSH_VAULT_TEST_HELPER_SLEEP", "1")
	_, _, code, err := execRunner(ctx, nil, os.Args[0], "-test.run=TestExecRunnerHelperProcess")
	if !errors.Is(err, context.Canceled) {
		t.Errorf("execRunner with a cancelled context = %v, want context.Canceled", err)
	}
	if code != -1 {
		t.Errorf("exit code = %d, want -1", code)
	}
}

// Killing the tool because the context ended must be reported as the
// context error so callers can tell cancellation from a crash.
func TestPOC10_ExecRunner_CancelledWhileRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	t.Setenv("MSSH_VAULT_TEST_HELPER_SLEEP", "1")
	start := time.Now()
	_, _, _, err := execRunner(ctx, nil, os.Args[0], "-test.run=TestExecRunnerHelperProcess")
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("execRunner took %v after cancellation", elapsed)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("execRunner after the deadline = %v, want context.DeadlineExceeded", err)
	}
}

// securityBackend.put must feed the command to `security -i` on stdin: the
// secret is then absent from every process's argv.
func TestPOC10_SecurityAddCommand(t *testing.T) {
	cmd, err := securityAddCommand("mssh", "db|password|h.example.com|bob|ssh", []byte("Uw=="))
	if err != nil {
		t.Fatal(err)
	}
	want := `add-generic-password -U -s "mssh" -a "db|password|h.example.com|bob|ssh" -w "Uw=="` + "\n"
	if string(cmd) != want {
		t.Errorf("command = %q, want %q", cmd, want)
	}
	if bytes.Count(cmd, []byte("\n")) != 1 {
		t.Errorf("command must be exactly one line: %q", cmd)
	}

	// Quotes and backslashes are escaped the way security -i reads a
	// double-quoted token; spaces stay inside the token.
	cmd, err = securityAddCommand("mssh svc", `a"b\c d|x|y|z|w`, []byte(`AA==`))
	if err != nil {
		t.Fatal(err)
	}
	want = `add-generic-password -U -s "mssh svc" -a "a\"b\\c d|x|y|z|w" -w "AA=="` + "\n"
	if string(cmd) != want {
		t.Errorf("quoted command = %q, want %q", cmd, want)
	}
	tokens, err := splitSecurityCommand(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 8 || tokens[5] != `a"b\c d|x|y|z|w` || tokens[3] != "mssh svc" {
		t.Errorf("round trip through the tokenizer gave %q", tokens)
	}

	// A control character would end the line and inject a second command;
	// it is refused even though validateRef already rejects such refs.
	for _, bad := range []string{"a\nb", "a\rb", "a\tb", "a\x00b"} {
		if _, err := securityAddCommand("mssh", bad, []byte("AA==")); err == nil {
			t.Errorf("account %q was accepted", bad)
		}
		if _, err := securityAddCommand("mssh", "acct", []byte("AA\n==")); err == nil {
			t.Error("payload with a newline was accepted")
		}
	}
}

// secret-tool exits 1 for a missing item and for a failed unlock prompt
// alike; only stderr tells them apart.
func TestPOC10_ClassifySecretToolFailure(t *testing.T) {
	cases := map[string]struct {
		stderr string
		want   error
	}{
		"genuine not found":  {stderr: "", want: ErrNotFound},
		"prompt dismissed":   {stderr: "secret-tool: prompt dismissed\n", want: ErrLocked},
		"prompt cancelled":   {stderr: "secret-tool: Prompt cancelled\n", want: ErrLocked},
		"collection locked":  {stderr: "secret-tool: The collection is locked\n", want: ErrLocked},
		"no secret service":  {stderr: "secret-tool: The name org.freedesktop.secrets was not provided by any .service files\n", want: ErrBackendUnavailable},
		"no session bus":     {stderr: "secret-tool: Cannot autolaunch D-Bus without X11 $DISPLAY\n", want: ErrBackendUnavailable},
		"cannot connect":     {stderr: "secret-tool: Cannot connect to secret service\n", want: ErrBackendUnavailable},
		"unknown failure":    {stderr: "secret-tool: something exploded\n", want: nil},
		"whitespace only":    {stderr: "\n", want: ErrNotFound},
		"tool prefix varies": {stderr: "secret-tool: the prompt was dismissed by the user\n", want: ErrLocked},
	}
	for name, tc := range cases {
		err := classifySecretToolFailure([]byte(tc.stderr))
		if tc.want == nil {
			if errors.Is(err, ErrNotFound) || errors.Is(err, ErrLocked) || errors.Is(err, ErrBackendUnavailable) {
				t.Errorf("%s: classifySecretToolFailure(%q) = %v, want an error that is not a sentinel", name, tc.stderr, err)
			}
			if !strings.Contains(err.Error(), "something exploded") {
				t.Errorf("%s: error %v does not quote the tool's message", name, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: classifySecretToolFailure(%q) = %v, want %v", name, tc.stderr, err, tc.want)
		}
	}
}

// The backend-level mapping: exit 1 with each kind of stderr, and exit 0.
func TestPOC10_SecretTool_ClassifiesExitOne(t *testing.T) {
	stub := func(stderr string, exit int) runner {
		return func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
			return nil, []byte(stderr), exit, nil
		}
	}
	ctx := context.Background()
	cases := map[string]struct {
		stderr string
		want   error
	}{
		"not found":        {stderr: "", want: ErrNotFound},
		"prompt dismissed": {stderr: "secret-tool: prompt dismissed\n", want: ErrLocked},
		"service missing":  {stderr: "secret-tool: The name org.freedesktop.secrets was not provided by any .service files\n", want: ErrBackendUnavailable},
	}
	for name, tc := range cases {
		b := &secretToolBackend{service: "mssh", run: stub(tc.stderr, 1)}
		if _, err := b.get(ctx, "acct"); !errors.Is(err, tc.want) {
			t.Errorf("get: %s = %v, want %v", name, err, tc.want)
		}
		if err := b.delete(ctx, "acct"); !errors.Is(err, tc.want) {
			t.Errorf("delete: %s = %v, want %v", name, err, tc.want)
		}
	}
	// store never means "not found": exit 1 is a failure with the
	// tool's message attached.
	b := &secretToolBackend{service: "mssh", run: stub("secret-tool: prompt dismissed\n", 1)}
	if err := b.put(ctx, "acct", []byte("AA==")); !errors.Is(err, ErrLocked) {
		t.Errorf("put with a dismissed prompt = %v, want ErrLocked", err)
	}
	if err := b.put(ctx, "acct", []byte("AA==")); errors.Is(err, ErrNotFound) {
		t.Error("put must never report ErrNotFound")
	}

	// A failing process (not just a failing exit code) keeps its error.
	failing := &secretToolBackend{service: "mssh", run: func(context.Context, []byte, string, ...string) ([]byte, []byte, int, error) {
		return nil, nil, -1, errors.New("broken pipe")
	}}
	if _, err := failing.get(ctx, "acct"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("get with a failed process = %v, want the process error", err)
	}
}
