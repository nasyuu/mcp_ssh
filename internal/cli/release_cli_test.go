package cli_test

import (
	"archive/tar"
	"compress/gzip"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/backup"
	"mssh/internal/cli"
	"mssh/internal/release"
)

func TestBackupMigrateCLI(t *testing.T) {
	withDataDir(t, func(dir string) {
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nmode: operations\n")
		writeFile(t, filepath.Join(dir, "state.db"), "")
		code, out, errOut := run(t, "--output", "json", "backup", "create", "--kind", "full")
		if code != 0 {
			t.Fatalf("backup create: %d %s", code, errOut)
		}
		var res backup.Result
		if err := json.Unmarshal([]byte(out), &res); err != nil {
			t.Fatalf("backup create output: %v %s", err, out)
		}
		if _, err := os.Stat(res.Path); err != nil {
			t.Fatalf("archive missing: %v", err)
		}
		if code, _, errOut := run(t, "backup", "verify", res.Path); code != 0 {
			t.Fatalf("backup verify: %d %s", code, errOut)
		}
		if code, out, _ := run(t, "--output", "json", "backup", "list"); code != 0 || !strings.Contains(out, filepath.Base(res.Path)) {
			t.Fatalf("backup list: %d %s", code, out)
		}
		// Restoring requires explicit confirmation.
		if code, _, _ := run(t, "backup", "restore", res.Path); code == 0 {
			t.Fatal("restore without --yes succeeded")
		}
		writeFile(t, filepath.Join(dir, "config.yaml"), "version: 1\nmode: debug\n")
		if code, _, errOut := run(t, "backup", "restore", "--yes", res.Path); code != 0 {
			t.Fatalf("backup restore: %d %s", code, errOut)
		}
		data, _ := os.ReadFile(filepath.Join(dir, "config.yaml"))
		if !strings.Contains(string(data), "mode: operations") {
			t.Fatalf("config not restored: %s", data)
		}

		// Migration preview reports pending migrations; apply needs --yes.
		code, out, errOut = run(t, "--output", "json", "migrate", "preview")
		if code != 0 {
			t.Fatalf("migrate preview: %d %s", code, errOut)
		}
		var plan map[string]any
		if err := json.Unmarshal([]byte(out), &plan); err != nil || plan["needs_migration"] != true {
			t.Fatalf("unexpected plan: %s %v", out, err)
		}
		if code, _, _ := run(t, "migrate", "apply"); code == 0 {
			t.Fatal("migrate apply without --yes succeeded")
		}
		if code, out, errOut := run(t, "migrate", "apply", "--yes"); code != 0 || !strings.Contains(out, "migrations applied") {
			t.Fatalf("migrate apply: %d %s %s", code, out, errOut)
		}
		if code, out, _ := run(t, "migrate", "apply", "--yes"); code != 0 || !strings.Contains(out, "no migrations required") {
			t.Fatalf("second migrate apply: %d %s", code, out)
		}
	})
}

func TestPortableInitUsesFileCredentialStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "portable")
	code, out, errOut := run(t, "init", "--non-interactive", "--portable", dir)
	if code != 0 {
		t.Fatalf("init: %d %s %s", code, out, errOut)
	}
	data, err := os.ReadFile(filepath.Join(dir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "backend: file") {
		t.Fatalf("portable config does not use the file credential store:\n%s", data)
	}
}

func makeCLIRelease(t *testing.T, version, script string) string {
	t.Helper()
	dir := t.TempDir()
	name := "mssh_" + version + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte(script)
	if err := tw.WriteHeader(&tar.Header{Name: "mssh", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	m, err := release.BuildManifest(dir, version, "test", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := release.WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := release.WriteChecksums(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestUpdateCLIOfflineUpgradeAndRollback(t *testing.T) {
	oldScript := "#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"mssh " + cli.Version + "\"; exit 0; fi\nexit 1\n"
	newScript := "#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"mssh 9.9.9\"; exit 0; fi\nexit 1\n"
	installDir := t.TempDir()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, "mssh"), []byte(oldScript), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dataDir, "config.yaml"), "version: 1\n")
	rel := makeCLIRelease(t, "9.9.9", newScript)
	t.Setenv("MSSH_DATA_DIR", dataDir)
	if code, _, _ := run(t, "update", "--from", rel, "--install-dir", installDir); code == 0 {
		t.Fatal("unsigned update without --allow-unsigned must fail")
	}
	if code, out, errOut := run(t, "update", "--from", rel, "--install-dir", installDir, "--allow-unsigned"); code != 0 {
		t.Fatalf("update: %d %s %s", code, out, errOut)
	}
	cur, _ := os.ReadFile(filepath.Join(installDir, "mssh"))
	if !strings.Contains(string(cur), "mssh 9.9.9") {
		t.Fatalf("binary not upgraded: %q", cur)
	}
	if code, out, errOut := run(t, "update", "--rollback", "--install-dir", installDir); code != 0 {
		t.Fatalf("rollback: %d %s %s", code, out, errOut)
	}
	cur, _ = os.ReadFile(filepath.Join(installDir, "mssh"))
	if !strings.Contains(string(cur), "mssh "+cli.Version) {
		t.Fatalf("binary not rolled back: %q", cur)
	}
	if code, _, _ := run(t, "update", "--from", rel, "--install-dir", installDir, "--url", "http://127.0.0.1:1"); code == 0 {
		t.Fatal("update accepted both --from and --url")
	}
}

func TestMCPSkillsCLI(t *testing.T) {
	code, out, _ := run(t, "mcp", "skills", "list")
	if code != 0 || !strings.Contains(out, "mssh-k8s-diagnosis") || !strings.Contains(out, "mssh-log-analysis") {
		t.Fatalf("skills list: %d %q", code, out)
	}
	if code, out, _ := run(t, "mcp", "skills", "show", "mssh"); code != 0 || !strings.Contains(out, "MSSH") {
		t.Fatalf("skills show: %d %q", code, out)
	}
	withDataDir(t, func(dir string) {
		code, out, errOut := run(t, "mcp", "skills", "install")
		if code != 0 {
			t.Fatalf("skills install: %d %s", code, errOut)
		}
		if !strings.Contains(out, filepath.Join(dir, "skills", "mssh", "SKILL.md")) {
			t.Fatalf("unexpected output: %s", out)
		}
		if _, err := os.Stat(filepath.Join(dir, "skills", "mssh-k8s-diagnosis", "SKILL.md")); err != nil {
			t.Fatalf("skill not written: %v", err)
		}
	})
}
