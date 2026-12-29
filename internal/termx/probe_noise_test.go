package termx_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"mssh/internal/sshtest"
	"mssh/internal/termx"
)

func TestRunFileProbeIgnoresLeadingChildSetpgidNoise(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, conn := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Reproduce the diagnostic text bash writes before its child execs, with
	// the real probe output following it.
	res, err := sh.RunFileProbe(ctx, "printf 'sh: child setpgid (11 to 12): Operation not permitted\\n'; printf 'ok\\n'", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "ok\n" {
		t.Fatalf("probe output %q, want the leading setpgid diagnostic removed", res.Output)
	}

	// A line that only looks similar must stay visible to callers.
	res, err = sh.RunFileProbe(ctx, "printf 'sh: child setpgid (x to 12): Operation not permitted\\n'; printf 'ok\\n'", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Output, "sh: child setpgid (x to 12)") {
		t.Fatalf("non-diagnostic output was rewritten: %q", res.Output)
	}

	// The diagnostic can also land between real output lines, and ordinary
	// (non-probe) runs such as identity checks must not see it either.
	res, err = sh.RunFileProbe(ctx, "printf 'first\\nsh: child setpgid (11 to 12): Operation not permitted\\nlast\\n'", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "first\nlast\n" {
		t.Fatalf("probe output %q, want the embedded setpgid diagnostic removed", res.Output)
	}
	res, err = sh.Run(ctx, "printf 'ops\\nnode\\n/home/ops\\nsh: child setpgid (11 to 12): Operation not permitted\\n'", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.Output != "ops\nnode\n/home/ops\n" {
		t.Fatalf("run output %q, want the trailing setpgid diagnostic removed", res.Output)
	}
}
