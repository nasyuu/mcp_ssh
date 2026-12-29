package cli_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/cli"
)

func run(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := cli.Execute(args, strings.NewReader(""), &out, &errOut)
	return code, out.String(), errOut.String()
}

func withDataDir(t *testing.T, fn func(dir string)) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MSSH_DATA_DIR", dir)
	fn(dir)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := run(t, "version")
	if code != 0 || !strings.Contains(out, "mssh") || !strings.Contains(out, cli.Version) {
		t.Fatalf("code=%d out=%q", code, out)
	}
}

func TestConfigExportJsonAndValidate(t *testing.T) {
	withDataDir(t, func(_ string) {
		code, out, _ := run(t, "config", "export", "--output", "json")
		if code != 0 {
			t.Fatalf("export exit %d", code)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatalf("export is not JSON: %v\n%s", err, out)
		}
		if doc["version"] != float64(1) {
			t.Errorf("version: %v", doc["version"])
		}
		if code, _, errOut := run(t, "config", "validate"); code != 0 {
			t.Fatalf("validate exit %d: %s", code, errOut)
		}
	})
}

func TestConfigValidateReportsBrokenFileWithExitCode3(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nmode: nope\n")
		code, _, errOut := run(t, "config", "validate")
		if code != 3 {
			t.Fatalf("exit %d, want 3 (CONFIG_INVALID)", code)
		}
		if !strings.Contains(errOut, "config.yaml") || !strings.Contains(errOut, "mode") {
			t.Errorf("diagnostic must name the file and the field: %q", errOut)
		}
	})
}

func TestSetFlagOverlaysConfigForOneInvocation(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nmode: debug\n")
		code, out, _ := run(t, "--set", "mode=operations", "config", "show", "--output", "json")
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		var doc map[string]any
		if err := json.Unmarshal([]byte(out), &doc); err != nil {
			t.Fatal(err)
		}
		if doc["mode"] != "operations" {
			t.Errorf("overlay not applied: %v", doc["mode"])
		}
		// The overlay is per invocation; the file is untouched.
		code, out, _ = run(t, "config", "show", "--output", "json")
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		_ = json.Unmarshal([]byte(out), &doc)
		if doc["mode"] != "debug" {
			t.Errorf("overlay leaked into the configuration: %v", doc["mode"])
		}
	})
}

func TestConfigShowOutputsYamlByDefault(t *testing.T) {
	withDataDir(t, func(_ string) {
		code, out, _ := run(t, "config", "show")
		if code != 0 || !strings.Contains(out, "mode: readonly") {
			t.Fatalf("code=%d out=%q", code, out)
		}
	})
}

func TestConfigSourcesListsLayers(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nlanguage: en\n")
		code, out, errOut := run(t, "config", "sources")
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errOut)
		}
		for _, want := range []string{"builtin", "user", "config.yaml"} {
			if !strings.Contains(out, want) {
				t.Errorf("sources output lacks %q:\n%s", want, out)
			}
		}
	})
}

func TestConfigSchemaIsDraft2020(t *testing.T) {
	withDataDir(t, func(string) {
		code, out, _ := run(t, "config", "schema")
		if code != 0 {
			t.Fatalf("exit %d", code)
		}
		if !strings.Contains(out, `"https://json-schema.org/draft/2020-12/schema"`) || !strings.Contains(out, `"version"`) {
			t.Errorf("unexpected schema output: %.200s", out)
		}
	})
}

func TestConfigImportWritesUserConfigAndListsPlaceholders(t *testing.T) {
	withDataDir(t, func(dir string) {
		src := filepath.Join(t.TempDir(), "team.yaml")
		writeFile(t, src, "version: 1\nhosts:\n  - name: web1\n    address: 10.0.0.10\n    credentials:\n      password: ${credential:prod-web}\n")
		code, out, errOut := run(t, "config", "import", src, "--dry-run")
		if code != 0 {
			t.Fatalf("dry-run exit %d: %s", code, errOut)
		}
		if !strings.Contains(out, "prod-web") || !strings.Contains(out, "web1") {
			t.Errorf("dry-run preview must list hosts and placeholders: %s", out)
		}
		if _, err := os.Stat(filepath.Join(dir, "config.yaml")); !os.IsNotExist(err) {
			t.Fatal("dry-run must not write the user config")
		}
		code, _, errOut = run(t, "config", "import", src)
		if code != 0 {
			t.Fatalf("import exit %d: %s", code, errOut)
		}
		data, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
		if err != nil || !strings.Contains(string(data), "web1") {
			t.Fatalf("import did not write the user config: %v %s", err, data)
		}
	})
}

func TestInitNonInteractiveCreatesPortableLayout(t *testing.T) {
	t.Setenv("MSSH_DATA_DIR", "")
	portable := filepath.Join(t.TempDir(), "portable")
	code, out, errOut := run(t, "init", "--non-interactive", "--portable", portable)
	if code != 0 {
		t.Fatalf("init exit %d: %s", code, errOut)
	}
	data, err := os.ReadFile(filepath.Join(portable, "config.yaml"))
	if err != nil || !strings.Contains(string(data), "version: 1") {
		t.Fatalf("portable config missing: %v %s", err, data)
	}
	for _, d := range []string{"hosts", "profiles", "policies", "logs"} {
		if fi, err := os.Stat(filepath.Join(portable, d)); err != nil || !fi.IsDir() {
			t.Errorf("missing directory %s: %v", d, err)
		}
	}
	if !strings.Contains(out, portable) {
		t.Errorf("init must print where the configuration was created: %s", out)
	}
}

func TestUnknownCommandAndBadFlagAreInvalidArguments(t *testing.T) {
	if code, _, _ := run(t, "frobnicate"); code != 2 {
		t.Errorf("unknown command exit %d, want 2", code)
	}
	if code, _, errOut := run(t, "config", "show", "--output", "xml"); code != 2 || !strings.Contains(errOut, "output") {
		t.Errorf("bad --output exit %d err %q, want 2 naming the flag", code, errOut)
	}
}

func TestOutputStrictlySeparated(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nmode: nope\n")
		code, out, errOut := run(t, "config", "show")
		if code == 0 || out != "" || errOut == "" {
			t.Fatalf("errors must go to stderr only: code=%d out=%q err=%q", code, out, errOut)
		}
	})
}

func TestInteractiveExecAndTaskInputFlags(t *testing.T) {
	code, out, errOut := run(t, "exec", "--help")
	if code != 0 {
		t.Fatalf("exec --help exit %d: %s", code, errOut)
	}
	for _, flag := range []string{"--input-pattern", "--complete-pattern", "--interactive"} {
		if !strings.Contains(out, flag) {
			t.Errorf("exec --help missing %s", flag)
		}
	}
	code, out, errOut = run(t, "task", "input", "--help")
	if code != 0 {
		t.Fatalf("task input --help exit %d: %s", code, errOut)
	}
	if !strings.Contains(out, "--secret") || !strings.Contains(out, "waiting for interactive input") {
		t.Errorf("task input --help = %q", out)
	}
}

func TestMCPServeDefaultPreset(t *testing.T) {
	code, out, stderr := run(t, "mcp", "serve", "--help")
	if code != 0 || !strings.Contains(out, `(default "debug")`) {
		t.Fatalf("serve must default to debug: %d %s %s", code, out, stderr)
	}
}

func TestCustomToolSelection(t *testing.T) {
	code, out, stderr := run(t, "mcp", "config", "--client", "codex", "--preset", "custom", "--tool", "mssh_discover", "--tool", "mssh_task")
	if code != 0 || !strings.Contains(out, `"--preset", "custom", "--tool", "mssh_discover", "--tool", "mssh_task"`) {
		t.Errorf("custom config = %q %q", out, stderr)
	}
	for _, args := range [][]string{
		{"--preset", "custom"},
		{"--preset", "custom", "--tool", "unknown"},
		{"--tool", "mssh_task"},
		{"--preset", "custom", "--tool", "mssh_task", "--tool", "mssh_task"},
	} {
		for _, command := range []string{"serve", "config"} {
			code, out, stderr := run(t, append([]string{"--data-dir", t.TempDir(), "mcp", command}, args...)...)
			if code == 0 || out != "" || !strings.Contains(stderr, "tool") {
				t.Errorf("%s %v: %d %q %q", command, args, code, out, stderr)
			}
		}
	}
}

func TestCredentialAddRejectsPipe(t *testing.T) {
	code, _, stderr := run(t, "credential", "add", "spare", "--target", "node", "--user", "ops")
	if code == 0 || !strings.Contains(stderr, "terminal") {
		t.Fatalf("need terminal: %s", stderr)
	}
}
