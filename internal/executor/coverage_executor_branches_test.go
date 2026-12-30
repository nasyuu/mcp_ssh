package executor_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"log/slog"

	"mssh/internal/executor"
	"mssh/internal/task"
	"mssh/internal/termx"
)

var errCM1Run = errors.New("cm1 fake run failure")

func TestCovMid1ExecValidationAndEncodings(t *testing.T) {
	ex := executor.NewExec(nil)
	ctx := t.Context()

	if _, err := ex.Exec(ctx, task.Spec{Backend: task.BackendShell, Command: "echo hi", Target: "node"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("exec backend mismatch = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "echo hi", Target: "node", Encoding: "no-such-encoding"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("unsupported encoding = %v", err)
	}
	// A rune that GBK cannot represent is an encoding error, not a dial.
	if _, err := ex.Exec(ctx, task.Spec{Command: "cat", Target: "node", Stdin: "\U0001F600", Encoding: "gbk"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("encoding rune error = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "echo hi", Target: "node", Env: []string{"A B=1"}}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("invalid env name = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "echo hi", Target: "node", Env: []string{"=v"}}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("empty env name = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "   ", Target: "node"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("empty command = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "echo hi"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("missing target = %v", err)
	}
	if _, err := ex.Exec(ctx, task.Spec{Command: "echo hi", Target: "node"}); err == nil || errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("nil dial = %v, want internal error", err)
	}
	// Every accepted encoding alias is recognised before the dial fails.
	names := []string{
		"", "UTF-8", "utf8", "GBK", "cp936", "gb18030", "gb2312", "hz-gb-2312",
		"hzgb2312", "big5", "big-5", "shift-jis", "shiftjis", "sjis", "cp932",
		"euc-jp", "iso-2022-jp", "euc-kr", "cp949", "iso-8859-1", "latin1",
		"latin-1", "windows-1252", "cp1252",
	}
	for _, name := range names {
		_, err := ex.Exec(ctx, task.Spec{Command: "echo hi", Target: "node", Encoding: name})
		if err == nil || errors.Is(err, task.ErrInvalidSpec) {
			t.Fatalf("encoding %q rejected before dial: %v", name, err)
		}
	}
}

func TestCovMid1ExecStreamsAndInteractiveInput(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	ctx := t.Context()

	// Stdout without a trailing newline gets one before stderr is appended
	// to the live stream.
	var live bytes.Buffer
	res, err := ex.ExecStream(ctx, task.Spec{Command: "printf out; printf err >&2", Target: "node"}, &live)
	if err != nil {
		t.Fatal(err)
	}
	if string(res.Output) != "out\nerr" || live.String() != "out\nerr" || !res.Merged {
		t.Fatalf("streamed receipt = %q live=%q merged=%v", res.Output, live.String(), res.Merged)
	}
	// Stdout already ending in a newline is not given another one.
	live.Reset()
	res, err = ex.ExecStream(ctx, task.Spec{Command: "printf 'a\\n'; printf 'b' >&2", Target: "node"}, &live)
	if err != nil {
		t.Fatal(err)
	}
	if live.String() != "a\nb" {
		t.Fatalf("streamed newline case = %q", live.String())
	}
	// Stderr-only output and DefaultEnv plumbing still produce a receipt.
	ex.DefaultEnv = map[string]string{"CM1_DEFAULT": "v"}
	live.Reset()
	res, err = ex.ExecStream(ctx, task.Spec{Command: "printf onlyerr >&2", Target: "node"}, &live)
	if err != nil || string(res.Output) != "onlyerr" || live.String() != "onlyerr" {
		t.Fatalf("stderr-only stream = %q live=%q err=%v", res.Output, live.String(), err)
	}

	// Interactive input reaches a running exec channel.
	resultCh := make(chan task.Result, 1)
	errCh := make(chan error, 1)
	go func() {
		r, e := ex.Exec(context.Background(), task.Spec{
			Command: "read x; echo got-$x", Target: "node", Interactive: true,
			InputPattern: "never-matches", Timeout: 15 * time.Second,
		})
		resultCh <- r
		errCh <- e
	}()
	deadline := time.Now().Add(10 * time.Second)
	for !ex.InFlight(task.ID("")) {
		if time.Now().After(deadline) {
			t.Fatal("interactive exec never became in flight")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := ex.SendInput(task.ID(""), []byte("cm1-input\n"), false); err != nil {
		t.Fatalf("SendInput: %v", err)
	}
	select {
	case r := <-resultCh:
		if e := <-errCh; e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(string(r.Output), "got-cm1-input") {
			t.Fatalf("interactive output = %q", r.Output)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("interactive exec did not finish")
	}
	if err := ex.SendInput(task.ID(""), []byte("late"), false); !errors.Is(err, task.ErrInvalidState) {
		t.Fatalf("SendInput when idle = %v, want ErrInvalidState", err)
	}
}

func TestCovMid1ExecInterruptModes(t *testing.T) {
	env, srv := newEnv(t)
	ex := executor.NewExec(directDial(env, srv))
	eng, err := task.New(task.Options{Executor: ex, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, mode string }{
		{"bogus", "bogus"},
		{"interrupt", task.ModeInterrupt},
		{"terminate", task.ModeTerminate},
		{"kill", task.ModeKill},
	} {
		mode := tc.mode
		tsk, err := eng.Submit(t.Context(), task.Request{
			Spec:     task.Spec{Command: "sleep 30", Target: "node"},
			Schedule: task.ScheduleAsync, Client: "cli", Approved: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		waitStatus(t, eng, tsk.ID, task.StatusRunning)
		waitInFlight(t, ex, tsk.ID)
		time.Sleep(100 * time.Millisecond)
		got, err := ex.Interrupt(tsk.ID, mode)
		if tc.name == "bogus" {
			if got || !errors.Is(err, task.ErrNotCancellable) {
				t.Fatalf("bogus interrupt = %v, %v", got, err)
			}
			got, err = ex.Interrupt(tsk.ID, task.ModeInterrupt)
			if got || err != nil {
				t.Fatalf("INT interrupt = %v, %v (must wait for exit receipt)", got, err)
			}
		} else if got || err != nil {
			t.Fatalf("%s interrupt = %v, %v (must wait for exit receipt)", mode, got, err)
		}
		deadline := time.Now().Add(10 * time.Second)
		for ex.InFlight(tsk.ID) {
			if time.Now().After(deadline) {
				t.Fatalf("%s interrupt left task in flight", mode)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// cm1Shell is an in-memory ShellHandle for driving the shell executor's
// branch matrix without a real session.
type cm1Shell struct {
	mu        sync.Mutex
	runFn     func(ctx context.Context, cmd string, opts termx.RunOptions) (termx.RunResult, error)
	sent      [][]byte
	secret    [][]byte
	sendErr   error
	secretErr error
	closed    int
	started   chan struct{}
	done      chan struct{}
	once      sync.Once
}

func newCM1Shell(runFn func(context.Context, string, termx.RunOptions) (termx.RunResult, error)) *cm1Shell {
	return &cm1Shell{runFn: runFn, started: make(chan struct{}), done: make(chan struct{})}
}

func (f *cm1Shell) Run(ctx context.Context, cmd string, opts termx.RunOptions) (termx.RunResult, error) {
	if f.runFn != nil {
		return f.runFn(ctx, cmd, opts)
	}
	return termx.RunResult{}, nil
}

func (f *cm1Shell) Send(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, append([]byte(nil), b...))
	return f.sendErr
}

func (f *cm1Shell) Done() <-chan struct{} { return f.done }

func (f *cm1Shell) Close() error {
	f.mu.Lock()
	f.closed++
	f.mu.Unlock()
	f.once.Do(func() { close(f.done) })
	return nil
}

func (f *cm1Shell) sentBytes() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][]byte(nil), f.sent...)
}

func (f *cm1Shell) closedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

type cm1SecretShell struct{ *cm1Shell }

func (f *cm1SecretShell) SendSecret(b []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secret = append(f.secret, append([]byte(nil), b...))
	return f.secretErr
}

func cm1ShellExec(t *testing.T, sh *cm1Shell, spec task.Spec) (task.Result, error) {
	t.Helper()
	s := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) { return sh, nil })
	if spec.Backend == "" {
		spec.Backend = task.BackendShell
	}
	return s.Exec(t.Context(), spec)
}

func TestCovMid1ShellValidationAndProviderErrors(t *testing.T) {
	ctx := t.Context()
	s := executor.NewShell(nil)
	if _, err := s.Exec(ctx, task.Spec{Backend: task.BackendExec, Command: "echo hi", Session: "s"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("shell backend mismatch = %v", err)
	}
	if _, err := s.Exec(ctx, task.Spec{Backend: task.BackendShell, Command: "echo hi"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("missing session = %v", err)
	}
	if _, err := s.Exec(ctx, task.Spec{Backend: task.BackendShell, Command: "echo hi", Session: "s", User: "root"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("user override = %v", err)
	}
	if _, err := s.Exec(ctx, task.Spec{Backend: task.BackendShell, Command: "  ", Session: "s"}); !errors.Is(err, task.ErrInvalidSpec) {
		t.Fatalf("empty shell command = %v", err)
	}
	provErr := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) {
		return nil, errCM1Run
	})
	if _, err := provErr.Exec(ctx, task.Spec{Backend: task.BackendShell, Command: "echo hi", Session: "s"}); !errors.Is(err, errCM1Run) {
		t.Fatalf("provider failure = %v", err)
	}
}

func TestCovMid1ShellResultBranches(t *testing.T) {
	code0, code3, code7 := 0, 3, 7
	cases := []struct {
		name     string
		res      termx.RunResult
		runErr   error
		pattern  string
		wantBy   string
		wantUnk  bool
		wantConf bool
		wantErr  error
	}{
		{name: "plain success", res: termx.RunResult{Output: "ok\n", ExitCode: &code0}},
		{name: "recovered", res: termx.RunResult{ExitCode: &code3, Recovered: true}, wantBy: "recovered"},
		{name: "recovered without code", res: termx.RunResult{Recovered: true}, wantBy: ""},
		{name: "unknown pattern match", res: termx.RunResult{Output: "DONE", Unknown: true}, pattern: "DON", runErr: errCM1Run, wantBy: "pattern"},
		{name: "unknown mismatch", res: termx.RunResult{Output: "nope", Unknown: true}, pattern: "DONE", runErr: errCM1Run, wantUnk: true, wantErr: errCM1Run},
		{name: "unknown invalid pattern", res: termx.RunResult{Output: "x", Unknown: true}, pattern: "(", runErr: errCM1Run, wantUnk: true, wantErr: errCM1Run},
		{name: "unknown without error", res: termx.RunResult{Unknown: true}, wantUnk: true},
		{name: "shell exited", res: termx.RunResult{ShellExited: true}, runErr: errCM1Run, wantConf: true, wantErr: errCM1Run},
		{name: "timed out with code", res: termx.RunResult{TimedOut: true, ExitCode: &code7}, runErr: errCM1Run, wantConf: true, wantErr: errCM1Run},
		{name: "timed out without code", res: termx.RunResult{TimedOut: true}, runErr: errCM1Run, wantErr: errCM1Run},
		{name: "generic error", res: termx.RunResult{}, runErr: errCM1Run, wantErr: errCM1Run},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sh := newCM1Shell(func(context.Context, string, termx.RunOptions) (termx.RunResult, error) {
				return tc.res, tc.runErr
			})
			spec := task.Spec{Command: "echo hi", Session: "s", CompletePattern: tc.pattern}
			res, err := cm1ShellExec(t, sh, spec)
			if err != nil {
				t.Fatalf("Exec error = %v", err)
			}
			if res.CompletedBy != tc.wantBy || res.Unknown != tc.wantUnk || res.ConfirmedStop != tc.wantConf {
				t.Fatalf("result flags = %+v", res)
			}
			if !errors.Is(res.Error, tc.wantErr) || (tc.wantErr == nil && res.Error != nil) {
				t.Fatalf("result error = %v, want %v", res.Error, tc.wantErr)
			}
			if !res.Merged {
				t.Fatal("shell receipt must be merged")
			}
		})
	}
}

func TestCovMid1ShellOptionsAndMaxOutput(t *testing.T) {
	code0 := 0
	var got termx.RunOptions
	var gotCmd string
	sh := newCM1Shell(func(_ context.Context, cmd string, opts termx.RunOptions) (termx.RunResult, error) {
		gotCmd, got = cmd, opts
		return termx.RunResult{ExitCode: &code0}, nil
	})
	s := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) { return sh, nil })
	s.MaxOutput = 77
	var live bytes.Buffer
	res, err := s.ExecStream(t.Context(), task.Spec{
		Backend: task.BackendShell, Command: "echo hi", Session: "s",
		Timeout: 5 * time.Second, InputPattern: "x",
	}, &live)
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 || gotCmd != "echo hi" {
		t.Fatalf("result = %+v, %v, cmd=%q", res, err, gotCmd)
	}
	if got.Timeout != 5*time.Second || got.MaxOutputBytes != 77 || !got.PartialLive || got.Live != &live {
		t.Fatalf("run options = %+v", got)
	}
	// Zero timeout and MaxOutput fall back to the defaults.
	s2 := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) { return sh, nil })
	if _, err := s2.Exec(t.Context(), task.Spec{Backend: task.BackendShell, Command: "echo hi", Session: "s"}); err != nil {
		t.Fatal(err)
	}
	if got.Timeout != time.Hour || got.MaxOutputBytes != 8<<20 || got.PartialLive || got.Live != nil {
		t.Fatalf("default run options = %+v", got)
	}
}

func TestCovMid1ShellInFlightInputAndInterrupt(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	code7 := 7
	sh := newCM1Shell(func(_ context.Context, _ string, _ termx.RunOptions) (termx.RunResult, error) {
		close(started)
		<-release
		return termx.RunResult{Output: "out", ExitCode: &code7}, nil
	})
	s := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) { return sh, nil })
	s.Grace = 20 * time.Millisecond
	resultCh := make(chan task.Result, 1)
	go func() {
		r, _ := s.Exec(context.Background(), task.Spec{Backend: task.BackendShell, Command: "echo hi", Session: "s"})
		resultCh <- r
	}()
	<-started
	if !s.InFlight(task.ID("")) || s.InFlight(task.ID("other")) {
		t.Fatal("InFlight did not track the running shell task")
	}
	if ok, err := s.Interrupt(task.ID("missing"), task.ModeInterrupt); ok || err != nil {
		t.Fatalf("interrupt missing = %v, %v", ok, err)
	}
	if ok, err := s.Interrupt(task.ID(""), "bogus"); ok || !errors.Is(err, task.ErrNotCancellable) {
		t.Fatalf("bogus interrupt = %v, %v", ok, err)
	}
	if ok, err := s.Interrupt(task.ID(""), task.ModeKill); ok || err != nil {
		t.Fatalf("kill interrupt = %v, %v (must wait for exit receipt)", ok, err)
	}
	if sent := sh.sentBytes(); len(sent) == 0 || sent[0][0] != 0x03 {
		t.Fatalf("interrupt did not send ^C: %v", sent)
	}
	// The kill grace expires and closes the shell.
	deadline := time.Now().Add(5 * time.Second)
	for sh.closedCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("kill grace never closed the shell")
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Non-secret input is written through, and an unsupported secret is an
	// invalid-state error rather than raw input.
	if err := s.SendInput(task.ID(""), []byte("plain"), false); err != nil {
		t.Fatalf("SendInput plain: %v", err)
	}
	if err := s.SendInput(task.ID(""), []byte("pw"), true); !errors.Is(err, task.ErrInvalidState) {
		t.Fatalf("SendInput unsupported secret = %v", err)
	}
	if err := s.SendInput(task.ID("missing"), []byte("x"), false); !errors.Is(err, task.ErrInvalidState) {
		t.Fatalf("SendInput missing = %v", err)
	}
	close(release)
	select {
	case res := <-resultCh:
		if !res.ConfirmedStop {
			t.Fatalf("signaled run = %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shell run did not return")
	}
}

func TestCovMid1ShellInputErrorsAndSecret(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	sh := newCM1Shell(func(_ context.Context, _ string, _ termx.RunOptions) (termx.RunResult, error) {
		close(started)
		<-release
		return termx.RunResult{}, nil
	})
	sh.sendErr = errCM1Run
	secret := &cm1SecretShell{cm1Shell: sh}
	secret.secretErr = errCM1Run
	s := executor.NewShell(func(context.Context, string) (executor.ShellHandle, error) { return secret, nil })
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = s.Exec(context.Background(), task.Spec{Backend: task.BackendShell, Command: "echo hi", Session: "s"})
	}()
	<-started
	if err := s.SendInput(task.ID(""), []byte("x"), false); !errors.Is(err, errCM1Run) || !strings.Contains(err.Error(), "shell input") {
		t.Fatalf("SendInput write failure = %v", err)
	}
	if err := s.SendInput(task.ID(""), []byte("pw"), true); !errors.Is(err, errCM1Run) {
		t.Fatalf("SendInput secret failure = %v", err)
	}
	if sent := secret.sentBytes(); len(sent) != 1 || string(sent[0]) != "x" {
		t.Fatalf("plain input = %v", sent)
	}
	if len(secret.secret) != 1 || string(secret.secret[0]) != "pw" {
		t.Fatalf("secret input = %v", secret.secret)
	}
	// A failing interrupt send reports the error.
	sh.sendErr = errCM1Run
	if ok, err := s.Interrupt(task.ID(""), task.ModeInterrupt); ok || !errors.Is(err, errCM1Run) {
		t.Fatalf("interrupt send failure = %v, %v", ok, err)
	}
	close(release)
	<-done
}
