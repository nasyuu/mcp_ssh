package app_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/container"
	"mssh/internal/errcode"
)

// installRemoteDocker writes a fake docker runtime into the isolated SSH
// fixture's PATH. Only `docker exec` is exercised: the runtime records its
// argv and then runs the requested command locally with the SSH channel's
// stdin, stdout and stderr attached, so a test observes real stdin bytes, EOF
// and exit codes without touching a container engine.
func installRemoteDocker(t *testing.T, f *fixture, logPath string) {
	t.Helper()
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" >> '%s'
if [ "$1" = "exec" ]; then
  shift
  while [ $# -gt 0 ]; do
    case "$1" in
      -i|-t) shift ;;
      -u|-w|-e) shift 2 ;;
      *) break ;;
    esac
  done
  shift
  exec "$@"
fi
exit 0
`, logPath)
	if err := os.WriteFile(filepath.Join(f.env.Root(), "bin", "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func waitForDockerLog(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, _ := os.ReadFile(path)
		if strings.Contains(string(data), want) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in the remote runtime log", want)
}

func openRemoteContainerApp(t *testing.T, f *fixture) *app.App {
	t.Helper()
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	return a
}

// TestRemoteContainerExecStdin covers the remote container command stdin path
// end to end over the isolated SSH fixture: binary bytes including NUL and
// invalid UTF-8, a payload spanning multiple SSH packets, the -i flag, and EOF
// observed by the remote command (Q102, Q103).
func TestRemoteContainerExecStdin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := newFixture(t, "")
	logPath := filepath.Join(t.TempDir(), "docker-calls.log")
	installRemoteDocker(t, f, logPath)
	a := openRemoteContainerApp(t, f)

	binary := make([]byte, 0, 256*129)
	for i := 0; i < 129; i++ {
		for b := 0; b < 256; b++ {
			binary = append(binary, byte(b))
		}
	}
	res, err := a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web", []string{"cat"},
		container.ExecOptions{Input: binary, User: "app", WorkDir: "/srv"}, "")
	if err != nil {
		t.Fatalf("remote exec stdin: %v", err)
	}
	if res.ExitCode != 0 {
		t.Fatalf("remote exec exit = %d, stderr = %q", res.ExitCode, res.Stderr)
	}
	if res.Stdout != string(binary) {
		t.Fatalf("remote exec echoed %d bytes, want %d identical bytes", len(res.Stdout), len(binary))
	}
	log, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(log), "exec -i -u app -w /srv web cat") {
		t.Fatalf("remote runtime argv = %q, want exec -i -u app -w /srv web cat", log)
	}

	payload := []byte("line-1\nline-2\x00end")
	res, err = a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web",
		[]string{"sh", "-c", "cat; echo AFTER-EOF"}, container.ExecOptions{Input: payload}, "")
	if err != nil {
		t.Fatalf("remote exec EOF: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != string(payload)+"AFTER-EOF\n" {
		t.Fatalf("remote exec EOF: exit=%d stdout=%q", res.ExitCode, res.Stdout)
	}
}

// TestRemoteContainerExecReceiptAndRedaction proves a non-zero remote exit is
// reported as a result receipt with stderr preserved, that stdout stays
// redacted, and that empty input still gives the remote command an immediate
// EOF without requiring stdin support (Q102, Q103).
func TestRemoteContainerExecReceiptAndRedaction(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	f := newFixture(t, "")
	logPath := filepath.Join(t.TempDir(), "docker-calls.log")
	installRemoteDocker(t, f, logPath)
	a := openRemoteContainerApp(t, f)

	res, err := a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web",
		[]string{"sh", "-c", "cat >/dev/null; echo boom >&2; exit 7"}, container.ExecOptions{Input: []byte("payload")}, "")
	if err != nil {
		t.Fatalf("non-zero remote exec is a receipt, got error: %v", err)
	}
	// The isolated fixture attaches both child stdout and stderr to the same
	// SSH channel, so the receipt assertion accepts either stream; what
	// matters is that the non-zero exit and its diagnostic survive as data.
	if res.ExitCode != 7 || !strings.Contains(res.Stdout+res.Stderr, "boom") {
		t.Fatalf("receipt = %+v, want exit 7 and the boom diagnostic", res)
	}

	res, err = a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web",
		[]string{"sh", "-c", "cat; echo TOKEN=supersecret"}, container.ExecOptions{Input: []byte("TOKEN=supersecret\n")}, "")
	if err != nil {
		t.Fatalf("redaction exec: %v", err)
	}
	if strings.Contains(res.Stdout, "supersecret") {
		t.Fatalf("remote exec stdout leaked a secret: %q", res.Stdout)
	}

	res, err = a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web",
		[]string{"sh", "-c", "cat; echo EMPTY-EOF"}, container.ExecOptions{}, "")
	if err != nil {
		t.Fatalf("remote exec empty stdin: %v", err)
	}
	if res.ExitCode != 0 || res.Stdout != "EMPTY-EOF\n" {
		t.Fatalf("remote exec empty stdin: exit=%d stdout=%q", res.ExitCode, res.Stdout)
	}
}

// TestRemoteContainerExecCancelAndTimeout proves cancellation and timeout of a
// remote command that is reading stdin both return promptly with coded errors
// and the context cause preserved (Q102, Q103).
func TestRemoteContainerExecCancelAndTimeout(t *testing.T) {
	f := newFixture(t, "")
	logPath := filepath.Join(t.TempDir(), "docker-calls.log")
	installRemoteDocker(t, f, logPath)
	a := openRemoteContainerApp(t, f)

	cctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, err := a.Containers().ContainerExec(cctx, f.agent, "node", "docker", "web",
			[]string{"sh", "-c", "cat >/dev/null; sleep 30"}, container.ExecOptions{Input: []byte("x")}, "")
		errc <- err
	}()
	waitForDockerLog(t, logPath, "sleep 30")
	cancel()
	select {
	case err := <-errc:
		if err == nil {
			t.Fatal("cancelled remote exec returned nil error")
		}
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancel error = %v, want context.Canceled cause", err)
		}
		if errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("cancel code = %s, want UNAVAILABLE", errcode.Code(err))
		}
	case <-time.After(15 * time.Second):
		t.Fatal("cancelled remote exec did not return")
	}

	tctx, tcancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer tcancel()
	_, err := a.Containers().ContainerExec(tctx, f.agent, "node", "docker", "web",
		[]string{"sh", "-c", "cat >/dev/null; sleep 30"}, container.ExecOptions{Input: []byte("y")}, "")
	if err == nil {
		t.Fatal("timed out remote exec returned nil error")
	}
	if errcode.Code(err) != errcode.CodeCommandTimeout {
		t.Fatalf("timeout code = %s, want COMMAND_TIMEOUT (err = %v)", errcode.Code(err), err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v, want context.DeadlineExceeded cause", err)
	}
}

// TestRemoteContainerExecConcurrentStdin proves independent remote commands
// do not share or cross-deliver their standard input (Q102, Q103).
func TestRemoteContainerExecConcurrentStdin(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := newFixture(t, "")
	logPath := filepath.Join(t.TempDir(), "docker-calls.log")
	installRemoteDocker(t, f, logPath)
	a := openRemoteContainerApp(t, f)

	const workers = 6
	payloads := make([][]byte, workers)
	for i := range payloads {
		p := make([]byte, 4096)
		for j := range p {
			p[j] = byte((i*97 + j) % 256)
		}
		payloads[i] = p
	}
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res, err := a.Containers().ContainerExec(ctx, f.agent, "node", "docker", "web", []string{"cat"},
				container.ExecOptions{Input: payloads[i]}, "")
			if err != nil {
				errs <- fmt.Errorf("worker %d: %w", i, err)
				return
			}
			if res.ExitCode != 0 || res.Stdout != string(payloads[i]) {
				errs <- fmt.Errorf("worker %d: exit=%d stdout length=%d", i, res.ExitCode, len(res.Stdout))
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
}
