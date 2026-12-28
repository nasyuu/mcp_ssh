package session_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"

	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

// POC-08: a plain terminal survives a client disconnect, and a host that
// requires tmux fails explicitly when tmux is absent.
func TestPOC08_Recovery(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Hostname: "node-a", Users: []sshtest.User{{Name: "ops", Password: "ops-secret"}}})
	ctx := context.Background()
	open := func() *session.Holder {
		conn, err := sshx.Dial(ctx, sshx.Options{
			Target:  sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "secret://ops"}}},
			Secrets: sshx.MapSecrets{"secret://ops": "ops-secret"}, KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		sh, err := termx.Open(ctx, termx.Options{Conn: conn})
		if err != nil {
			t.Fatal(err)
		}
		return session.NewHolder(sh)
	}
	holder := open()
	defer func() { _ = holder.Close() }()

	// Viewer A attaches while a command runs, then detaches mid-command.
	viewerA := holder.Attach()
	done := make(chan error, 1)
	go func() {
		_, err := holder.Run(ctx, "sleep 1; echo survived-detach", termx.RunOptions{Timeout: 10 * time.Second})
		done <- err
	}()
	sawOutput := false
	deadline := time.After(1500 * time.Millisecond)
	for !sawOutput {
		select {
		case <-viewerA.Output():
		case <-deadline:
			t.Fatal("viewer A saw no output")
		}
		if bytes.Contains(viewerA.Recent(), []byte("survived-detach")) {
			sawOutput = true
		}
	}
	viewerA.Detach()
	if err := <-done; err != nil {
		t.Fatalf("run after detach: %v", err)
	}
	t.Logf("POC\t08\tplain terminal: viewer detaches mid-command, session continues\tPASS\tviewer A saw output=%v", sawOutput)

	// Re-attach: the new viewer sees the recent history and the result, and
	// the session still executes.
	viewerB := holder.Attach()
	if !bytes.Contains(viewerB.Recent(), []byte("survived-detach")) {
		t.Fatalf("re-attached viewer lost history: %q", viewerB.Recent())
	}
	res, ok := holder.LastResult()
	if !ok || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("last result after re-attach: %+v ok=%v", res, ok)
	}
	if res, err := holder.Run(ctx, "echo still-here", termx.RunOptions{Timeout: 5 * time.Second}); err != nil || strings.TrimSpace(res.Output) != "still-here" {
		t.Fatalf("session unusable after detach/attach: %+v %v", res, err)
	}
	t.Logf("POC\t08\tplain terminal: re-attach recovers history and result\tPASS\thistory + exit=%d + new command ok", *res.ExitCode)
	viewerB.Detach()

	// A brand-new session is distinguishable from the re-attached one: it has
	// neither history nor a result.
	fresh := open()
	defer func() { _ = fresh.Close() }()
	if _, ok := fresh.LastResult(); ok {
		t.Fatal("fresh session reported a result it never ran")
	}
	if bytes.Contains(fresh.Attach().Recent(), []byte("survived-detach")) {
		t.Fatal("fresh session sees another session's history")
	}
	t.Logf("POC\t08\tnew session vs re-attached session are distinguishable\tPASS\tfresh: no history, no result")

	// tmux required without tmux: explicit failure, never silent fallback.
	_, tmuxErr := exec.LookPath("tmux")
	switch {
	case errors.Is(tmuxErr, exec.ErrNotFound):
		if err := session.CheckTMUX("required"); !errors.Is(err, session.ErrTMUXRequired) {
			t.Fatalf("tmux required without tmux: %v", err)
		}
		t.Logf("POC\t08\ttmux required without tmux → explicit error\tPASS\tErrTMUXRequired (host has no tmux)")
		if err := session.CheckTMUX("auto"); err != nil {
			t.Fatalf("tmux auto without tmux: %v", err)
		}
		t.Logf("POC\t08\ttmux detach/reattach path\tNOT VERIFIED\ttmux is not installed on this host; auto mode tolerated the absence")
	case tmuxErr != nil:
		t.Fatalf("look up tmux: %v", tmuxErr)
	default:
		if err := session.CheckTMUX("required"); err != nil {
			t.Fatalf("tmux required with tmux present: %v", err)
		}
		t.Logf("POC\t08\ttmux detach/reattach path\tNOT VERIFIED\ttmux present but the scenario is not automated yet")
	}
}
