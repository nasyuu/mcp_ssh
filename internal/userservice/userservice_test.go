package userservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type call struct {
	name string
	args []string
}

type fakeRunner struct {
	calls []call
	fail  map[string]error
	out   string
}

func (f *fakeRunner) Run(_ context.Context, name string, args ...string) (string, error) {
	f.calls = append(f.calls, call{name, args})
	if f.fail != nil {
		if err := f.fail[name]; err != nil {
			return "", err
		}
	}
	return f.out, nil
}

func newTestManager(t *testing.T, goos string, r Runner) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, "data")
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	m, err := New(Options{DataDir: data, Executable: "/opt/mssh", HomeDir: home, GOOS: goos, UID: "501", Runner: r})
	if err != nil {
		t.Fatal(err)
	}
	return m, home
}

func TestSystemdRenderAndLifecycle(t *testing.T) {
	r := &fakeRunner{}
	m, home := newTestManager(t, "linux", r)
	data, err := m.Render()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"ExecStart=/opt/mssh daemon run --data-dir ", "--log-file ", "WantedBy=default.target", "Restart=on-failure"} {
		if !strings.Contains(text, want) {
			t.Errorf("unit missing %q:\n%s", want, text)
		}
	}
	if want := filepath.Join(home, ".config", "systemd", "user", "mssh.service"); m.UnitPath() != want {
		t.Errorf("UnitPath = %q, want %q", m.UnitPath(), want)
	}
	if err := m.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(m.UnitPath())
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("unit mode = %o, want 600", fi.Mode().Perm())
	}
	joined := []string{}
	for _, c := range r.calls {
		joined = append(joined, c.name+" "+strings.Join(c.args, " "))
	}
	all := strings.Join(joined, "; ")
	for _, want := range []string{"systemctl --user daemon-reload", "systemctl --user enable mssh.service", "systemctl --user start mssh.service"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing command %q in %s", want, all)
		}
	}
	r.calls = nil
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 || r.calls[0].args[1] != "stop" || r.calls[1].args[1] != "restart" {
		t.Errorf("unexpected calls: %+v", r.calls)
	}
	if err := m.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.UnitPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("unit file still exists: %v", err)
	}
}

func TestLaunchdRenderAndLifecycle(t *testing.T) {
	r := &fakeRunner{out: "gui/501/com.mssh.daemon = {state = running}"}
	m, home := newTestManager(t, "darwin", r)
	data, err := m.Render()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"<string>com.mssh.daemon</string>", "<string>/opt/mssh</string>", "<string>--data-dir</string>", "<key>StandardOutPath</key>"} {
		if !strings.Contains(text, want) {
			t.Errorf("plist missing %q:\n%s", want, text)
		}
	}
	wantPath := filepath.Join(home, "Library", "LaunchAgents", "com.mssh.daemon.plist")
	if m.UnitPath() != wantPath {
		t.Errorf("UnitPath = %q, want %q", m.UnitPath(), wantPath)
	}
	if err := m.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 || r.calls[0].name != "launchctl" || r.calls[0].args[0] != "bootstrap" || r.calls[1].args[0] != "kickstart" {
		t.Errorf("unexpected install calls: %+v", r.calls)
	}
	status, err := m.Status(context.Background())
	if err != nil || status != "active" {
		t.Errorf("Status = %q, %v", status, err)
	}
	r.out = "gui/501/com.mssh.daemon = {state = not running}"
	if st, err := m.Status(context.Background()); err != nil || st != "inactive" {
		t.Errorf("exited darwin status = %q, %v; want inactive", st, err)
	}
	r.calls = nil
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsRenderAndLifecycle(t *testing.T) {
	r := &fakeRunner{}
	m, _ := newTestManager(t, "windows", r)
	data, err := m.Render()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, want := range []string{"LogonTrigger", "LeastPrivilege", "<Command>/opt/mssh</Command>", "daemon run --data-dir"} {
		if !strings.Contains(text, want) {
			t.Errorf("task XML missing %q:\n%s", want, text)
		}
	}
	if err := m.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 || r.calls[0].name != "schtasks" || r.calls[0].args[0] != "/Create" || r.calls[1].args[0] != "/Run" {
		t.Errorf("unexpected calls: %+v", r.calls)
	}
	r.out = "Status: Disabled\n"
	if st, err := m.Status(context.Background()); err != nil || st != "disabled" {
		t.Errorf("disabled windows status = %q, %v; want disabled", st, err)
	}
	r.out = "Status: Ready\n"
	if st, err := m.Status(context.Background()); err != nil || st != "inactive" {
		t.Errorf("ready windows status = %q, %v; want inactive", st, err)
	}
	r.out = "Status: Running\n"
	if st, err := m.Status(context.Background()); err != nil || st != "active" {
		t.Errorf("running windows status = %q, %v; want active", st, err)
	}
	r.calls = nil
	if err := m.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestLogsTailAndMissing(t *testing.T) {
	r := &fakeRunner{}
	m, _ := newTestManager(t, "linux", r)
	if _, err := m.Logs(10); err == nil {
		t.Fatal("expected error for missing log")
	}
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.logPath, []byte("one\ntwo\nthree\nfour\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := m.Logs(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(lines) != 2 || lines[0] != "three" || lines[1] != "four" {
		t.Errorf("logs = %v", lines)
	}
}

func TestUnsupportedPlatformAndRunnerFailure(t *testing.T) {
	r := &fakeRunner{fail: map[string]error{"systemctl": errors.New("no systemd")}}
	m, _ := newTestManager(t, "plan9", r)
	if _, err := m.Render(); err == nil {
		t.Fatal("expected unsupported platform error")
	}
	m, _ = newTestManager(t, "linux", r)
	if err := m.Start(context.Background()); err == nil {
		t.Fatal("expected runner failure")
	}
}

func TestNewRequiresDataDir(t *testing.T) {
	if _, err := New(Options{GOOS: "linux", HomeDir: t.TempDir(), Executable: "/bin/true"}); err == nil {
		t.Fatal("expected data dir validation error")
	}
}
