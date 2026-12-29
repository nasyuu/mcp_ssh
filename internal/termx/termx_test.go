package termx_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
)

func openShell(t *testing.T, env *sshtest.Env, s *sshtest.Server, user, password string, rows, cols uint16) (*termx.Shell, *sshx.Conn) {
	t.Helper()
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target:  sshx.Target{Host: "127.0.0.1", Port: portOf(t, s.Addr()), User: user, Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets: sshx.MapSecrets{"pw": password}, KnownHostsFile: env.KnownHostsFile(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sh, err := termx.Open(context.Background(), termx.Options{Conn: conn, Rows: rows, Cols: cols})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sh.Close() })
	return sh, conn
}

func portOf(t *testing.T, addr string) int {
	t.Helper()
	_, p, _ := strings.Cut(addr, ":")
	port, err := strconv.Atoi(p)
	if err != nil {
		t.Fatal(err)
	}
	return port
}

func TestRunReportsOutputAndExitCode(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	cases := []struct {
		cmd  string
		out  string
		code int
	}{
		{"echo hello", "hello\n", 0},
		{"printf 'a\\nb\\n'", "a\nb\n", 0},
		{"echo to-stderr >&2; false", "to-stderr\n", 1},
		{"printf 'no-newline'", "no-newline", 0},
	}
	cases = append(cases, struct {
		cmd  string
		out  string
		code int
	}{"cat <<'EOF'\nline one\n$HOME stays literal\nEOF", "line one\n$HOME stays literal\n", 0})
	for _, c := range cases {
		res, err := sh.Run(context.Background(), c.cmd, termx.RunOptions{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatalf("%q: %v", c.cmd, err)
		}
		if res.ExitCode == nil || *res.ExitCode != c.code || res.Output != c.out {
			t.Fatalf("%q: got code=%v out=%q want code=%d out=%q", c.cmd, res.ExitCode, res.Output, c.code, c.out)
		}
		if res.TimedOut || res.Unknown {
			t.Fatalf("%q: unexpected flags %+v", c.cmd, res)
		}
	}
	// exit ends the shell; its status is the command's status
	res, err := sh.Run(context.Background(), "exit 3", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("exit: %v", err)
	}
	if res.ExitCode == nil || *res.ExitCode != 3 || !res.ShellExited || res.Unknown {
		t.Fatalf("exit 3: %+v", res)
	}
	if _, err := sh.Run(context.Background(), "echo again", termx.RunOptions{Timeout: 5 * time.Second}); !errors.Is(err, termx.ErrClosed) {
		t.Fatalf("run after exit: %v", err)
	}
}

func TestRunMarkerLookalikesDoNotComplete(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	// The command text contains the marker's printf form; its echo and output
	// must not be mistaken for the completion marker.
	res, err := sh.Run(context.Background(), `printf '\\036%s:%d\\036\\n' deadbeef 0; printf '\036deadbeef:0\036\n'; echo done`, termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 || !strings.Contains(res.Output, "done") {
		t.Fatalf("lookalike test: %+v", res)
	}
	if strings.Contains(res.Output, "done") && strings.Index(res.Output, "done") < strings.Index(res.Output, "deadbeef") {
		t.Fatalf("output order wrong: %q", res.Output)
	}
}

func TestRunTimeoutInterruptsAndShellStaysUsable(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	start := time.Now()
	res, err := sh.Run(context.Background(), "sleep 30", termx.RunOptions{Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if !res.TimedOut || time.Since(start) > 5*time.Second {
		t.Fatalf("expected timeout, got %+v after %v", res, time.Since(start))
	}
	if res.ExitCode == nil || *res.ExitCode != 130 {
		t.Fatalf("interrupted command should report 130, got %v", res.ExitCode)
	}
	res, err = sh.Run(context.Background(), "echo after", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || res.Output != "after\n" {
		t.Fatalf("shell unusable after interrupt: %+v %v", res, err)
	}
}

func TestRunUnknownWhenConnectionDrops(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	go func() {
		time.Sleep(300 * time.Millisecond)
		s.DropConnections()
	}()
	res, err := sh.Run(context.Background(), "sleep 30", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil && !errors.Is(err, termx.ErrClosed) {
		t.Fatalf("unexpected error %v", err)
	}
	if !res.Unknown || res.ExitCode != nil {
		t.Fatalf("expected unknown result, got %+v", res)
	}
}

func TestShellResizeAndPersistentState(t *testing.T) {
	env := sshtest.NewEnv(t)
	root := env.Root()
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	res, err := sh.Run(context.Background(), "stty size", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "24 80" {
		t.Fatalf("initial size: %q %v", res.Output, err)
	}
	if err := sh.Resize(40, 120); err != nil {
		t.Fatal(err)
	}
	res, _ = sh.Run(context.Background(), "stty size", termx.RunOptions{Timeout: 5 * time.Second})
	if strings.TrimSpace(res.Output) != "40 120" {
		t.Fatalf("after resize: %q", res.Output)
	}
	// state persists across runs: cwd and environment
	if _, err := sh.Run(context.Background(), "cd "+root+" && export MSSH_POC=kept", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	res, _ = sh.Run(context.Background(), "pwd; echo $MSSH_POC", termx.RunOptions{Timeout: 5 * time.Second})
	if strings.TrimSpace(res.Output) != root+"\nkept" {
		t.Fatalf("persistent state lost: %q", res.Output)
	}
	if recent := string(sh.Recent()); !strings.Contains(recent, "kept") {
		t.Fatalf("recent output missing: %q", recent)
	}
}

func TestMultiLevelLoginInPersistentShell(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{
		Hostname: "node-a",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: "app-pass", MFA: "424242", Prompt: "[appuser@node-a]$ "},
		},
	})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	// enter appuser: the fixture su asks for password + verification code
	if err := sh.Send([]byte("su appuser\n")); err != nil {
		t.Fatal(err)
	}
	if err := sh.WaitFor(context.Background(), []byte("Password: "), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := sh.Send([]byte("app-pass\n")); err != nil {
		t.Fatal(err)
	}
	if err := sh.WaitFor(context.Background(), []byte("Verification code: "), 5*time.Second); err != nil {
		t.Fatal(err)
	}
	if err := sh.Send([]byte("424242\n")); err != nil {
		t.Fatal(err)
	}
	res, err := sh.Run(context.Background(), "whoami; pwd", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "appuser\n"+filepath.Join(env.Root(), "home", "appuser") {
		t.Fatalf("after su: %q %v", res.Output, err)
	}
	// the secrets never appear in the captured output
	if recent := string(sh.Recent()); strings.Contains(recent, "app-pass") || strings.Contains(recent, "424242") {
		t.Fatalf("secret echoed in output: %q", recent)
	}
	// exit back to ops: the nested shell ends, so the marker line is never run
	// by it; the outcome is recovered from the outer shell (status of the
	// exited layer) and the session continues.
	res, err = sh.Run(context.Background(), "exit", termx.RunOptions{Timeout: 1 * time.Second})
	if err != nil {
		t.Fatalf("exit from appuser: %v", err)
	}
	if !res.Recovered || res.ExitCode == nil || *res.ExitCode != 0 || res.TimedOut || res.Unknown {
		t.Fatalf("exit from appuser: %+v", res)
	}
	res, err = sh.Run(context.Background(), "whoami", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "ops" {
		t.Fatalf("back to ops: %q %v", res.Output, err)
	}
}

func TestCloseStopsReader(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	if _, err := sh.Run(context.Background(), "echo x", termx.RunOptions{Timeout: 5 * time.Second}); err != nil {
		t.Fatal(err)
	}
	if err := sh.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sh.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shell reader goroutine still running after Close")
	}
}

func TestRunLiveTapStreamsCleanLinesBeforeCompletion(t *testing.T) {
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, conn := openShell(t, env, srv, "ops", "ops-pass", 24, 80)
	defer func() { _ = sh.Close(); _ = conn.Close() }()
	live := newSyncBuffer()
	got := make(chan string, 1)
	// Colour escapes are written the way a user types them (the remote
	// printf turns them into control bytes); a literal control byte in the
	// command text would be interpreted as a key by the remote readline.
	go func() {
		res, err := sh.Run(t.Context(), "printf 'line one\n'; printf '\\033[31mred\\033[0m\n'; sleep 1; echo line three", termx.RunOptions{Timeout: 10 * time.Second, Live: live})
		got <- fmt.Sprintf("%v|%s|%v", err, res.Output, res.ExitCode)
	}()
	// Clean lines must arrive while the command is still sleeping.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s := live.String(); strings.Contains(s, "line one") && strings.Contains(s, "red") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	early := live.String()
	if !strings.Contains(early, "line one\n") || !strings.Contains(early, "red\n") || strings.Contains(early, "line three") {
		t.Fatalf("live tap before completion = %q", early)
	}
	if strings.Contains(early, "\033[") || strings.Contains(early, "\x1e") {
		t.Fatalf("live tap must carry clean output only: %q", early)
	}
	select {
	case g := <-got:
		if !strings.HasPrefix(g, "<nil>|line one\nred\nline three\n|") {
			t.Fatalf("run = %s", g)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not finish")
	}
	if final := live.String(); final != "line one\nred\nline three\n" {
		t.Fatalf("live tap final = %q", final)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func newSyncBuffer() *syncBuffer { return &syncBuffer{} }

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestFileProbeOutputIsNotReplayed(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	sh, _ := openShell(t, env, s, "ops", "ops-pass", 24, 80)
	chunks, cancel := sh.Subscribe()
	defer cancel()
	const sentinel = "fixture-file-sentinel"
	res, err := sh.RunFileProbe(t.Context(), "echo "+sentinel, 4096)
	if err != nil || strings.TrimSpace(res.Output) != sentinel {
		t.Fatalf("probe failed: %v", err)
	}
	if _, err := sh.Run(t.Context(), "echo ordinary-output", termx.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	recent := string(sh.Recent())
	if strings.Contains(recent, sentinel) || !strings.Contains(recent, "ordinary-output") {
		t.Fatal("incorrect replay visibility")
	}
	var live strings.Builder
	for len(chunks) > 0 {
		live.Write(<-chunks)
	}
	if strings.Contains(live.String(), sentinel) || !strings.Contains(live.String(), "ordinary-output") {
		t.Fatal("incorrect live visibility")
	}
}
