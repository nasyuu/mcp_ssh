package upgrade

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/release"
)

func writeTarGz(t *testing.T, path string, entries []tar.Header, bodies map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, h := range entries {
		hdr := h
		body := bodies[hdr.Name]
		if hdr.Typeflag == tar.TypeReg {
			hdr.Size = int64(len(body))
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag == tar.TypeReg {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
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
}

func TestExtractBinaryZipAndTarVariants(t *testing.T) {
	// ZIP: directories and other files are skipped, nested binary name matches.
	zp := filepath.Join(t.TempDir(), "release.zip")
	zf, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	for _, e := range []struct {
		name, body string
		isDir      bool
	}{
		{"docs/", "", true},
		{"docs/README.md", "readme", false},
		{"bin/" + binaryName(), "zip-binary", false},
	} {
		if e.isDir {
			if _, err := zw.Create(e.name); err != nil {
				t.Fatal(err)
			}
			continue
		}
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zf.Close(); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "out")
	if err := extractBinary(zp, dst); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(dst)
	if err != nil || string(got) != "zip-binary" {
		t.Fatalf("zip extracted = %q, %v", got, err)
	}

	// ZIP without the binary is rejected.
	badZip := filepath.Join(t.TempDir(), "empty.zip")
	zf2, _ := os.Create(badZip)
	zw2 := zip.NewWriter(zf2)
	w, _ := zw2.Create("README.md")
	_, _ = w.Write([]byte("no binary"))
	_ = zw2.Close()
	_ = zf2.Close()
	if err := extractBinary(badZip, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "does not contain") {
		t.Fatalf("zip missing binary err = %v", err)
	}
	// Corrupt ZIP.
	corruptZip := filepath.Join(t.TempDir(), "corrupt.zip")
	if err := os.WriteFile(corruptZip, []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractBinary(corruptZip, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("corrupt zip must fail")
	}

	// TAR.GZ: directories, symlinks and other files are skipped.
	tp := filepath.Join(t.TempDir(), "release.tar.gz")
	writeTarGz(t, tp, []tar.Header{
		{Name: "dir/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "bin/link", Typeflag: tar.TypeSymlink, Linkname: "mssh", Mode: 0o777},
		{Name: "README.md", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "bin/" + binaryName(), Typeflag: tar.TypeReg, Mode: 0o755},
	}, map[string]string{
		"README.md":           "readme",
		"bin/" + binaryName(): "tar-binary",
	})
	dst2 := filepath.Join(t.TempDir(), "out2")
	if err := extractBinary(tp, dst2); err != nil {
		t.Fatal(err)
	}
	got, err = os.ReadFile(dst2)
	if err != nil || string(got) != "tar-binary" {
		t.Fatalf("tar extracted = %q, %v", got, err)
	}

	// TAR.GZ without the binary is rejected.
	tpMissing := filepath.Join(t.TempDir(), "missing.tar.gz")
	writeTarGz(t, tpMissing, []tar.Header{{Name: "README.md", Typeflag: tar.TypeReg, Mode: 0o644}}, map[string]string{"README.md": "x"})
	if err := extractBinary(tpMissing, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "does not contain") {
		t.Fatalf("tar missing binary err = %v", err)
	}
	// Non-gzip input and missing archive.
	notGz := filepath.Join(t.TempDir(), "bad.tar.gz")
	if err := os.WriteFile(notGz, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extractBinary(notGz, filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("non-gzip archive must fail")
	}
	if err := extractBinary(filepath.Join(t.TempDir(), "nope.tar.gz"), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("missing archive must fail")
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestWriteExtractedAndCopyExecutableErrors(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("data"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Success with io.Copy + close.
	dst := filepath.Join(dir, "dst")
	if err := writeExtracted(dst, strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(dst)
	if string(got) != "hello" {
		t.Fatalf("writeExtracted = %q", got)
	}
	// Existing target fails because O_EXCL is used.
	if err := writeExtracted(dst, strings.NewReader("again")); err == nil {
		t.Fatal("writeExtracted must refuse to overwrite")
	}
	// Reader failure is propagated and leaves a partial file behind.
	if err := writeExtracted(filepath.Join(dir, "partial"), failingReader{}); err == nil {
		t.Fatal("writeExtracted reader failure not reported")
	}
	// Missing destination directory.
	if err := writeExtracted(filepath.Join(dir, "missing", "file"), strings.NewReader("x")); err == nil {
		t.Fatal("writeExtracted missing dir must fail")
	}

	if err := copyExecutable(filepath.Join(dir, "nope"), filepath.Join(dir, "copy")); err == nil {
		t.Fatal("missing source must fail")
	}
	if err := copyExecutable(src, filepath.Join(dir, "missing", "copy")); err == nil {
		t.Fatal("copy to missing dir must fail")
	}
	copyDst := filepath.Join(dir, "copy")
	if err := copyExecutable(src, copyDst); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(copyDst)
	if err != nil || st.Mode().Perm()&0o111 == 0 {
		t.Fatalf("copy mode = %v, %v", st, err)
	}
	// Source is a directory: copy to a regular file fails during read or chmod.
	if err := copyExecutable(dir, filepath.Join(dir, "copy-dirsource")); err == nil {
		t.Fatal("copying a directory must fail")
	}
}

func TestRollbackErrorBranches(t *testing.T) {
	ctx := context.Background()
	if _, err := Rollback(ctx, Options{}); err == nil {
		t.Fatal("Rollback without required dirs must fail")
	}
	installDir, dataDir, archive := seedInstall(t)
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir}); err == nil {
		t.Fatal("Rollback without state must fail")
	}
	// Invalid state JSON.
	if err := os.WriteFile(statePath(dataDir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir}); err == nil {
		t.Fatal("invalid state must fail")
	}
	// Install then break each rollback precondition.
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, CurrentVersion: "0.1.0-dev"}); err != nil {
		t.Fatal(err)
	}
	// Health check failure for previous binary must not swap anything.
	curBefore, _ := os.ReadFile(filepath.Join(installDir, binaryName()))
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir, HealthCheck: func(context.Context, string, string) error { return errors.New("hc") }}); err == nil {
		t.Fatal("rollback health failure must be reported")
	}
	curAfter, _ := os.ReadFile(filepath.Join(installDir, binaryName()))
	if string(curAfter) != string(curBefore) {
		t.Fatal("current binary changed after failed rollback health check")
	}
	prev := filepath.Join(installDir, binaryName()+".previous")
	if err := os.Remove(prev); err != nil {
		t.Fatal(err)
	}
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir}); err == nil || !strings.Contains(err.Error(), "previous binary is missing") {
		t.Fatalf("missing previous err = %v", err)
	}
	// Missing current binary is tolerated (ErrNotExist ignored on move aside).
	if err := os.WriteFile(prev, []byte(scriptFor("0.1.0-dev")), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(installDir, binaryName())); err != nil {
		t.Fatal(err)
	}
	if res, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir}); err != nil || res.Version != "0.1.0-dev" {
		t.Fatalf("rollback without current binary = %+v, %v", res, err)
	}
	// Restored binary failing health check is rolled back to the failed copy.
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, CurrentVersion: "0.1.0-dev"}); err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(installDir, binaryName()+".previous")
	if err := os.WriteFile(bad, []byte(scriptFor("0.1.0-dev")), 0o755); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if _, err := Rollback(ctx, Options{InstallDir: installDir, DataDir: dataDir, HealthCheck: func(context.Context, string, string) error {
		calls++
		if calls == 2 {
			return errors.New("restored failed")
		}
		return nil
	}}); err == nil || !strings.Contains(err.Error(), "restored binary failed health check") {
		t.Fatalf("restored health failure err = %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(installDir, binaryName())); err != nil || !strings.Contains(string(data), "mssh 1.0.0") {
		t.Fatalf("failed restored binary should restore previous current: %q %v", data, err)
	}
}

func TestInstallErrorBranchesAndDefaultHealth(t *testing.T) {
	ctx := context.Background()
	if _, err := Install(ctx, Options{}); err == nil {
		t.Fatal("Install without required dirs must fail")
	}
	installDir, dataDir, archive := seedInstall(t)
	// Missing manifest.
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, MetadataDir: t.TempDir()}); err == nil {
		t.Fatal("missing manifest must fail")
	}
	// Bad manifest JSON and bad public key/missing signature.
	meta := t.TempDir()
	if err := os.WriteFile(filepath.Join(meta, release.ManifestName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, MetadataDir: meta}); err == nil {
		t.Fatal("invalid manifest must fail")
	}
	releaseDir, pub := makeRelease(t, "1.0.0", scriptFor("1.0.0"), true)
	relArchive := filepath.Join(releaseDir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: relArchive, MetadataDir: releaseDir, PublicKey: filepath.Join(t.TempDir(), "nokey")}); err == nil {
		t.Fatal("missing public key must fail")
	}
	if err := os.Remove(filepath.Join(releaseDir, release.SignatureName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: relArchive, MetadataDir: releaseDir, PublicKey: pub}); err == nil {
		t.Fatal("missing signature must fail")
	}
	// Invalid version in manifest.
	badVerDir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	badArchive := filepath.Join(badVerDir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	mPath := filepath.Join(badVerDir, release.ManifestName)
	raw, _ := os.ReadFile(mPath)
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["version"] = "not-a-version"
	raw, _ = json.Marshal(m)
	if err := os.WriteFile(mPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: badArchive, AllowUnsigned: true}); err == nil {
		t.Fatal("invalid manifest version must fail")
	}
	// Checksum mismatch/missing checksums.
	noSumDir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	noSumArchive := filepath.Join(noSumDir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	if err := os.Remove(filepath.Join(noSumDir, release.ChecksumsName)); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: noSumArchive, AllowUnsigned: true}); err == nil {
		t.Fatal("missing checksums must fail")
	}
	// Archive not listed in manifest.
	unlistedDir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	unlistedArchive := filepath.Join(unlistedDir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	mPath = filepath.Join(unlistedDir, release.ManifestName)
	raw, _ = os.ReadFile(mPath)
	m = map[string]any{}
	_ = json.Unmarshal(raw, &m)
	m["artifacts"] = []any{}
	raw, _ = json.Marshal(m)
	_ = os.WriteFile(mPath, raw, 0o600)
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: unlistedArchive, AllowUnsigned: true}); err == nil {
		t.Fatal("unlisted archive must fail")
	}
	// Hash failure: archive removed after checksums are verified is hard to time;
	// instead HealthCheck failure on the extracted binary.
	hcDir, _ := makeRelease(t, "1.0.0", scriptFor("1.0.0"), false)
	hcArchive := filepath.Join(hcDir, "mssh_1.0.0_"+runtime.GOOS+"_"+runtime.GOARCH+".tar.gz")
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: hcArchive, AllowUnsigned: true, HealthCheck: func(context.Context, string, string) error { return errors.New("bad") }}); err == nil {
		t.Fatal("first health check failure must fail")
	}
	// Backup failure: BackupDir points at a regular file.
	backupFile := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(backupFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, BackupDir: backupFile}); err == nil {
		t.Fatal("backup failure must fail")
	}
	// Missing install directory.
	if _, err := Install(ctx, Options{InstallDir: filepath.Join(t.TempDir(), "missing"), DataDir: dataDir, Archive: archive, AllowUnsigned: true}); err == nil {
		t.Fatal("missing install dir must fail")
	}
	// State write failure: a directory blocks upgrade-state.json.
	stateDirInstall, stateDirData, stateArchive := seedInstall(t)
	if err := os.Mkdir(filepath.Join(stateDirData, "upgrade-state.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(ctx, Options{InstallDir: stateDirInstall, DataDir: stateDirData, Archive: stateArchive, AllowUnsigned: true}); err == nil {
		t.Fatal("state write failure must fail")
	}
	cur, _ := os.ReadFile(filepath.Join(stateDirInstall, binaryName()))
	if !strings.Contains(string(cur), "mssh 0.1.0-dev") {
		t.Fatalf("state write failure must restore previous binary: %q", cur)
	}

	// defaultHealth directly: wrong version, failing exit, and empty version.
	script := func(path, body string) {
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	okBin := filepath.Join(t.TempDir(), "ok")
	script(okBin, "echo 'mssh 1.0.0'\n")
	if err := defaultHealth(ctx, okBin, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := defaultHealth(ctx, okBin, ""); err != nil {
		t.Fatal(err)
	}
	if err := defaultHealth(ctx, okBin, "2.0.0"); err == nil || !strings.Contains(err.Error(), "want version") {
		t.Fatalf("wrong version err = %v", err)
	}
	badBin := filepath.Join(t.TempDir(), "bad")
	script(badBin, "echo fail; exit 2\n")
	if err := defaultHealth(ctx, badBin, "1.0.0"); err == nil {
		t.Fatal("failing health binary must error")
	}
	// Now non-empty would include version string; ensure timestamp behavior.
	res, err := Install(ctx, Options{InstallDir: installDir, DataDir: dataDir, Archive: archive, AllowUnsigned: true, Now: func() time.Time { return time.Unix(100, 0) }})
	if err != nil || res.UpdatedAt.Unix() != 100 {
		t.Fatalf("custom Now install = %+v, %v", res, err)
	}
}
