package cli_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/cli"
	"mssh/internal/wire"
)

func TestShareExportPreviewAndApply(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), `version: 1
hosts:
  - name: app
    address: 10.0.0.5
    user: ops
    credentials:
      password: app-password
`)
		bundle := filepath.Join(t.TempDir(), "shared")
		code, out, errOut := run(t, "share", "export", "--output", bundle, "--kind", "dir")
		if code != 0 {
			t.Fatalf("export exit %d: %s", code, errOut)
		}
		if !strings.Contains(out, "no credentials") {
			t.Fatalf("export out = %q", out)
		}
		manifest, err := os.ReadFile(filepath.Join(bundle, "manifest.json"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(manifest), "mssh-share/v1") || !strings.Contains(string(manifest), "placeholder") {
			t.Fatalf("manifest = %s", manifest)
		}
		cfgBytes, _ := os.ReadFile(filepath.Join(bundle, "config.yaml"))
		if !strings.Contains(string(cfgBytes), "${credential:") {
			t.Fatalf("bundle config lacks placeholder:\n%s", cfgBytes)
		}
		code, out, errOut = run(t, "share", "preview", bundle)
		if code != 0 {
			t.Fatalf("preview exit %d: %s", code, errOut)
		}
		if !strings.Contains(out, "app") || !strings.Contains(out, "hosts: 1") {
			t.Fatalf("preview out = %q", out)
		}
		code, out, errOut = run(t, "share", "diff", bundle)
		if code != 0 {
			t.Fatalf("diff exit %d: %s", code, errOut)
		}
		if !strings.Contains(out, "changed 1") {
			t.Fatalf("diff out = %q", out)
		}
		// Import into a fresh data dir with --apply.
		fresh := t.TempDir()
		t.Setenv("MSSH_DATA_DIR", fresh)
		code, _, errOut = run(t, "share", "import", bundle)
		if code != 0 {
			t.Fatalf("import preview exit %d: %s", code, errOut)
		}
		if _, err := os.Stat(filepath.Join(fresh, "config.yaml")); err == nil {
			t.Fatal("import preview must not write the local config")
		}
		code, out, errOut = run(t, "share", "import", bundle, "--apply")
		if code != 0 {
			t.Fatalf("import apply exit %d: %s", code, errOut)
		}
		if !strings.Contains(out, "applied to") || !strings.Contains(out, "hosts: +1") {
			t.Fatalf("import out = %q", out)
		}
		written, err := os.ReadFile(filepath.Join(fresh, "config.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(written), "app") {
			t.Fatalf("merged config = %s", written)
		}
	})
}

type replFake struct {
	wire.Backend
	execs []wire.ExecRequest
}

func (f *replFake) Exec(_ context.Context, req wire.ExecRequest) (*wire.TaskInfo, error) {
	f.execs = append(f.execs, req)
	return &wire.TaskInfo{ID: "t1", Status: "succeeded"}, nil
}

func (f *replFake) TaskOutput(context.Context, string, wire.OutputSpec) (*wire.TaskOutput, error) {
	return &wire.TaskOutput{Bytes: []byte("linux\n")}, nil
}

func TestREPLCommandPiped(t *testing.T) {
	backend := &replFake{}
	var out, errOut bytes.Buffer
	root := cli.NewRootWithBackend(strings.NewReader("help\nuse host node\nuname -s\nuse local\nversion\nexit\n"), &out, &errOut, backend)
	root.SetArgs([]string{"repl", "--no-history"})
	if err := root.Execute(); err != nil {
		t.Fatalf("repl: %v\nstderr: %s", err, errOut.String())
	}
	got := out.String()
	if !strings.Contains(got, "Local commands") || !strings.Contains(got, "mssh") {
		t.Fatalf("repl output = %q", got)
	}
	if len(backend.execs) != 1 || backend.execs[0].Target != "node" || backend.execs[0].Command != "uname -s" {
		t.Fatalf("execs = %+v", backend.execs)
	}
}

func TestTUIRequiresTerminal(t *testing.T) {
	var out, errOut bytes.Buffer
	root := cli.NewRootWithBackend(strings.NewReader(""), &out, &errOut, &replFake{})
	root.SetArgs([]string{"tui"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "not a terminal") {
		t.Fatalf("err = %v", err)
	}
}

func TestCompletionContextsAndShells(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nhosts:\n  - name: node\n    address: 127.0.0.1\n    user: ops\n    allowed_users: [appuser, deploy]\n    aliases: [n1]\n")
		for _, shell := range []string{"zsh", "bash", "fish", "powershell"} {
			code, out, errOut := run(t, "completion", shell)
			if code != 0 || !strings.Contains(out, "mssh") {
				t.Errorf("completion %s: code=%d out=%d bytes err=%q", shell, code, len(out), errOut)
			}
		}
		code, out, errOut := run(t, "__complete", "connect", "node", "--user", "")
		if code != 0 {
			t.Fatalf("completion context failed: %d %q", code, errOut)
		}
		for _, want := range []string{"appuser", "deploy", "ops"} {
			if !strings.Contains(out, want) {
				t.Errorf("user completion missing %q: %q", want, out)
			}
		}
	})
}
