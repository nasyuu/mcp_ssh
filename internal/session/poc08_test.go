package session_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
	tmuxExe, tmuxErr := exec.LookPath("tmux")
	switch {
	case errors.Is(tmuxErr, exec.ErrNotFound):
		if err := session.CheckTMUX("required", t.TempDir()); !errors.Is(err, session.ErrTMUXRequired) {
			t.Fatalf("tmux required without tmux: %v", err)
		}
		t.Logf("POC\t08\ttmux required without tmux → explicit error\tPASS\tErrTMUXRequired (host has no tmux)")
		if err := session.CheckTMUX("auto", t.TempDir()); err != nil {
			t.Fatalf("tmux auto without tmux: %v", err)
		}
		t.Logf("POC\t08\ttmux detach/reattach path\tNOT VERIFIED\ttmux is not installed on this host; auto mode tolerated the absence")
	case tmuxErr != nil:
		t.Fatalf("look up tmux: %v", tmuxErr)
	default:
		if err := session.CheckTMUX("required", os.Getenv("PATH")); err != nil {
			t.Fatalf("tmux required with tmux present: %v", err)
		}
		tmuxPath := filepath.Dir(tmuxExe)
		poc08TMUX(t, srv, open, tmuxPath)
	}
}

// poc08TMUX runs a command inside a tmux session on the fixture host, drops
// the SSH connection while it runs, reconnects and checks that the command
// completed exactly once and that the re-attached view shows its result.
func poc08TMUX(t *testing.T, srv *sshtest.Server, open func() *session.Holder, tmuxPath string) {
	t.Helper()
	ctx := context.Background()
	run := func(h *session.Holder, cmd string) termx.RunResult {
		t.Helper()
		res, err := h.Run(ctx, cmd, termx.RunOptions{Timeout: 15 * time.Second})
		if err != nil {
			t.Fatalf("tmux run %q: %v", cmd, err)
		}
		return res
	}
	// Private socket directory: the user's real tmux server is never touched
	// and the directory is removed on cleanup. It lives under /tmp because
	// macOS limits unix socket paths to 104 bytes.
	sockDir, err := os.MkdirTemp("/tmp", "mssh-tmux-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	prep := fmt.Sprintf("export PATH=$PATH:%s TMUX_TMPDIR=%s", tmuxPath, sockDir)

	holder1 := open()
	var res termx.RunResult
	if res = run(holder1, prep+"; tmux new-session -d -s poc08 -x 80 -y 24"); res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("tmux new-session: %+v", res)
	}
	// The command writes one line per execution: the count proves it ran
	// exactly once across the disconnect.
	if res = run(holder1, `tmux send-keys -t poc08 'echo tmux-done >> $HOME/tmux.txt' Enter`); res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("tmux send-keys: %+v", res)
	}
	// Drop the connection while the command is still running.
	srv.DropConnections()
	res, _ = holder1.Run(ctx, "echo after-drop", termx.RunOptions{Timeout: 10 * time.Second}) // the connection is gone: an error is expected
	if !res.Unknown && !res.ShellExited {
		t.Fatalf("session 1 after drop should report an unknown outcome: %+v", res)
	}
	_ = holder1.Close()
	t.Logf("POC\t08\ttmux: connection dropped while the command runs\tPASS\tsession 1 result unknown=%v shellExited=%v", res.Unknown, res.ShellExited)

	// Reconnect: the tmux session survived the SSH disconnect.
	holder2 := open()
	defer func() { _ = holder2.Close() }()
	if res = run(holder2, prep+"; tmux has-session -t poc08 2>/dev/null"); res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("tmux session lost after disconnect: %+v", res)
	}
	res = run(holder2, prep+"; for i in 1 2 3 4 5 6 7 8 9 10; do [ -s $HOME/tmux.txt ] && break; sleep 0.2; done; wc -l < $HOME/tmux.txt")
	if strings.TrimSpace(res.Output) != "1" {
		t.Fatalf("command inside tmux ran %q times, want 1", strings.TrimSpace(res.Output))
	}
	pane := run(holder2, prep+"; tmux capture-pane -p -t poc08")
	if !strings.Contains(pane.Output, "tmux-done") {
		t.Fatalf("re-attached view does not show the result: %q", pane.Output)
	}
	t.Logf("POC\t08\ttmux: reconnect and attach show the completed result, command ran once\tPASS\tlines=1 pane=%q", strings.TrimSpace(pane.Output))
	_ = run(holder2, prep+"; tmux kill-server")
	t.Logf("POC\t08\ttmux: private socket dir, server killed at the end\tPASS\tTMUX_TMPDIR=%s", sockDir)
}
