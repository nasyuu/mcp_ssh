package sshx_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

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
	host, port, _ := net.SplitHostPort(s.Addr())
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
	if strings.Contains(err.Error(), "wrong") {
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
	_, err := sshx.Dial(context.Background(), sshx.Options{
		Target: target(t, s, "ops", passwordAuth("ops")), Secrets: secrets("ops", "not-the-password"), KnownHostsFile: knownHosts(t, env), Timeout: 5 * time.Second,
	})
	if !errors.Is(err, sshx.ErrAuthFailed) {
		t.Fatalf("expected ErrAuthFailed, got %v", err)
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
