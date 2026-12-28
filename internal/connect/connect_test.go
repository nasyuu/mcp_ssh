package connect_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/connpool"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/vault"
)

// recordingSecrets wraps the credential service and records every reference
// it resolved, so tests can prove which credentials a connection touched.
type recordingSecrets struct {
	svc  *cred.Service
	mu   sync.Mutex
	refs []string
}

func (r *recordingSecrets) Resolve(ctx context.Context, t host.Target, req cred.Request) ([]byte, error) {
	r.mu.Lock()
	r.refs = append(r.refs, t.Name+"/"+string(req.Kind)+"/"+req.Stage)
	r.mu.Unlock()
	return r.svc.Resolve(ctx, t, req)
}

func (r *recordingSecrets) resolved() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.refs...)
}

// generateKey returns an encrypted private key and its public key.
func generateKey(t *testing.T, passphrase string) (string, ssh.PublicKey) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "mssh test key", []byte(passphrase))
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(block)), signer.PublicKey()
}

type fixture struct {
	env      *sshtest.Env
	srvA     *sshtest.Server
	srvB     *sshtest.Server
	secrets  *recordingSecrets
	registry *host.Registry
	cfg      config.Config
	known    string
}

var human = policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

func newFixture(t *testing.T, mode config.Mode) *fixture {
	t.Helper()
	env := sshtest.NewEnv(t)
	goodPEM, goodPub := generateKey(t, "unlock")
	badPEM, _ := generateKey(t, "unlock")
	srvA := env.Start(t, sshtest.Options{Hostname: "node-a", Users: []sshtest.User{
		{Name: "ops", Password: "ops-pass"},
		{Name: "keyuser", PublicKey: goodPub},
	}})
	srvB := env.Start(t, sshtest.Options{Hostname: "node-b", Users: []sshtest.User{{Name: "deploy", Password: "deploy-pass"}}})

	ctx := context.Background()
	store, err := vault.OpenFileStore(ctx, env.Root()+"/vault.enc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Unlock(ctx, []byte("master")); err != nil {
		t.Fatal(err)
	}
	entries := []struct {
		name, target, user string
		kind               vault.Kind
		value              string
	}{
		{"bastion-pw", "bastion", "ops", vault.KindPassword, "ops-pass"},
		{"app1-pw", "app1", "deploy", vault.KindPassword, "deploy-pass"},
		// Bound to root on keyhost: a password for keyuser must never be
		// found through it.
		{"keyhost-pw", "keyhost", "root", vault.KindPassword, "nope"},
		{"keyuser-key", "keyhost", "keyuser", vault.KindPrivateKey, goodPEM},
		{"keyuser-pass", "keyhost", "keyuser", vault.KindKeyPassphrase, "unlock"},
		{"intruder-key", "keyhost-bad", "keyuser", vault.KindPrivateKey, badPEM},
		{"intruder-pass", "keyhost-bad", "keyuser", vault.KindKeyPassphrase, "unlock"},
	}
	for _, e := range entries {
		if err := store.Put(ctx, vault.Ref{Name: e.name, Kind: e.kind, Target: e.target, User: e.user, Stage: "ssh"}, []byte(e.value)); err != nil {
			t.Fatal(err)
		}
	}
	svc := cred.New(store, config.LockPolicy{})

	cfg := config.Defaults()
	cfg.Mode = mode
	cfg.Hosts = []config.Host{
		{Name: "bastion", Address: "127.0.0.1", Port: srvA.Port(), User: "ops", Credentials: config.CredentialRefs{Password: "bastion-pw"}},
		{Name: "app1", Address: "127.0.0.1", Port: srvB.Port(), User: "deploy", Jump: []string{"bastion"}, Credentials: config.CredentialRefs{Password: "app1-pw"}},
		{Name: "keyhost", Address: "127.0.0.1", Port: srvA.Port(), User: "keyuser", Credentials: config.CredentialRefs{PrivateKey: "keyuser-key", KeyPassphrase: "keyuser-pass"}},
		{Name: "keyhost-bad", Address: "127.0.0.1", Port: srvA.Port(), User: "keyuser", Credentials: config.CredentialRefs{PrivateKey: "intruder-key", KeyPassphrase: "intruder-pass"}},
	}
	registry, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{
		env: env, srvA: srvA, srvB: srvB, secrets: &recordingSecrets{svc: svc},
		registry: registry, cfg: cfg, known: env.KnownHostsFile(),
	}
}

func (f *fixture) service(t *testing.T, extra ...func(*connect.Options)) *connect.Service {
	t.Helper()
	engine, err := policy.NewEngine(f.cfg)
	if err != nil {
		t.Fatal(err)
	}
	opts := connect.Options{
		Hosts:          f.registry,
		Creds:          f.secrets,
		Policy:         engine,
		KnownHostsFile: f.known,
		Timeout:        5 * time.Second,
		Keepalive:      0,
	}
	for _, fn := range extra {
		fn(&opts)
	}
	return connect.New(opts)
}

func TestDialUsesBoundCredentialsPerHop(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	svc := f.service(t)

	conn, err := svc.Dial(context.Background(), "app1", host.Call{}, human)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if got := conn.Identity.User; got != "deploy" {
		t.Fatalf("identity user = %q", got)
	}
	if len(conn.Path) != 2 {
		t.Fatalf("path = %v", conn.Path)
	}
	if conn.Path[0].User != "ops" || conn.Path[0].Host != "127.0.0.1" || conn.Path[0].Port != f.srvA.Port() {
		t.Fatalf("jump hop = %+v", conn.Path[0])
	}
	resolved := f.secrets.resolved()
	if len(resolved) != 2 || resolved[0] != "bastion/password/ssh" || resolved[1] != "app1/password/ssh" {
		t.Fatalf("resolved = %v", resolved)
	}
	res, err := conn.Exec(context.Background(), "whoami", nil)
	if err != nil || strings.TrimSpace(res.Stdout) != "deploy" || strings.TrimSpace(res.Stderr) != "" {
		t.Fatalf("exec: %+v %v", res, err)
	}
}

func TestDialRefusesCredentialBoundToAnotherUser(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	svc := f.service(t)

	// keyhost lists only the private key; the password entry "keyhost-pw"
	// is bound to root and is not listed, so nothing may fall back to it.
	_, err := svc.Dial(context.Background(), "keyhost", host.Call{}, human)
	if err != nil {
		t.Fatalf("keyhost must connect with the listed key: %v", err)
	}
	// The entry bound to root must not be resolvable for keyuser.
	_, err = f.secrets.svc.Resolve(context.Background(),
		*mustTarget(t, f.registry, "keyhost"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if !errors.Is(err, vault.ErrUnbound) && !errors.Is(err, cred.ErrNoReference) {
		t.Fatalf("unlisted password must not resolve, got %v", err)
	}
}

func TestNoFallbackToUnlistedCredentials(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	svc := f.service(t)

	_, err := svc.Dial(context.Background(), "keyhost-bad", host.Call{}, human)
	if !errors.Is(err, errcode.ErrAuthFailed) {
		t.Fatalf("unauthorised key must fail auth, got %v", err)
	}
	for _, ref := range f.secrets.resolved() {
		if strings.Contains(ref, "/password/") {
			t.Fatalf("a password was tried although none is listed: %v", f.secrets.resolved())
		}
	}
}

func TestHostKeyFirstContactNeedsHumanConfirmation(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	empty := f.env.Root() + "/fresh_known_hosts"
	var asked int
	svc := f.service(t, func(o *connect.Options) {
		o.KnownHostsFile = empty
	})

	_, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if !errors.Is(err, errcode.ErrHumanRequired) {
		t.Fatalf("unknown host key without confirmation must need a human, got %v", err)
	}
	if asked != 0 {
		t.Fatal("no confirmation may happen without a callback")
	}
	svc = f.service(t, func(o *connect.Options) {
		o.KnownHostsFile = empty
		o.ConfirmHostKey = func(_ context.Context, ch sshx.HostKeyChallenge) error {
			asked++
			if ch.Host != "127.0.0.1" || ch.Port != f.srvA.Port() || ch.Fingerprint == "" {
				t.Errorf("challenge = %+v", ch)
			}
			return nil
		}
	})
	conn, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatalf("dial after confirmation: %v", err)
	}
	if asked != 1 {
		t.Fatalf("confirmations = %d", asked)
	}
	_ = conn.Close()
	// The confirmed key is now trusted: no second confirmation.
	conn, err = svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatalf("dial with recorded host key: %v", err)
	}
	_ = conn.Close()
	if asked != 1 {
		t.Fatalf("trusted host key asked again: %d", asked)
	}
}

func TestHostKeyChangeIsBlocked(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	// Pre-trust the fixture key under a stale entry: write a known_hosts file
	// that trusts a different key for the same address.
	otherPEM, _ := generateKey(t, "unlock")
	signer, err := ssh.ParsePrivateKeyWithPassphrase([]byte(otherPEM), []byte("unlock"))
	if err != nil {
		t.Fatal(err)
	}
	stale := f.env.Root() + "/stale_known_hosts"
	if err := os.WriteFile(stale, []byte("[127.0.0.1]:"+strconv.Itoa(f.srvA.Port())+" "+string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := f.service(t, func(o *connect.Options) {
		o.KnownHostsFile = stale
		o.ConfirmHostKey = func(context.Context, sshx.HostKeyChallenge) error {
			t.Error("a changed host key must never be confirmed through the unknown-host callback")
			return nil
		}
	})
	_, err = svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if !errors.Is(err, errcode.ErrHostKeyChanged) {
		t.Fatalf("changed host key must be blocked, got %v", err)
	}
}

func TestPolicyDeniesBeforeAnyCredentialIsUsed(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	f.cfg.Policies = []config.Policy{{Name: "no-app1", Effect: "deny", Match: config.Match{Hosts: []string{"app1"}}, Shell: config.LevelL3}}
	svc := f.service(t)
	_, err := svc.Dial(context.Background(), "app1", host.Call{}, human)
	if !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("deny policy must refuse the connection, got %v", err)
	}
	if n := len(f.secrets.resolved()); n != 0 {
		t.Fatalf("credentials resolved before the policy decision: %v", f.secrets.resolved())
	}
}

func TestPoolReusesOnlyIdenticalTargets(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	pool := connpool.New(connpool.Options{MaxIdle: 4, MaxPerHost: 4, IdleTimeout: time.Minute})
	svc := f.service(t, func(o *connect.Options) { o.Pool = pool })

	c1, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	if c1.Conn != c2.Conn {
		t.Fatal("identical target, identity, path and permissions must reuse the connection")
	}
	// A different login user on the same server is a different identity.
	c3, err := svc.Dial(context.Background(), "keyhost", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	if c3.Conn == c1.Conn {
		t.Fatal("a different login user must not reuse another user's connection")
	}
	// An address that belongs to several registered hosts is ambiguous:
	// a temporary target is only derived from an unregistered address (Q12).
	_, err = svc.Dial(context.Background(), "ops@127.0.0.1", host.Call{Port: f.srvA.Port(), Credential: config.CredentialRefs{Password: "bastion-pw"}}, human)
	if !errors.Is(err, errcode.ErrInvalidArgument) {
		t.Fatalf("ambiguous address must stop, got %v", err)
	}
	// Release returns the connection to the pool; the next dial reuses it.
	if err := c2.Release(); err != nil {
		t.Fatal(err)
	}
	// Two tracked transports: the shared bastion connection and keyhost.
	if pool.Len() != 2 {
		t.Fatalf("pool = %d after one release", pool.Len())
	}
	c5, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	if c5.Conn != c1.Conn {
		t.Fatal("released connection must be reused")
	}
	// Closing removes it from the pool for good.
	if err := c1.Close(); err != nil {
		t.Fatal(err)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool still holds %d connections after close (keyhost expected)", pool.Len())
	}
	if _, err := c5.Conn.NewSession(); err == nil {
		t.Fatal("closed connection still usable")
	}
	_ = c3.Close()
	_ = pool.Close()
}

func TestPoolDropsDeadConnections(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	pool := connpool.New(connpool.Options{MaxIdle: 2, IdleTimeout: time.Minute})
	svc := f.service(t, func(o *connect.Options) { o.Pool = pool })
	c1, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	if err := c1.Release(); err != nil {
		t.Fatal(err)
	}
	if pool.Len() != 1 {
		t.Fatalf("pool = %d", pool.Len())
	}
	// The server goes away: the health check on Get must notice and discard.
	f.srvA.DropConnections()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := pool.Acquire(c1.Key()); !ok {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if pool.Len() != 0 {
		t.Fatalf("dead connection kept in pool (len=%d)", pool.Len())
	}
	_ = pool.Close()
}

func TestIdleConnectionsAreClosed(t *testing.T) {
	f := newFixture(t, config.ModeOperations)
	now := time.Now()
	pool := connpool.New(connpool.Options{MaxIdle: 2, IdleTimeout: time.Minute, Now: func() time.Time { return now }})
	svc := f.service(t, func(o *connect.Options) { o.Pool = pool })
	c1, err := svc.Dial(context.Background(), "bastion", host.Call{}, human)
	if err != nil {
		t.Fatal(err)
	}
	if err := c1.Release(); err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	if _, ok := pool.Acquire(c1.Key()); ok {
		t.Fatal("idle connection past the timeout must be discarded")
	}
	if pool.Len() != 0 {
		t.Fatalf("pool = %d", pool.Len())
	}
	if _, err := c1.Conn.NewSession(); err == nil {
		t.Fatal("expired connection still usable")
	}
	_ = pool.Close()
}

func mustTarget(t *testing.T, r *host.Registry, name string) *host.Target {
	t.Helper()
	tg, err := r.Resolve(name, host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	return tg
}
