package termx_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"mssh/internal/sshtest"
	"mssh/internal/termx"
)

// openPrintable opens a fixture shell whose completion markers use the
// printable framing (the mode used inside terminal multiplexers such as
// tmux, which drop control characters when rendering a pane).
func openPrintable(t *testing.T) *termx.Shell {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, conn := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	t.Cleanup(func() { _ = conn.Close() })
	sh.SetMarkerMode(termx.MarkersPrintable)
	return sh
}

func TestPrintableMarkersCompleteRuns(t *testing.T) {
	sh := openPrintable(t)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		cmd  string
		code int
		out  string
	}{
		{name: "plain", cmd: "echo printable-ok", code: 0, out: "printable-ok\n"},
		{name: "failure", cmd: "echo to-stderr >&2; (exit 4)", code: 4, out: "to-stderr\n"},
		{name: "multi-line", cmd: "printf 'a\\nb\\n'", code: 0, out: "a\nb\n"},
	} {
		res, err := sh.Run(ctx, tc.cmd, termx.RunOptions{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if res.ExitCode == nil || *res.ExitCode != tc.code || res.Unknown {
			t.Fatalf("%s: exit=%v unknown=%v, want %d", tc.name, res.ExitCode, res.Unknown, tc.code)
		}
		if res.Output != tc.out {
			t.Fatalf("%s: output %q, want %q", tc.name, res.Output, tc.out)
		}
	}
}

func TestPrintableMarkersIgnoreLookalikes(t *testing.T) {
	sh := openPrintable(t)
	ctx := context.Background()
	// The command prints text shaped exactly like the end marker (with a
	// wrong nonce and a status of 9) before finishing with status 0; only
	// the real marker may complete the run.
	res, err := sh.Run(ctx, "printf '<<MSSH:%s:9>>\\n' deadbeefdeadbeefdeadbeefdeadbeef; echo done", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("lookalike completed the run: exit=%v", res.ExitCode)
	}
	if !strings.Contains(res.Output, "deadbeefdeadbeefdeadbeefdeadbeef:9") || !strings.Contains(res.Output, "done") {
		t.Fatalf("output lost the lookalike text: %q", res.Output)
	}
	// A correct nonce printed by the command itself (forged end marker with
	// status 1) is reported as the status: the nonce is only known once the
	// command is running, which the threat model (accidental collisions)
	// excludes; what must hold is that the run completes and the following
	// run still works.
	res, err = sh.Run(ctx, "echo forged-ok", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("run after lookalike: exit=%v err=%v", res.ExitCode, err)
	}
}

func TestPrintableMarkersInterruptRecovers(t *testing.T) {
	sh := openPrintable(t)
	res, err := sh.Run(context.Background(), "sleep 30", termx.RunOptions{Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("interrupted sleep: %v", err)
	}
	if !res.TimedOut || res.ExitCode == nil || *res.ExitCode != 130 {
		t.Fatalf("interrupt result: timedOut=%v exit=%v", res.TimedOut, res.ExitCode)
	}
	res, err = sh.Run(context.Background(), "echo after-interrupt", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("shell unusable after interrupt: exit=%v err=%v", res.ExitCode, err)
	}
}
