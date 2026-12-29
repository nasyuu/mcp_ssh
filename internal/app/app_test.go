package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

type fixture struct {
	env     *sshtest.Env
	srv     *sshtest.Server
	dataDir string
	cfg     *config.Manager
	human   policy.ClientInfo
	agent   policy.ClientInfo
}

const masterPass = "master-passphrase"

func newFixture(t *testing.T, extra string) *fixture {
	t.Helper()
	return newFixtureWith(t, extra, "operations")
}

// newFixtureWith is newFixture with an explicit permission mode.
func newFixtureWith(t *testing.T, extra, mode string) *fixture {
	t.Helper()
	return newFixtureWithSFTP(t, extra, mode, false)
}

// newFixtureWithSFTP builds the shared SSH fixture, optionally without the
// SFTP subsystem to exercise capability-based channel selection (Q85).
func newFixtureWithSFTP(t *testing.T, extra, mode string, disableSFTP bool) *fixture {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname:    "node",
		Users:       []sshtest.User{{Name: "ops", Password: "ops-pass"}},
		DisableSFTP: disableSFTP,
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: "app-secret", Home: filepath.Join(env.Root(), "home", "appuser"), Prompt: "[appuser@node]$ "},
		},
	})
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: `+mode+`
credential_store:
  backend: file
hosts:
  - name: node
    address: 127.0.0.1
    port: `+strconv.Itoa(srv.Port())+`
    user: ops
    credentials:
      password: node-pw
login_profiles:
  - name: app
    steps:
      - action: su
        user: appuser
        credential: app-pw
`+extra)
	if err := os.WriteFile(filepath.Join(dataDir, "known_hosts"), []byte(strings.Join(env.KnownHostsLines(), "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return &fixture{env: env, srv: srv, dataDir: dataDir, cfg: cfg,
		human: policy.ClientInfo{Kind: "cli", Name: "tester", Human: true},
		agent: policy.ClientInfo{Kind: "mcp", Name: "agent-a"}}
}

func seedVault(t *testing.T, dataDir string) {
	t.Helper()
	ctx := context.Background()
	st, err := vault.Open(ctx, dataDir, vault.BackendFile)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Unlock(ctx, []byte(masterPass)); err != nil {
		t.Fatal(err)
	}
	for _, ref := range []struct {
		name, target, user, stage, secret string
	}{
		{"node-pw", "node", "ops", "ssh", "ops-pass"},
		{"app-pw", "node", "appuser", "su", "app-secret"},
	} {
		if err := st.Put(ctx, vault.Ref{Name: ref.name, Kind: vault.KindPassword, Target: ref.target, User: ref.user, Stage: ref.stage}, []byte(ref.secret)); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, dir, name, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func openApp(t *testing.T, f *fixture) *app.App {
	t.Helper()
	a, err := app.Open(context.Background(), app.Options{DataDir: f.dataDir, Config: f.cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestOpenIsLockedUntilUnlocked(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if !a.Locked() {
		t.Fatal("credential store must start locked")
	}
	_, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human})
	if errcode.Code(err) != errcode.CodeCredentialLocked {
		t.Fatalf("locked store: %v", err)
	}
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if a.Locked() {
		t.Fatal("store still locked after unlock")
	}
	s, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human, Name: "ops"})
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	defer func() { _ = s.Close() }()
	if s.Snapshot().Host != "node" {
		t.Fatalf("host = %q", s.Snapshot().Host)
	}
}

func TestNewSessionAppliesLoginProfile(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	// Without an interactive channel the privilege change of the profile is
	// queued for a human (Q128): an agent must present an approval.
	if _, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.agent, LoginProfile: "app"}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent profile without approval: %v", err)
	}
	var asked []string
	a.SetConfirmHuman(func(_ context.Context, c policy.ClientInfo, subj app.Subject) (bool, error) {
		asked = append(asked, subj.Action)
		return c.Human, nil
	})
	s, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "app", Purpose: "deploy check"})
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	defer func() { _ = s.Close() }()
	layers := s.Layers()
	if len(layers) != 2 || layers[1].User != "appuser" {
		t.Fatalf("layers = %+v", layers)
	}
	res, err := s.Run(context.Background(), "whoami", termx.RunOptions{Timeout: 5 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "appuser" {
		t.Fatalf("whoami: %q %v", res.Output, err)
	}
	if len(asked) != 1 || asked[0] != policy.ActionPrivilegeSu {
		t.Fatalf("human confirmations = %v, want one privilege.su", asked)
	}
	if _, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human, LoginProfile: "ghost"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown profile: %v", err)
	}
}

func TestPolicyAskQueuesApprovalAndConsumesOnce(t *testing.T) {
	f := newFixture(t, `
policies:
  - name: ask-open
    effect: ask
    match:
      actions: [session.open]
      kinds: [cli]
`)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	_, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human})
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) || need.ApprovalID == "" {
		t.Fatalf("expected approval, got %v", err)
	}
	if errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("code = %v", errcode.Code(err))
	}
	// Self-approval is refused (Q129).
	if _, err := a.Approvals().Decide(context.Background(), need.ApprovalID, approval.Approver{ID: "tester", Human: true}, true, "ok"); !errors.Is(err, approval.ErrSelfApproval) {
		t.Fatalf("self approval: %v", err)
	}
	if _, err := a.Approvals().Decide(context.Background(), need.ApprovalID, approval.Approver{ID: "agent-a", Human: false}, true, "ok"); !errors.Is(err, approval.ErrNotHuman) {
		t.Fatalf("agent approval: %v", err)
	}
	if _, err := a.Approvals().Decide(context.Background(), need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "ok"); err != nil {
		t.Fatalf("decide: %v", err)
	}
	s, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human, ApprovalID: need.ApprovalID})
	if err != nil {
		t.Fatalf("approved session: %v", err)
	}
	defer func() { _ = s.Close() }()
	// A once-scoped approval is consumed by the first use.
	_, err = a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human, ApprovalID: need.ApprovalID})
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("reused approval: %v", err)
	}
	// The agent kind is not covered by the rule and needs no approval.
	sa, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.agent})
	if err != nil {
		t.Fatalf("agent session: %v", err)
	}
	defer func() { _ = sa.Close() }()
	if err := a.Lock(cred.ReasonManual); err != nil {
		t.Fatal(err)
	}
	if !a.Locked() {
		t.Fatal("lock did not seal the store")
	}
}

func TestReloadRebindsHostsAndKeepalive(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if _, ok := a.Hosts().Get("node2"); ok {
		t.Fatal("node2 must not exist yet")
	}
	writeFile(t, f.dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts:
  - name: node
    address: 127.0.0.1
    port: `+strconv.Itoa(f.srv.Port())+`
    user: ops
    credentials:
      password: node-pw
  - name: node2
    address: 127.0.0.1
    port: `+strconv.Itoa(f.srv.Port())+`
    user: ops
    credentials:
      password: node-pw
sessions:
  keepalive: 5s
`)
	if err := a.Reload(context.Background()); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := a.Hosts().Get("node2"); !ok {
		t.Fatal("node2 missing after reload")
	}
	if a.Policy() == nil {
		t.Fatal("policy engine missing after reload")
	}
}

func TestAuditRecordsDecisions(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatal(err)
	}
	s, err := a.NewSession(context.Background(), app.SessionRequest{Spec: "node", Client: f.human})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	var sb strings.Builder
	if err := a.Audit().Export(context.Background(), &sb, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sb.String(), "session.open") || !strings.Contains(sb.String(), "allow") {
		t.Fatalf("audit export missing decision: %s", sb.String())
	}
	// A denied action is audited too (operations mode denies host.delete).
	if _, err := a.Authorize(context.Background(), policy.Request{Action: policy.ActionHostDelete, Client: f.agent, Host: policy.HostInfo{Name: "node"}, Shell: policy.L1}, app.Subject{Action: policy.ActionHostDelete, Target: "node"}, app.AuthorizeOptions{}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("deny: %v", err)
	}
	sb.Reset()
	if err := a.Audit().Export(context.Background(), &sb, audit.FormatMarkdown, audit.Filter{}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sb.String(), "host.delete") || !strings.Contains(sb.String(), "deny") {
		t.Fatalf("audit export missing denial: %s", sb.String())
	}
}

var _ = session.StatusReady
var _ = audit.ClassSecurity
