//go:build unix

package session_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

type fixture struct {
	env   *sshtest.Env
	srv   *sshtest.Server
	conn  *connect.Service
	dir   string
	creds *cred.Service
}

var human = policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

func newFixture(t *testing.T, su ...map[string]sshtest.SuProfile) *fixture {
	t.Helper()
	env := sshtest.NewEnv(t)
	opts := sshtest.Options{Hostname: "node-a", Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}}
	// Make a locally installed tmux visible to the fixture shells so the
	// tmux modes are exercised end to end when the host has tmux.
	if exe, err := lookPath("tmux"); err == nil {
		opts.ExtraPath = []string{filepath.Dir(exe)}
	}
	if len(su) > 0 {
		opts.Su = su[0]
	}
	srv := env.Start(t, opts)
	ctx := context.Background()
	store, err := vault.OpenFileStore(ctx, env.Root()+"/vault.enc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Unlock(ctx, []byte("master")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, vault.Ref{Name: "node-pw", Kind: vault.KindPassword, Target: "node", User: "ops", Stage: "ssh"}, []byte("ops-pass")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, vault.Ref{Name: "app-pw", Kind: vault.KindPassword, Target: "node", User: "appuser", Stage: "su"}, []byte("app-secret")); err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, vault.Ref{Name: "ghost-pw", Kind: vault.KindPassword, Target: "node", User: "ghost", Stage: "su"}, []byte("ghost-secret")); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Mode = config.ModeOperations
	cfg.Hosts = []config.Host{{Name: "node", Address: "127.0.0.1", Port: srv.Port(), User: "ops", Credentials: config.CredentialRefs{Password: "node-pw"}}}
	registry, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := policy.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	creds := cred.New(store, config.LockPolicy{})
	conn := connect.New(connect.Options{Hosts: registry, Creds: creds, Policy: engine, KnownHostsFile: env.KnownHostsFile(), Timeout: 5 * time.Second})
	dir := t.TempDir()
	return &fixture{env: env, srv: srv, conn: conn, dir: dir, creds: creds}
}

// suAppuser is a Prepare hook that performs one su step on the session's
// shell and reports the resulting layer, the way the login package will.
func suAppuser(_ *testing.T) session.PrepareFunc {
	return func(ctx context.Context, sh *termx.Shell, target host.Target) ([]session.Layer, error) {
		if err := sh.Send([]byte("su appuser\n")); err != nil {
			return nil, err
		}
		if err := sh.WaitFor(ctx, []byte("Password:"), 5*time.Second); err != nil {
			return nil, err
		}
		if err := sh.Send([]byte("app-secret\n")); err != nil {
			return nil, err
		}
		if err := sh.WaitFor(ctx, []byte("[appuser@node-a"), 5*time.Second); err != nil {
			return nil, err
		}
		res, err := sh.Run(ctx, "whoami", termx.RunOptions{Timeout: 5 * time.Second})
		if err != nil {
			return nil, err
		}
		return []session.Layer{{Index: 1, Kind: "su", User: strings.TrimSpace(res.Output), Host: target.Name, VerifiedAt: time.Now()}}, nil
	}
}

func newManager(t *testing.T, f *fixture, mutate ...func(*session.Options)) *session.Manager {
	t.Helper()
	opts := session.Options{
		Connect: f.conn,
		Creds:   f.creds,
		Store:   session.NewFileStore(f.dir),
		Limits:  config.Limits{MaxSessionsPerHost: 4, MaxSessionsPerClient: 4},
		Settings: config.SessionSettings{
			Keepalive:       config.Duration{Duration: 30 * time.Second},
			IdleConnection:  config.Duration{Duration: 10 * time.Minute},
			IdleShell:       config.Duration{Duration: 8 * time.Hour},
			RecordRetention: config.Duration{Duration: 7 * 24 * time.Hour},
			Tmux:            config.TmuxOff,
		},
		Timeout: 5 * time.Second,
	}
	for _, fn := range mutate {
		fn(&opts)
	}
	return session.NewManager(opts)
}

func TestOpenNamedSessionKeepsLayersAfterDetach(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: fhome(t)}})
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	s, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "deploy", Purpose: "release", Tags: map[string]string{"env": "prod"}, Prepare: suAppuser(t)})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if s.Name != "deploy" || s.ID == "" || s.Purpose != "release" || s.Tags["env"] != "prod" {
		t.Fatalf("session meta: %+v", s.Snapshot())
	}
	if len(s.Layers()) != 2 || s.Layers()[0].User != "ops" || s.Layers()[1].User != "appuser" || s.Layers()[1].Kind != "su" {
		t.Fatalf("layers: %+v", s.Layers())
	}
	if s.Status() != session.StatusReady || !s.CanWrite() {
		t.Fatalf("status=%s write=%v", s.Status(), s.CanWrite())
	}
	att, err := m.Attach(s.ID, session.AttachOptions{Viewer: "cli/tester", Info: human})
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if len(att.Viewer.Recent()) == 0 {
		t.Fatal("viewer must receive the recent screen")
	}
	att.Detach()
	time.Sleep(50 * time.Millisecond)
	if got := m.List(session.Filter{}); len(got) != 1 || got[0].Status != session.StatusReady {
		t.Fatalf("detached session must stay: %+v", m.List(session.Filter{}))
	}
	if _, ok := f.srv.User("ops"); !ok {
		t.Fatal(err)
	}
}

func fhome(t *testing.T) string { return filepath.Join(t.TempDir(), "appuser") }

func TestDuplicateNamesAndLimits(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) { o.Limits.MaxSessionsPerHost = 1 })
	defer func() { _ = m.Close() }()
	if _, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "a"}); !errors.Is(err, session.ErrDuplicateName) {
		t.Fatalf("duplicate name accepted: %v", err)
	}
	if _, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c2", ClientInfo: human}); !errors.Is(err, session.ErrLimit) {
		t.Fatalf("host limit not enforced: %v", err)
	}
}

func TestLayersVerifyAndUnknownIdentityPausesWrites(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: fhome(t)}, "ghost": {Password: "app-secret", Home: fhome(t), HideIdentity: true}})
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	s, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatalf("enter appuser: %v", err)
	}
	if len(s.Layers()) != 2 || s.Layers()[1].User != "appuser" || !s.CanWrite() {
		t.Fatalf("layers=%+v write=%v", s.Layers(), s.CanWrite())
	}
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatalf("exit: %v", err)
	}
	if len(s.Layers()) != 1 || s.Layers()[0].User != "ops" {
		t.Fatalf("after exit: %+v", s.Layers())
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "ghost", CredentialRef: "ghost-pw"}); err == nil {
		t.Fatal("identity-hiding su must not be accepted as a verified layer")
	} else if !errors.Is(err, session.ErrVerification) {
		t.Fatalf("unexpected error: %v", err)
	}
	if s.CanWrite() {
		t.Fatal("writes must be paused after an unverified layer change")
	}
	// Returning to the base layer restores a known identity.
	if err := s.ReturnTo(ctx, 0); err != nil {
		t.Fatalf("return: %v", err)
	}
	if !s.CanWrite() || len(s.Layers()) != 1 {
		t.Fatalf("after return: layers=%+v write=%v", s.Layers(), s.CanWrite())
	}
}

func TestIdleReclaimExemptsPinnedAndRunning(t *testing.T) {
	f := newFixture(t)
	var clock atomic.Int64
	clock.Store(time.Now().UnixNano())
	now := func() time.Time { return time.Unix(0, clock.Load()) }
	m := newManager(t, f, func(o *session.Options) { o.Now = now })
	defer func() { _ = m.Close() }()
	ctx := context.Background()
	idle, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human})
	if err != nil {
		t.Fatal(err)
	}
	pinned, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "pin", Pinned: true})
	if err != nil {
		t.Fatal(idle, err)
	}
	// A command in flight keeps the session alive.
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = pinned.Run(ctx, "sleep 2", termx.RunOptions{Timeout: 10 * time.Second})
	}()
	time.Sleep(300 * time.Millisecond)
	clock.Add(int64(9 * time.Hour))
	closed := m.Reclaim(now())
	if len(closed) != 1 || closed[0] != idle.ID {
		t.Fatalf("reclaim closed %v, want only the idle session %s", closed, idle.ID)
	}
	<-done
	if pinned.Status() == session.StatusClosed {
		t.Fatal("pinned session was reclaimed")
	}
	// Expiry overrides pinning.
	exp, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "exp", Pinned: true, TTL: time.Minute})
	if err != nil {
		t.Fatal(err)
	}
	clock.Add(int64(2 * time.Minute))
	if closed := m.Reclaim(now()); len(closed) != 1 || closed[0] != exp.ID {
		t.Fatalf("expiry must close even a pinned session: %v", closed)
	}
	if exp.Status() != session.StatusClosed || !strings.Contains(exp.CloseReason(), "expired") {
		t.Fatalf("status=%s reason=%q", exp.Status(), exp.CloseReason())
	}
}

func TestReconnectVerifiesLevelsSeparately(t *testing.T) {
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: fhome(t)}})
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Prepare: suAppuser(t)})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.DropConnections()
	deadline := time.Now().Add(5 * time.Second)
	for s.Status() == session.StatusReady && time.Now().Before(deadline) {
		m.Reclaim(time.Now())
		time.Sleep(20 * time.Millisecond)
	}
	if s.Status() != session.StatusReconnecting {
		t.Fatalf("status after drop = %s", s.Status())
	}
	rep, err := m.Reconnect(ctx, s.ID, nil)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if !rep.Reconnected || rep.ContextRestored || rep.Reattached {
		t.Fatalf("report: %+v", rep)
	}
	if s.Status() != session.StatusReady || !s.CanWrite() {
		t.Fatalf("status=%s write=%v", s.Status(), s.CanWrite())
	}
	// The deeper su layer cannot be re-entered without replaying login
	// steps; the live layers are only the verified ones and the lost
	// context is reported separately (Q26, Q235).
	if len(s.Layers()) != 1 || s.Layers()[0].User != "ops" || len(s.LostLayers()) != 1 || s.LostLayers()[0].User != "appuser" {
		t.Fatalf("layers=%+v lost=%+v", s.Layers(), s.LostLayers())
	}
	// An unknown change on the host (identity mismatch) blocks the
	// reconnect and nothing is replayed.
	f.srv.DropConnections()
	deadline = time.Now().Add(5 * time.Second)
	for s.Status() == session.StatusReady && time.Now().Before(deadline) {
		m.Reclaim(time.Now())
		time.Sleep(20 * time.Millisecond)
	}
	session.SetLayerHostForTest(s, 0, "someone-else")
	called := false
	_, err = m.Reconnect(ctx, s.ID, func(_ context.Context, _ *termx.Shell, _ host.Target) ([]session.Layer, error) {
		called = true
		return nil, nil
	})
	if err == nil || !errors.Is(err, session.ErrVerification) {
		t.Fatalf("identity mismatch accepted: %v", err)
	}
	if called {
		t.Fatal("login steps were replayed although the host changed")
	}
}

func TestTMUXModes(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	if _, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Tmux: config.TmuxRequired, TmuxPath: filepath.Join(t.TempDir(), "empty")}); !errors.Is(err, session.ErrTMUXRequired) {
		t.Fatalf("required without tmux: %v", err)
	}
	tmuxDir := ""
	if exe, err := lookPath("tmux"); err == nil {
		tmuxDir = filepath.Dir(exe)
	}
	s, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Tmux: config.TmuxAuto, TmuxPath: tmuxDir})
	if err != nil {
		t.Fatalf("auto mode: %v", err)
	}
	switch {
	case s.TmuxSession() == "" && tmuxDir != "":
		t.Fatalf("tmux is installed but auto mode did not use it: %+v", s.Snapshot())
	case s.TmuxSession() != "":
		res, err := s.Run(context.Background(), "echo inside-tmux", termx.RunOptions{Timeout: 5 * time.Second})
		if err != nil || !strings.Contains(res.Output, "inside-tmux") {
			t.Fatalf("run inside tmux: %v %q", err, res.Output)
		}
	}
	off, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "off", Tmux: config.TmuxOff})
	if err != nil {
		t.Fatal(err)
	}
	if off.TmuxSession() != "" {
		t.Fatal("off mode must never start tmux")
	}
}

var lookPath = exec.LookPath

func TestRecordsPersistAndRecoverAsInterrupted(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	s, err := m.Open(context.Background(), session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human, Name: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(f.dir, "sessions", "*.json"))
	if len(files) != 1 {
		t.Fatalf("record not written: %v", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "app-secret") || strings.Contains(string(data), "ops-pass") {
		t.Fatal("record must not contain secrets")
	}
	// Simulate a daemon restart: a new manager on the same directory.
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	m2 := newManager(t, f)
	defer func() { _ = m2.Close() }()
	recs := m2.Recover()
	if len(recs) != 1 || recs[0].Status != session.StatusInterrupted || recs[0].Name != "keep" {
		t.Fatalf("recover: %+v", recs)
	}
	if recovered, err := m2.Get(recs[0].ID); err != nil || recovered.Client().Human {
		t.Fatal("recovery must not restore human authority")
	}
	if err := m2.Forget(recs[0].ID); err != nil {
		t.Fatal(err)
	}
	if files, _ := filepath.Glob(filepath.Join(f.dir, "sessions", "*.json")); len(files) != 0 {
		t.Fatalf("record not removed: %v", files)
	}
	_ = s
}

func TestKeepaliveLossMarksSessionReconnecting(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f, func(o *session.Options) {
		o.Connect.SetKeepalive(50*time.Millisecond, 2)
	})
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "c1", ClientInfo: human})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.DropConnections()
	deadline := time.Now().Add(10 * time.Second)
	for s.Status() != session.StatusReconnecting {
		if time.Now().After(deadline) {
			t.Fatalf("session not marked reconnecting after connection loss: %s", s.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := s.Run(ctx, "echo x", termx.RunOptions{Timeout: time.Second}); !errors.Is(err, session.ErrNotReady) {
		t.Fatalf("run on lost session: %v", err)
	}
	rep, err := m.Reconnect(ctx, s.ID, nil)
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	if !rep.Reconnected || !rep.ContextRestored || s.Status() != session.StatusReady {
		t.Fatalf("reconnect report: %+v status=%s", rep, s.Status())
	}
	res, err := s.Run(ctx, "echo back", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || res.Output != "back\n" {
		t.Fatalf("run after reconnect: %+v %v", res, err)
	}
}

func TestRevokeClientAndAllLeases(t *testing.T) {
	f := newFixture(t)
	m := newManager(t, f)
	defer func() { _ = m.Close() }()
	s := openOwned(t, m, agentA, "revocable")
	defer func() { _ = s.Close() }()
	own := attach(t, m, s, agentA, true)
	defer own.Detach()

	if n := m.RevokeClient("agent-a", "client revoked"); n != 1 {
		t.Fatalf("RevokeClient revoked %d leases, want 1", n)
	}
	if l, ok := s.Lease(); !ok || !l.Released || l.Reason != "client revoked" {
		t.Fatalf("session lease after revoke = %+v ok=%v, want released with reason", l, ok)
	}
	if err := own.Write([]byte("id\n")); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("write after revoke err = %v, want permission denied", err)
	}
	humanAtt := attach(t, m, s, humanOp, true)
	defer humanAtt.Detach()
	if err := humanAtt.Write([]byte("\n")); err != nil {
		t.Fatalf("human write after revoking agent: %v", err)
	}
	if n := m.RevokeAllLeases("emergency stop"); n != 1 {
		t.Fatalf("RevokeAllLeases revoked %d leases, want 1", n)
	}
	if err := humanAtt.Write([]byte("id\n")); err == nil || errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("human write after RevokeAllLeases err = %v, want permission denied", err)
	}
}
