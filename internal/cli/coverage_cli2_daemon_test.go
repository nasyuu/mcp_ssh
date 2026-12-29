package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
)

// covCli2ShortDir returns a short temporary directory: unix socket paths are
// limited to roughly 100 bytes on macOS, which t.TempDir() can exceed.
func covCli2ShortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "mssh-cli2-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// covCli2StartDaemon runs an in-process daemon on an isolated data directory.
// Nothing here touches a real host, credential store or user service.
func covCli2StartDaemon(t *testing.T) string {
	t.Helper()
	dataDir := covCli2ShortDir(t)
	cfgYAML := "version: 1\nmode: readonly\ncredential_store:\n  backend: file\n"
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	ctx := context.Background()
	a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	d, err := daemon.New(daemon.Options{VerifyHuman: func(context.Context, string, bool) bool { return true },
		DataDir:   dataDir,
		Version:   "test",
		Clients:   daemon.NewMemoryClientStore(),
		Approvals: a.Approvals(),
		Redact:    a.Redactor().Text,
	})
	if err != nil {
		t.Fatalf("daemon: %v", err)
	}
	h := api.Register(d, a)
	t.Cleanup(h.Close)
	t.Cleanup(func() { _ = d.Stop(context.Background()) })
	if err := d.Start(ctx); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	return dataDir
}

func covCli2RunRoot(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRoot(strings.NewReader(stdin), &out, &errOut)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func TestCovCli2DaemonStatusAndLifecycle(t *testing.T) {
	dataDir := covCli2StartDaemon(t)

	out, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status: %v", err)
	}
	for _, want := range []string{"daemon: running", "credential store:", "mode:", "clients:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("status output missing %q:\n%s", want, out)
		}
	}

	jsonOut, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "json", "daemon", "status")
	if err != nil {
		t.Fatalf("daemon status json: %v", err)
	}
	if !strings.Contains(jsonOut, "\"pid\"") || !strings.Contains(jsonOut, "\"version\"") {
		t.Fatalf("json status output = %s", jsonOut)
	}

	// Invalid --output is rejected before any daemon connection.
	if _, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "nope", "daemon", "status"); err == nil {
		t.Fatal("expected invalid output error")
	}

	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "lock")
	if err != nil {
		t.Fatalf("daemon lock: %v", err)
	}
	if !strings.Contains(out, "locked") {
		t.Fatalf("lock output = %q", out)
	}

	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "emergency-stop", "--reason", "maintenance")
	if err != nil {
		t.Fatalf("daemon emergency-stop: %v", err)
	}
	if !strings.Contains(out, "\"halted\": true") || !strings.Contains(out, "affected_tasks") {
		t.Fatalf("emergency output = %q", out)
	}

	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "resume")
	if err != nil {
		t.Fatalf("daemon resume: %v", err)
	}
	if !strings.Contains(out, "tasks resumed:") {
		t.Fatalf("resume output = %q", out)
	}

	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "stop")
	if err != nil {
		t.Fatalf("daemon stop: %v", err)
	}
	if !strings.Contains(out, "daemon stopped") {
		t.Fatalf("stop output = %q", out)
	}
}

// covCli2SyncBuffer is a goroutine-safe bytes.Buffer for commands whose output
// is written by Execute in another goroutine while the test polls it.
type covCli2SyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *covCli2SyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *covCli2SyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestCovCli2DaemonRunForegroundAndLogFile(t *testing.T) {
	dataDir := covCli2ShortDir(t)
	cfgYAML := "version: 1\nmode: readonly\ncredential_store:\n  backend: file\n"
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "logs", "daemon.log")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var out, errOut covCli2SyncBuffer
	cmd := newDaemonRunCmd(&globalFlags{dataDir: dataDir}, &out)
	cmd.SetContext(ctx)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := cmd.Flags().Set("log-file", logFile); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()

	deadline := time.After(10 * time.Second)
	for !strings.Contains(out.String(), "listening") {
		select {
		case err := <-done:
			t.Fatalf("daemon run exited early: %v\n%s", err, errOut.String())
		case <-deadline:
			t.Fatal("daemon did not report listening")
		default:
			time.Sleep(10 * time.Millisecond)
		}
	}
	// A second daemon on the same data dir must be rejected as already running.
	_, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "run")
	if err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("second daemon run error = %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("daemon run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon run did not stop")
	}
	if data, err := os.ReadFile(logFile); err != nil || !strings.Contains(string(data), "daemon listening") {
		t.Fatalf("log file = %q, %v", data, err)
	}
}

func TestCovCli2DaemonUnlockAndNoDaemonErrors(t *testing.T) {
	// No daemon: every client-backed command reports an error instead of hanging.
	empty := covCli2ShortDir(t)
	for _, args := range [][]string{
		{"daemon", "status"},
		{"daemon", "lock"},
		{"daemon", "emergency-stop"},
		{"daemon", "resume"},
		{"daemon", "stop"},
	} {
		full := append([]string{"--data-dir", empty}, args...)
		if _, _, err := covCli2RunRoot(t, "", full...); err == nil {
			t.Fatalf("%v: expected error without a daemon", args)
		}
	}

	// unlock reads the passphrase from os.Stdin (piped, un-echoed) and
	// forwards it to the daemon.
	dataDir := covCli2StartDaemon(t)
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("secret-pass\n"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		_ = r.Close()
	})
	out, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "daemon", "unlock")
	if err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if !strings.Contains(out, "unlocked") {
		t.Fatalf("unlock output = %q", out)
	}
}

func TestCovCli2ReadPassphrasePiped(t *testing.T) {
	old := os.Stdin
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("line-value\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = w.Close()
	os.Stdin = r
	t.Cleanup(func() {
		os.Stdin = old
		_ = r.Close()
	})
	got, err := readPassphrase("prompt: ")
	if err != nil {
		t.Fatalf("readPassphrase: %v", err)
	}
	if got != "line-value" {
		t.Fatalf("passphrase = %q", got)
	}

	// An empty pipe is an error, not an empty passphrase.
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	empty, w2, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_ = w2.Close()
	os.Stdin = empty
	t.Cleanup(func() { _ = empty.Close() })
	if _, err := readPassphrase("prompt: "); err == nil {
		t.Fatal("expected error for empty stdin")
	}
}

func TestCovCli2WriteJSON(t *testing.T) {
	var b bytes.Buffer
	if err := writeJSON(&b, map[string]string{"a": "b"}); err != nil {
		t.Fatalf("writeJSON: %v", err)
	}
	if !strings.Contains(b.String(), "\"a\": \"b\"") {
		t.Fatalf("writeJSON output = %q", b.String())
	}
	// json.MarshalIndent cannot encode func values.
	if err := writeJSON(&b, map[string]any{"fn": func() {}}); err == nil {
		t.Fatal("expected marshal error")
	}
}

func TestCovCli2DaemonServiceArgValidation(t *testing.T) {
	// The service command family rejects extra positional arguments before
	// any service manager is touched.
	for _, args := range [][]string{
		{"daemon", "service", "install", "extra"},
		{"daemon", "service", "remove", "extra"},
		{"daemon", "service", "start", "extra"},
		{"daemon", "service", "stop", "extra"},
		{"daemon", "service", "restart", "extra"},
		{"daemon", "service", "status", "extra"},
		{"daemon", "service", "logs", "extra"},
	} {
		full := append([]string{"--data-dir", t.TempDir()}, args...)
		if _, _, err := covCli2RunRoot(t, "", full...); err == nil {
			t.Fatalf("%v: expected arg validation error", args)
		}
	}
}
