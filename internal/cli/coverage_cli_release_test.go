package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/release"
)

func runReleaseCmd(t *testing.T, format, dataDir string, build func(*env) *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: format, dataDir: dataDir}, strings.NewReader(""), &out, &errOut, &fileCoverageBackend{})
	cmd := build(e)
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func writeReleaseManifest(t *testing.T, dir, version string, artifacts []release.Artifact) {
	t.Helper()
	m := release.Manifest{Format: release.FormatVersion, Version: version, Artifacts: artifacts}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, release.ManifestName), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageCLIBackupCommands(t *testing.T) {
	dataDir := t.TempDir()
	// create text and json.
	out, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "create", "--kind", "full", "--dir", filepath.Join(dataDir, "out"))
	if err != nil {
		t.Fatalf("backup create: %v", err)
	}
	if !strings.Contains(out, "backup created: ") {
		t.Fatalf("backup create output = %q", out)
	}
	var archive string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "backup created: ") {
			archive = strings.TrimPrefix(line, "backup created: ")
			if i := strings.LastIndex(archive, " ("); i > 0 {
				archive = archive[:i]
			}
		}
	}
	if archive == "" {
		t.Fatalf("no archive path in %q", out)
	}

	out, _, err = runReleaseCmd(t, "json", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "create", "--dir", filepath.Join(dataDir, "out2"))
	if err != nil || !strings.Contains(out, `"kind": "full"`) {
		t.Fatalf("backup create json out=%q err=%v", out, err)
	}
	// Unknown kind is rejected by backup.ParseKind.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "create", "--kind", "bogus"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("backup create bad kind error = %v", err)
	}

	// list text and json.
	out, _, err = runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "list", "--dir", filepath.Dir(archive))
	if err != nil || !strings.Contains(out, "files") {
		t.Fatalf("backup list out=%q err=%v", out, err)
	}
	out, _, err = runReleaseCmd(t, "json", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "list", "--dir", filepath.Dir(archive))
	if err != nil || !strings.Contains(out, `"path"`) {
		t.Fatalf("backup list json out=%q err=%v", out, err)
	}
	// list with default directory (none yet) returns an empty list.
	out, _, err = runReleaseCmd(t, "text", t.TempDir(), func(e *env) *cobra.Command { return e.newBackupCmd() }, "list")
	if err != nil || out != "" {
		t.Fatalf("backup list empty out=%q err=%v", out, err)
	}
	// list on a non-directory path returns an error.
	badDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(badDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "list", "--dir", badDir); err == nil {
		t.Fatal("backup list on a file should fail")
	}

	// verify text and json.
	out, _, err = runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "verify", archive)
	if err != nil || !strings.Contains(out, "verified full backup") {
		t.Fatalf("backup verify out=%q err=%v", out, err)
	}
	out, _, err = runReleaseCmd(t, "json", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "verify", archive)
	if err != nil || !strings.Contains(out, `"format": 1`) {
		t.Fatalf("backup verify json out=%q err=%v", out, err)
	}
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "verify", filepath.Join(t.TempDir(), "missing.tar.gz")); err == nil {
		t.Fatal("backup verify missing archive should fail")
	}

	// restore requires --yes.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "restore", archive); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("backup restore without --yes error = %v", err)
	}
	restoreDir := t.TempDir()
	out, _, err = runReleaseCmd(t, "text", restoreDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "restore", archive, "--yes")
	if err != nil || !strings.Contains(out, "restored full backup") {
		t.Fatalf("backup restore out=%q err=%v", out, err)
	}
	out, _, err = runReleaseCmd(t, "json", restoreDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "restore", archive, "--yes")
	if err != nil || !strings.Contains(out, `"snapshot"`) {
		t.Fatalf("backup restore json out=%q err=%v", out, err)
	}
	if _, _, err := runReleaseCmd(t, "text", restoreDir, func(e *env) *cobra.Command { return e.newBackupCmd() }, "restore", filepath.Join(t.TempDir(), "missing.tar.gz"), "--yes"); err == nil {
		t.Fatal("backup restore missing archive should fail")
	}
}

func TestCoverageCLIMigrateCommands(t *testing.T) {
	dataDir := t.TempDir()
	out, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newMigrateCmd() }, "preview")
	if err != nil || !strings.Contains(out, "config: version") || !strings.Contains(out, "migration required:") {
		t.Fatalf("migrate preview out=%q err=%v", out, err)
	}
	out, _, err = runReleaseCmd(t, "json", dataDir, func(e *env) *cobra.Command { return e.newMigrateCmd() }, "preview")
	if err != nil || !strings.Contains(out, `"data_dir"`) {
		t.Fatalf("migrate preview json out=%q err=%v", out, err)
	}
	// apply with nothing pending reports no migrations in text and json.
	out, _, err = runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newMigrateCmd() }, "apply")
	if err != nil || !strings.Contains(out, "no migrations required") {
		t.Fatalf("migrate apply out=%q err=%v", out, err)
	}
	out, _, err = runReleaseCmd(t, "json", dataDir, func(e *env) *cobra.Command { return e.newMigrateCmd() }, "apply")
	if err != nil || !strings.Contains(out, `"applied": false`) {
		t.Fatalf("migrate apply json out=%q err=%v", out, err)
	}
	// A malformed config.yaml surfaces a preview error.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, "config.yaml"), []byte("version: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runReleaseCmd(t, "text", badDir, func(e *env) *cobra.Command { return e.newMigrateCmd() }, "preview"); err == nil {
		t.Fatal("migrate preview malformed config should fail")
	}
}

func TestCoverageCLIUpdateValidationAndRollback(t *testing.T) {
	dataDir := t.TempDir()
	installDir := t.TempDir()
	// Neither --from nor --url.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newUpdateCmd() }, "--install-dir", installDir); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("update without source error = %v", err)
	}
	// Both --from and --url.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newUpdateCmd() }, "--install-dir", installDir, "--from", installDir, "--url", "https://example.invalid/release"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("update with both sources error = %v", err)
	}
	// Rollback with no recorded upgrade.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newUpdateCmd() }, "--install-dir", installDir, "--rollback"); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("update rollback without state error = %v", err)
	}
	// --from pointing to a directory without a manifest.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newUpdateCmd() }, "--install-dir", installDir, "--from", t.TempDir()); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("update missing manifest error = %v", err)
	}
	// Default install dir is the directory of the running test binary; the
	// missing manifest error must still be returned before any install work.
	if _, _, err := runReleaseCmd(t, "text", dataDir, func(e *env) *cobra.Command { return e.newUpdateCmd() }, "--from", t.TempDir()); err == nil {
		t.Fatal("update default install dir missing manifest should fail")
	}
}

func TestCoverageCLIFindArchive(t *testing.T) {
	dir := t.TempDir()
	if _, err := findArchive(dir); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("findArchive missing manifest error = %v", err)
	}
	writeReleaseManifest(t, dir, "9.9.9", []release.Artifact{{Name: "other-pkg.tar.gz", OS: "plan9", Arch: "mips", Kind: "archive"}})
	if _, err := findArchive(dir); err == nil || !strings.Contains(err.Error(), "has no package for") {
		t.Fatalf("findArchive no matching platform error = %v", err)
	}
	name := "mssh-pkg.tar.gz"
	writeReleaseManifest(t, dir, "9.9.9", []release.Artifact{{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Kind: "archive"}})
	if _, err := findArchive(dir); err == nil || !strings.Contains(err.Error(), "is missing") {
		t.Fatalf("findArchive missing package error = %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("pkg"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := findArchive(dir)
	if err != nil || got != filepath.Join(dir, name) {
		t.Fatalf("findArchive got=%q err=%v", got, err)
	}
}

func TestCoverageCLIFetchRelease(t *testing.T) {
	// Invalid URLs and insecure non-loopback URLs are rejected before any network use.
	if err := fetchRelease(t.Context(), "not a url", t.TempDir(), false); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid URL error = %v", err)
	}
	if err := fetchRelease(t.Context(), "http://example.com/release", t.TempDir(), false); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("insecure non-loopback URL error = %v", err)
	}

	name := "mssh-pkg.tar.gz"
	pkg := []byte("package-bytes")
	dir := t.TempDir()
	writeReleaseManifest(t, dir, "9.9.9", []release.Artifact{{Name: name, OS: runtime.GOOS, Arch: runtime.GOARCH, Kind: "archive"}})
	manifest, err := os.ReadFile(filepath.Join(dir, release.ManifestName))
	if err != nil {
		t.Fatal(err)
	}
	handler := http.NewServeMux()
	handler.HandleFunc("/release/manifest.json", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(manifest) })
	handler.HandleFunc("/release/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("checksums\n")) })
	handler.HandleFunc("/release/"+name, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(pkg) })
	srv := httptest.NewServer(handler)
	defer srv.Close()

	dst := t.TempDir()
	if err := fetchRelease(t.Context(), srv.URL+"/release", dst, false); err != nil {
		t.Fatalf("fetchRelease loopback: %v", err)
	}
	for _, want := range []string{release.ManifestName, release.ChecksumsName, name} {
		if _, err := os.Stat(filepath.Join(dst, want)); err != nil {
			t.Fatalf("downloaded %s: %v", want, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dst, name))
	if err != nil || string(got) != string(pkg) {
		t.Fatalf("downloaded package = %q, err = %v", got, err)
	}
	// A loopback http URL is allowed even without --allow-insecure.
	if err := fetchRelease(t.Context(), srv.URL+"/release/", t.TempDir(), false); err != nil {
		t.Fatalf("fetchRelease trailing slash: %v", err)
	}

	// Required metadata returning a non-200 status fails.
	badNamed := http.NewServeMux()
	badNamed.HandleFunc("/release/manifest.json", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(manifest) })
	badNamed.HandleFunc("/release/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "no", http.StatusInternalServerError) })
	srv2 := httptest.NewServer(badNamed)
	defer srv2.Close()
	if err := fetchRelease(t.Context(), srv2.URL+"/release", t.TempDir(), false); err == nil || errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("fetchRelease HTTP error = %v", err)
	}

	// Downloaded manifest without this platform returns an error.
	noPkg := http.NewServeMux()
	noPkg.HandleFunc("/release/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"format":1,"version":"9.9.9","artifacts":[{"name":"other.tar.gz","os":"plan9","arch":"mips"}]}`))
	})
	noPkg.HandleFunc("/release/SHA256SUMS", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("checksums")) })
	srv3 := httptest.NewServer(noPkg)
	defer srv3.Close()
	if err := fetchRelease(t.Context(), srv3.URL+"/release", t.TempDir(), false); err == nil || !strings.Contains(err.Error(), "has no package for") {
		t.Fatalf("fetchRelease no platform error = %v", err)
	}

	// A server that cannot be reached returns an error for the first fetch.
	if err := fetchRelease(t.Context(), "http://127.0.0.1:1/release", t.TempDir(), false); err == nil || errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("fetchRelease unreachable error = %v", err)
	}
}
