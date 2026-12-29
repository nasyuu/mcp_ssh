package sshx_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"mssh/internal/sshtest"
	"mssh/internal/sshx"
)

func newEnv(t *testing.T, users ...sshtest.User) (*sshtest.Env, *sshtest.Server) {
	t.Helper()
	env := sshtest.NewEnv(t)
	if len(users) == 0 {
		users = []sshtest.User{{Name: "ops", Password: "ops-pass"}}
	}
	s := env.Start(t, sshtest.Options{Users: users})
	return env, s
}

func knownHosts(t *testing.T, env *sshtest.Env) string {
	t.Helper()
	return env.KnownHostsFile()
}

func target(t *testing.T, s *sshtest.Server, user string, auth ...sshx.AuthMethod) sshx.Target {
	t.Helper()
	return targetAt(t, s.Addr(), user, auth...)
}

// targetAt builds a target for an arbitrary host:port address.
func targetAt(t *testing.T, addr, user string, auth ...sshx.AuthMethod) sshx.Target {
	t.Helper()
	host, port, _ := net.SplitHostPort(addr)
	p, err := strconv.Atoi(port)
	if err != nil {
		t.Fatalf("port %q: %v", port, err)
	}
	return sshx.Target{Host: host, Port: p, User: user, Auth: auth}
}

func passwordAuth(ref string) sshx.AuthMethod {
	return sshx.AuthMethod{Type: sshx.AuthPassword, CredentialRef: ref}
}

func secrets(kv ...string) sshx.Secrets {
	m := sshx.MapSecrets{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

func TestDialPasswordAndIdentity(t *testing.T) {
	env, s := newEnv(t)
	kh := knownHosts(t, env)
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: kh,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	id := conn.Identity()
	if id.User != "ops" || id.Host != "127.0.0.1" || id.Port == 0 || id.Fingerprint == "" || id.HostKey == nil {
		t.Fatalf("identity %+v", id)
	}
	out, err := conn.Exec(context.Background(), "whoami", nil)
	if err != nil || strings.TrimSpace(out.Stdout) != "ops" {
		t.Fatalf("exec %q %v", out.Stdout, err)
	}
}

func TestHostKeyPolicyUnknownChangedAndTOFU(t *testing.T) {
	_, s := newEnv(t)                               // fixture known_hosts is deliberately NOT used: trust starts empty
	kh := filepath.Join(t.TempDir(), "known_hosts") // empty: no trust yet
	opt := sshx.Options{Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: kh}
	_, err := sshx.Dial(context.Background(), opt)
	if !errors.Is(err, sshx.ErrHostKeyUnknown) {
		t.Fatalf("expected ErrHostKeyUnknown, got %v", err)
	}
	// TOFU: a human confirms the fingerprint once, it is recorded, then it is trusted.
	var confirmed string
	opt.HostKeyConfirm = func(c sshx.HostKeyChallenge) error {
		confirmed = c.Fingerprint
		return nil
	}
	conn, err := sshx.Dial(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if confirmed == "" {
		t.Fatal("confirm callback did not receive a fingerprint")
	}
	_ = conn.Close()
	if data, err := os.ReadFile(kh); err != nil || !strings.Contains(string(data), "ssh-ed25519") {
		t.Fatalf("known_hosts not written: %q %v", data, err)
	}
	opt.HostKeyConfirm = nil
	conn, err = sshx.Dial(context.Background(), opt)
	if err != nil {
		t.Fatalf("second dial should trust recorded key: %v", err)
	}
	_ = conn.Close()

	// A different key for the same address must be rejected before any
	// credentials are sent.
	_, other, _ := ed25519.GenerateKey(rand.Reader)
	otherSigner, _ := ssh.NewSignerFromKey(other)
	// Replace the recorded key with a different one for the same address
	// (MarshalAuthorizedKeys yields "keytype base64").
	marshalled := ssh.MarshalAuthorizedKey(otherSigner.PublicKey())
	parts := strings.Fields(string(marshalled))
	line := strings.SplitN(strings.TrimSpace(readFile(t, kh)), " ", 2)[0] + " " + parts[0] + " " + parts[1] + "\n"
	writeFile(t, kh, line)
	opt.HostKeyConfirm = func(sshx.HostKeyChallenge) error { t.Fatal("changed key must not prompt"); return nil }
	opt.Target.Auth = []sshx.AuthMethod{passwordAuth("ops")}
	_, err = sshx.Dial(context.Background(), opt)
	var hkErr *sshx.HostKeyError
	if !errors.Is(err, sshx.ErrHostKeyChanged) || !errors.As(err, &hkErr) {
		t.Fatalf("expected ErrHostKeyChanged, got %v", err)
	}
	if hkErr.Fingerprint == "" || len(hkErr.Known) == 0 {
		t.Fatalf("host key error lacks details: %+v", hkErr)
	}
	// The password configured for this target must not appear anywhere in
	// the error text (it is present in the secret map, so the check is real).
	if v, rerr := opt.Secrets.Resolve(context.Background(), "ops"); rerr != nil || string(v) != "ops-pass" {
		t.Fatalf("secret map must hold the password under ref %q: %q %v", "ops", v, rerr)
	}
	if strings.Contains(err.Error(), "ops-pass") {
		t.Fatalf("error must not leak credentials: %v", err)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAuthFailedAndSecretsNeverInErrors(t *testing.T) {
	env, s := newEnv(t)
	rejected := secrets("ops", "not-the-password")
	_, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: rejected, KnownHostsFile: knownHosts(t, env), Timeout: 5 * time.Second,
	})
	if !errors.Is(err, sshx.ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
	// The rejected password is really in the secret map the dial used, so
	// its absence from the error text proves redaction rather than an empty map.
	if v, rerr := rejected.Resolve(context.Background(), "ops"); rerr != nil || string(v) != "not-the-password" {
		t.Fatalf("secret map must hold the rejected password: %q %v", v, rerr)
	}
	if strings.Contains(err.Error(), "not-the-password") {
		t.Fatalf("secret leaked in error: %v", err)
	}
	// unknown credential reference is reported before any network attempt
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("missing")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if !errors.Is(err, sshx.ErrSecretNotFound) {
		t.Fatalf("expected ErrSecretNotFound, got %v", err)
	}
}

func TestPrivateKeyWithPassphrase(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	env, s := newEnv(t, sshtest.User{Name: "ops", PublicKey: signer.PublicKey()})
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "poc", []byte("key-pass"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "id_ed25519")
	writeFile(t, keyPath, string(pem.EncodeToMemory(block)))
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthPublicKey, KeyPath: keyPath}), Secrets: secrets(), KnownHostsFile: knownHosts(t, env),
	})
	if err == nil {
		t.Fatal("encrypted key without passphrase must fail")
	}
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthPublicKey, KeyPath: keyPath, PassphraseRef: "kp"}), Secrets: secrets("kp", "key-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatalf("key auth: %v", err)
	}
	_ = conn.Close()
}

func TestJumpHostChainAndFailures(t *testing.T) {
	env := sshtest.NewEnv(t)
	jump := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "jump", Password: "jump-pass"}}})
	final := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target:         target(t, final, "ops", passwordAuth("ops")),
		Jumps:          []sshx.Target{target(t, jump, "jump", passwordAuth("jump"))},
		Secrets:        secrets("ops", "ops-pass", "jump", "jump-pass"),
		KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatalf("dial through jump: %v", err)
	}
	out, err := conn.Exec(context.Background(), "hostname", nil)
	if err != nil || strings.TrimSpace(out.Stdout) != final.Hostname() {
		t.Fatalf("exec through jump %q %v", out.Stdout, err)
	}
	if len(conn.Path()) != 2 || conn.Path()[0].User != "jump" || conn.Path()[1].User != "ops" {
		t.Fatalf("path %+v", conn.Path())
	}
	_ = conn.Close()

	// a jump that is unreachable yields a wrapped error naming the hop
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target:  target(t, final, "ops", passwordAuth("ops")),
		Jumps:   []sshx.Target{{Host: "127.0.0.1", Port: 1, User: "jump", Auth: []sshx.AuthMethod{passwordAuth("jump")}}},
		Secrets: secrets("ops", "ops-pass", "jump", "jump-pass"), KnownHostsFile: knownHosts(t, env), Timeout: 2 * time.Second,
	})
	var hopErr *sshx.HopError
	if !errors.As(err, &hopErr) || hopErr.Index != 0 || !errors.Is(err, sshx.ErrConnect) {
		t.Fatalf("expected HopError for jump, got %v", err)
	}
	// wrong jump credentials
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target:  target(t, final, "ops", passwordAuth("ops")),
		Jumps:   []sshx.Target{target(t, jump, "jump", passwordAuth("jump"))},
		Secrets: secrets("ops", "ops-pass", "jump", "bad"), KnownHostsFile: knownHosts(t, env), Timeout: 5 * time.Second,
	})
	if !errors.As(err, &hopErr) || hopErr.Index != 0 || !errors.Is(err, sshx.ErrAuthFailed) {
		t.Fatalf("expected auth failure at hop 0, got %v", err)
	}
}

func TestKeyboardInteractive(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass", MFA: "777001"}}, InteractiveAuth: true})
	var questions []string
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthKeyboardInteractive, CredentialRef: "ops", Interactive: sshx.InteractiveFunc(func(_ context.Context, _ string, qs []string, _ []bool) ([]string, error) {
			questions = append(questions, qs...)
			return []string{"ops-pass", "777001"}, nil
		})}),
		Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if len(questions) != 2 || !strings.HasPrefix(questions[0], "Password") || !strings.HasPrefix(questions[1], "Verification") {
		t.Fatalf("unexpected questions %v", questions)
	}
	// wrong second factor
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthKeyboardInteractive, Interactive: sshx.InteractiveFunc(func(context.Context, string, []string, []bool) ([]string, error) {
			return []string{"ops-pass", "000000"}, nil
		})}),
		Secrets: secrets(), KnownHostsFile: knownHosts(t, env),
	})
	if !errors.Is(err, sshx.ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
	}
}

func TestAgentAuthentication(t *testing.T) {
	agentPath, err := exec.LookPath("ssh-agent")
	if err != nil {
		t.Skip("ssh-agent not available")
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, _ := ssh.NewSignerFromKey(priv)
	block, _ := ssh.MarshalPrivateKey(priv, "poc")
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", PublicKey: signer.PublicKey()}}})
	dir := t.TempDir()
	sock := filepath.Join(dir, "agent.sock")
	keyPath := filepath.Join(dir, "id_ed25519")
	writeFile(t, keyPath, string(pem.EncodeToMemory(block)))
	agentCmd := exec.Command(agentPath, "-D", "-a", sock)
	if err := agentCmd.Start(); err != nil {
		t.Skipf("cannot start ssh-agent: %v", err)
	}
	defer func() { _ = agentCmd.Process.Kill(); _, _ = agentCmd.Process.Wait() }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(sock); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent socket never appeared")
		}
		time.Sleep(20 * time.Millisecond)
	}
	add := exec.Command("ssh-add", keyPath)
	add.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sock)
	if out, err := add.CombinedOutput(); err != nil {
		t.Fatalf("ssh-add: %v %s", err, out)
	}
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthAgent, AgentSocket: sock}), Secrets: secrets(), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatalf("agent auth: %v", err)
	}
	_ = conn.Close()
	// Without the agent socket the same target cannot be authenticated.
	_, err = sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", sshx.AuthMethod{Type: sshx.AuthAgent, AgentSocket: filepath.Join(dir, "missing.sock")}), Secrets: secrets(), KnownHostsFile: knownHosts(t, env), Timeout: 3 * time.Second,
	})
	if !errors.Is(err, sshx.ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed without agent, got %v", err)
	}
}

func TestKeepaliveDetectsDroppedConnection(t *testing.T) {
	env, s := newEnv(t)
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env), Keepalive: 50 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	time.Sleep(250 * time.Millisecond)
	select {
	case <-conn.Done():
		t.Fatal("connection should still be alive")
	default:
	}
	s.DropConnections()
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("keepalive did not detect the dropped connection")
	}
	_ = conn.Close() // idempotent
}

// dialWithin calls sshx.Dial and fails the test if it does not return within
// d: a dial that ignores its timeout would otherwise hang the whole run.
func dialWithin(ctx context.Context, t *testing.T, d time.Duration, opt sshx.Options) (*sshx.Conn, error) {
	t.Helper()
	type outcome struct {
		conn *sshx.Conn
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		c, err := sshx.Dial(ctx, opt)
		ch <- outcome{conn: c, err: err}
	}()
	select {
	case o := <-ch:
		return o.conn, o.err
	case <-time.After(d):
		t.Fatalf("Dial(%s) did not return within %s", opt.Target.Address(), d)
		return nil, errors.New("unreachable")
	}
}

// execWithin runs conn.Exec and fails the test if it does not return within d.
func execWithin(ctx context.Context, t *testing.T, d time.Duration, conn *sshx.Conn, cmd string, opts ...sshx.ExecOption) (sshx.ExecResult, error) {
	t.Helper()
	type outcome struct {
		res sshx.ExecResult
		err error
	}
	ch := make(chan outcome, 1)
	go func() {
		res, err := conn.Exec(ctx, cmd, nil, opts...)
		ch <- outcome{res: res, err: err}
	}()
	select {
	case o := <-ch:
		return o.res, o.err
	case <-time.After(d):
		t.Fatalf("Exec(%q) did not return within %s", cmd, d)
		return sshx.ExecResult{}, errors.New("unreachable")
	}
}

// goroutinesSettle waits until the goroutine count returns to baseline.
func goroutinesSettle(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			stacks := make([]byte, 64<<10)
			n := runtime.Stack(stacks, true)
			t.Fatalf("goroutines did not settle: %d running, baseline %d\n%s", runtime.NumGoroutine(), baseline, stacks[:n])
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestDialContextCancellationAfterConnectKeepsConn verifies that cancelling the
// dial context after Dial returned does not close the established connection:
// a pooled connection outlives the request that dialled it.
func TestDialContextCancellationAfterConnectKeepsConn(t *testing.T) {
	env, s := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	conn, err := sshx.Dial(ctx, sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	cancel()
	select {
	case <-conn.Done():
		t.Fatal("cancelling the dial context closed an established connection")
	case <-time.After(100 * time.Millisecond):
	}
	res, err := conn.Exec(context.Background(), "echo still-alive", nil)
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 || !strings.Contains(res.Stdout, "still-alive") {
		t.Fatalf("exec after dial context cancelled = %+v, %v", res, err)
	}
}

// TestExecEnvNonZeroExitAndClosedConn covers environment forwarding, a
// non-zero exit status receipt and StartExec on an already closed connection.
func TestExecEnvNonZeroExitAndClosedConn(t *testing.T) {
	_, _, conn := dialFixture(t)
	res, err := conn.Exec(context.Background(), "echo $MSSH_COVER_ENV", map[string]string{"MSSH_COVER_ENV": "present"})
	if err != nil || res.ExitCode == nil || *res.ExitCode != 0 || !strings.Contains(res.Stdout, "present") {
		t.Fatalf("exec with env = %+v, %v", res, err)
	}
	res, err = conn.Exec(context.Background(), "exit 7", nil)
	if err != nil || res.ExitCode == nil || *res.ExitCode != 7 {
		t.Fatalf("exec exit 7 = %+v, %v", res, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	p, err := conn.StartExec(context.Background(), "echo never", nil)
	if err != nil {
		t.Fatalf("StartExec after close: %v", err)
	}
	if _, err := p.Wait(); err == nil {
		t.Fatal("Wait after close succeeded on a closed connection")
	}
}

// dialFixture dials the default fixture server; the connection is closed when
// the test ends.
func dialFixture(t *testing.T) (*sshtest.Env, *sshtest.Server, *sshx.Conn) {
	t.Helper()
	env, s := newEnv(t)
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return env, s, conn
}

// stalledListener accepts TCP connections but never speaks SSH: a host that
// is reachable but whose daemon hangs before the identification banner.
type stalledListener struct {
	ln    net.Listener
	mu    sync.Mutex
	conns []net.Conn
}

func startStalledListener(t *testing.T) *stalledListener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &stalledListener{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, c)
			s.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, c := range s.conns {
			_ = c.Close()
		}
	})
	return s
}

func (s *stalledListener) Addr() string { return s.ln.Addr().String() }

func TestDialTimeoutStalledHandshake(t *testing.T) {
	stall := startStalledListener(t)
	opt := sshx.Options{
		Target: targetAt(t, stall.Addr(), "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"),
		KnownHostsFile: filepath.Join(t.TempDir(), "known_hosts"), Timeout: 500 * time.Millisecond,
	}
	start := time.Now()
	_, err := dialWithin(context.Background(), t, 5*time.Second, opt)
	if !errors.Is(err, sshx.ErrTimeout) {
		t.Fatalf("expected ErrTimeout for a stalled handshake, got %v", err)
	}
	var hopErr *sshx.HopError
	if !errors.As(err, &hopErr) || hopErr.Index != 0 {
		t.Fatalf("expected a HopError for hop 0, got %T %v", err, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("dial took %s, want about %s", took, opt.Timeout)
	}
	// A context deadline shorter than Timeout ends the handshake sooner.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start = time.Now()
	_, err = dialWithin(ctx, t, 5*time.Second, opt)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected the context deadline to abort the handshake, got %v", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("dial took %s, want about 200ms", took)
	}
}

func TestDialTimeoutStalledHandshakeThroughJump(t *testing.T) {
	env, s := newEnv(t, sshtest.User{Name: "jump", Password: "jump-pass"}, sshtest.User{Name: "ops", Password: "ops-pass"})
	stall := startStalledListener(t)
	opt := sshx.Options{
		Target:         targetAt(t, stall.Addr(), "ops", passwordAuth("ops")),
		Jumps:          []sshx.Target{target(t, s, "jump", passwordAuth("jump"))},
		Secrets:        secrets("ops", "ops-pass", "jump", "jump-pass"),
		KnownHostsFile: knownHosts(t, env),
		Timeout:        500 * time.Millisecond,
	}
	start := time.Now()
	_, err := dialWithin(context.Background(), t, 5*time.Second, opt)
	if !errors.Is(err, sshx.ErrTimeout) {
		t.Fatalf("expected ErrTimeout when the tunnelled handshake stalls, got %v", err)
	}
	var hopErr *sshx.HopError
	if !errors.As(err, &hopErr) || hopErr.Index != 1 {
		t.Fatalf("expected a HopError for hop 1, got %T %v", err, err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("dial took %s, want about %s", took, opt.Timeout)
	}
}

// connProxy is a TCP proxy that counts the connections currently open to its
// upstream, so a test can observe whether a client released them.
type connProxy struct {
	ln   net.Listener
	up   string
	open atomic.Int64
}

func startConnProxy(t *testing.T, upstream string) *connProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &connProxy{ln: ln, up: upstream}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			u, err := net.Dial("tcp", upstream)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.open.Add(1)
			go func() {
				defer p.open.Add(-1)
				done := make(chan struct{}, 2)
				go func() { _, _ = io.Copy(u, c); done <- struct{}{} }()
				go func() { _, _ = io.Copy(c, u); done <- struct{}{} }()
				<-done
				_ = c.Close()
				_ = u.Close()
				<-done
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return p
}

func (p *connProxy) Addr() string { return p.ln.Addr().String() }

// waitClosed waits until the proxy has no connection to its upstream left.
func (p *connProxy) waitClosed(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for p.open.Load() != 0 {
		if time.Now().After(deadline) {
			t.Fatalf("proxy still has %d open upstream connection(s)", p.open.Load())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDialClosesPreviousHopsOnFailure(t *testing.T) {
	env := sshtest.NewEnv(t)
	jump := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "jump", Password: "jump-pass"}}})
	final := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	proxy := startConnProxy(t, jump.Addr())
	proxyTarget := targetAt(t, proxy.Addr(), "jump", passwordAuth("jump"))

	// known_hosts trusts the jump hop (as reached through the proxy) and pins
	// the final hop to a key it does not present.
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherSigner, err := ssh.NewSignerFromKey(other)
	if err != nil {
		t.Fatal(err)
	}
	known := filepath.Join(t.TempDir(), "known_hosts")
	writeFile(t, known, knownhosts.Line([]string{knownhosts.Normalize(proxyTarget.Address())}, jump.HostKey())+"\n"+
		knownhosts.Line([]string{knownhosts.Normalize(final.Addr())}, otherSigner.PublicKey())+"\n")

	cases := []struct {
		name   string
		target sshx.Target
		want   error
	}{
		{"no auth method", sshx.Target{Host: "127.0.0.1", Port: final.Port(), User: "ops"}, sshx.ErrNoAuthMethods},
		{"missing credential", target(t, final, "ops", passwordAuth("missing")), sshx.ErrSecretNotFound},
		{"changed host key", target(t, final, "ops", passwordAuth("ops")), sshx.ErrHostKeyChanged},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := dialWithin(context.Background(), t, 15*time.Second, sshx.Options{
				Target:         tc.target,
				Jumps:          []sshx.Target{proxyTarget},
				Secrets:        secrets("jump", "jump-pass", "ops", "ops-pass"),
				KnownHostsFile: known,
				Timeout:        5 * time.Second,
			})
			var hopErr *sshx.HopError
			if !errors.As(err, &hopErr) || hopErr.Index != 1 {
				t.Fatalf("expected a HopError for hop 1, got %T %v", err, err)
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("expected %v, got %v", tc.want, err)
			}
			// The jump hop (reached through the proxy) must have been released.
			proxy.waitClosed(t)
		})
	}
}

func TestDialKnownHostsErrorIsAHopError(t *testing.T) {
	_, s := newEnv(t)
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	writeFile(t, blocker, "regular file")
	_, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"),
		KnownHostsFile: filepath.Join(blocker, "known_hosts"),
	})
	var hopErr *sshx.HopError
	if !errors.As(err, &hopErr) || hopErr.Index != 0 {
		t.Fatalf("expected a HopError for an unusable known_hosts file, got %T %v", err, err)
	}
}

func TestExecOutputIsCapped(t *testing.T) {
	_, _, conn := dialFixture(t)

	// 20 MiB on stdout: only the default cap is kept, the rest is drained and
	// counted, and the command still reports its exit status.
	res, err := execWithin(context.Background(), t, 60*time.Second, conn, "yes | head -c 20000000")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("expected exit status 0, got %+v", res)
	}
	if got := len(res.Stdout); got != sshx.DefaultMaxOutputBytes || !res.StdoutTruncated {
		t.Fatalf("stdout kept %d bytes (truncated=%v), want %d bytes and truncated=true", got, res.StdoutTruncated, sshx.DefaultMaxOutputBytes)
	}
	if res.StdoutBytes < 20000000 || res.StdoutBytes <= int64(len(res.Stdout)) {
		t.Fatalf("stdout total %d, want the 20000000 bytes the command produced", res.StdoutBytes)
	}
	if strings.TrimRight(res.Stdout, "y\n") != "" {
		t.Fatal("kept stdout is not the head of the command output")
	}
	if res.Stderr != "" || res.StderrTruncated {
		t.Fatalf("unexpected stderr: %q (truncated=%v)", res.Stderr, res.StderrTruncated)
	}

	// The fixture merges stderr into stdout, so the stderr cap is exercised
	// against the in-test server, which keeps the streams apart.
	raw := startRawServer(t)
	rawConn, err := sshx.Dial(context.Background(), raw.options(t))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rawConn.Close() }()

	// stderr has its own cap.
	res, err = execWithin(context.Background(), t, 60*time.Second, rawConn, "yes | head -c 100000 >&2", sshx.WithMaxStderrBytes(1024))
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if got := len(res.Stderr); got != 1024 || !res.StderrTruncated || res.StderrBytes < 100000 {
		t.Fatalf("stderr kept %d bytes (truncated=%v, total=%d), want 1024 kept of at least 100000", got, res.StderrTruncated, res.StderrBytes)
	}
	if res.Stdout != "" || res.StdoutTruncated {
		t.Fatalf("unexpected stdout: %q (truncated=%v)", res.Stdout, res.StdoutTruncated)
	}

	// One limit for both streams.
	res, err = execWithin(context.Background(), t, 60*time.Second, rawConn, "yes | head -c 5000; yes | head -c 5000 >&2", sshx.WithMaxOutputBytes(1000))
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(res.Stdout) != 1000 || len(res.Stderr) != 1000 || !res.StdoutTruncated || !res.StderrTruncated {
		t.Fatalf("want both streams capped at 1000 bytes, got stdout=%d stderr=%d truncated=%v/%v",
			len(res.Stdout), len(res.Stderr), res.StdoutTruncated, res.StderrTruncated)
	}
}

func TestExecHonoursContext(t *testing.T) {
	_, _, conn := dialFixture(t)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err := execWithin(ctx, t, 10*time.Second, conn, "sleep 30", sshx.WithCancelGrace(500*time.Millisecond))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if took := time.Since(start); took > 5*time.Second {
		t.Fatalf("exec took %s to return after cancellation", took)
	}
	// The connection stays usable afterwards.
	res, err := execWithin(context.Background(), t, 10*time.Second, conn, "echo ok")
	if err != nil || strings.TrimSpace(res.Stdout) != "ok" {
		t.Fatalf("connection unusable after a cancelled exec: %+v %v", res, err)
	}

	// A context that is already done fails before the command runs.
	done, cancelDone := context.WithCancel(context.Background())
	cancelDone()
	start = time.Now()
	_, err = execWithin(done, t, 10*time.Second, conn, "sleep 30")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled for an already cancelled context, got %v", err)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("exec took %s with a cancelled context", took)
	}
}

func TestExecSignaledHasNoExitCode(t *testing.T) {
	_, _, conn := dialFixture(t)
	res, err := execWithin(context.Background(), t, 10*time.Second, conn, "kill -TERM $$")
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	// The fixture reports the signal name it observed; only its presence matters here.
	if !res.Signaled || res.Signal == "" {
		t.Fatalf("expected the result to report the signal, got %+v", res)
	}
	if res.ExitCode != nil {
		t.Fatalf("a process killed by a signal has no exit status, got exit code %d", *res.ExitCode)
	}
}

func TestKeepaliveGivesUpWhenServerNeverReplies(t *testing.T) {
	// The fixture answers every global request, so a server that never
	// answers needs the in-test server: its keepalive probes go unanswered,
	// like a server that is stuck rather than dropped.
	raw := startRawServer(t)
	baseline := runtime.NumGoroutine() // the server's accept loop is part of the harness
	opt := raw.options(t)
	opt.Keepalive = 50 * time.Millisecond
	conn, err := sshx.Dial(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	start := time.Now()
	select {
	case <-conn.Done():
	case <-time.After(10 * time.Second):
		t.Fatal("keepalive did not give up on a server that never answers")
	}
	if took := time.Since(start); took > 6*time.Second {
		t.Fatalf("keepalive took %s to give up; want about three reply windows", took)
	}
	// The reason is recorded once and Close keeps reporting it.
	for i := 0; i < 2; i++ {
		if err := conn.Close(); !errors.Is(err, sshx.ErrKeepalive) {
			t.Fatalf("Close #%d: expected ErrKeepalive, got %v", i+1, err)
		}
	}
	goroutinesSettle(t, baseline)

	// A local Close is never overwritten by a watchdog verdict: the first
	// caller decides, so Close keeps reporting success.
	conn, err = sshx.Dial(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if err := conn.Close(); err != nil {
		t.Fatalf("Close after a local close must stay nil, got %v", err)
	}
	goroutinesSettle(t, baseline)
}

func TestDoneClosesWhenRemoteDrops(t *testing.T) {
	// No keepalive configured: losing the transport must still surface.
	env, s := newEnv(t)
	baseline := runtime.NumGoroutine()
	conn, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"), KnownHostsFile: knownHosts(t, env),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	s.DropConnections()
	select {
	case <-conn.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("Done was not closed after the remote dropped the connection")
	}
	if err := conn.Close(); !errors.Is(err, sshx.ErrConnectionLost) {
		t.Fatalf("expected ErrConnectionLost from Close, got %v", err)
	}
	if _, err := conn.NewSession(); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("expected ErrClosed from NewSession, got %v", err)
	}
	goroutinesSettle(t, baseline)
}

func TestFormattingRedactsSecrets(t *testing.T) {
	auth := sshx.AuthMethod{
		Type:          sshx.AuthPublicKey,
		KeyData:       pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("fake-key-material")}),
		PassphraseRef: "pp",
		Certificate:   []byte("fake-cert-material"),
	}
	opts := sshx.Options{
		Target: sshx.Target{Host: "10.0.0.9", Port: 22, User: "ops", Auth: []sshx.AuthMethod{passwordAuth("pw"), auth}},
		Jumps:  []sshx.Target{{Host: "10.0.0.1", Port: 2222, User: "jump", Auth: []sshx.AuthMethod{passwordAuth("jw")}}},
		Secrets: sshx.MapSecrets{
			"pw": "hunter2", "jw": "jump-secret", "pp": "passphrase-secret",
		},
		KnownHostsFile: "/tmp/known_hosts", Timeout: time.Second, Keepalive: 2 * time.Second,
	}
	secrets := []string{"hunter2", "jump-secret", "passphrase-secret", "fake-key-material", "fake-cert-material", "PRIVATE KEY"}
	rendered := map[string]string{
		"options %v":  fmt.Sprintf("%v", opts),
		"options %+v": fmt.Sprintf("%+v", opts),
		"options %#v": fmt.Sprintf("%#v", opts),
		"target":      fmt.Sprintf("%v|%+v|%#v", opts.Target, opts.Target, opts.Target),
		"auth":        fmt.Sprintf("%v|%+v|%#v", auth, auth, auth),
		"secrets":     fmt.Sprintf("%v|%+v|%#v", opts.Secrets, opts.Secrets, opts.Secrets),
	}
	var logBuf bytes.Buffer
	slog.New(slog.NewTextHandler(&logBuf, nil)).Info("dial", "options", opts, "target", opts.Target, "auth", auth, "secrets", opts.Secrets)
	rendered["slog"] = logBuf.String()
	for where, s := range rendered {
		for _, secret := range secrets {
			if strings.Contains(s, secret) {
				t.Fatalf("%s leaks %q: %s", where, secret, s)
			}
		}
	}
	// The redacted forms still identify the configuration.
	if s := rendered["target"]; !strings.Contains(s, "ops@10.0.0.9:22") {
		t.Fatalf("target formatting lost the address: %s", s)
	}
	if s := rendered["auth"]; !strings.Contains(s, "passphrase_ref=pp") || !strings.Contains(s, "key_data=") {
		t.Fatalf("auth formatting lost its references: %s", s)
	}
	if s := rendered["secrets"]; !strings.Contains(s, "pp") || !strings.Contains(s, "pw") {
		t.Fatalf("secret map formatting must list references only: %s", s)
	}
}

func TestKnownHostsPermissionsUnchanged(t *testing.T) {
	_, s := newEnv(t)
	// An existing known_hosts file keeps the permissions its owner gave it;
	// only newly created files get 0600.
	kh := filepath.Join(t.TempDir(), "known_hosts")
	writeFile(t, kh, "")
	if err := os.Chmod(kh, 0o644); err != nil {
		t.Fatal(err)
	}
	dial := func(file string) {
		t.Helper()
		conn, err := sshx.Dial(context.Background(), sshx.Options{
			Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "ops-pass"),
			KnownHostsFile: file, HostKeyConfirm: func(sshx.HostKeyChallenge) error { return nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}
	dial(kh)
	info, err := os.Stat(kh)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Fatalf("known_hosts permissions changed to %o, want 644", got)
	}
	fresh := filepath.Join(t.TempDir(), "known_hosts")
	dial(fresh)
	info, err = os.Stat(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("new known_hosts permissions %o, want 600", got)
	}
}

// rawServer is a minimal SSH server built on x/crypto directly for the
// behaviours the sshtest fixture deliberately does not have: it drains
// global requests without ever answering them (a keepalive probe stalls)
// and it runs commands with separate stdout and stderr streams.
type rawServer struct {
	addr string
}

func startRawServer(t *testing.T) *rawServer {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if meta.User() == "tester" && string(password) == "tester-pass" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go serveRawConn(raw, cfg)
		}
	}()
	return &rawServer{addr: ln.Addr().String()}
}

// options returns the Options that dial the raw server with its only account.
func (s *rawServer) options(t *testing.T) sshx.Options {
	t.Helper()
	host, port, _ := net.SplitHostPort(s.addr)
	p, _ := strconv.Atoi(port)
	return sshx.Options{
		Target:         sshx.Target{Host: host, Port: p, User: "tester", Auth: []sshx.AuthMethod{passwordAuth("pw")}},
		Secrets:        secrets("pw", "tester-pass"),
		KnownHostsFile: filepath.Join(t.TempDir(), "known_hosts"),
		HostKeyConfirm: func(sshx.HostKeyChallenge) error { return nil }, // trust on first use
	}
}

func serveRawConn(raw net.Conn, cfg *ssh.ServerConfig) {
	sconn, chans, reqs, err := ssh.NewServerConn(raw, cfg)
	if err != nil {
		_ = raw.Close()
		return
	}
	defer func() { _ = sconn.Close() }()
	// Global requests are read but never answered: the client's reply wait
	// lasts until the connection ends.
	go func() {
		for range reqs {
		}
	}()
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "only sessions are supported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go handleRawSession(ch, chReqs)
	}
}

func handleRawSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	for req := range reqs {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
			_ = req.Reply(false, nil)
			return
		}
		_ = req.Reply(true, nil)
		cmd := exec.Command("/bin/sh", "-c", payload.Command)
		cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
		_ = cmd.Start()
		_ = cmd.Wait()
		status := 0
		if cmd.ProcessState != nil {
			status = cmd.ProcessState.ExitCode()
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(status)}))
		return
	}
}

func TestStartExecImmediateSignalIsDelivered(t *testing.T) {
	_, _, c := dialFixture(t)
	for i := 0; i < 20; i++ {
		p, err := c.StartExec(t.Context(), "sleep 30", nil)
		if err != nil {
			t.Fatalf("iteration %d: start: %v", i, err)
		}
		// Signal immediately: the exec request may still be in flight. The
		// signal must wait for it instead of being rejected and lost.
		if err := p.Signal("INT"); err != nil {
			t.Fatalf("iteration %d: signal: %v", i, err)
		}
		waited := make(chan sshx.ExecResult, 1)
		go func() {
			res, _ := p.Wait()
			waited <- res
		}()
		select {
		case res := <-waited:
			if !res.Signaled || res.Signal != "INT" {
				t.Fatalf("iteration %d: receipt = %+v, want exit-signal INT", i, res)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("iteration %d: interrupted command did not end", i)
		}
	}
}

func TestStartExecSignalStopsTheCommand(t *testing.T) {
	_, _, c := dialFixture(t)
	p, err := c.StartExec(t.Context(), "sleep 30", nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if err := p.Signal("INT"); err != nil {
		t.Fatalf("signal: %v", err)
	}
	waited := make(chan sshx.ExecResult, 1)
	go func() {
		res, _ := p.Wait()
		waited <- res
	}()
	var res sshx.ExecResult
	select {
	case res = <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("interrupted command did not end")
	}
	if !res.Signaled || res.Signal != "INT" {
		t.Fatalf("receipt = %+v, want exit-signal INT", res)
	}
	if err := p.Signal("TERM"); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("signal after exit = %v, want ErrClosed", err)
	}
	// The connection stays usable.
	if out, err := c.Exec(t.Context(), "echo alive", nil); err != nil || strings.TrimSpace(out.Stdout) != "alive" {
		t.Fatalf("exec after signal: %q %v", out.Stdout, err)
	}
}

func TestExecStdinAndPTY(t *testing.T) {
	_, _, c := dialFixture(t)
	res, err := c.Exec(t.Context(), "cat", nil, sshx.WithInput([]byte("hello stdin\n")))
	if err != nil || res.Stdout != "hello stdin\n" {
		t.Fatalf("stdin exec = %+v %v", res, err)
	}
	res, err = c.Exec(t.Context(), "if [ -t 0 ]; then echo tty; else echo pipe; fi", nil, sshx.WithPTY())
	if err != nil || strings.TrimSpace(res.Stdout) != "tty" {
		t.Fatalf("pty exec = %+v %v", res, err)
	}
	res, err = c.Exec(t.Context(), "read x; echo got:$x", nil, sshx.WithPTY(), sshx.WithInput([]byte("hi\n")))
	if err != nil || !strings.Contains(strings.TrimSpace(res.Stdout), "got:hi") {
		t.Fatalf("pty input exec = %+v %v", res, err)
	}
}

func TestStartExecSuppliesInteractiveInput(t *testing.T) {
	_, _, c := dialFixture(t)
	p, err := c.StartExec(t.Context(), "read x; echo got:$x", nil, sshx.WithKeepStdin())
	if err != nil {
		t.Fatal(err)
	}
	if err := p.WriteInput([]byte("answer\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}
	if err := p.CloseInput(); err != nil {
		t.Fatalf("close input: %v", err)
	}
	res, err := p.Wait()
	if err != nil {
		t.Fatalf("wait: %v", err)
	}
	if !strings.Contains(res.Stdout, "got:answer") || res.ExitCode == nil || *res.ExitCode != 0 {
		t.Fatalf("result = %+v, want exit 0 and answer output", res)
	}
	if err := p.WriteInput([]byte("late\n")); !errors.Is(err, sshx.ErrClosed) {
		t.Fatalf("write after exit = %v, want ErrClosed", err)
	}
}

func TestExecStreamDeliversLiveOutput(t *testing.T) {
	env := sshtest.NewEnv(t)
	s := env.Start(t, sshtest.Options{Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	c, err := sshx.Dial(t.Context(), sshx.Options{
		Target:         sshx.Target{Host: "127.0.0.1", Port: s.Port(), User: "ops", Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}}},
		Secrets:        sshx.MapSecrets{"pw": "ops-pass"},
		KnownHostsFile: env.KnownHostsFile(),
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	var mu sync.Mutex
	var live []byte
	first := make(chan struct{})
	var once sync.Once
	res, err := c.Exec(t.Context(), "echo first; sleep 1; echo second", nil, sshx.WithStream(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		live = append(live, p...)
		mu.Unlock()
		once.Do(func() { close(first) })
		return len(p), nil
	})))
	if err != nil || strings.TrimSpace(res.Stdout) != "first\nsecond" {
		t.Fatalf("exec: %v %+v", err, res)
	}
	// "first" arrived while the command was still sleeping.
	select {
	case <-first:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("live output was not delivered before completion")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(string(live), "first") {
		t.Fatalf("stream = %q", live)
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestExecWaitSharesReceipt(t *testing.T) {
	_, _, c := dialFixture(t)
	p, err := c.StartExec(t.Context(), "echo ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	first, err := p.Wait()
	if err != nil || first.Stdout != "ready\n" {
		t.Fatalf("first wait: %+v, %v", first, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		got, err := p.Wait()
		if err != nil || got.Stdout != first.Stdout || got.DurationMS != first.DurationMS {
			t.Errorf("repeat wait: %+v, %v", got, err)
		}
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("repeat wait blocked")
	}
}
