package upgrade

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/release"
)

func scriptFor(version string) string {
	return "#!/bin/sh\nif [ \"$1\" = \"version\" ]; then echo \"mssh " + version + "\"; exit 0; fi\nexit 1\n"
}

func makeRelease(t *testing.T, version, binscript string, sign bool) (dir string, pub string) {
	t.Helper()
	dir = t.TempDir()
	name := "mssh_" + version + "_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
	archive := filepath.Join(dir, name)
	f, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	body := []byte(binscript)
	if err := tw.WriteHeader(&tar.Header{Name: binaryName(), Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	for _, extra := range []struct{ name, body string }{{"README.md", "readme"}, {"CHANGELOG.md", "changes"}, {"examples/mcp.json", "{}"}} {
		b := []byte(extra.body)
		if err := tw.WriteHeader(&tar.Header{Name: extra.name, Mode: 0o644, Size: int64(len(b)), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(b); err != nil {
			t.Fatal(err)
		}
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
	built := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	m, err := release.BuildManifest(dir, version, "commit", built)
	if err != nil {
		t.Fatal(err)
	}
	if err := release.WriteManifest(dir, m); err != nil {
		t.Fatal(err)
	}
	if err := release.WriteChecksums(dir); err != nil {
		t.Fatal(err)
	}
	if sign {
		pk, sk, err := release.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		data, _ := os.ReadFile(filepath.Join(dir, release.ManifestName))
		if err := os.WriteFile(filepath.Join(dir, release.SignatureName), release.Sign(sk, data), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "release.pub"), []byte(release.EncodePublicKey(pk)), 0o644); err != nil {
			t.Fatal(err)
		}
		pub = filepath.Join(dir, "release.pub")
	}
	return dir, pub
}

func seedInstall(t *testing.T) (installDir, dataDir, archive string) {
	t.Helper()
	installDir = t.TempDir()
	dataDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(installDir, binaryName()), []byte(scriptFor("0.1.0-dev")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte("version: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	archive = filepath.Join(dir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	return
}

func TestInstallAndRollback(t *testing.T) {
	ctx := context.Background()
	installDir, dataDir, archive := seedInstall(t)
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, CurrentVersion: "0.1.0-dev"}); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("unsigned install without AllowUnsigned must fail, got %v", err)
	}
	res, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, CurrentVersion: "0.1.0-dev"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Version != "1.0.0" || res.Backup == "" {
		t.Fatalf("unexpected result: %+v", res)
	}
	cur, err := os.ReadFile(filepath.Join(installDir, binaryName()))
	if err != nil || !strings.Contains(string(cur), "mssh 1.0.0") {
		t.Fatalf("new binary not installed: %q %v", cur, err)
	}
	if _, err := os.Stat(res.Backup); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "upgrade-state.json")); err != nil {
		t.Fatal(err)
	}
	rb, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir})
	if err != nil {
		t.Fatal(err)
	}
	if rb.Version != "0.1.0-dev" {
		t.Fatalf("rollback result: %+v", rb)
	}
	cur, _ = os.ReadFile(filepath.Join(installDir, binaryName()))
	if !strings.Contains(string(cur), "mssh 0.1.0-dev") {
		t.Fatalf("old binary not restored: %q", cur)
	}
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir}); err == nil {
		t.Fatal("second rollback should fail")
	}
}

func TestInstallRejectsTamperingAndBadSignature(t *testing.T) {
	ctx := context.Background()
	installDir, dataDir, archive := seedInstall(t)
	orig, _ := os.ReadFile(filepath.Join(installDir, binaryName()))

	// Tamper with the archive after checksums were written.
	bad := filepath.Join(t.TempDir(), filepath.Base(archive))
	data, _ := os.ReadFile(archive)
	data = append(data, 0)
	if err := os.WriteFile(bad, data, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{release.ManifestName, release.ChecksumsName} {
		b, _ := os.ReadFile(filepath.Join(filepath.Dir(archive), name))
		if err := os.WriteFile(filepath.Join(filepath.Dir(bad), name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: bad, AllowUnsigned: true}); err == nil {
		t.Fatal("tampered archive installed")
	}
	cur, _ := os.ReadFile(filepath.Join(installDir, binaryName()))
	if string(cur) != string(orig) {
		t.Fatal("binary changed after rejected install")
	}

	// Signature required when public key supplied.
	dir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	dir2, pub := makeRelease(t, "1.0.0", scriptFor("1.0.0"), true)
	_ = dir
	archive2 := filepath.Join(dir2, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	// Valid signature succeeds.
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive2, PublicKey: pub, CurrentVersion: "0.1.0-dev"}); err != nil {
		t.Fatalf("signed install failed: %v", err)
	}
	// Bad signature rejected.
	_ = os.WriteFile(filepath.Join(dir2, release.SignatureName), []byte("not-a-signature"), 0o644)
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive2, PublicKey: pub, CurrentVersion: "0.1.0-dev"}); err == nil {
		t.Fatal("bad signature accepted")
	}
}

func TestInstallRestoresOnHealthFailure(t *testing.T) {
	ctx := context.Background()
	installDir, dataDir, archive := seedInstall(t)
	calls := 0
	hc := func(_ context.Context, _, _ string) error {
		calls++
		if calls >= 2 {
			return errors.New("boom")
		}
		return nil
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, HealthCheck: hc, CurrentVersion: "0.1.0-dev"}); err == nil {
		t.Fatal("expected health failure")
	}
	cur, _ := os.ReadFile(filepath.Join(installDir, binaryName()))
	if !strings.Contains(string(cur), "mssh 0.1.0-dev") {
		t.Fatalf("previous binary not restored: %q", cur)
	}
}

func TestInstallRejectsDowngrade(t *testing.T) {
	ctx := context.Background()
	installDir, dataDir, archive := seedInstall(t)
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, CurrentVersion: "2.0.0"}); err == nil || !strings.Contains(err.Error(), "downgrade") {
		t.Fatalf("expected downgrade rejection, got %v", err)
	}
}

// mssh-release writes a newline-terminated base64 signature, unlike the
// legacy raw signature that the other fixtures exercise.
func TestInstallReleaseCommandSignature(t *testing.T) {
	installDir, dataDir, archive := seedInstall(t)
	dir, pub := makeRelease(t, "1.0.0", scriptFor("1.0.0"), true)
	path := filepath.Join(dir, release.SignatureName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(raw)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	opts := Options{InstallDir: installDir, DataDir: dataDir, Archive: filepath.Join(dir, filepath.Base(archive)), PublicKey: pub, HealthCheck: func(context.Context, string, string) error { return nil }}
	if _, err := Install(t.Context(), opts); err != nil {
		t.Fatalf("install signed archive: %v", err)
	}
	raw[0] ^= 1
	if err := os.WriteFile(path, []byte(base64.StdEncoding.EncodeToString(raw)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(t.Context(), opts); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("modified signature: %v", err)
	}
}
