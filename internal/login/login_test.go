//go:build unix

package login_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/host"
	"mssh/internal/login"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

const (
	opsPassword = "ops-secret"
	appPassword = "app-secret"
	appMFA      = "424242"
)

// fakeSecrets resolves credentials by reference name and records every request
// so tests can assert the stage and kind each credential was bound to.
type fakeSecrets struct {
	mu     sync.Mutex
	values map[string]string // "<kind>:<name>" -> secret
	errs   map[string]error  // "<kind>:<name>" -> error returned instead
	calls  []fakeSecretsCall
}

type fakeSecretsCall struct {
	name, kind, stage, user string
}

func newFakeSecrets() *fakeSecrets {
	return &fakeSecrets{values: map[string]string{}, errs: map[string]error{}}
}

func (f *fakeSecrets) set(kind vault.Kind, name, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.values[string(kind)+":"+name] = secret
}

func (f *fakeSecrets) fail(kind vault.Kind, name string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs[string(kind)+":"+name] = err
}

func (f *fakeSecrets) Resolve(_ context.Context, t host.Target, req cred.Request) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	name := ""
	switch req.Kind {
	case vault.KindPassword:
		name = t.CredentialRefs.Password
	case vault.KindToken:
		name = t.CredentialRefs.MFA
	default:
		return nil, errors.New("fake vault: unexpected kind " + string(req.Kind))
	}
	f.calls = append(f.calls, fakeSecretsCall{name: name, kind: string(req.Kind), stage: req.Stage, user: t.Params.User})
	key := string(req.Kind) + ":" + name
	if err, ok := f.errs[key]; ok {
		return nil, err
	}
	secret, ok := f.values[key]
	if !ok {
		return nil, errors.New("fake vault: no credential " + name)
	}
	return []byte(secret), nil
}

func (f *fakeSecrets) snapshot() []fakeSecretsCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeSecretsCall(nil), f.calls...)
}

// fakeApprover records privilege requests and answers with a fixed decision.
type fakeApprover struct {
	mu      sync.Mutex
	calls   []login.PrivilegeRequest
	expires time.Time
	err     error
}

func (a *fakeApprover) approve(_ context.Context, req login.PrivilegeRequest) (time.Time, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, req)
	return a.expires, a.err
}

func (a *fakeApprover) requests() []login.PrivilegeRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]login.PrivilegeRequest(nil), a.calls...)
}

func home(env *sshtest.Env, user string) string {
	return filepath.Join(env.Root(), "home", user)
}

// sameDir reports whether two paths name the same directory after the OS
// resolved its symlinks (macOS reports /private/var for a /var path).
func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

func target(srv *sshtest.Server, user, hostname string) host.Target {
	addr := srv.Addr()
	return host.Target{
		Name:    hostname,
		Address: addr,
		Host:    &config.Host{Name: hostname, Address: addr, Port: srv.Port(), User: user},
		Params:  host.Params{Port: srv.Port(), User: user},
	}
}

func openShell(t *testing.T, env *sshtest.Env, srv *sshtest.Server, user, password string) *termx.Shell {
	t.Helper()
	ctx := context.Background()
	conn, err := sshx.Dial(ctx, sshx.Options{
		Target: sshx.Target{
			Host: "127.0.0.1",
			Port: srv.Port(),
			User: user,
			Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}},
		},
		Secrets:        sshx.MapSecrets{"pw": password},
		KnownHostsFile: env.KnownHostsFile(),
	})
	if err != nil {
		t.Fatalf("dial fixture: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sh, err := termx.Open(ctx, termx.Options{Conn: conn})
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	t.Cleanup(func() { _ = sh.Close() })
	return sh
}

// writeShim drops an executable into the user's private bin directory, which
// the fixture puts on PATH after its own shims: it can add a command the
// fixture lacks (sudo) but not replace one it provides.
func writeShim(t *testing.T, env *sshtest.Env, user, name, body string) {
	t.Helper()
	dir := filepath.Join(home(env, user), "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("create %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

func startFixture(t *testing.T) (*sshtest.Env, *sshtest.Server) {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node-a",
		Users:    []sshtest.User{{Name: "ops", Password: opsPassword}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: appPassword, MFA: appMFA, Prompt: "[appuser@node-a]$ "},
		},
	})
	return env, srv
}

func assertNoSecrets(t *testing.T, sh *termx.Shell, secrets ...string) {
	t.Helper()
	recent := string(sh.Recent())
	for _, s := range secrets {
		if strings.Contains(recent, s) {
			t.Errorf("secret %q appeared in the shell output window", s)
		}
	}
}

func TestRunSwitchesUserWithPasswordAndMFA(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	sh := openShell(t, env, srv, "ops", opsPassword)

	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-pw", appPassword)
	secrets.set(vault.KindToken, "appuser-pw", appMFA)
	approver := &fakeApprover{expires: time.Now().Add(5 * time.Minute)}

	st, err := login.Run(ctx, sh, login.Options{
		Target: target(srv, "ops", "node-a"),
		Profile: &config.LoginProfile{
			Name:  "app",
			Steps: []config.LoginStep{{Action: "su", User: "appuser", Credential: "appuser-pw"}},
		},
		Secrets:          secrets,
		ApprovePrivilege: approver.approve,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(st.Layers) != 2 || len(st.Steps) != 1 {
		t.Fatalf("Run returned %d layers, %d steps; want 2 layers, 1 step", len(st.Layers), len(st.Steps))
	}
	if got := st.Layers[0]; got.Index != 0 || got.Kind != "local" || got.User != "ops" || got.Host != "node-a" ||
		!got.IdentityKnown || !sameDir(got.Cwd, home(env, "ops")) || got.VerifiedAt.IsZero() {
		t.Errorf("initial layer = %+v; want ops@node-a in %s", got, home(env, "ops"))
	}
	got := st.Layers[1]
	if got.Index != 1 || got.Kind != "su" || got.User != "appuser" || got.Host != "node-a" ||
		!got.IdentityKnown || !sameDir(got.Cwd, home(env, "appuser")) || !got.PrivilegeExpires.Equal(approver.expires) {
		t.Errorf("su layer = %+v; want appuser@node-a in %s with the approval expiry", got, home(env, "appuser"))
	}
	if st.Steps[0].Status != "done" || st.Steps[0].Action != "su" || st.Steps[0].Index != 0 {
		t.Errorf("step result = %+v; want done su step", st.Steps[0])
	}
	if st.FinishedAt.IsZero() {
		t.Error("FinishedAt was not recorded")
	}

	reqs := approver.requests()
	if len(reqs) != 1 || reqs[0].Kind != "su" || reqs[0].User != "appuser" || reqs[0].Step.Action != "su" {
		t.Errorf("privilege requests = %+v; want one su request for appuser", reqs)
	}
	wantCalls := []fakeSecretsCall{
		{name: "appuser-pw", kind: string(vault.KindPassword), stage: "su", user: "appuser"},
		{name: "appuser-pw", kind: string(vault.KindToken), stage: "mfa", user: "appuser"},
	}
	if calls := secrets.snapshot(); len(calls) != 2 {
		t.Errorf("credential requests = %+v; want %+v", calls, wantCalls)
	} else {
		for i := range wantCalls {
			if calls[i] != wantCalls[i] {
				t.Errorf("credential request %d = %+v; want %+v", i, calls[i], wantCalls[i])
			}
		}
	}
	assertNoSecrets(t, sh, opsPassword, appPassword, appMFA)

	// The layer is real: the shell answers as appuser and Verify sees it.
	out, err := sh.Run(ctx, "whoami", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || strings.TrimSpace(out.Output) != "appuser" {
		t.Fatalf("whoami after login = %q, %v; want appuser", out.Output, err)
	}
	layer, err := login.Verify(ctx, sh, "appuser", "node-a")
	if err != nil || layer.User != "appuser" || layer.Host != "node-a" || !layer.IdentityKnown || !sameDir(layer.Cwd, home(env, "appuser")) {
		t.Fatalf("Verify in appuser layer = %+v, %v", layer, err)
	}
	if err := sh.Send([]byte("exit\n")); err != nil {
		t.Fatalf("exit appuser shell: %v", err)
	}
	if err := sh.WaitFor(ctx, []byte("[ops@node-a]$"), 10*time.Second); err != nil {
		t.Fatalf("wait for the ops prompt after exit: %v", err)
	}
	layer, err = login.Verify(ctx, sh, "ops", "node-a")
	if err != nil || layer.User != "ops" || !sameDir(layer.Cwd, home(env, "ops")) {
		t.Fatalf("Verify after exit = %+v, %v; want ops@node-a", layer, err)
	}
	assertNoSecrets(t, sh, opsPassword, appPassword, appMFA)
}

func TestRunSSHSecondHop(t *testing.T) {
	env, srvA := startFixture(t)
	// The second fixture reports its address as its hostname, so the host the
	// step dials is also the host the layer is verified against.
	srvB := env.Start(t, sshtest.Options{
		Hostname: "127.0.0.1",
		Users:    []sshtest.User{{Name: "ops", Password: opsPassword}},
	})
	ctx := context.Background()
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "hop-pw", opsPassword)

	t.Run("password hop is verified as a new layer", func(t *testing.T) {
		sh := openShell(t, env, srvA, "ops", opsPassword)
		st, err := login.Run(ctx, sh, login.Options{
			Target: target(srvA, "ops", "node-a"),
			Profile: &config.LoginProfile{Name: "hop", Steps: []config.LoginStep{
				{Action: "ssh", Host: "127.0.0.1", Port: srvB.Port(), User: "ops", Credential: "hop-pw"},
			}},
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(st.Layers) != 2 {
			t.Fatalf("Run returned %d layers; want local and ssh layers", len(st.Layers))
		}
		got := st.Layers[1]
		if got.Index != 1 || got.Kind != "ssh" || got.User != "ops" || got.Host != "127.0.0.1" ||
			!got.IdentityKnown || !sameDir(got.Cwd, home(env, "ops")) || !got.PrivilegeExpires.IsZero() {
			t.Errorf("ssh layer = %+v; want ops@127.0.0.1 with no privilege expiry", got)
		}
		if st.Steps[0].Status != "done" {
			t.Errorf("step result = %+v; want done", st.Steps[0])
		}
		wantCmd := "ssh -o StrictHostKeyChecking=yes -p " + strconv.Itoa(srvB.Port()) + " ops@127.0.0.1"
		if recent := string(sh.Recent()); !strings.Contains(recent, wantCmd) {
			t.Errorf("shell output lacks the ssh command %q", wantCmd)
		}
		calls := secrets.snapshot()
		if len(calls) != 1 || calls[0].kind != string(vault.KindPassword) || calls[0].stage != "ssh" || calls[0].name != "hop-pw" || calls[0].user != "ops" {
			t.Errorf("credential requests = %+v; want one password request bound to stage ssh", calls)
		}
		assertNoSecrets(t, sh, opsPassword)
		layer, err := login.Verify(ctx, sh, "ops", "127.0.0.1")
		if err != nil || layer.Host != "127.0.0.1" {
			t.Fatalf("Verify on the second hop = %+v, %v; want host 127.0.0.1", layer, err)
		}
	})

	t.Run("wrong password stops without a second attempt", func(t *testing.T) {
		sh := openShell(t, env, srvA, "ops", opsPassword)
		wrong := newFakeSecrets()
		wrong.set(vault.KindPassword, "hop-pw", "not-the-password")
		st, err := login.Run(ctx, sh, login.Options{
			Target: target(srvA, "ops", "node-a"),
			Profile: &config.LoginProfile{Name: "hop", Steps: []config.LoginStep{
				{Action: "ssh", Host: "127.0.0.1", Port: srvB.Port(), User: "ops", Credential: "hop-pw"},
			}},
			Secrets: wrong,
		})
		if !errors.Is(err, login.ErrStepFailed) {
			t.Fatalf("Run error = %v; want ErrStepFailed", err)
		}
		if st != nil {
			t.Errorf("Run returned a state %+v together with an error", st)
		}
		if recent := string(sh.Recent()); !strings.Contains(recent, "Permission denied") {
			t.Errorf("fixture did not report the rejected password: %q", recent)
		}
		if calls := wrong.snapshot(); len(calls) != 1 {
			t.Errorf("credential was requested %d times; the password must not be retried", len(calls))
		}
		assertNoSecrets(t, sh, "not-the-password")
	})
}

func TestRunExpectBranchFailure(t *testing.T) {
	env, _ := startFixture(t)
	// appuser without a verification code: the prompt follows the password at once.
	srv := env.Start(t, sshtest.Options{
		Hostname: "node-a",
		Users:    []sshtest.User{{Name: "ops", Password: opsPassword}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: appPassword, Prompt: "[appuser@node-a]$ "},
		},
	})
	ctx := context.Background()
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-wrong", "not-the-password")
	secrets.set(vault.KindPassword, "appuser-pw", appPassword)
	steps := func(ref string) []config.LoginStep {
		return []config.LoginStep{
			// "^" matches the empty window at once: type the command immediately.
			{Action: "expect", Expect: "^", Send: "su appuser\n", SkipVerify: true},
			{Action: "expect", Expect: "Password:", Send: "${credential:" + ref + "}\n", SkipVerify: true},
			{Action: "expect", Branches: []config.ExpectBranch{
				{Match: `su: Sorry`, Fail: "su rejected the password for appuser"},
				{Match: `\[appuser@`, Send: "echo inside-appuser\n"},
			}},
		}
	}

	t.Run("wrong password takes the failure branch", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		st, err := login.Run(ctx, sh, login.Options{
			Target:  target(srv, "ops", "node-a"),
			Profile: &config.LoginProfile{Name: "app-branch", Steps: steps("appuser-wrong")},
			Secrets: secrets,
		})
		if !errors.Is(err, login.ErrStepFailed) || !strings.Contains(err.Error(), "su rejected the password for appuser") {
			t.Fatalf("Run error = %v; want ErrStepFailed carrying the branch message", err)
		}
		if st != nil {
			t.Errorf("Run returned a state with an error: %+v", st)
		}
		recent := string(sh.Recent())
		if strings.Contains(recent, "inside-appuser") {
			t.Error("the success branch ran although the password was rejected")
		}
		assertNoSecrets(t, sh, "not-the-password", appPassword)
		calls := secrets.snapshot()
		if len(calls) != 1 || calls[0].stage != "expect" || calls[0].name != "appuser-wrong" || calls[0].kind != string(vault.KindPassword) {
			t.Errorf("credential requests = %+v; want one request for appuser-wrong bound to stage expect", calls)
		}
	})

	t.Run("right password takes the send branch", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		profile := &config.LoginProfile{Name: "app-branch", Steps: steps("appuser-pw")}
		// An expect step does not change the identity Run expects; a profile that
		// switches users through expect steps verifies the new identity itself.
		profile.Steps[2].SkipVerify = true
		st, err := login.Run(ctx, sh, login.Options{
			Target:  target(srv, "ops", "node-a"),
			Profile: profile,
			Secrets: secrets,
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if len(st.Layers) != 1 {
			t.Errorf("layers = %+v; want only the initial layer, expect steps do not declare an identity", st.Layers)
		}
		// Once for the echoed command and once for its output.
		if recent := string(sh.Recent()); strings.Count(recent, "inside-appuser") < 2 {
			t.Errorf("the send branch did not run: %q", recent)
		}
		for _, s := range st.Steps {
			if s.Status != "done" {
				t.Errorf("step %+v has status %q; want done", s, s.Status)
			}
		}
		layer, err := login.Verify(ctx, sh, "appuser", "node-a")
		if err != nil || !layer.IdentityKnown || layer.User != "appuser" {
			t.Errorf("Verify after the branch flow = %+v, %v; want the appuser identity", layer, err)
		}
		assertNoSecrets(t, sh, appPassword, appMFA)
	})
}

func TestRunManualSteps(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	var mu sync.Mutex
	var reqs []login.ManualRequest
	handler := func(_ context.Context, req login.ManualRequest) error {
		mu.Lock()
		defer mu.Unlock()
		reqs = append(reqs, req)
		return nil
	}
	short := config.Duration{Duration: 300 * time.Millisecond}
	profile := &config.LoginProfile{Name: "manual", Steps: []config.LoginStep{
		{Action: "wait", Expect: "never-appears", Timeout: short, OnTimeout: "manual"},
		{Action: "manual"},
		{Action: "wait", Expect: "also-never", Timeout: short, OnTimeout: "continue"},
	}}

	t.Run("handler is invoked for timeouts and manual steps", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		st, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile, Manual: handler})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		mu.Lock()
		got := append([]login.ManualRequest(nil), reqs...)
		mu.Unlock()
		if len(got) != 2 {
			t.Fatalf("manual handler called %d times; want 2", len(got))
		}
		if got[0].Step != 0 || !strings.Contains(got[0].Reason, "never-appears") {
			t.Errorf("first manual request = %+v; want step 0 timed out waiting for never-appears", got[0])
		}
		if got[1].Step != 1 {
			t.Errorf("second manual request = %+v; want step 1", got[1])
		}
		if len(got[1].Recent) == 0 {
			t.Error("manual request carried no recent output")
		}
		want := []string{"manual", "manual", "skipped"}
		for i, s := range st.Steps {
			if s.Status != want[i] || s.Index != i {
				t.Errorf("step %d = %+v; want status %q", i, s, want[i])
			}
		}
		if len(st.Layers) != 1 {
			t.Errorf("manual steps changed the layer list: %+v", st.Layers)
		}
	})

	t.Run("missing handler fails with ErrManualRequired", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		_, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile})
		if !errors.Is(err, login.ErrManualRequired) {
			t.Fatalf("Run error = %v; want ErrManualRequired", err)
		}
		manualOnly := &config.LoginProfile{Steps: []config.LoginStep{{Action: "manual"}}}
		_, err = login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: manualOnly})
		if !errors.Is(err, login.ErrManualRequired) {
			t.Fatalf("Run(manual step, no handler) error = %v; want ErrManualRequired", err)
		}
	})

	t.Run("handler error stops the flow", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		refused := errors.New("operator refused")
		st, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile, Manual: func(context.Context, login.ManualRequest) error { return refused }})
		if !errors.Is(err, refused) {
			t.Fatalf("Run error = %v; want the handler error", err)
		}
		if st != nil {
			t.Errorf("Run returned a state with an error: %+v", st)
		}
	})
}

func TestRunPrivilegeApproval(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	profile := &config.LoginProfile{Name: "app", Steps: []config.LoginStep{{Action: "su", User: "appuser", Credential: "appuser-pw"}}}

	t.Run("no approver denies and nothing is sent", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		secrets := newFakeSecrets()
		secrets.set(vault.KindPassword, "appuser-pw", appPassword)
		st, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile, Secrets: secrets})
		if !errors.Is(err, login.ErrPrivilegeDenied) {
			t.Fatalf("Run error = %v; want ErrPrivilegeDenied", err)
		}
		if st != nil {
			t.Errorf("Run returned a state with an error: %+v", st)
		}
		if recent := string(sh.Recent()); strings.Contains(recent, "su - appuser") || strings.Contains(recent, "Password:") {
			t.Errorf("a su command was sent although the privilege change was denied: %q", recent)
		}
		if len(secrets.snapshot()) != 0 {
			t.Errorf("credentials were resolved although nothing was sent: %+v", secrets.snapshot())
		}
	})

	t.Run("approver refusal is honoured", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		approver := &fakeApprover{err: errors.New("outside the maintenance window")}
		_, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile, ApprovePrivilege: approver.approve})
		if !errors.Is(err, login.ErrPrivilegeDenied) || !strings.Contains(err.Error(), "outside the maintenance window") {
			t.Fatalf("Run error = %v; want ErrPrivilegeDenied carrying the refusal", err)
		}
		if recent := string(sh.Recent()); strings.Contains(recent, "su - appuser") {
			t.Errorf("a su command was sent after the approver refused: %q", recent)
		}
	})

	t.Run("expired approval is denied", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		approver := &fakeApprover{expires: time.Now().Add(-time.Minute)}
		_, err := login.Run(ctx, sh, login.Options{Target: target(srv, "ops", "node-a"), Profile: profile, ApprovePrivilege: approver.approve})
		if !errors.Is(err, login.ErrPrivilegeDenied) {
			t.Fatalf("Run error = %v; want ErrPrivilegeDenied for an expired approval", err)
		}
		if recent := string(sh.Recent()); strings.Contains(recent, "su - appuser") {
			t.Errorf("a su command was sent with an expired approval: %q", recent)
		}
	})

	t.Run("sudo to root is approved as kind root", func(t *testing.T) {
		// The fixture has no sudo; a private shim behaves like it for one prompt.
		// Echo goes off before the prompt, as the real program does, so that a
		// password sent as soon as the prompt appears is never echoed.
		writeShim(t, env, "ops", "sudo", "#!/bin/sh\n"+
			"stty -echo; printf '[sudo] password for ops: '; IFS= read -r got; stty echo; printf '\\n'\n"+
			"[ \"$got\" = \"sudo-secret\" ] || { echo 'sudo: 1 incorrect password attempt' >&2; exit 1; }\n"+
			"export MSSHTEST_USER=root PS1='[root@node-a]# '\n"+
			"exec /bin/sh\n")
		sh := openShell(t, env, srv, "ops", opsPassword)
		secrets := newFakeSecrets()
		secrets.set(vault.KindPassword, "sudo-pw", "sudo-secret")
		approver := &fakeApprover{expires: time.Now().Add(time.Minute)}
		st, err := login.Run(ctx, sh, login.Options{
			Target:  target(srv, "ops", "node-a"),
			Profile: &config.LoginProfile{Name: "root", Steps: []config.LoginStep{{Action: "sudo", Credential: "sudo-pw"}}},
			Secrets: secrets, ApprovePrivilege: approver.approve,
		})
		if err != nil {
			t.Fatalf("Run: %v\nrecent output:\n%s", err, sh.Recent())
		}
		if len(st.Layers) != 2 || st.Layers[1].Kind != "sudo" || st.Layers[1].User != "root" || !st.Layers[1].IdentityKnown {
			t.Fatalf("layers = %+v; want a verified root layer of kind sudo", st.Layers)
		}
		if recent := string(sh.Recent()); !strings.Contains(recent, "sudo -i") {
			t.Errorf("sudo -i was not sent: %q", recent)
		}
		reqs := approver.requests()
		if len(reqs) != 1 || reqs[0].Kind != "root" || reqs[0].User != "root" {
			t.Errorf("privilege requests = %+v; want one root request", reqs)
		}
		calls := secrets.snapshot()
		if len(calls) != 1 || calls[0].stage != "sudo" || calls[0].kind != string(vault.KindPassword) {
			t.Errorf("credential requests = %+v; want one password request bound to stage sudo", calls)
		}
		assertNoSecrets(t, sh, "sudo-secret", opsPassword)
	})
}

func TestRunCancelInterruptsShell(t *testing.T) {
	env, srv := startFixture(t)
	sh := openShell(t, env, srv, "ops", opsPassword)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-pw", appPassword)
	begin := time.Now()
	st, err := login.Run(ctx, sh, login.Options{
		Target: target(srv, "ops", "node-a"),
		Profile: &config.LoginProfile{Name: "slow", Steps: []config.LoginStep{
			{Action: "wait", Expect: "never-appears"},
			{Action: "su", User: "appuser", Credential: "appuser-pw"},
		}},
		Secrets:          secrets,
		ApprovePrivilege: (&fakeApprover{expires: time.Now().Add(time.Minute)}).approve,
	})
	if !errors.Is(err, login.ErrCancelled) || !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v; want ErrCancelled wrapping context.Canceled", err)
	}
	if st != nil {
		t.Errorf("Run returned a state after cancellation: %+v", st)
	}
	if took := time.Since(begin); took > 5*time.Second {
		t.Errorf("cancellation took %s; want it to interrupt the wait promptly", took)
	}
	recent := string(sh.Recent())
	if strings.Contains(recent, "su - appuser") {
		t.Error("a further step ran after cancellation")
	}
	assertNoSecrets(t, sh, opsPassword, appPassword, appMFA)
	// The interrupt left the shell usable at its prompt.
	res, err := sh.Run(context.Background(), "echo still-alive", termx.RunOptions{Timeout: 10 * time.Second})
	if err != nil || strings.TrimSpace(res.Output) != "still-alive" {
		t.Fatalf("shell unusable after cancellation: %q, %v", res.Output, err)
	}
}

func TestRunInitAndFailOn(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	basic := login.Options{Target: target(srv, "ops", "node-a")}

	t.Run("init command matching fail_on aborts", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		opts := basic
		opts.Init = []string{"echo DEPLOY-LOCKED", "echo should-not-run"}
		opts.FailOn = []*regexp.Regexp{regexp.MustCompile(`DEPLOY-LOCKED`)}
		st, err := login.Run(ctx, sh, opts)
		if !errors.Is(err, login.ErrFailCondition) || !strings.Contains(err.Error(), "DEPLOY-LOCKED") {
			t.Fatalf("Run error = %v; want ErrFailCondition naming the pattern", err)
		}
		if st != nil {
			t.Errorf("Run returned a state with an error: %+v", st)
		}
		if recent := string(sh.Recent()); strings.Contains(recent, "should-not-run") {
			t.Error("a later init command ran after the fail condition")
		}
	})

	t.Run("profile init and fail_on are honoured", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		opts := basic
		opts.Profile = &config.LoginProfile{Name: "p", Init: []string{"echo PROFILE-LOCKED"}, FailOn: []string{`PROFILE-LOCKED`}}
		if _, err := login.Run(ctx, sh, opts); !errors.Is(err, login.ErrFailCondition) {
			t.Fatalf("Run error = %v; want ErrFailCondition from the profile", err)
		}
	})

	t.Run("failing init command names its index", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		opts := basic
		opts.Init = []string{"echo first", "exit 3"}
		_, err := login.Run(ctx, sh, opts)
		if !errors.Is(err, login.ErrStepFailed) || !strings.Contains(err.Error(), "init command 1") {
			t.Fatalf("Run error = %v; want ErrStepFailed naming init command 1", err)
		}
	})

	t.Run("fail_on is checked after every step", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		opts := basic
		opts.Profile = &config.LoginProfile{Name: "p", Steps: []config.LoginStep{
			{Action: "expect", Expect: "^", Send: "echo STEP-LOCKED\n", SkipVerify: true},
			{Action: "expect", Expect: "^", Send: "echo after-lock\n", SkipVerify: true},
		}}
		opts.FailOn = []*regexp.Regexp{regexp.MustCompile(`STEP-LOCKED`)}
		_, err := login.Run(ctx, sh, opts)
		if !errors.Is(err, login.ErrFailCondition) || !strings.Contains(err.Error(), "after step 0") {
			t.Fatalf("Run error = %v; want ErrFailCondition after step 0", err)
		}
		if recent := string(sh.Recent()); strings.Contains(recent, "after-lock") {
			t.Error("a later step ran after the fail condition")
		}
	})

	t.Run("init commands run after the steps and must succeed", func(t *testing.T) {
		sh := openShell(t, env, srv, "ops", opsPassword)
		opts := basic
		opts.Init = []string{"echo init-ran"}
		st, err := login.Run(ctx, sh, opts)
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if st.FinishedAt.IsZero() || len(st.Layers) != 1 {
			t.Errorf("Run state = %+v; want the initial layer and a finish time", st)
		}
		if recent := string(sh.Recent()); !strings.Contains(recent, "init-ran") {
			t.Errorf("init command did not run: %q", recent)
		}
	})
}

func TestRunSkipVerify(t *testing.T) {
	env, _ := startFixture(t)
	ctx := context.Background()
	// A fresh server whose su target hides the identity: whoami keeps reporting ops.
	srvHide := env.Start(t, sshtest.Options{
		Hostname: "node-c",
		Users:    []sshtest.User{{Name: "ops", Password: opsPassword}},
		Su: map[string]sshtest.SuProfile{
			"appuser": {Password: appPassword, Home: filepath.Join(env.Root(), "hide", "appuser"), Prompt: "[hidden]$ ", HideIdentity: true},
		},
	})
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-pw", appPassword)
	approver := (&fakeApprover{expires: time.Now().Add(time.Minute)}).approve
	step := config.LoginStep{Action: "su", User: "appuser", Credential: "appuser-pw"}

	sh := openShell(t, env, srvHide, "ops", opsPassword)
	_, err := login.Run(ctx, sh, login.Options{
		Target: target(srvHide, "ops", "node-c"), Profile: &config.LoginProfile{Steps: []config.LoginStep{step}},
		Secrets: secrets, ApprovePrivilege: approver,
	})
	if !errors.Is(err, login.ErrVerificationFailed) || !strings.Contains(err.Error(), "appuser") {
		t.Fatalf("Run error = %v; want ErrVerificationFailed naming appuser", err)
	}

	step.SkipVerify = true
	sh2 := openShell(t, env, srvHide, "ops", opsPassword)
	st, err := login.Run(ctx, sh2, login.Options{
		Target: target(srvHide, "ops", "node-c"), Profile: &config.LoginProfile{Steps: []config.LoginStep{step}},
		Secrets: secrets, ApprovePrivilege: approver,
	})
	if err != nil {
		t.Fatalf("Run with SkipVerify: %v", err)
	}
	if len(st.Layers) != 1 || st.Layers[0].User != "ops" {
		t.Errorf("layers = %+v; want only the initial layer, the skipped one is never recorded as verified", st.Layers)
	}
	if len(st.Steps) != 1 || st.Steps[0].Status != "done" {
		t.Errorf("steps = %+v; want one done step", st.Steps)
	}
	assertNoSecrets(t, sh2, appPassword)
}

func TestRunMissingCredentialNamesReference(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-pw", appPassword) // exists, but the step points elsewhere
	profile := &config.LoginProfile{Name: "app", Steps: []config.LoginStep{
		{Action: "su", User: "appuser", Credential: "missing-pw"},
		{Action: "expect", Expect: "^", Send: "echo should-not-run\n", SkipVerify: true},
	}}

	failing := newFakeSecrets()
	failing.fail(vault.KindPassword, "missing-pw", errors.New("vault sealed"))
	for name, opts := range map[string]login.Options{
		"unknown reference": {Secrets: secrets},
		"no resolver":       {},
		"resolver error":    {Secrets: failing},
	} {
		t.Run(name, func(t *testing.T) {
			sh := openShell(t, env, srv, "ops", opsPassword)
			opts.Target = target(srv, "ops", "node-a")
			opts.Profile = profile
			opts.ApprovePrivilege = (&fakeApprover{expires: time.Now().Add(time.Minute)}).approve
			st, err := login.Run(ctx, sh, opts)
			if !errors.Is(err, login.ErrStepFailed) || !strings.Contains(err.Error(), `"missing-pw"`) {
				t.Fatalf("Run error = %v; want ErrStepFailed naming the reference", err)
			}
			if name == "resolver error" && !strings.Contains(err.Error(), "vault sealed") {
				t.Errorf("Run error = %v; want the resolver's reason preserved", err)
			}
			if strings.Contains(err.Error(), appPassword) {
				t.Error("error message carries a secret")
			}
			if st != nil {
				t.Errorf("Run returned a state with an error: %+v", st)
			}
			if recent := string(sh.Recent()); strings.Contains(recent, "should-not-run") {
				t.Error("a later step ran although the credential was missing")
			}
			assertNoSecrets(t, sh, appPassword, appMFA)
		})
	}
}

func TestVerifyIdentityUnknown(t *testing.T) {
	env, _ := startFixture(t)
	ctx := context.Background()

	t.Run("hidden identity cannot be verified as the target user", func(t *testing.T) {
		srvHide := env.Start(t, sshtest.Options{
			Hostname: "node-c",
			Users:    []sshtest.User{{Name: "ops", Password: opsPassword}},
			Su: map[string]sshtest.SuProfile{
				"appuser": {Password: appPassword, HideIdentity: true},
			},
		})
		sh := openShell(t, env, srvHide, "ops", opsPassword)
		if err := sh.Send([]byte("su appuser\n")); err != nil {
			t.Fatalf("send su: %v", err)
		}
		if err := sh.WaitFor(ctx, []byte("Password:"), 10*time.Second); err != nil {
			t.Fatalf("wait for password prompt: %v", err)
		}
		if err := sh.Send([]byte(appPassword + "\n")); err != nil {
			t.Fatalf("send password: %v", err)
		}
		if err := sh.WaitFor(ctx, []byte("$"), 10*time.Second); err != nil {
			t.Fatalf("wait for the appuser prompt: %v", err)
		}
		_, err := login.Verify(ctx, sh, "appuser", "node-c")
		if !errors.Is(err, login.ErrVerificationFailed) || !strings.Contains(err.Error(), "ops") {
			t.Fatalf("Verify error = %v; want ErrVerificationFailed reporting the identity ops", err)
		}
		assertNoSecrets(t, sh, appPassword)
	})

	// An identity the host does not report at all (empty whoami) cannot be
	// produced by the fixture: its whoami shim falls back to id -un. That
	// path is covered by TestVerifyUnknownIdentity with a scripted shell.
}

func TestRunStopsWhenInitialIdentityMismatches(t *testing.T) {
	env, srv := startFixture(t)
	ctx := context.Background()
	secrets := newFakeSecrets()
	secrets.set(vault.KindPassword, "appuser-pw", appPassword)
	profile := &config.LoginProfile{Steps: []config.LoginStep{{Action: "su", User: "appuser", Credential: "appuser-pw"}}}

	for name, tgt := range map[string]host.Target{
		"wrong user": target(srv, "root", "node-a"),
		"wrong host": target(srv, "ops", "other-host"),
	} {
		t.Run(name, func(t *testing.T) {
			sh := openShell(t, env, srv, "ops", opsPassword)
			st, err := login.Run(ctx, sh, login.Options{
				Target: tgt, Profile: profile, Secrets: secrets,
				ApprovePrivilege: (&fakeApprover{expires: time.Now().Add(time.Minute)}).approve,
			})
			if !errors.Is(err, login.ErrVerificationFailed) {
				t.Fatalf("Run error = %v; want ErrVerificationFailed", err)
			}
			if st != nil {
				t.Errorf("Run returned a state with an error: %+v", st)
			}
			if recent := string(sh.Recent()); strings.Contains(recent, "su - appuser") || strings.Contains(recent, "Password:") {
				t.Errorf("a step ran although the initial identity did not match: %q", recent)
			}
			if len(secrets.snapshot()) != 0 {
				t.Errorf("credentials were resolved before the identity matched: %+v", secrets.snapshot())
			}
		})
	}
}
