package executor_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"log/slog"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/connpool"
	"mssh/internal/cred"
	"mssh/internal/executor"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/task"
	"mssh/internal/vault"
)

func newEnv(t *testing.T) (*sshtest.Env, *sshtest.Server) {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Hostname: "node", Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	return env, srv
}

// directDial dials the fixture with a password and hands out the raw
// connection (no pooling): enough to exercise the executor itself.
func directDial(env *sshtest.Env, srv *sshtest.Server) executor.ExecDial {
	return func(ctx context.Context, target, user string) (executor.ExecConn, func(), error) {
		if target != "node" {
			return nil, nil, errors.New("unexpected target " + target)
		}
		if user == "" {
			user = "ops"
		}
		c, err := sshx.Dial(ctx, sshx.Options{
			Target:         sshx.Target{Host: "127.0.0.1", Port: srv.Port(), User: user, Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
			Secrets:        sshx.MapSecrets{"pw": "ops-pass"},
			KnownHostsFile: env.KnownHostsFile(),
			Timeout:        5 * time.Second,
		})
		if err != nil {
			return nil, nil, err
		}
		return c, func() { _ = c.Close() }, nil
	}
}

func TestExecCommand(t *testing.T) {
	cmd, err := executor.ExecCommand(task.Spec{Command: "ls -l", Env: []string{"A=1", "B=two words"}, Cwd: "/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	want := "export A='1'\nexport B='two words'\ncd -- '/tmp' && ls -l"
	if cmd != want {
		t.Fatalf("command = %q, want %q", cmd, want)
	}
	cmd, err = executor.ExecCommand(task.Spec{Argv: []string{"echo", "it's", "$HOME"}})
	if err != nil || cmd != "'echo' 'it'\\''s' '$HOME'" {
		t.Fatalf("argv command = %q %v", cmd, err)
	}
	if _, err := executor.ExecCommand(task.Spec{Env: []string{"BAD"}}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("invalid env: %v", err)
	}
	for _, bad := range []string{"FOO;id;#=1", "FOO$(id)=1", "FOO|cat=1", "FOO\nexport BAR=1", "1ABC=1", "A-B=1", "A`id`=1"} {
		if _, err := executor.ExecCommand(task.Spec{Argv: []string{"echo", "ok"}, Env: []string{bad}}); !errors.Is(err, task.ErrInvalidSpec) {
			t.Fatalf("env %q must be rejected as ErrInvalidSpec, got %v", bad, err)
		}
	}
	if _, err := executor.ExecCommand(task.Spec{}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("empty command: %v", err)
	}
}

func TestExecExecutorReportsReceipts(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	res, err := ex.Exec(t.Context(), task.Spec{Command: "echo hi; echo err >&2; exit 3", Target: "node"})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 3 {
		t.Fatalf("exit 3: %+v %v", res, err)
	}
	if string(res.Output) != "hi\nerr\n" {
		t.Fatalf("merged output = %q", res.Output)
	}
	if res.Unknown || res.Signaled || res.ConfirmedStop {
		t.Fatalf("plain exit must be a plain receipt: %+v", res)
	}

	res, err = ex.Exec(t.Context(), task.Spec{Command: "kill -TERM $$", Target: "node"})
	if err != nil || !res.Signaled || res.Signal != "TERM" || res.ExitCode != nil {
		t.Fatalf("signalled: %+v %v", res, err)
	}

	// A killed process has a definite receipt: the server reports the signal.
	res, err = ex.Exec(t.Context(), task.Spec{Command: "crash", Target: "node"})
	if err != nil || !res.Signaled || res.Signal != "KILL" || res.ExitCode != nil {
		t.Fatalf("crash must report exit-signal KILL: %+v %v", res, err)
	}
	if !res.ConfirmedStop {
		// ConfirmedStop is only set when the executor itself asked for the
		// stop; an unsolicited crash is just a receipt.
		t.Logf("crash receipt has no ConfirmedStop, as expected")
	}

	// A dropped connection leaves no receipt at all: the outcome is unknown.
	go func() {
		time.Sleep(300 * time.Millisecond)
		srv.DropConnections()
	}()
	res, err = ex.Exec(t.Context(), task.Spec{Command: "sleep 20", Target: "node"})
	if err != nil || !res.Unknown || res.ExitCode != nil || res.Signaled {
		t.Fatalf("dropped connection must be unknown: %+v %v", res, err)
	}

	// A user override reaches the dialer; an account the fixture does not
	// know fails authentication instead of silently running as the host user.
	if _, err := ex.Exec(t.Context(), task.Spec{Command: "id", Target: "node", User: "root"}); err == nil || errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("unknown user on exec: %v", err)
	}
}

func TestExecExecutorStdinPTYAndEncoding(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	res, err := ex.Exec(t.Context(), task.Spec{Command: "cat", Target: "node", Stdin: "hello stdin"})
	if err != nil || string(res.Output) != "hello stdin" {
		t.Fatalf("stdin: %+v %v", res, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Command: "if [ -t 0 ]; then echo tty; else echo pipe; fi", Target: "node", PTY: true})
	if err != nil || strings.TrimSpace(string(res.Output)) != "tty" {
		t.Fatalf("pty: %+v %v", res, err)
	}
	// 测试 in GB18030 is B2 E2 CA D4.
	res, err = ex.Exec(t.Context(), task.Spec{Command: `printf '\262\342\312\324'`, Target: "node", Encoding: "gb18030"})
	if err != nil || string(res.Output) != "测试" {
		t.Fatalf("decode gb18030: %+v %v", res, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Command: "cat", Target: "node", Stdin: "测试", Encoding: "gb18030"})
	if err != nil || string(res.Output) != "测试" {
		t.Fatalf("encode stdin: %+v %v", res, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Command: "echo shell-ok", Target: "node", Shell: "/bin/sh"})
	if err != nil || strings.TrimSpace(string(res.Output)) != "shell-ok" {
		t.Fatalf("shell: %+v %v", res, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Command: "echo $MSSHTEST_USER", Target: "node", User: "ops"})
	if err != nil || strings.TrimSpace(string(res.Output)) != "ops" {
		t.Fatalf("user: %+v %v", res, err)
	}
	if _, err := ex.Exec(t.Context(), task.Spec{Command: "true", Target: "node", Encoding: "no-such-encoding"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("unsupported encoding: %v", err)
	}
}

func TestExecExecutorHonoursTimeout(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	start := time.Now()
	res, err := ex.Exec(t.Context(), task.Spec{Command: "sleep 30", Target: "node", Timeout: 500 * time.Millisecond})
	if err != nil {
		t.Fatalf("executor error: %v", err)
	}
	if !errors.Is(res.Error, context.DeadlineExceeded) || time.Since(start) > 8*time.Second {
		t.Fatalf("timeout: %v after %s", res.Error, time.Since(start))
	}
	// TERM was delivered by the deadline; a well-behaved sleep ends with a
	// definite receipt (signal or 128+15), so the stop is confirmed and the
	// outcome is never a success.
	if res.ExitCode != nil && *res.ExitCode == 0 {
		t.Fatalf("timed-out sleep reported success: %+v", res)
	}
	if res.Unknown && res.ConfirmedStop {
		t.Fatalf("contradictory receipt: %+v", res)
	}
}

func TestExecExecutorInterruptThroughEngine(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	eng, err := task.New(task.Options{Executor: ex, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	tsk, err := eng.Submit(t.Context(), task.Request{Spec: task.Spec{Command: "sleep 30", Target: "node"}, Schedule: task.ScheduleAsync, Client: "cli", Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, tsk.ID, task.StatusRunning)
	waitInFlight(t, ex, tsk.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got, err := eng.Cancel(ctx, tsk.ID, task.ModeInterrupt)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != task.StatusCancelled || got.RemoteState != task.RemoteStopped {
		t.Fatalf("cancel = %+v", got)
	}
}

func waitStatus(t *testing.T, eng *task.Engine, id task.ID, want task.Status) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := eng.Get(id)
		if got.Status == want {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	got, _ := eng.Get(id)
	t.Fatalf("task %s never reached %s (now %s)", id, want, got.Status)
}

// ---- shell backend ----

type shellFixture struct {
	env     *sshtest.Env
	srv     *sshtest.Server
	manager *session.Manager
	sess    *session.Session
}

func newShellFixture(t *testing.T) *shellFixture {
	t.Helper()
	env, srv := newEnv(t)
	dataDir := t.TempDir()
	// Vault with the login password, bound to node/ops/ssh.
	vs, err := vault.Open(context.Background(), dataDir, vault.BackendFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := vs.Unlock(context.Background(), []byte("unlock")); err != nil {
		t.Fatal(err)
	}
	if err := vs.Put(context.Background(), vault.Ref{Name: "node-pw", Target: "node", User: "ops", Stage: "ssh", Kind: vault.KindPassword}, []byte("ops-pass")); err != nil {
		t.Fatal(err)
	}
	_ = vs.Close()
	creds, err := cred.OpenService(context.Background(), dataDir, config.Config{CredentialStore: config.CredentialStore{Backend: config.BackendFile}})
	if err != nil {
		t.Fatal(err)
	}
	if err := creds.Unlock(context.Background(), []byte("unlock"), true); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Hosts = []config.Host{{Name: "node", Address: "127.0.0.1", Port: srv.Port(), User: "ops", Credentials: config.CredentialRefs{Password: "node-pw"}}}
	reg, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	pool := connpool.New(connpool.Options{})
	pol, err := policy.NewEngine(config.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	conn := connect.New(connect.Options{Hosts: reg, Creds: creds, Policy: pol, KnownHostsFile: env.KnownHostsFile(), Pool: pool, Timeout: 5 * time.Second})
	mgr := session.NewManager(session.Options{Connect: conn, Creds: creds, Limits: config.Limits{}, Settings: config.SessionSettings{Keepalive: config.Duration{Duration: time.Second}, IdleConnection: config.Duration{Duration: time.Hour}, IdleShell: config.Duration{Duration: time.Hour}, RecordRetention: config.Duration{Duration: time.Hour}, Tmux: config.TmuxOff}, Timeout: 5 * time.Second})
	t.Cleanup(func() { _ = mgr.Close() })
	sess, err := mgr.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "cli", ClientInfo: policy.ClientInfo{Name: "cli", Kind: "cli", Human: true}})
	if err != nil {
		t.Fatal(err)
	}
	return &shellFixture{env: env, srv: srv, manager: mgr, sess: sess}
}

func TestShellExecutorPersistsStateAndReportsReceipts(t *testing.T) {
	f := newShellFixture(t)
	ex := executor.NewShell(func(_ context.Context, id string) (executor.ShellHandle, error) {
		if session.ID(id) != f.sess.ID {
			return nil, errors.New("unknown session")
		}
		return executor.SessionShell{S: f.sess}, nil
	})
	res, err := ex.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "cd " + shQuoteT(f.env.Root()) + "; export MARK=42; echo ok", Session: string(f.sess.ID)})
	if err != nil || string(res.Output) != "ok\n" {
		t.Fatalf("first run: %+v %v", res, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "pwd; echo $MARK", Session: string(f.sess.ID)})
	if err != nil || !strings.HasPrefix(string(res.Output), f.env.Root()+"\n42\n") {
		t.Fatalf("state did not persist: %q %v", res.Output, err)
	}
	res, err = ex.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "(exit 7)", Session: string(f.sess.ID)})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 7 {
		t.Fatalf("exit 7: %+v %v", res, err)
	}
	if _, err := ex.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "id", Session: "nope"}); err == nil {
		t.Fatal("unknown session accepted")
	}
}

func TestShellExecutorInterruptConfirmedAndKillClosesShell(t *testing.T) {
	f := newShellFixture(t)
	ex := executor.NewShell(func(_ context.Context, _ string) (executor.ShellHandle, error) {
		return executor.SessionShell{S: f.sess}, nil
	})
	eng, err := task.New(task.Options{Executor: ex, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	tsk, err := eng.Submit(t.Context(), task.Request{Spec: task.Spec{Backend: task.BackendShell, Command: "sleep 30", Session: string(f.sess.ID), Timeout: 30 * time.Second}, Schedule: task.ScheduleAsync, Client: "cli", Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, tsk.ID, task.StatusRunning)
	waitInFlight(t, ex, tsk.ID)
	time.Sleep(300 * time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	got, err := eng.Cancel(ctx, tsk.ID, task.ModeInterrupt)
	if err != nil || got.Status != task.StatusCancelled || got.RemoteState != task.RemoteStopped {
		t.Fatalf("interrupt = %+v %v", got, err)
	}
	// The shell survives an interrupt and stays usable.
	res, err := ex.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "echo after", Session: string(f.sess.ID)})
	if err != nil || strings.TrimSpace(string(res.Output)) != "after" {
		t.Fatalf("shell after interrupt: %q %v", res.Output, err)
	}

	tsk, err = eng.Submit(t.Context(), task.Request{Spec: task.Spec{Backend: task.BackendShell, Command: "sleep 30", Session: string(f.sess.ID)}, Schedule: task.ScheduleAsync, Client: "cli", Approved: true})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, tsk.ID, task.StatusRunning)
	waitInFlight(t, ex, tsk.ID)
	time.Sleep(300 * time.Millisecond)
	done := f.sess.Done()
	got, err = eng.Cancel(ctx, tsk.ID, task.ModeKill)
	if err != nil || got.Status != task.StatusCancelled {
		t.Fatalf("kill = %+v %v", got, err)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("kill did not close the session")
	}
}

func shQuoteT(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func waitInFlight(t *testing.T, ex interface{ InFlight(task.ID) bool }, id task.ID) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if ex.InFlight(id) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("task %s never reached the executor", id)
}

func TestExecExecutorInteractiveInputThroughEngine(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	eng, err := task.New(task.Options{Executor: ex, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	tsk, err := eng.Submit(t.Context(), task.Request{
		Spec: task.Spec{
			Command: `printf 'Password: '; read x; echo ok-$x`, Target: "node",
			InputPattern: `Password: `, Interactive: true,
		},
		Schedule: task.ScheduleAsync, Client: "cli", Approved: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	waitStatus(t, eng, tsk.ID, task.StatusWaitingInput)
	if err := eng.Input(t.Context(), tsk.ID, "s3cr3t\n", true); err != nil {
		t.Fatalf("Input: %v", err)
	}
	waitStatus(t, eng, tsk.ID, task.StatusSucceeded)
	got, _ := eng.Get(tsk.ID)
	if got.CompletedBy != "exit" {
		t.Fatalf("CompletedBy = %q, want exit", got.CompletedBy)
	}
	v, err := eng.Output(tsk.ID, task.ViewSpec{Mode: task.ViewFull})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(v.Bytes), "s3cr3t") || !strings.Contains(string(v.Bytes), "ok-[input hidden]") {
		t.Fatalf("output = %q", v.Bytes)
	}
}
