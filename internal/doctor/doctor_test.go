package doctor_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/doctor"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// stubBackend embeds the full wire.Backend and overrides only the reads that
// the doctor uses; any other call would panic on the nil embedded interface,
// which doubles as a guard that doctor never invokes state-changing methods.
type stubBackend struct {
	wire.Backend
	status    *wire.DaemonStatus
	statusErr error
	hosts     []wire.HostInfo
	creds     []wire.CredentialInfo
	credErr   error
}

func (s *stubBackend) Status(context.Context) (*wire.DaemonStatus, error) {
	if s.statusErr != nil {
		return nil, s.statusErr
	}
	return s.status, nil
}

func (s *stubBackend) HostList(context.Context) ([]wire.HostInfo, error) { return s.hosts, nil }

func (s *stubBackend) CredentialList(context.Context) ([]wire.CredentialInfo, error) {
	if s.credErr != nil {
		return nil, s.credErr
	}
	return s.creds, nil
}

func checkByID(t *testing.T, r doctor.Report, id string) doctor.Check {
	t.Helper()
	for _, c := range r.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("check %q missing from report %+v", id, r.Checks)
	return doctor.Check{}
}

func baseConfig() config.Config {
	cfg := config.Defaults()
	cfg.Hosts = []config.Host{{
		Name: "node", Address: "127.0.0.1", Port: 22, User: "ops",
		Credentials: config.CredentialRefs{Password: "node-pw"},
	}}
	cfg.LoginProfiles = []config.LoginProfile{{
		Name:  "app",
		Steps: []config.LoginStep{{Action: "su", User: "appuser", Credential: "app-pw"}},
	}}
	return cfg
}

func TestRunChecksProtocolPermissionsToolsAndReferences(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := baseConfig()
	b := &stubBackend{
		status: &wire.DaemonStatus{PID: 42, Version: "test", DataDir: dir},
		hosts:  []wire.HostInfo{{Name: "node", Address: "127.0.0.1", Port: 22}},
		creds:  []wire.CredentialInfo{{Name: "node-pw"}, {Name: "app-pw"}, {Name: "unused"}},
	}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b, Config: &cfg, Version: "test"})
	if !r.OK {
		t.Fatalf("report not OK: %+v", r.Checks)
	}
	if c := checkByID(t, r, "protocol"); c.Status != doctor.StatusOK {
		t.Fatalf("protocol = %+v", c)
	}
	if c := checkByID(t, r, "permissions"); c.Status != doctor.StatusOK {
		t.Fatalf("permissions = %+v", c)
	}
	if c := checkByID(t, r, "tools"); c.Status != doctor.StatusOK {
		t.Fatalf("tools = %+v", c)
	}
	if c := checkByID(t, r, "credentials"); c.Status != doctor.StatusOK {
		t.Fatalf("credentials = %+v", c)
	}
	if c := checkByID(t, r, "login_paths"); c.Status != doctor.StatusOK {
		t.Fatalf("login_paths = %+v", c)
	}
	if c := checkByID(t, r, "remote_probe"); c.Status != doctor.StatusSkipped {
		t.Fatalf("remote_probe = %+v", c)
	}
}

func TestRunWarnsOnVersionMismatchAndOpenDataDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	b := &stubBackend{status: &wire.DaemonStatus{PID: 1, Version: "old", DataDir: dir}}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b, Version: "new"})
	if !r.OK {
		t.Fatalf("warnings must not fail the report: %+v", r.Checks)
	}
	if c := checkByID(t, r, "protocol"); c.Status != doctor.StatusWarn {
		t.Fatalf("protocol = %+v, want warn", c)
	}
	if c := checkByID(t, r, "permissions"); c.Status != doctor.StatusWarn {
		t.Fatalf("permissions = %+v, want warn", c)
	}
}

func TestRunReportsUnreachableDaemon(t *testing.T) {
	b := &stubBackend{statusErr: errcode.New(errcode.CodeUnavailable, "daemon connection failed")}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b})
	if r.OK {
		t.Fatalf("unreachable daemon must fail")
	}
	if c := checkByID(t, r, "protocol"); c.Status != doctor.StatusFail || c.Detail == "" {
		t.Fatalf("protocol = %+v", c)
	}
}

func TestRunLockedVaultIsWarning(t *testing.T) {
	cfg := baseConfig()
	b := &stubBackend{
		status:  &wire.DaemonStatus{PID: 1, Version: "test"},
		credErr: errcode.New(errcode.CodeCredentialLocked, "credential store is locked"),
	}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b, Config: &cfg})
	if !r.OK {
		t.Fatalf("locked vault must be a warning, not a failure: %+v", r.Checks)
	}
	if c := checkByID(t, r, "credentials"); c.Status != doctor.StatusWarn {
		t.Fatalf("credentials = %+v", c)
	}
}

func TestRunReportsMissingCredentialReference(t *testing.T) {
	cfg := baseConfig()
	b := &stubBackend{
		status: &wire.DaemonStatus{PID: 1, Version: "test"},
		creds:  []wire.CredentialInfo{{Name: "node-pw"}},
	}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b, Config: &cfg})
	if r.OK {
		t.Fatalf("missing referenced credential must fail")
	}
	if c := checkByID(t, r, "credentials"); c.Status != doctor.StatusFail {
		t.Fatalf("credentials = %+v", c)
	}
}

func TestRunReportsBrokenLoginPath(t *testing.T) {
	cfg := baseConfig()
	cfg.Hosts[0].LoginProfile = "does-not-exist"
	cfg.LoginProfiles = append(cfg.LoginProfiles, config.LoginProfile{
		Name:  "broken",
		Steps: []config.LoginStep{{Action: "teleport"}},
	})
	b := &stubBackend{
		status: &wire.DaemonStatus{PID: 1, Version: "test"},
		creds:  []wire.CredentialInfo{{Name: "node-pw"}, {Name: "app-pw"}},
	}
	r := doctor.Run(context.Background(), doctor.Options{Backend: b, Config: &cfg})
	if r.OK {
		t.Fatalf("broken login path must fail")
	}
	c := checkByID(t, r, "login_paths")
	if c.Status != doctor.StatusFail {
		t.Fatalf("login_paths = %+v", c)
	}
}

func TestRunRemoteProbeIsOptIn(t *testing.T) {
	cfg := baseConfig()
	b := &stubBackend{
		status: &wire.DaemonStatus{PID: 1, Version: "test"},
		hosts:  []wire.HostInfo{{Name: "node", Address: "127.0.0.1", Port: 2222}},
		creds:  []wire.CredentialInfo{{Name: "node-pw"}, {Name: "app-pw"}},
	}
	var dialed []string
	opts := doctor.Options{
		Backend:     b,
		Config:      &cfg,
		RemoteProbe: true,
		Timeout:     50 * time.Millisecond,
		Dial: func(_ context.Context, network, addr string) error {
			dialed = append(dialed, network+" "+addr)
			return nil
		},
	}
	r := doctor.Run(context.Background(), opts)
	if !r.OK {
		t.Fatalf("probe failed: %+v", r.Checks)
	}
	if c := checkByID(t, r, "remote_probe"); c.Status != doctor.StatusOK {
		t.Fatalf("remote_probe = %+v", c)
	}
	if len(dialed) != 1 || dialed[0] != "tcp 127.0.0.1:2222" {
		t.Fatalf("dialed = %v", dialed)
	}

	opts.Dial = func(context.Context, string, string) error { return errors.New("connection refused") }
	r = doctor.Run(context.Background(), opts)
	if r.OK {
		t.Fatalf("failed probe must fail the report")
	}
	if c := checkByID(t, r, "remote_probe"); c.Status != doctor.StatusFail {
		t.Fatalf("remote_probe = %+v", c)
	}
}
