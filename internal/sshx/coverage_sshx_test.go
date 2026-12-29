package sshx_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/sshx"
)

func TestCoveragePingDialTCPAndClient(t *testing.T) {
	_, s, c := dialFixture(t)
	if c.Client() == nil {
		t.Fatal("Client() = nil")
	}
	if err := c.Ping(context.Background()); err != nil {
		t.Fatalf("Ping on live connection: %v", err)
	}
	// direct-tcpip to the fixture server's own SSH listener exercises the
	// direct-tcpip channel path without leaving loopback.
	stream, err := c.DialTCP(s.Addr())
	if err != nil {
		t.Fatalf("DialTCP(loopback) = %v", err)
	}
	if stream == nil {
		t.Fatal("DialTCP returned nil stream")
	}
	_ = stream.Close()

	// After Close, Ping reports the connection as lost rather than blocking.
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := c.Ping(context.Background()); !errors.Is(err, sshx.ErrConnectionLost) {
		t.Fatalf("Ping after close = %v, want ErrConnectionLost", err)
	}
}

func TestCoverageExecOutputCaps(t *testing.T) {
	_, _, c := dialFixture(t)
	// Separate stdout/stderr caps prove each option applies independently.
	res, err := c.Exec(context.Background(), "printf 'abcdef'; printf 'XYZ' >&2", nil,
		sshx.WithMaxStdoutBytes(3), sshx.WithMaxStderrBytes(1))
	if err != nil {
		t.Fatalf("capped exec: %v", err)
	}
	if res.Stdout != "abc" || !res.StdoutTruncated || res.StdoutBytes != 6 {
		t.Fatalf("stdout = %q truncated=%v bytes=%d", res.Stdout, res.StdoutTruncated, res.StdoutBytes)
	}
	if res.Stderr != "X" || !res.StderrTruncated || res.StderrBytes != 3 {
		t.Fatalf("stderr = %q truncated=%v bytes=%d", res.Stderr, res.StderrTruncated, res.StderrBytes)
	}

	// The combined option caps both streams at the same value.
	res, err = c.Exec(context.Background(), "printf 'hello world'; printf 'oops' >&2", nil, sshx.WithMaxOutputBytes(4))
	if err != nil {
		t.Fatalf("combined cap exec: %v", err)
	}
	if res.Stdout != "hell" || res.Stderr != "oops" || !res.StdoutTruncated || res.StderrTruncated {
		t.Fatalf("combined caps = %+v", res)
	}
}

func TestCoverageExecStopAndClosedInput(t *testing.T) {
	_, _, c := dialFixture(t)
	p, err := c.StartExec(context.Background(), "sleep 30", nil, sshx.WithKeepStdin())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatalf("CloseInput = %v", err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatalf("CloseInput twice = %v", err)
	}
	if err := p.WriteInput([]byte("x")); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("WriteInput on closed stdin = %v, want ErrClosed", err)
	}
	p.Stop(2 * time.Second)
	p.Stop(2 * time.Second) // idempotent
	waited := make(chan struct{})
	go func() {
		_, _ = p.Wait()
		close(waited)
	}()
	select {
	case <-waited:
	case <-time.After(8 * time.Second):
		t.Fatal("stopped process did not finish")
	}
	if err := p.WriteInput([]byte("late")); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("WriteInput after exit = %v, want ErrClosed", err)
	}
	if err := p.Signal("TERM"); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("Signal after exit = %v, want ErrClosed", err)
	}
}

func TestCoverageExecKeepStdinAndTrimTrailingSpace(t *testing.T) {
	_, _, c := dialFixture(t)
	p, err := c.StartExec(context.Background(), "cat", nil, sshx.WithKeepStdin())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.WriteInput([]byte("one\n")); err != nil {
		t.Fatalf("first input: %v", err)
	}
	if err := p.WriteInput([]byte("two\n")); err != nil {
		t.Fatalf("second input: %v", err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatalf("close input twice: %v", err)
	}
	res, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if strings.TrimSpace(res.Stdout) != "one\ntwo" {
		t.Fatalf("stdout = %q", res.Stdout)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("exit = %v, want 0", res.ExitCode)
	}
}

func TestCoverageTargetFormatting(t *testing.T) {
	if got := (sshx.Target{Host: "10.0.0.5"}).Address(); got != "10.0.0.5:22" {
		t.Errorf("Address default port = %q", got)
	}
	if got := (sshx.Target{Host: "10.0.0.5", Port: 2222}).Address(); got != "10.0.0.5:2222" {
		t.Errorf("Address explicit port = %q", got)
	}
	if got := (sshx.Target{Host: "::1"}).Address(); got != "[::1]:22" {
		t.Errorf("Address IPv6 = %q", got)
	}
	plain := sshx.Target{Host: "node1", User: "ops"}
	if got := plain.String(); got != "ops@node1:22" {
		t.Errorf("String without auth = %q", got)
	}
	if got := plain.GoString(); got != "sshx.Target(ops@node1:22)" {
		t.Errorf("GoString = %q", got)
	}
	if got := plain.LogValue().String(); got != "ops@node1:22" {
		t.Errorf("LogValue = %q", got)
	}
	withAuth := sshx.Target{Host: "node1", Port: 2200, User: "ops", Auth: []sshx.AuthMethod{
		{Type: sshx.AuthPassword, CredentialRef: "cred-ref"},
	}}
	got := withAuth.String()
	if !strings.HasPrefix(got, "ops@node1:2200 auth=[") || !strings.Contains(got, "ref=cred-ref") {
		t.Errorf("String with auth = %q", got)
	}
}
