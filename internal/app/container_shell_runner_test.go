package app

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"mssh/internal/container"
)

func TestOSRunnerStartShellTTYAndPipes(t *testing.T) {
	for _, tty := range []bool{true, false} {
		p, err := (osRunner{}).StartShell(context.Background(), []string{"/bin/sh"}, container.ShellStartOptions{TTY: tty, Rows: 24, Cols: 80})
		if err != nil {
			t.Fatalf("tty=%v StartShell: %v", tty, err)
		}
		chunks := make(chan string, 32)
		go func() {
			buf := make([]byte, 512)
			for {
				n, err := p.Read(buf)
				if n > 0 {
					chunks <- string(buf[:n])
				}
				if err != nil {
					close(chunks)
					return
				}
			}
		}()
		if _, err := p.Write([]byte("echo SHELL-$((1+1))\n")); err != nil {
			t.Fatalf("tty=%v write: %v", tty, err)
		}
		var got strings.Builder
		deadline := time.After(3 * time.Second)
		for !strings.Contains(got.String(), "SHELL-2") {
			select {
			case s, ok := <-chunks:
				if !ok {
					t.Fatalf("tty=%v output closed after %q, err=%v", tty, got.String(), p.Wait())
				}
				got.WriteString(s)
			case <-deadline:
				t.Fatalf("tty=%v timeout, output=%q", tty, got.String())
			}
		}
		if err := p.Resize(30, 100); err != nil {
			t.Fatalf("tty=%v resize: %v", tty, err)
		}
		if _, err := p.Write([]byte("exit\n")); err != nil {
			t.Fatalf("tty=%v exit write: %v", tty, err)
		}
		_ = p.Close()
		_ = p.Wait()
	}
}

func TestOSRunnerStartShellFakeRuntimeScript(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n exec)\n  shift\n  while [ \"$#\" -gt 0 ]; do\n   case \"$1\" in\n    -i|-t) shift ;;\n    -u|-w|-e) shift 2 ;;\n    *) break ;;\n   esac\n  done\n  shift || exit 0\n  exec \"$@\"\n  ;;\nesac\n"
	path := dir + "/docker"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := (osRunner{}).StartShell(context.Background(), []string{path, "exec", "-i", "-t", "-e", "TOKEN=x", "web", "/bin/sh"}, container.ShellStartOptions{TTY: true, Rows: 24, Cols: 80})
	if err != nil {
		t.Fatal(err)
	}
	chunks := make(chan string, 32)
	go func() {
		buf := make([]byte, 512)
		for {
			n, err := p.Read(buf)
			if n > 0 {
				chunks <- string(buf[:n])
			}
			if err != nil {
				close(chunks)
				return
			}
		}
	}()
	if _, err := p.Write([]byte("echo FAKE-$((1+1))\n")); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	deadline := time.After(3 * time.Second)
	for !strings.Contains(got.String(), "FAKE-2") {
		select {
		case s, ok := <-chunks:
			if !ok {
				t.Fatalf("closed after %q err=%v", got.String(), p.Wait())
			}
			got.WriteString(s)
		case <-deadline:
			t.Fatalf("timeout output=%q", got.String())
		}
	}
	_ = p.Close()
}

type testRealStarter struct{}

func (testRealStarter) Run(context.Context, []string, []byte) ([]byte, []byte, int, error) {
	return nil, nil, 0, nil
}
func (testRealStarter) StartShell(ctx context.Context, argv []string, opts container.ShellStartOptions) (container.ShellProcess, error) {
	return (osRunner{}).StartShell(ctx, argv, opts)
}

func TestContainerOpenShellRealProcess(t *testing.T) {
	dir := t.TempDir()
	script := "#!/bin/sh\ncase \"$1\" in\n exec)\n  shift\n  while [ \"$#\" -gt 0 ]; do\n   case \"$1\" in\n    -i|-t) shift ;;\n    -u|-w|-e) shift 2 ;;\n    *) break ;;\n   esac\n  done\n  shift || exit 0\n  exec \"$@\"\n  ;;\nesac\n"
	if err := os.WriteFile(dir+"/docker", []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	sh, err := container.OpenShell(context.Background(), "docker", testRealStarter{}, container.ShellOptions{Container: "web", Shell: "/bin/sh", Owner: "a"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sh.Close() }()
	if err := sh.Write("a", []byte("echo WRAP-$((2+3))\n")); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(sh.Screen(0), "WRAP-5") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("screen = %q", sh.Screen(0))
}
