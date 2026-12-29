package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/release"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

type cliHelperBackend struct {
	wire.Backend
	session    *wire.SessionInfo
	sessionErr error
	output     *wire.TaskOutput
	outputErr  error
}

func (b *cliHelperBackend) SessionGet(_ context.Context, _ string) (*wire.SessionInfo, error) {
	if b.sessionErr != nil {
		return nil, b.sessionErr
	}
	return b.session, nil
}

func (b *cliHelperBackend) TaskOutput(_ context.Context, _ string, _ wire.OutputSpec) (*wire.TaskOutput, error) {
	if b.outputErr != nil {
		return nil, b.outputErr
	}
	return b.output, nil
}

func coverageCLIEnv(format string, be wire.Backend) (*env, *bytes.Buffer, *bytes.Buffer) {
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: format}, strings.NewReader(""), &out, &errOut, be)
	return e, &out, &errOut
}

func TestCoverageParsePortSpec(t *testing.T) {
	cases := []struct {
		in          string
		hostIP      string
		hostPort    int
		container   int
		protocol    string
		wantInvalid bool
	}{
		{in: "80", container: 80},
		{in: "8080:80", hostPort: 8080, container: 80},
		{in: ":80", container: 80},
		{in: "127.0.0.1:8080:80", hostIP: "127.0.0.1", hostPort: 8080, container: 80},
		{in: "80/udp", container: 80, protocol: "udp"},
		{in: "127.0.0.1:53:53/tcp", hostIP: "127.0.0.1", hostPort: 53, container: 53, protocol: "tcp"},
		{in: "nope", wantInvalid: true},
		{in: "80:notaport", wantInvalid: true},
		{in: "1:2:notaport", wantInvalid: true},
		{in: "1:2:3:4", wantInvalid: true},
	}
	for _, tc := range cases {
		got, err := parsePortSpec(tc.in)
		if tc.wantInvalid {
			if err == nil {
				t.Errorf("parsePortSpec(%q) succeeded: %+v", tc.in, got)
				continue
			}
			var coded *errcode.Error
			if !errors.As(err, &coded) || coded.Code != errcode.CodeInvalidArgument {
				t.Errorf("parsePortSpec(%q) error = %v, want invalid argument", tc.in, err)
			}
			if !strings.Contains(err.Error(), "invalid port mapping") {
				t.Errorf("parsePortSpec(%q) error text = %q", tc.in, err.Error())
			}
			continue
		}
		if err != nil {
			t.Errorf("parsePortSpec(%q): %v", tc.in, err)
			continue
		}
		if got.HostIP != tc.hostIP || got.HostPort != tc.hostPort || got.ContainerPort != tc.container || got.Protocol != tc.protocol {
			t.Errorf("parsePortSpec(%q) = %+v", tc.in, got)
		}
	}
}

func TestCoverageIsLoopbackHost(t *testing.T) {
	for _, host := range []string{"localhost", "127.0.0.1", "127.8.9.10", "::1"} {
		if !isLoopbackHost(host) {
			t.Errorf("isLoopbackHost(%q) = false", host)
		}
	}
	for _, host := range []string{"", "example.com", "10.0.0.1", "192.168.1.5", "not an ip"} {
		if isLoopbackHost(host) {
			t.Errorf("isLoopbackHost(%q) = true", host)
		}
	}
}

func TestCoverageFindArchive(t *testing.T) {
	writeManifest := func(t *testing.T, dir string, m release.Manifest) {
		t.Helper()
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, release.ManifestName), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	base := release.Manifest{Format: release.FormatVersion, Version: "1.2.3", Artifacts: []release.Artifact{
		{Name: "mssh-other.tar.gz", OS: "plan9", Arch: "mips"},
		{Name: "mssh-this.tar.gz", OS: runtime.GOOS, Arch: runtime.GOARCH},
	}}

	if _, err := findArchive(t.TempDir()); err == nil {
		t.Fatal("missing manifest should fail")
	}

	dir := t.TempDir()
	writeManifest(t, dir, base)
	if _, err := findArchive(dir); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("missing package error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "mssh-this.tar.gz"), []byte("archive"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := findArchive(dir)
	if err != nil || got != filepath.Join(dir, "mssh-this.tar.gz") {
		t.Fatalf("findArchive = %q, %v", got, err)
	}

	// Only a foreign platform is available.
	other := release.Manifest{Format: release.FormatVersion, Version: "9.9.9", Artifacts: []release.Artifact{{Name: "x", OS: "plan9", Arch: "mips"}}}
	dir2 := t.TempDir()
	writeManifest(t, dir2, other)
	if _, err := findArchive(dir2); err == nil || !strings.Contains(err.Error(), "has no package") {
		t.Fatalf("no-platform error = %v", err)
	}
}

func TestCoverageGlobalFlagValue(t *testing.T) {
	for _, name := range []string{"--data-dir", "--output", "--set", "--lang"} {
		if !globalFlagValue(name) {
			t.Errorf("globalFlagValue(%q) = false", name)
		}
	}
	for _, name := range []string{"--json", "-o", "--verbose", "", "--output-file"} {
		if globalFlagValue(name) {
			t.Errorf("globalFlagValue(%q) = true", name)
		}
	}
}

func TestCoverageKnownHostTarget(t *testing.T) {
	dir := t.TempDir()
	cfg := "version: 1\nhosts:\n  - name: node1\n    address: 127.0.0.1\n    user: ops\n    aliases: [n1, primary]\n"
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MSSH_DATA_DIR", dir)
	for _, target := range []string{"node1", "n1", "primary"} {
		if !knownHostTarget(nil, target) {
			t.Errorf("knownHostTarget(nil, %q) = false", target)
		}
		if !knownHostTarget([]string{"--data-dir", dir}, target) {
			t.Errorf("knownHostTarget(--data-dir %q, %q) = false", dir, target)
		}
		if !knownHostTarget([]string{"--data-dir=" + dir}, target) {
			t.Errorf("knownHostTarget(--data-dir=..., %q) = false", target)
		}
	}
	if knownHostTarget(nil, "missing") {
		t.Error("unknown host reported as known")
	}
	// Dangling --data-dir flag does not panic and uses the environment.
	if knownHostTarget([]string{"--data-dir"}, "node1") != true {
		t.Error("dangling --data-dir should fall back to the environment data dir")
	}
	// A broken config yields false rather than an error.
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "config.yaml"), []byte("version: [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("MSSH_DATA_DIR", bad)
	if knownHostTarget(nil, "node1") {
		t.Error("broken config reported a known host")
	}
}

func TestCoverageExpandShortcut(t *testing.T) {
	// Builtin command and shortcut-less invocations pass through unchanged.
	for _, args := range [][]string{{"version"}, {"host", "list"}, {"--output", "json", "help"}, {"--"}} {
		got, err := expandShortcut(args)
		if err != nil {
			t.Fatalf("expandShortcut(%v): %v", args, err)
		}
		if strings.Join(got, "\x00") != strings.Join(args, "\x00") {
			t.Errorf("expandShortcut(%v) = %v, want unchanged", args, got)
		}
	}
	// A plain word that is not a configured host stays an ordinary argument.
	got, err := expandShortcut([]string{"definitely-not-a-builtin"})
	if err != nil || len(got) != 1 || got[0] != "definitely-not-a-builtin" {
		t.Errorf("plain unknown word = %v, %v", got, err)
	}
	// A host-like target becomes a connect shortcut with global flags kept in front.
	got, err = expandShortcut([]string{"--output", "json", "ops@10.0.0.5", "-p", "2222", "--jump", "j1,j2"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"--output", "json", "connect", "--non-interactive", "10.0.0.5", "--user", "ops", "--port", "2222", "--jump", "j1,j2"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("connect shortcut = %v, want %v", got, want)
	}
	// A target with a command resolves to exec.
	got, err = expandShortcut([]string{"--data-dir=/tmp/x", "ops@10.0.0.6", "-l", "deploy", "-p", "22", "uname", "-a"})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"--data-dir=/tmp/x", "exec", "--non-interactive", "--user", "deploy", "--port", "22", "10.0.0.6", "--", "uname -a"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("exec shortcut = %v, want %v", got, want)
	}
	// Invalid shortcut syntax surfaces an invalid-argument error.
	if _, err := expandShortcut([]string{"10.0.0.5", "-p", "99999"}); err == nil {
		t.Error("invalid port should fail")
	}
	var coded *errcode.Error
	if err := func() error { _, err := expandShortcut([]string{"10.0.0.5", "-z"}); return err }(); !errors.As(err, &coded) || coded.Code != errcode.CodeInvalidArgument {
		t.Errorf("invalid flag error = %v, want invalid argument", err)
	}
}

func TestCoverageSessionStatusHelper(t *testing.T) {
	be := &cliHelperBackend{session: &wire.SessionInfo{Status: "active"}}
	e, _, _ := coverageCLIEnv("text", be)
	status, err := e.sessionStatus(context.Background(), "sess-1")
	if err != nil || status != "active" {
		t.Fatalf("sessionStatus = %q, %v", status, err)
	}
	be.sessionErr = errors.New("session gone")
	status, err = e.sessionStatus(context.Background(), "sess-1")
	if err == nil || !strings.Contains(err.Error(), "session gone") || status != "" {
		t.Fatalf("sessionStatus error = %q, %v", status, err)
	}
}

func TestCoveragePrintTaskOutput(t *testing.T) {
	exit := 3
	task := &wire.TaskInfo{ID: "task-1", Status: "failed", ExitCode: &exit}

	// text: raw bytes get a trailing newline, remote exit code goes to stderr.
	be := &cliHelperBackend{output: &wire.TaskOutput{Bytes: []byte("out")}}
	e, out, errOut := coverageCLIEnv("text", be)
	if err := e.printTaskOutput(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if out.String() != "out\n" || !strings.Contains(errOut.String(), "remote exit code: 3 (task task-1, status failed)") {
		t.Fatalf("text output = %q, stderr = %q", out.String(), errOut.String())
	}

	// quiet: raw bytes only, no diagnostic line.
	be = &cliHelperBackend{output: &wire.TaskOutput{Bytes: []byte("done\n")}}
	e, out, errOut = coverageCLIEnv("quiet", be)
	if err := e.printTaskOutput(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	if out.String() != "done\n" || errOut.String() != "" {
		t.Fatalf("quiet output = %q, stderr = %q", out.String(), errOut.String())
	}

	// text without exit code reports the status; empty output writes nothing.
	be = &cliHelperBackend{output: &wire.TaskOutput{}}
	e, out, errOut = coverageCLIEnv("text", be)
	if err := e.printTaskOutput(context.Background(), &wire.TaskInfo{ID: "task-2", Status: "running"}); err != nil {
		t.Fatal(err)
	}
	if out.String() != "" || !strings.Contains(errOut.String(), "task task-2: running") {
		t.Fatalf("status output = %q, stderr = %q", out.String(), errOut.String())
	}

	// backend errors propagate; nil task is a no-op.
	be = &cliHelperBackend{outputErr: errors.New("output unavailable")}
	e, _, _ = coverageCLIEnv("text", be)
	if err := e.printTaskOutput(context.Background(), task); err == nil || !strings.Contains(err.Error(), "output unavailable") {
		t.Fatalf("output error = %v", err)
	}
	if err := e.printTaskOutput(context.Background(), nil); err != nil {
		t.Fatalf("nil task = %v", err)
	}

	// json renders the task table fields.
	be = &cliHelperBackend{}
	e, out, _ = coverageCLIEnv("json", be)
	if err := e.printTaskOutput(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("json task output: %v (%q)", err, out.String())
	}
	if decoded["id"] != "task-1" || decoded["status"] != "failed" {
		t.Fatalf("decoded task = %+v", decoded)
	}
}

func TestCoverageRenderTransferJob(t *testing.T) {
	job := &transfer.Job{ID: "job-1", Kind: "copy", Label: "web:/a", Status: transfer.StatusRunning, Bytes: 5, Total: 10}

	e, out, _ := coverageCLIEnv("text", nil)
	if err := e.renderTransferJob(job, true); err != nil {
		t.Fatal(err)
	}
	if out.String() != "job-1\trunning\t5/10\n" {
		t.Fatalf("text job = %q", out.String())
	}

	e, out, _ = coverageCLIEnv("quiet", nil)
	if err := e.renderTransferJob(job, false); err != nil || out.String() != "job-1\trunning\t5/10\n" {
		t.Fatalf("quiet job = %q, %v", out.String(), err)
	}

	e, out, _ = coverageCLIEnv("table", nil)
	if err := e.renderTransferJob(job, true); err != nil {
		t.Fatal(err)
	}
	compact := out.String()
	if !strings.Contains(compact, "job-1") || !strings.Contains(compact, "copy") || strings.Contains(compact, "label") {
		t.Fatalf("compact table = %q", compact)
	}

	e, out, _ = coverageCLIEnv("table", nil)
	if err := e.renderTransferJob(job, false); err != nil {
		t.Fatal(err)
	}
	full := out.String()
	if !strings.Contains(full, "label") || !strings.Contains(full, "speed_bps") || !strings.Contains(full, "web:/a") {
		t.Fatalf("full table = %q", full)
	}

	e, out, _ = coverageCLIEnv("json", nil)
	if err := e.renderTransferJob(job, true); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil || decoded["id"] != "job-1" || decoded["status"] != "running" {
		t.Fatalf("json job = %q, %v", out.String(), err)
	}
}
