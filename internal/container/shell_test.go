package container

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/errcode"
)

type fakeShellRunner struct {
	mu       sync.Mutex
	argv     []string
	opts     ShellStartOptions
	procs    []*fakeShellProc
	startErr error
}

func (f *fakeShellRunner) Run(context.Context, []string, []byte) ([]byte, []byte, int, error) {
	return nil, nil, 0, nil
}

func (f *fakeShellRunner) StartShell(_ context.Context, argv []string, opts ShellStartOptions) (ShellProcess, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.argv = append([]string(nil), argv...)
	f.opts = opts
	if f.startErr != nil {
		return nil, f.startErr
	}
	p := newFakeShellProc()
	f.procs = append(f.procs, p)
	return p, nil
}

type fakeShellProc struct {
	outR   *io.PipeReader
	outWr  *io.PipeWriter
	inputs chan []byte
	done   chan struct{}
	once   sync.Once

	mu         sync.Mutex
	resize     [][2]int
	waitResult error
	closed     bool
}

func newFakeShellProc() *fakeShellProc {
	r, w := io.Pipe()
	return &fakeShellProc{outR: r, outWr: w, inputs: make(chan []byte, 16), done: make(chan struct{})}
}

func (p *fakeShellProc) Read(b []byte) (int, error) { return p.outR.Read(b) }
func (p *fakeShellProc) Write(b []byte) (int, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, io.ErrClosedPipe
	}
	p.mu.Unlock()
	p.inputs <- append([]byte(nil), b...)
	return len(b), nil
}
func (p *fakeShellProc) Resize(rows, cols int) error {
	p.mu.Lock()
	p.resize = append(p.resize, [2]int{rows, cols})
	p.mu.Unlock()
	return nil
}
func (p *fakeShellProc) Wait() error {
	<-p.done
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitResult
}
func (p *fakeShellProc) Close() error {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	p.once.Do(func() { close(p.done) })
	return p.outWr.Close()
}
func (p *fakeShellProc) Output(s string) {
	_, _ = io.WriteString(p.outWr, s)
}
func (p *fakeShellProc) Exit(_ int, err error) {
	p.mu.Lock()
	p.waitResult = err
	p.mu.Unlock()
	p.once.Do(func() { close(p.done) })
}

func waitScreen(t *testing.T, sh *Shell, want string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sh.Screen(0), want) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("screen %q does not contain %q", sh.Screen(0), want)
}

func TestOpenShellCommandDefaultsAndSettings(t *testing.T) {
	runner := &fakeShellRunner{}
	sh, err := OpenShell(context.Background(), "docker", runner, ShellOptions{
		Container: "web", User: "app", WorkDir: "/work", Env: map[string]string{"B": "2", "A": "1"}, Owner: "alice",
	})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer func() { _ = sh.Close() }()
	want := []string{"docker", "exec", "-i", "-t", "-u", "app", "-w", "/work", "-e", "A=1", "-e", "B=2", "web", "/bin/sh"}
	if strings.Join(runner.argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("argv = %v, want %v", runner.argv, want)
	}
	if !runner.opts.TTY || runner.opts.Rows != 24 || runner.opts.Cols != 80 {
		t.Fatalf("start opts = %+v", runner.opts)
	}
	info := sh.Info(0)
	if info.ID == "" || info.Container != "web" || info.Runtime != "docker" || info.Owner != "alice" || info.Rows != 24 || info.Cols != 80 {
		t.Fatalf("info = %+v", info)
	}
	if info.Shell != "/bin/sh" || len(info.Env) != 2 || info.Env[0] != "A=1" || info.Exited {
		t.Fatalf("info env/shell = %+v", info)
	}
	if !strings.Contains(sh.String(), "docker") || !strings.Contains(sh.String(), "web") {
		t.Fatalf("String() = %q", sh.String())
	}

	noTTY, err := OpenShell(context.Background(), "podman", runner, ShellOptions{Container: "c", NoTTY: true, Shell: "/bin/bash", Rows: 30, Cols: 100, ScreenMax: 4})
	if err != nil {
		t.Fatalf("OpenShell no tty: %v", err)
	}
	defer func() { _ = noTTY.Close() }()
	if runner.opts.TTY || runner.opts.Rows != 30 || runner.opts.Cols != 100 {
		t.Fatalf("noTTY opts = %+v", runner.opts)
	}
	if want := []string{"podman", "exec", "-i", "c", "/bin/bash"}; strings.Join(runner.argv, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("noTTY argv = %v", runner.argv)
	}
}

func TestShellOutputInputOwnershipResizeAndRelease(t *testing.T) {
	runner := &fakeShellRunner{}
	sh, err := OpenShell(context.Background(), "docker", runner, ShellOptions{Container: "web", Owner: "alice"})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer func() { _ = sh.Close() }()
	proc := runner.procs[0]
	proc.Output("hello\r\n$ ")
	waitScreen(t, sh, "hello")
	if got := sh.Screen(6); got != "lo\r\n$ " {
		t.Fatalf("Screen(6) = %q, want trailing 6 bytes", got)
	}
	info := sh.Info(4)
	if info.Screen != "\r\n$ " {
		t.Fatalf("Info screen = %q, want 4 trailing bytes", info.Screen)
	}
	if err := sh.Write("bob", []byte("id\n")); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("Write wrong owner = %v, want permission denied", err)
	}
	if err := sh.Write("", []byte("id\n")); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("Write empty owner = %v, want permission denied", err)
	}
	if err := sh.Write("alice", nil); err != nil {
		t.Fatalf("Write empty data: %v", err)
	}
	if err := sh.Write("alice", []byte("echo hi\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	select {
	case got := <-proc.inputs:
		if string(got) != "echo hi\n" {
			t.Fatalf("proc input = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("input did not reach process")
	}
	if sh.Owner() != "alice" {
		t.Fatalf("owner = %q", sh.Owner())
	}
	if err := sh.Handover("bob", "carol", false); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("Handover wrong from = %v", err)
	}
	if err := sh.Handover("alice", "bob", false); err != nil {
		t.Fatalf("Handover: %v", err)
	}
	if err := sh.Write("alice", []byte("x")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("old owner write = %v, want denied", err)
	}
	if err := sh.Write("bob", []byte("x")); err != nil {
		t.Fatalf("new owner write: %v", err)
	}
	<-proc.inputs
	if err := sh.Handover("", "alice", true); err != nil {
		t.Fatalf("forced Handover: %v", err)
	}
	if sh.Owner() != "alice" {
		t.Fatalf("forced owner = %q", sh.Owner())
	}
	if err := sh.Handover("alice", "", false); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("Handover empty to = %v", err)
	}
	if err := sh.Release("bob"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("Release wrong owner = %v", err)
	}
	if err := sh.Release("alice"); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if err := sh.Write("alice", []byte("x")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("write after release = %v", err)
	}
	if err := sh.Resize(40, 120); err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if err := sh.Resize(0, 120); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("Resize invalid = %v", err)
	}
	proc.mu.Lock()
	if len(proc.resize) != 1 || proc.resize[0] != [2]int{40, 120} {
		t.Fatalf("resize calls = %v", proc.resize)
	}
	proc.mu.Unlock()
}

func TestShellExitAndClose(t *testing.T) {
	runner := &fakeShellRunner{}
	sh, err := OpenShell(context.Background(), "docker", runner, ShellOptions{Container: "web", Owner: "alice"})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	proc := runner.procs[0]
	if sh.Exited() || sh.ExitCode() != nil {
		t.Fatal("new shell already exited")
	}
	proc.Exit(7, errors.New("boom"))
	select {
	case <-sh.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("Done not closed after exit")
	}
	if !sh.Exited() || sh.ExitCode() == nil || *sh.ExitCode() != -1 {
		t.Fatalf("exit state = %+v code=%v", sh.Info(0), sh.ExitCode())
	}
	if sh.ExitError() != "boom" {
		t.Fatalf("ExitError = %q", sh.ExitError())
	}
	if err := sh.Write("alice", []byte("x")); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("write after exit = %v", err)
	}
	if err := sh.Handover("alice", "bob", true); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("handover after exit = %v", err)
	}
	if _, err := OpenShell(context.Background(), "docker", runner, ShellOptions{Container: "web"}); err != nil {
		t.Fatalf("second OpenShell: %v", err)
	}
	// Closing twice is idempotent and unblocks Wait.
	if err := sh.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	sh2, _ := OpenShell(context.Background(), "docker", runner, ShellOptions{Container: "web"})
	p := runner.procs[len(runner.procs)-1]
	_ = sh2.Close()
	_ = sh2.Close()
	<-sh2.Done()
	if sh2.ExitCode() == nil || *sh2.ExitCode() != 0 {
		t.Fatalf("closed shell exit code = %v", sh2.ExitCode())
	}
	_ = p.Close()
}

func TestOpenShellErrorsAndCommand(t *testing.T) {
	ctx := context.Background()
	if _, err := OpenShell(ctx, "docker", nil, ShellOptions{Container: "c"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("nil runner = %v", err)
	}
	if _, err := OpenShell(ctx, "", &fakeShellRunner{}, ShellOptions{Container: "c"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty runtime = %v", err)
	}
	if _, err := OpenShell(ctx, "docker", &fakeShellRunner{}, ShellOptions{Container: "  "}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty container = %v", err)
	}
	if _, err := OpenShell(ctx, "docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) { return nil, nil, 0, nil }), ShellOptions{Container: "c"}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("buffered runner = %v, want capability unavailable", err)
	}
	runner := &fakeShellRunner{startErr: errors.New("no tty")}
	if _, err := OpenShell(ctx, "docker", runner, ShellOptions{Container: "c"}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("start error = %v", err)
	}
	got := ShellCommand("docker", ShellOptions{Container: "web", User: "root", WorkDir: "/", Env: map[string]string{"Z": "9", "A": "1"}, Shell: "/bin/zsh"})
	want := []string{"docker", "exec", "-i", "-t", "-u", "root", "-w", "/", "-e", "A=1", "-e", "Z=9", "web", "/bin/zsh"}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("ShellCommand = %v, want %v", got, want)
	}
}

func TestShellScreenBounded(t *testing.T) {
	runner := &fakeShellRunner{}
	sh, err := OpenShell(context.Background(), "docker", runner, ShellOptions{Container: "c", ScreenMax: 8})
	if err != nil {
		t.Fatalf("OpenShell: %v", err)
	}
	defer func() { _ = sh.Close() }()
	proc := runner.procs[0]
	proc.Output("0123456789abcdef")
	waitScreen(t, sh, "89abcdef")
	if got := sh.Screen(0); got != "89abcdef" {
		t.Fatalf("bounded screen = %q", got)
	}
	if sh.Screen(0) == "" || len(sh.Screen(0)) > 8 {
		t.Fatalf("screen length = %d", len(sh.Screen(0)))
	}
}
