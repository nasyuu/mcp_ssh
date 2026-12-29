package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

type covCli2RawCaller struct {
	backend string
	err     error
	called  string
	params  any
}

func (c *covCli2RawCaller) Call(_ context.Context, method string, params, out any) error {
	c.called = method
	c.params = params
	if c.err != nil {
		return c.err
	}
	if p, ok := out.(*struct {
		Backend string `json:"backend"`
	}); ok {
		p.Backend = c.backend
	}
	return nil
}

func TestCovCli2CredentialBackend(t *testing.T) {
	cases := []struct {
		name        string
		caller      *covCli2RawCaller
		wantBackend string
		wantErr     string
	}{
		{name: "file", caller: &covCli2RawCaller{backend: "file"}, wantBackend: "file"},
		{name: "system", caller: &covCli2RawCaller{backend: "system"}, wantBackend: "system"},
		{name: "unknown", caller: &covCli2RawCaller{backend: "carrier-pigeon"}, wantErr: "unknown credential backend"},
		{name: "unavailable falls back to file", caller: &covCli2RawCaller{err: errcode.New(errcode.CodeUnavailable, "no route")}, wantBackend: "file"},
		{name: "other error propagates", caller: &covCli2RawCaller{err: errcode.New(errcode.CodePermissionDenied, "denied")}, wantErr: "denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := credentialBackend(context.Background(), tc.caller)
			if tc.caller.called != "credential.backend" {
				t.Fatalf("called method = %q", tc.caller.called)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.wantBackend {
				t.Fatalf("credentialBackend = %q, %v", got, err)
			}
		})
	}
}

func TestCovCli2ReadCredentialNeedsTerminal(t *testing.T) {
	e, _, _ := coverageCLIEnv("table", nil)
	if _, err := e.readCredential("password"); err == nil {
		t.Fatal("readCredential(password) succeeded without a terminal")
	}
	if _, err := e.readCredential("private_key"); err == nil {
		t.Fatal("readCredential(private_key) succeeded without a terminal")
	}
}

func TestCovCli2CredentialChangeValidation(t *testing.T) {
	// Missing args and non-terminal stdin are rejected before any daemon call.
	cases := []struct {
		name    string
		args    []string
		wantErr string
	}{
		{name: "arg count", args: []string{"credential", "add"}, wantErr: "accepts 1 arg"},
		{name: "invalid binding", args: []string{"credential", "add", "name"}, wantErr: "provide --target, --user"},
		{name: "invalid kind", args: []string{"credential", "add", "name", "--target", "host1", "--user", "ops", "--kind", "bogus"}, wantErr: "provide --target, --user"},
		{name: "requires terminal", args: []string{"credential", "add", "name", "--target", "host1", "--user", "ops"}, wantErr: "terminal"},
		{name: "delete requires terminal", args: []string{"credential", "delete", "name", "--target", "host1", "--user", "ops"}, wantErr: "terminal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := covCli2RunRoot(t, "", append([]string{"--data-dir", covCli2ShortDir(t)}, tc.args...)...)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				// Terminal errors come from the cred package without a terminal;
				// accept any message containing "terminal" case-insensitively.
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), "terminal") || !strings.Contains(strings.ToLower(tc.wantErr), "terminal") {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
			}
		})
	}
}

func TestCovCli2MCPCommandValidation(t *testing.T) {
	dir := covCli2ShortDir(t)
	cases := []struct {
		args    []string
		wantErr string
	}{
		{args: []string{"mcp", "serve", "--preset", "full", "--tool", "mssh_discover"}, wantErr: "requires --preset custom"},
		{args: []string{"mcp", "serve", "--preset", "custom"}, wantErr: "at least one tool"},
		{args: []string{"mcp", "serve", "--preset", "custom", "--tool", "not-a-tool"}, wantErr: "unknown tool"},
		{args: []string{"mcp", "serve", "--preset", "custom", "--tool", "mssh_discover", "--tool", "mssh_discover"}, wantErr: "duplicate tool"},
		{args: []string{"mcp", "serve", "extra"}, wantErr: "unknown command"},
		{args: []string{"mcp", "config", "--preset", "full", "--tool", "mssh_discover"}, wantErr: "requires --preset custom"},
		{args: []string{"mcp", "config", "--preset", "custom", "--tool", "mssh_discover", "--arg", "x"}, wantErr: "--tool cannot be combined with --arg"},
		{args: []string{"mcp", "config", "--client", "unknown-client"}, wantErr: "unknown"},
		{args: []string{"mcp", "config", "extra"}, wantErr: "unknown command"},
	}
	for _, tc := range cases {
		full := append([]string{"--data-dir", dir}, tc.args...)
		_, _, err := covCli2RunRoot(t, "", full...)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("%v: error = %v, want %q", tc.args, err, tc.wantErr)
		}
	}

	// A valid generic snippet, with and without a data dir, is printed.
	out, _, err := covCli2RunRoot(t, "", "mcp", "config")
	if err != nil || !strings.Contains(out, `"mcp"`) || !strings.Contains(out, `"serve"`) {
		t.Fatalf("mcp config output = %q, %v", out, err)
	}
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "mcp", "config", "--preset", "readonly", "--command", "/opt/mssh")
	if err != nil || !strings.Contains(out, "/opt/mssh") || !strings.Contains(out, dir) {
		t.Fatalf("mcp config --command output = %q, %v", out, err)
	}
	// Explicit --arg overrides the launch arguments.
	out, _, err = covCli2RunRoot(t, "", "mcp", "config", "--client", "generic", "--arg", "one", "--arg", "two")
	if err != nil || !strings.Contains(out, `"one"`) || !strings.Contains(out, `"two"`) {
		t.Fatalf("mcp config --arg output = %q, %v", out, err)
	}

	// A valid selection with no daemon running fails at the connection step.
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "mcp", "serve")
	if err == nil {
		t.Fatal("mcp serve succeeded without a daemon")
	}
}

func TestCovCli2DoctorChecks(t *testing.T) {
	dataDir := covCli2StartDaemon(t)
	out, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "doctor")
	if !strings.Contains(out, "protocol") || !strings.Contains(out, "tools") {
		t.Fatalf("doctor output = %q, err = %v", out, err)
	}
	if err != nil && !strings.Contains(err.Error(), "failing check") {
		t.Fatalf("unexpected doctor error: %v", err)
	}

	jsonOut, _, jsonErr := covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "json", "doctor")
	if !strings.Contains(jsonOut, `"checks"`) || !strings.Contains(jsonOut, `"ok"`) {
		t.Fatalf("doctor json output = %q, err = %v", jsonOut, jsonErr)
	}
	if (jsonErr == nil) != (err == nil) {
		t.Fatalf("text and json doctor conclusions differ: %v vs %v", err, jsonErr)
	}

	// Bad output format and broken configuration are rejected up front.
	if _, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "bogus", "doctor"); err == nil {
		t.Fatal("expected invalid output error")
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "config.yaml"), []byte("version: [broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, err = covCli2RunRoot(t, "", "--data-dir", bad, "doctor")
	if err == nil || !strings.Contains(err.Error(), "CONFIG_INVALID") {
		t.Fatalf("broken config error = %v", err)
	}
}

func TestCovCli2TUIRequiresTerminal(t *testing.T) {
	var be struct{ wire.Backend }
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(""), &out, &errOut, &be)
	root.SetArgs([]string{"tui"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "not a terminal") {
		t.Fatalf("tui error = %v", err)
	}

	// Without an injected backend and without a daemon, connection fails first.
	_, _, err = covCli2RunRoot(t, "", "--data-dir", covCli2ShortDir(t), "tui")
	if err == nil {
		t.Fatal("tui succeeded without a daemon")
	}
}

func TestCovCli2InitFunctions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	var out bytes.Buffer
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: dir}); err != nil {
		t.Fatalf("runInit: %v", err)
	}
	for _, want := range []string{"created " + filepath.Join(dir, "config.yaml"), "data directory: " + dir} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("init output = %q, missing %q", out.String(), want)
		}
	}
	for _, d := range initDirs {
		if info, err := os.Stat(filepath.Join(dir, d)); err != nil || !info.IsDir() {
			t.Fatalf("init dir %q: %v", d, err)
		}
	}
	cfg, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil || !strings.Contains(string(cfg), "language: zh-CN") {
		t.Fatalf("config.yaml = %q, %v", cfg, err)
	}

	// A second init refuses to touch an existing configuration.
	out.Reset()
	err = runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, dataDir: dir})
	if err == nil || !strings.Contains(err.Error(), "already contains a configuration") {
		t.Fatalf("second init error = %v", err)
	}
	if errcode.Code(err) != errcode.CodeConfigInvalid {
		t.Fatalf("second init code = %q", errcode.Code(err))
	}

	// Portable mode starts from a fresh directory and forces the file backend.
	portable := filepath.Join(t.TempDir(), "portable")
	out.Reset()
	if err := runInit(strings.NewReader(""), &out, initOptions{nonInteractive: true, portable: portable, dataDir: portable}); err != nil {
		t.Fatalf("portable init: %v", err)
	}
	if !strings.Contains(out.String(), "portable mode:") {
		t.Fatalf("portable output = %q", out.String())
	}
	cfg, err = os.ReadFile(filepath.Join(portable, "config.yaml"))
	if err != nil || !strings.Contains(string(cfg), "# Portable layout") || !strings.Contains(string(cfg), "backend: file") {
		t.Fatalf("portable config.yaml = %q, %v", cfg, err)
	}

	// askInit: valid answers, defaults, and an invalid mode.
	var prompt bytes.Buffer
	answers, err := askInit(strings.NewReader("en\noperations\n"), &prompt)
	if err != nil || answers.Language != "en" || answers.Mode != config.ModeOperations {
		t.Fatalf("askInit = %+v, %v", answers, err)
	}
	prompt.Reset()
	answers, err = askInit(strings.NewReader("\n\n"), &prompt)
	if err != nil || answers.Language != "zh-CN" || answers.Mode != config.ModeReadonly {
		t.Fatalf("askInit defaults = %+v, %v", answers, err)
	}
	_, err = askInit(strings.NewReader("zh-CN\nbogus\n"), &prompt)
	if err == nil || !strings.Contains(err.Error(), "unknown mode bogus") {
		t.Fatalf("askInit invalid mode error = %v", err)
	}

	// isTerminal only accepts character devices.
	if isTerminal(strings.NewReader("")) {
		t.Fatal("strings.Reader reported as terminal")
	}
	regular, err := os.CreateTemp(t.TempDir(), "file")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = regular.Close() })
	if isTerminal(regular) {
		t.Fatal("regular file reported as terminal")
	}
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = null.Close() })
	if !isTerminal(null) {
		t.Fatal("character device not reported as terminal")
	}
}

type covCli2ErrWriter struct{}

func (covCli2ErrWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestCovCli2ConfigErrorAndPrint(t *testing.T) {
	if err := configError(nil); err != nil {
		t.Fatalf("configError(nil) = %v", err)
	}
	plain := configError(errors.New("plain failure"))
	if errcode.Code(plain) != errcode.CodeConfigInvalid || !strings.Contains(plain.Error(), "plain failure") {
		t.Fatalf("configError(plain) = %v", plain)
	}
	ve := &config.ValidationError{Source: "config.yaml", Issues: []config.Issue{{Path: "hosts", Message: "bad host"}}}
	wrapped := configError(ve)
	if errcode.Code(wrapped) != errcode.CodeConfigInvalid || !strings.Contains(wrapped.Error(), "bad host") {
		t.Fatalf("configError(validation) = %v", wrapped)
	}

	cfg := config.Defaults()
	cfg.Language = "en"
	var out bytes.Buffer
	if err := printConfig(&out, "json", &cfg); err != nil || !strings.Contains(out.String(), `"language": "en"`) {
		t.Fatalf("printConfig json = %q, %v", out.String(), err)
	}
	out.Reset()
	if err := printConfig(&out, "table", &cfg); err != nil || !strings.Contains(out.String(), "language: en") {
		t.Fatalf("printConfig table = %q, %v", out.String(), err)
	}
	out.Reset()
	if err := printConfig(&out, "yaml", &cfg); err != nil || !strings.Contains(out.String(), "language: en") {
		t.Fatalf("printConfig yaml = %q, %v", out.String(), err)
	}
	if err := printConfig(covCli2ErrWriter{}, "json", &cfg); err == nil {
		t.Fatal("printConfig to failing writer succeeded")
	}
	if err := printConfig(covCli2ErrWriter{}, "table", &cfg); err == nil {
		t.Fatal("printConfig YAML to failing writer succeeded")
	}
}

func TestCovCli2LoaderAndImport(t *testing.T) {
	// --set values without '=' are rejected by loader().
	g := &globalFlags{sets: []string{"no-equals"}}
	if _, err := g.loader(); err == nil || !strings.Contains(err.Error(), "invalid --set") {
		t.Fatalf("loader error = %v", err)
	}
	g = &globalFlags{sets: []string{"config.language=en"}}
	if _, err := g.loader(); err != nil {
		t.Fatalf("loader valid error = %v", err)
	}

	dir := covCli2ShortDir(t)
	src := filepath.Join(t.TempDir(), "import.yaml")
	body := "version: 1\nhosts:\n  - name: imported\n    address: 10.0.0.9\n    credentials:\n      password: ${credential:prod}\n"
	if err := os.WriteFile(src, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	// Dry-run previews without writing.
	var out bytes.Buffer
	if err := runImport(&globalFlags{dataDir: dir}, &out, src, true); err != nil {
		t.Fatalf("runImport dry-run: %v", err)
	}
	if !strings.Contains(out.String(), "hosts: imported") || !strings.Contains(out.String(), "credential placeholder: ${credential:prod}") || !strings.Contains(out.String(), "dry-run: nothing written") {
		t.Fatalf("import preview = %q", out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, "config.yaml")); !os.IsNotExist(err) {
		t.Fatalf("dry-run wrote config.yaml: %v", err)
	}

	// Real import writes the user layer.
	out.Reset()
	if err := runImport(&globalFlags{dataDir: dir}, &out, src, false); err != nil {
		t.Fatalf("runImport: %v", err)
	}
	wantTarget := filepath.Join(dir, "config.yaml")
	if !strings.Contains(out.String(), "written: "+wantTarget) {
		t.Fatalf("import output = %q", out.String())
	}
	if data, err := os.ReadFile(wantTarget); err != nil || !strings.Contains(string(data), "imported") {
		t.Fatalf("config.yaml = %q, %v", data, err)
	}

	// Missing file and invalid content are reported without writing.
	if err := runImport(&globalFlags{dataDir: dir}, &out, filepath.Join(t.TempDir(), "missing.yaml"), true); err == nil || !strings.Contains(err.Error(), "cannot read") {
		t.Fatalf("missing import error = %v", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("version: 1\nbogus_key: true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runImport(&globalFlags{dataDir: dir}, &out, bad, true); err == nil || errcode.Code(err) != errcode.CodeConfigInvalid {
		t.Fatalf("invalid import error = %v", err)
	}
}

func TestCovCli2DecodeStrictHostYAML(t *testing.T) {
	type hostDoc struct {
		Name string `yaml:"name"`
	}
	var doc hostDoc
	if err := decodeStrictHostYAML([]byte("name: web\n"), &doc); err != nil || doc.Name != "web" {
		t.Fatalf("decode valid = %+v, %v", doc, err)
	}
	if err := decodeStrictHostYAML([]byte("name: web\nunknown: 1\n"), &doc); err == nil {
		t.Fatal("unknown field accepted")
	}
	if err := decodeStrictHostYAML([]byte("name: web\n---\nname: second\n"), &doc); err == nil || !strings.Contains(err.Error(), "single YAML document") {
		t.Fatalf("multi-document error = %v", err)
	}
	if err := decodeStrictHostYAML([]byte("name: [broken\n"), &doc); err == nil {
		t.Fatal("malformed YAML accepted")
	}
}
