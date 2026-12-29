package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"mssh/internal/release"
)

func covCli2ReleaseManifest(version string, platforms ...string) []byte {
	artifacts := make([]release.Artifact, 0, len(platforms))
	for _, p := range platforms {
		parts := strings.SplitN(p, "/", 2)
		artifacts = append(artifacts, release.Artifact{Name: "mssh-" + parts[0] + "-" + parts[1] + ".tar.gz", OS: parts[0], Arch: parts[1]})
	}
	b, _ := json.Marshal(release.Manifest{Format: release.FormatVersion, Version: version, Artifacts: artifacts})
	return b
}

func TestCovCli2FetchReleaseURLValidation(t *testing.T) {
	good := func(base string, allowInsecure bool) error {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // cancelled before any network I/O for invalid-URL cases
		return fetchRelease(ctx, base, dir, allowInsecure)
	}
	for _, base := range []string{"://bad", "example.com/release", "https://"} {
		err := good(base, true)
		if err == nil || !strings.Contains(err.Error(), "invalid release URL") {
			t.Fatalf("fetchRelease(%q) error = %v", base, err)
		}
	}
	err := good("http://example.com/release", false)
	if err == nil || !strings.Contains(err.Error(), "must use https") {
		t.Fatalf("non-https remote error = %v", err)
	}
	// Loopback HTTP is allowed without --allow-insecure; the cancelled context
	// makes the request fail with a download error rather than an HTTP error.
	err = good("http://127.0.0.1:1", false)
	if err == nil || !strings.Contains(err.Error(), "download manifest.json failed") {
		t.Fatalf("loopback http error = %v", err)
	}
}

func TestCovCli2FetchReleaseServer(t *testing.T) {
	platformPkg := "mssh-" + runtime.GOOS + "-" + runtime.GOARCH + ".tar.gz"
	manifest := covCli2ReleaseManifest("1.2.3", runtime.GOOS+"/"+runtime.GOARCH, "plan9/mips")
	files := map[string]string{
		release.ManifestName:  string(manifest),
		release.ChecksumsName: "deadbeef  " + platformPkg + "\n",
		platformPkg:           "package-bytes",
		release.SignatureName: "signature-bytes",
	}
	statusOverrides := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if code, ok := statusOverrides[name]; ok {
			w.WriteHeader(code)
			return
		}
		body, ok := files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()

	// Success with signature present.
	dir := t.TempDir()
	if err := fetchRelease(context.Background(), srv.URL, dir, false); err != nil {
		t.Fatalf("fetchRelease: %v", err)
	}
	for name, want := range map[string]string{release.ManifestName: string(manifest), release.ChecksumsName: files[release.ChecksumsName], platformPkg: "package-bytes", release.SignatureName: "signature-bytes"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != want {
			t.Fatalf("fetched %s = %q, %v", name, data, err)
		}
	}
	if info, err := os.Stat(filepath.Join(dir, platformPkg)); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("package mode = %v, %v", info, err)
	}

	// Missing optional signature is accepted.
	delete(files, release.SignatureName)
	dir = t.TempDir()
	if err := fetchRelease(context.Background(), srv.URL+"/", dir, true); err != nil {
		t.Fatalf("fetchRelease without signature: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, release.SignatureName)); !os.IsNotExist(err) {
		t.Fatalf("absent signature should not be written: %v", err)
	}
	files[release.SignatureName] = "signature-bytes"

	// Manifest and checksum HTTP failures.
	for _, tc := range []struct {
		name    string
		file    string
		code    int
		wantErr string
	}{
		{name: "manifest 500", file: release.ManifestName, code: 500, wantErr: "download manifest.json: HTTP 500"},
		{name: "checksums 404", file: release.ChecksumsName, code: 404, wantErr: "download SHA256SUMS: HTTP 404"},
		{name: "signature 500", file: release.SignatureName, code: 500, wantErr: "download manifest.json.sig: HTTP 500"},
		{name: "package 404", file: platformPkg, code: 404, wantErr: "download " + platformPkg + ": HTTP 404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			statusOverrides[tc.file] = tc.code
			defer delete(statusOverrides, tc.file)
			err := fetchRelease(context.Background(), srv.URL, t.TempDir(), false)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
		})
	}

	// Malformed manifest received over HTTP.
	origManifest := files[release.ManifestName]
	files[release.ManifestName] = "{not json"
	err := fetchRelease(context.Background(), srv.URL, t.TempDir(), false)
	if err == nil || !strings.Contains(err.Error(), "invalid release manifest") {
		t.Fatalf("malformed manifest error = %v", err)
	}
	// Manifest without a package for this platform.
	files[release.ManifestName] = string(covCli2ReleaseManifest("1.2.3", "plan9/mips"))
	err = fetchRelease(context.Background(), srv.URL, t.TempDir(), false)
	if err == nil || !strings.Contains(err.Error(), "has no package for "+runtime.GOOS+"/"+runtime.GOARCH) {
		t.Fatalf("missing platform error = %v", err)
	}
	files[release.ManifestName] = origManifest

	// Unwritable destination directory.
	if err := fetchRelease(context.Background(), srv.URL, filepath.Join(t.TempDir(), "missing", "dir"), false); err == nil {
		t.Fatal("fetchRelease into missing dir succeeded")
	}

	// Network failure after closing the server.
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	err = fetchRelease(context.Background(), closedURL, t.TempDir(), false)
	if err == nil || !strings.Contains(err.Error(), "download manifest.json failed") {
		t.Fatalf("closed server error = %v", err)
	}
}

func TestCovCli2UpdateCommand(t *testing.T) {
	dir := covCli2ShortDir(t)

	// Neither or both sources are rejected.
	_, _, err := covCli2RunRoot(t, "", "--data-dir", dir, "update", "--install-dir", dir)
	if err == nil || !strings.Contains(err.Error(), "specify exactly one of --from <release-dir> or --url <release-url>") {
		t.Fatalf("missing source error = %v", err)
	}
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "update", "--from", dir, "--url", "http://127.0.0.1:1", "--install-dir", dir)
	if err == nil || !strings.Contains(err.Error(), "specify exactly one") {
		t.Fatalf("both sources error = %v", err)
	}

	// A URL that fails to fetch reports the fetch error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusBadGateway)
	}))
	defer srv.Close()
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "update", "--url", srv.URL, "--install-dir", dir)
	if err == nil || !strings.Contains(err.Error(), "HTTP 502") {
		t.Fatalf("update from bad url error = %v", err)
	}

	// A local directory without a manifest fails with a coded error.
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "update", "--from", t.TempDir(), "--install-dir", dir)
	if err == nil || !strings.Contains(err.Error(), "cannot read release manifest") {
		t.Fatalf("update from empty dir error = %v", err)
	}

	// Rollback without prior upgrade state fails cleanly.
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dir, "update", "--rollback", "--install-dir", t.TempDir())
	if err == nil {
		t.Fatal("rollback without saved state succeeded")
	}
}

func TestCovCli2BackupAndMigrateCommands(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte("version: 1\nmode: readonly\ncredential_store:\n  backend: file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	outDir := t.TempDir()

	// Argument and confirmation errors.
	_, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "create", "--kind", "bogus", "--dir", outDir)
	if err == nil || !strings.Contains(err.Error(), "unknown backup kind") {
		t.Fatalf("invalid kind error = %v", err)
	}
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "restore", filepath.Join(outDir, "missing.tar.gz"))
	if err == nil || !strings.Contains(err.Error(), "pass --yes") {
		t.Fatalf("restore without --yes error = %v", err)
	}
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "verify", filepath.Join(outDir, "missing.tar.gz"))
	if err == nil {
		t.Fatal("verify of missing archive succeeded")
	}
	_, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "restore", filepath.Join(outDir, "missing.tar.gz"), "--yes")
	if err == nil {
		t.Fatal("restore of missing archive succeeded")
	}

	// JSON create.
	out, _, err := covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "json", "backup", "create", "--kind", "config", "--dir", outDir)
	if err != nil {
		t.Fatalf("backup create: %v", err)
	}
	var created struct {
		Path  string `json:"path"`
		Files int    `json:"files"`
	}
	if err := json.Unmarshal([]byte(out), &created); err != nil || created.Path == "" || created.Files == 0 {
		t.Fatalf("backup create json = %q, %v", out, err)
	}

	// Text list and verify.
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "list", "--dir", outDir)
	if err != nil || !strings.Contains(out, "config") {
		t.Fatalf("backup list = %q, %v", out, err)
	}
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "backup", "verify", created.Path)
	if err != nil || !strings.Contains(out, "verified config backup") {
		t.Fatalf("backup verify = %q, %v", out, err)
	}
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "json", "backup", "verify", created.Path)
	if err != nil || !strings.Contains(out, `"files"`) {
		t.Fatalf("backup verify json = %q, %v", out, err)
	}

	// Restore into a separate data directory with confirmation.
	restoreDir := t.TempDir()
	out, _, err = covCli2RunRoot(t, "", "--data-dir", restoreDir, "backup", "restore", created.Path, "--yes")
	if err != nil || !strings.Contains(out, "restored config backup") || !strings.Contains(out, "pre-restore snapshot") {
		t.Fatalf("backup restore = %q, %v", out, err)
	}
	restoreJSONDir := t.TempDir()
	out, _, err = covCli2RunRoot(t, "", "--data-dir", restoreJSONDir, "--output", "json", "backup", "restore", created.Path, "--yes")
	if err != nil || !strings.Contains(out, `"snapshot"`) {
		t.Fatalf("backup restore json = %q, %v", out, err)
	}

	// Migrate preview text and json.
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "migrate", "preview")
	if err != nil || !strings.Contains(out, "config: version") || !strings.Contains(out, "migration required:") {
		t.Fatalf("migrate preview = %q, %v", out, err)
	}
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "--output", "json", "migrate", "preview")
	if err != nil || !strings.Contains(out, `"config_version"`) {
		t.Fatalf("migrate preview json = %q, %v", out, err)
	}

	// Applying migration without confirmation is rejected when a migration is pending.
	empty := t.TempDir()
	out, _, err = covCli2RunRoot(t, "", "--data-dir", empty, "migrate", "preview")
	if err != nil {
		t.Fatalf("migrate preview empty = %q, %v", out, err)
	}
	if strings.Contains(out, "migration required: true") {
		_, _, err = covCli2RunRoot(t, "", "--data-dir", empty, "migrate", "apply")
		if err == nil || !strings.Contains(err.Error(), "migration requires confirmation") {
			t.Fatalf("migrate apply without confirmation error = %v", err)
		}
	}
	// Apply on a fully current data dir reports nothing to do.
	out, _, err = covCli2RunRoot(t, "", "--data-dir", dataDir, "migrate", "apply")
	if err != nil {
		t.Fatalf("migrate apply current: %v", err)
	}
	if !strings.Contains(out, "no migrations required") && !strings.Contains(out, "migrations applied") {
		t.Fatalf("migrate apply current output = %q", out)
	}
	_ = fmt.Sprintf
}
