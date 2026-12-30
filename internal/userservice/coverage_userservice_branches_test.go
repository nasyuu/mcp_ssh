package userservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cm1RunCall struct {
	name string
	args []string
}

// cm1Runner is a scriptable runner: failName fails with failOut/failErr,
// otherwise returns out.
type cm1Runner struct {
	calls    []cm1RunCall
	failName string
	failOut  string
	failErr  error
	out      string
}

func (r *cm1Runner) Run(_ context.Context, name string, args ...string) (string, error) {
	r.calls = append(r.calls, cm1RunCall{name: name, args: append([]string(nil), args...)})
	if r.failName == name {
		return r.failOut, r.failErr
	}
	return r.out, nil
}

func cm1Manager(t *testing.T, goos string, r Runner) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	m, err := New(Options{
		DataDir:    filepath.Join(home, "data"),
		Executable: "/opt/mssh",
		HomeDir:    home,
		GOOS:       goos,
		UID:        "501",
		Runner:     r,
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, home
}

func TestCovMid1NewDefaults(t *testing.T) {
	data := t.TempDir()
	// Empty GOOS/Runner/HomeDir/Executable/UID must fall back to host defaults.
	m, err := New(Options{DataDir: data})
	if err != nil {
		t.Fatalf("New defaults: %v", err)
	}
	if m.runner == nil {
		t.Error("runner not defaulted")
	}
	if m.home == "" || m.exe == "" || m.uid == "" {
		t.Errorf("defaults missing: home=%q exe=%q uid=%q", m.home, m.exe, m.uid)
	}
	if m.goos == "" {
		t.Error("GOOS not defaulted")
	}
	if m.UnitPath() == "" && m.goos != "linux" && m.goos != "darwin" && m.goos != "windows" {
		// Supported hosts always have a unit path.
		t.Errorf("unexpected host %s without UnitPath", m.goos)
	}
	// Relative data dir resolves to an absolute path.
	rel, err := New(Options{DataDir: ".", HomeDir: t.TempDir(), Executable: "/bin/true", GOOS: "linux"})
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(rel.dataDir) {
		t.Errorf("dataDir = %q, want absolute", rel.dataDir)
	}
}

func TestCovMid1UnsupportedPlatformOperations(t *testing.T) {
	r := &cm1Runner{}
	m, _ := cm1Manager(t, "plan9", r)
	if got := m.UnitPath(); got != "" {
		t.Errorf("UnitPath = %q, want empty", got)
	}
	ctx := context.Background()
	if err := m.Install(ctx); err == nil {
		t.Error("Install on unsupported platform should fail")
	}
	if err := m.Start(ctx); err == nil {
		t.Error("Start on unsupported platform should fail")
	}
	if err := m.Stop(ctx); err == nil {
		t.Error("Stop on unsupported platform should fail")
	}
	if _, err := m.Status(ctx); err == nil {
		t.Error("Status on unsupported platform should fail")
	}
	if err := m.Remove(ctx); err == nil {
		t.Error("Remove on unsupported platform should fail")
	}
}

func TestCovMid1InstallFileErrors(t *testing.T) {
	ctx := context.Background()
	// A file where the service directory should be makes MkdirAll fail.
	r := &cm1Runner{}
	m, home := cm1Manager(t, "linux", r)
	blocker := filepath.Join(home, ".config")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Install(ctx); err == nil {
		t.Fatal("expected MkdirAll failure")
	}

	// A directory at the service file path makes WriteFile fail.
	r = &cm1Runner{}
	m, _ = cm1Manager(t, "linux", r)
	if err := os.MkdirAll(m.UnitPath(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.Install(ctx); err == nil {
		t.Fatal("expected WriteFile failure")
	}
}

func TestCovMid1InstallRunnerFailures(t *testing.T) {
	ctx := context.Background()
	steps := map[string]int{
		"daemon-reload": 1,
		"enable":        2,
		"start":         3,
	}
	for step, count := range steps {
		r := &cm1Runner{failName: "systemctl", failErr: errors.New("boom"), failOut: "   "}
		m, _ := cm1Manager(t, "linux", r)
		// Let the first count-1 calls succeed by only failing on the Nth.
		r2 := &cm1FailAfter{inner: r, failOn: count}
		m.runner = r2
		err := m.Install(ctx)
		if err == nil {
			t.Fatalf("%s: expected Install failure", step)
		}
		if !strings.Contains(err.Error(), "boom") {
			t.Errorf("%s: error %q does not include runner output", step, err)
		}
	}
	// Launchd: bootstrap failure and kickstart failure.
	for _, failOn := range []int{1, 2} {
		r := &cm1Runner{failName: "launchctl", failErr: errors.New("lctl"), failOut: "some output"}
		m, _ := cm1Manager(t, "darwin", r)
		m.runner = &cm1FailAfter{inner: r, failOn: failOn}
		if err := m.Install(ctx); err == nil {
			t.Fatalf("launchctl failOn=%d: expected failure", failOn)
		}
	}
	// run uses err.Error() when output is empty.
	r := &cm1Runner{failName: "systemctl", failErr: errors.New("bare"), failOut: ""}
	m, _ := cm1Manager(t, "linux", r)
	if err := m.Start(ctx); err == nil || !strings.Contains(err.Error(), "bare") {
		t.Errorf("Start error = %v, want runner error text", err)
	}
}

type cm1FailAfter struct {
	inner  *cm1Runner
	calls  int
	failOn int
}

func (f *cm1FailAfter) Run(ctx context.Context, name string, args ...string) (string, error) {
	f.calls++
	if f.calls == f.failOn {
		return f.inner.Run(ctx, name, args...)
	}
	// Temporarily make the inner runner succeed.
	saved := f.inner.failName
	f.inner.failName = ""
	out, err := f.inner.Run(ctx, name, args...)
	f.inner.failName = saved
	return out, err
}

func TestCovMid1RestartStopAndStatus(t *testing.T) {
	ctx := context.Background()
	for _, goos := range []string{"darwin", "windows"} {
		r := &cm1Runner{}
		m, _ := cm1Manager(t, goos, r)
		if err := m.Restart(ctx); err != nil {
			t.Fatalf("%s Restart: %v", goos, err)
		}
		if len(r.calls) != 2 {
			t.Errorf("%s Restart calls = %d, want stop+start", goos, len(r.calls))
		}
	}
	// Stop failure in Restart is surfaced and Start is not attempted.
	r := &cm1Runner{failName: "launchctl", failErr: errors.New("stop failed")}
	m, _ := cm1Manager(t, "darwin", r)
	if err := m.Restart(ctx); err == nil {
		t.Fatal("Restart should surface Stop failure")
	}
	if len(r.calls) != 1 {
		t.Errorf("Restart after failed Stop made %d calls, want 1", len(r.calls))
	}

	// Status: linux active text is trimmed; failure reports inactive/not installed.
	r = &cm1Runner{out: "  active  \n"}
	m, _ = cm1Manager(t, "linux", r)
	if got, err := m.Status(ctx); err != nil || got != "active" {
		t.Errorf("linux Status = %q, %v", got, err)
	}
	r = &cm1Runner{failName: "systemctl", failErr: errors.New("inactive")}
	m, _ = cm1Manager(t, "linux", r)
	if got, err := m.Status(ctx); err != nil || got != "not installed" {
		t.Errorf("linux Status missing unit = %q, %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(m.UnitPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("unit"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Status(ctx); err != nil || got != "inactive" {
		t.Errorf("linux Status installed = %q, %v", got, err)
	}
	// Windows status failure also reports installed state.
	r = &cm1Runner{failName: "schtasks", failErr: errors.New("no task")}
	m, _ = cm1Manager(t, "windows", r)
	if got, err := m.Status(ctx); err != nil || got != "not installed" {
		t.Errorf("windows Status missing = %q, %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(m.UnitPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("task"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Status(ctx); err != nil || got != "inactive" {
		t.Errorf("windows Status installed = %q, %v", got, err)
	}
	// Darwin status failure uses the same stat fallback.
	r = &cm1Runner{failName: "launchctl", failErr: errors.New("not loaded")}
	m, _ = cm1Manager(t, "darwin", r)
	if got, err := m.Status(ctx); err != nil || got != "not installed" {
		t.Errorf("darwin Status missing = %q, %v", got, err)
	}
	if err := os.MkdirAll(filepath.Dir(m.UnitPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("plist"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Status(ctx); err != nil || got != "inactive" {
		t.Errorf("darwin Status installed = %q, %v", got, err)
	}
	// Windows status parses schtasks output instead of blindly returning "active".
	r = &cm1Runner{out: "TaskName: MSSH Daemon\nStatus: Running\n"}
	m, _ = cm1Manager(t, "windows", r)
	if got, err := m.Status(ctx); err != nil || got != "active" {
		t.Errorf("windows Status running = %q, %v", got, err)
	}
	r = &cm1Runner{out: "TaskName: MSSH Daemon\nStatus: Ready\n"}
	m, _ = cm1Manager(t, "windows", r)
	if got, err := m.Status(ctx); err != nil || got != "inactive" {
		t.Errorf("windows Status ready = %q, %v", got, err)
	}
}

func TestCovMid1LogsBranches(t *testing.T) {
	m, _ := cm1Manager(t, "linux", &cm1Runner{})
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	// An over-long line exceeds the scanner buffer and returns the scanner error.
	long := make([]byte, 2<<20)
	for i := range long {
		long[i] = 'a'
	}
	if err := os.WriteFile(m.logPath, append(long, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Logs(1); err == nil {
		t.Fatal("expected scanner error for over-long line")
	}
	// logs path is a regular file => daemon.log open fails with ENOTDIR, not NotExist.
	if err := os.RemoveAll(filepath.Dir(m.logPath)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Dir(m.logPath), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Logs(0); err == nil {
		t.Fatal("expected open failure other than not-exist")
	}
	// lines <= 0 defaults to 50.
	if err := os.Remove(filepath.Dir(m.logPath)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(m.logPath), 0o700); err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for i := 0; i < 60; i++ {
		b.WriteString("line\n")
	}
	if err := os.WriteFile(m.logPath, []byte(b.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	lines, err := m.Logs(0)
	if err != nil || len(lines) != 50 {
		t.Fatalf("Logs(0) = %d lines, %v; want 50", len(lines), err)
	}
}

func TestCovMid1RemoveBranches(t *testing.T) {
	ctx := context.Background()
	// Linux: removing a non-empty directory at the unit path fails with a wrapped error.
	r := &cm1Runner{}
	m, _ := cm1Manager(t, "linux", r)
	if err := os.MkdirAll(filepath.Join(m.UnitPath(), "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx); err == nil {
		t.Fatal("expected linux remove error")
	}
	// Darwin: same failure path.
	r = &cm1Runner{}
	m, _ = cm1Manager(t, "darwin", r)
	if err := os.MkdirAll(filepath.Join(m.UnitPath(), "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx); err == nil {
		t.Fatal("expected darwin remove error")
	}
	// Windows: schtasks delete fails but the task file is already gone => success.
	r = &cm1Runner{failName: "schtasks", failErr: errors.New("delete failed")}
	m, _ = cm1Manager(t, "windows", r)
	if err := m.Remove(ctx); err != nil {
		t.Fatalf("windows Remove with missing file = %v, want nil", err)
	}
	// Windows: delete fails and the task file still exists => error surfaced.
	r = &cm1Runner{failName: "schtasks", failErr: errors.New("delete failed")}
	m, _ = cm1Manager(t, "windows", r)
	if err := os.MkdirAll(filepath.Dir(m.UnitPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.UnitPath(), []byte("task"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(ctx); err == nil {
		t.Fatal("expected windows delete failure")
	}
}

func TestCovMid1RenderQuoting(t *testing.T) {
	// Paths with spaces and quotes exercise systemd and XML escaping.
	home := t.TempDir()
	m, err := New(Options{
		DataDir:    filepath.Join(home, "my data"),
		Executable: `/opt/my "app" <bin> & 'x'`,
		HomeDir:    home,
		GOOS:       "linux",
		UID:        "7",
		Runner:     &cm1Runner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	data, err := m.Render()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `\"app\"`) || !strings.Contains(text, "my data") {
		t.Errorf("systemd quoting missing in %q", text)
	}
	if !strings.Contains(text, `"/opt/my \"app\" <bin> & 'x'"`) {
		t.Errorf("systemd escaped executable missing in unit:\n%s", text)
	}
	darwin, err := New(Options{
		DataDir:    filepath.Join(home, "a&b"),
		Executable: `/opt/<mssh> "x" & 'y'`,
		HomeDir:    home,
		GOOS:       "darwin",
		UID:        "9",
		Runner:     &cm1Runner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	plist, err := darwin.Render()
	if err != nil {
		t.Fatal(err)
	}
	ptext := string(plist)
	for _, want := range []string{"&lt;mssh&gt;", "&quot;x&quot;", "&amp;", "&apos;y&apos;", "a&amp;b"} {
		if !strings.Contains(ptext, want) {
			t.Errorf("plist missing escaped %q:\n%s", want, ptext)
		}
	}
	win, err := New(Options{
		DataDir:    filepath.Join(home, "w&d"),
		Executable: "/opt/<mssh>.exe",
		HomeDir:    home,
		GOOS:       "windows",
		UID:        "9",
		Runner:     &cm1Runner{},
	})
	if err != nil {
		t.Fatal(err)
	}
	xml, err := win.Render()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(xml), "&lt;mssh&gt;.exe") || !strings.Contains(string(xml), "w&amp;d") {
		t.Errorf("windows XML not escaped:\n%s", xml)
	}
}
