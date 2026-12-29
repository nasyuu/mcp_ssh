//go:build unix

package sshtest_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"mssh/internal/sshtest"
)

type tty struct {
	t       *testing.T
	mu      sync.Mutex
	cond    *sync.Cond
	buf     bytes.Buffer
	from    int
	sess    *ssh.Session
	stdin   io.WriteCloser
	done    chan error
	closing sync.Once
}

func (ty *tty) Write(p []byte) (int, error) {
	ty.mu.Lock()
	ty.buf.Write(p)
	ty.mu.Unlock()
	ty.cond.Broadcast()
	return len(p), nil
}

func (ty *tty) send(s string) {
	ty.t.Helper()
	if _, err := ty.stdin.Write([]byte(s)); err != nil {
		ty.t.Fatalf("write %q: %v", s, err)
	}
}

// expect waits until substr appears after the previously consumed position and
// returns everything consumed up to and including it.
func (ty *tty) expect(substr string, timeout time.Duration) string {
	ty.t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		ty.mu.Lock()
		all := ty.buf.Bytes()
		if i := bytes.Index(all[ty.from:], []byte(substr)); i >= 0 {
			consumed := string(all[ty.from : ty.from+i+len(substr)])
			ty.from += i + len(substr)
			ty.mu.Unlock()
			return consumed
		}
		if time.Now().After(deadline) {
			ty.t.Fatalf("timeout waiting for %q; have:\n%q", substr, all[ty.from:])
		}
		ty.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
}

func (ty *tty) close() {
	ty.closing.Do(func() {
		_ = ty.stdin.Close()
		_ = ty.sess.Close()
	})
}

func dial(t *testing.T, addr, user string, auth ssh.AuthMethod) *ssh.Client {
	t.Helper()
	c, err := ssh.Dial("tcp", addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{auth},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func openShell(t *testing.T, c *ssh.Client, cols, rows uint16) *tty {
	t.Helper()
	sess, err := c.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	if err := sess.RequestPty("xterm-256color", int(rows), int(cols), ssh.TerminalModes{ssh.ECHO: 1}); err != nil {
		t.Fatalf("pty: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatalf("stdin: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout: %v", err)
	}
	ty := &tty{t: t, sess: sess, stdin: stdin, done: make(chan error, 1)}
	ty.cond = sync.NewCond(&ty.mu)
	sess.Stderr = ty
	go func() {
		_, _ = io.Copy(ty, stdout)
	}()
	if err := sess.Shell(); err != nil {
		t.Fatalf("shell: %v", err)
	}
	t.Cleanup(ty.close)
	return ty
}

func TestPasswordShellPromptAndIdentity(t *testing.T) {
	env := sshtest.NewEnv(t)
	realRoot, err := filepath.EvalSymlinks(env.Root())
	if err != nil {
		t.Fatal(err)
	}
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	ty.send("whoami; hostname; pwd\n")
	out := ty.expect("$ ", 5*time.Second)
	if !strings.Contains(out, "ops\r\nnode-a\r\n"+realRoot+"/home/ops") {
		t.Fatalf("unexpected identity output %q", out)
	}
	// Job control must really be off: with it on, bash 3.2 on macOS
	// occasionally prints a setpgid race into the terminal under load and
	// corrupts probe output. Checking `$-` is not enough because bash 3.2
	// restores job control after the ENV file, leaving 'm' clear while
	// children are still placed in their own process group. Compare the
	// process groups of a child and the interactive shell instead.
	ty.send("sh -c 'set -- $(ps -o pgid= -p $$); a=$1; set -- $(ps -o pgid= -p $PPID); b=$1; [ \"$a\" = \"$b\" ] && echo jc:off || echo jc:on'\n")
	out = ty.expect("$ ", 5*time.Second)
	if !strings.Contains(out, "jc:off") {
		t.Fatalf("job control is enabled in the fixture shell: %q", out)
	}
}

func TestExecExitStatus(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	for _, tc := range []struct {
		cmd  string
		code int
		out  string
	}{
		{"echo hi; exit 0", 0, "hi\n"},
		{"echo err >&2; exit 7", 7, ""},
		{"kill -9 $$", 137, ""},
	} {
		sess, err := c.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		out, err := sess.CombinedOutput(tc.cmd)
		_ = sess.Close()
		var got int
		if err == nil {
			got = 0
		} else if ee, ok := err.(*ssh.ExitError); ok {
			got = ee.ExitStatus()
		} else {
			t.Fatalf("%s: unexpected error %v", tc.cmd, err)
		}
		if tc.code == 137 {
			if err == nil || !strings.Contains(err.Error(), "signal") {
				t.Fatalf("expected exit-signal for kill -9, got %v", err)
			}
			continue
		}
		if got != tc.code || (tc.out != "" && string(out) != tc.out) {
			t.Fatalf("%s: code=%d out=%q want code=%d out=%q", tc.cmd, got, out, tc.code, tc.out)
		}
	}
}

func TestPTYResize(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 15*time.Second)
	ty.send("stty size\n")
	ty.expect("24 80", 15*time.Second)
	ty.expect("$ ", 15*time.Second)
	if err := ty.sess.WindowChange(40, 120); err != nil {
		t.Fatal(err)
	}
	ty.send("stty size\n")
	ty.expect("40 120", 15*time.Second)
}

func TestSuPasswordMFAAndExit(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{
		Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		Su:    map[string]sshtest.SuProfile{"app": {Password: "app-pass", MFA: "424242"}},
	})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	ty.send("su - app\n")
	ty.expect("Password: ", 5*time.Second)
	ty.send("app-pass\n")
	ty.expect("Verification code: ", 5*time.Second)
	ty.send("424242\n")
	ty.expect("[app@node-a app]$ ", 5*time.Second)
	ty.send("whoami; pwd\n")
	out := ty.expect("$ ", 5*time.Second)
	if !strings.Contains(out, "app\r\n"+env.Root()+"/home/app") {
		t.Fatalf("unexpected app identity %q", out)
	}
	// The password and verification code must not have been echoed back.
	ty.mu.Lock()
	all := ty.buf.String()
	ty.mu.Unlock()
	if strings.Contains(all, "app-pass") || strings.Contains(all, "424242") {
		t.Fatalf("secret echo detected in terminal output")
	}
	ty.send("exit\n")
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	ty.send("whoami\n")
	ty.expect("ops\r\n", 5*time.Second)
}

func TestSuWrongPassword(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{
		Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		Su:    map[string]sshtest.SuProfile{"app": {Password: "app-pass"}},
	})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	ty.send("su app\n")
	ty.expect("Password: ", 5*time.Second)
	ty.send("wrong\n")
	ty.expect("su: Sorry", 5*time.Second)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
}

func TestWrongPasswordRejected(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	_, err := ssh.Dial("tcp", s.Addr(), &ssh.ClientConfig{
		User: "ops", Auth: []ssh.AuthMethod{ssh.Password("nope")}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 15 * time.Second,
	})
	if err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("expected auth failure, got %v", err)
	}
}

func TestPublicKeyAuth(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", PublicKey: signer.PublicKey()}}})
	if _, err := ssh.Dial("tcp", s.Addr(), &ssh.ClientConfig{
		User: "ops", Auth: []ssh.AuthMethod{ssh.Password("x")}, HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 15 * time.Second,
	}); err == nil {
		t.Fatal("password auth must fail for key-only user")
	}
	c := dial(t, s.Addr(), "ops", ssh.PublicKeys(signer))
	sess, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.Output("echo keyok")
	if err != nil || strings.TrimSpace(string(out)) != "keyok" {
		t.Fatalf("key session: %q %v", out, err)
	}
}

func TestSFTPSubsystem(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	sess, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.RequestSubsystem("sftp"); err != nil {
		t.Fatalf("sftp subsystem: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	sc, err := sftp.NewClientPipe(stdout, stdin)
	if err != nil {
		t.Fatalf("sftp client: %v", err)
	}
	defer func() { _ = sc.Close() }()
	f, err := sc.Create("notes/hello.txt")
	if err != nil {
		// directory may not exist yet; create it and retry
		if err := sc.Mkdir("notes"); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if f, err = sc.Create("notes/hello.txt"); err != nil {
			t.Fatalf("create: %v", err)
		}
	}
	if _, err := f.Write([]byte("hello sftp\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	rf, err := sc.Open("notes/hello.txt")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(rf)
	if err != nil || string(data) != "hello sftp\n" {
		t.Fatalf("read back %q %v", data, err)
	}
	if fi, err := sc.Stat("notes/hello.txt"); err != nil || fi.Size() != 11 {
		t.Fatalf("stat %v %v", fi, err)
	}
	entries, err := sc.ReadDir(".")
	if err != nil || len(entries) == 0 {
		t.Fatalf("readdir %v %v", entries, err)
	}
	// escaping the home directory must fail.
	if _, err := sc.Stat("../../etc"); err == nil {
		t.Fatal("path escape was not rejected")
	}
	// A symlink whose target leaves the home directory can be created (the
	// target is only data), but following it must fail.
	if err := sc.Symlink("/etc/hosts", "esc"); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if target, err := sc.ReadLink("esc"); err != nil || target != "/etc/hosts" {
		t.Fatalf("readlink: %q %v", target, err)
	}
	if fi, err := sc.Lstat("esc"); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("lstat of link: %v %v", fi, err)
	}
	if _, err := sc.Stat("esc"); err == nil {
		t.Fatal("stat through an escaping symlink was not rejected")
	}
	if f, err := sc.Open("esc"); err == nil {
		_ = f.Close()
		t.Fatal("open through an escaping symlink was not rejected")
	}
	if _, err := sc.Stat("/etc/hosts"); err == nil {
		t.Fatal("absolute path outside the root was not rejected")
	}
	// local file really exists under the user's home
	home := env.Root() + "/home/ops/notes/hello.txt"
	if b, err := os.ReadFile(home); err != nil || string(b) != "hello sftp\n" {
		t.Fatalf("local file %q %v", b, err)
	}
}

func TestDirectTCPIPLoopbackOnly(t *testing.T) {
	env := sshtest.NewEnv(t)
	a := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	b := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, a.Addr(), "ops", ssh.Password("ops-pass"))
	// non-loopback targets are rejected
	ch, _, err := c.OpenChannel("direct-tcpip", ssh.Marshal(struct {
		Addr       string
		Port       uint32
		OriginAddr string
		OriginPort uint32
	}{"10.0.0.1", 80, "127.0.0.1", 0}))
	if err == nil {
		_ = ch.Close()
		t.Fatal("non-loopback forwarding must be rejected")
	}
	// loopback forwarding to server B works and the SSH handshake succeeds there
	conn, err := c.Dial("tcp", b.Addr())
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, b.Addr(), &ssh.ClientConfig{
		User: "ops", Auth: []ssh.AuthMethod{ssh.Password("ops-pass")}, HostKeyCallback: ssh.FixedHostKey(b.HostKey()), Timeout: 15 * time.Second,
	})
	if err != nil {
		t.Fatalf("handshake through jump: %v", err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	sess, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.Output("hostname")
	if err != nil || strings.TrimSpace(string(out)) != b.Hostname() {
		t.Fatalf("through jump: %q %v", out, err)
	}
}

func TestDisabledSFTPAndExec(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}, DisableSFTP: true, DisableExec: true})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	sess, _ := c.NewSession()
	if err := sess.RequestSubsystem("sftp"); err == nil {
		t.Fatal("sftp must be disabled")
	}
	if err := sess.Run("echo x"); err == nil {
		t.Fatal("exec must be disabled")
	}
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
}

func TestInteractiveSecondHopWithRealSSH(t *testing.T) {
	env := sshtest.NewEnv(t)
	a := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	b := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "deploy", Password: "deploy-pass"}}})
	c := dial(t, a.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	_, port, _ := net.SplitHostPort(b.Addr())
	ty.send("ssh -p " + port + " deploy@127.0.0.1\n")
	ty.expect("password:", 10*time.Second)
	ty.send("deploy-pass\n")
	ty.expect("[deploy@node-b]$ ", 10*time.Second)
	ty.send("whoami\n")
	ty.expect("deploy\r\n", 5*time.Second)
}

func TestCrashShimClosesChannel(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	ty := openShell(t, c, 80, 24)
	ty.expect("[ops@node-a]$ ", 5*time.Second)
	ty.send("crash\n")
	// The shell dies without an exit status; the channel closes and the
	// client must see the session end instead of hanging.
	done := make(chan error, 1)
	go func() { done <- ty.sess.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("crashed shell reported a clean session end")
		}
	case <-time.After(15 * time.Second):
		t.Fatal("session did not end after the shell crashed")
	}
}

func TestExecSignalIsForwarded(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c := dial(t, s.Addr(), "ops", ssh.Password("ops-pass"))
	sess, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.Start("sleep 30"); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if ok, err := sess.SendRequest("signal", true, ssh.Marshal(struct{ Signal string }{"INT"})); err != nil || !ok {
		t.Fatalf("signal: %v %v", ok, err)
	}
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err := <-done:
		var ee *ssh.ExitError
		if err == nil || !errors.As(err, &ee) {
			t.Fatalf("interrupted command: %v", err)
		}
		// Either the server reports exit-signal INT or the shell exits
		// with 128+2 after the child was interrupted.
		if ee.Signal() != "INT" && ee.ExitStatus() != 130 {
			t.Fatalf("unexpected wait message: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("signal did not stop the command")
	}
}
