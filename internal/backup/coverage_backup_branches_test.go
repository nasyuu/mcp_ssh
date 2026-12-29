package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type cm1Entry struct {
	name string
	body []byte
	typ  byte
}

func cm1WriteTarGz(t *testing.T, path string, entries []cm1Entry) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		hdr := &tar.Header{Name: e.name, Mode: 0o600, Size: int64(len(e.body)), ModTime: time.Unix(0, 0), Typeflag: typ}
		if typ != tar.TypeReg {
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			if _, err := tw.Write(e.body); err != nil {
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

func cm1ManifestBytes(t *testing.T, m Manifest) []byte {
	t.Helper()
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func cm1Hash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func cm1ManifestFor(files map[string]string) Manifest {
	m := Manifest{Format: FormatVersion, Kind: KindData}
	for name, body := range files {
		m.Files = append(m.Files, FileEntry{Path: name, Size: int64(len(body)), Mode: "0600", SHA256: cm1Hash([]byte(body))})
	}
	return m
}

func cm1WriteBackup(t *testing.T, path string, files map[string]string, m Manifest) {
	t.Helper()
	entries := []cm1Entry{{name: "manifest.json", body: cm1ManifestBytes(t, m)}}
	for name, body := range files {
		entries = append(entries, cm1Entry{name: "data/" + name, body: []byte(body)})
	}
	cm1WriteTarGz(t, path, entries)
}

func cm1DataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range map[string]string{
		"config.yaml":   "version: 1\n",
		"known_hosts":   "host key\n",
		"sessions/a/r":  "row\n",
		"audit/log.txt": "audit\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func cm1WriteDB(t *testing.T, path string) {
	t.Helper()
	// Snapshot requires a real sqlite database; create one through the driver
	// used by the package.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("CREATE TABLE IF NOT EXISTS t (k TEXT); INSERT INTO t VALUES ('x')"); err != nil {
		t.Fatal(err)
	}
}

func TestCovMid1CreateErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := Create(ctx, Options{}); err == nil {
		t.Fatal("Create without data dir should fail")
	}
	if _, err := ParseKind("bogus"); err == nil {
		t.Fatal("ParseKind should reject unknown kind")
	}
	if _, err := Create(ctx, Options{DataDir: t.TempDir(), Kind: "bogus"}); err == nil {
		t.Fatal("Create with unknown kind should fail")
	}
	// OutputDir lives below a regular file => MkdirAll fails.
	base := t.TempDir()
	blocker := filepath.Join(base, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(ctx, Options{DataDir: cm1DataDir(t), OutputDir: filepath.Join(blocker, "out"), Kind: KindConfig}); err == nil {
		t.Fatal("Create with blocked output dir should fail")
	}
	// uniquePath tries suffixes when the timestamped name already exists.
	dir := cm1DataDir(t)
	out := filepath.Join(dir, "backups")
	if err := os.MkdirAll(out, 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	first := filepath.Join(out, "mssh-config-20260102T030405Z.tar.gz")
	if err := os.WriteFile(first, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := Create(ctx, Options{DataDir: dir, OutputDir: out, Kind: KindConfig, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(res.Path) != "mssh-config-20260102T030405Z-1.tar.gz" {
		t.Errorf("collision path = %q", res.Path)
	}
	// uniquePath exhausts its 1000-name search space.
	full := t.TempDir()
	baseName := "mssh-config-20260102T030405Z"
	for i := 0; i < 1000; i++ {
		name := baseName + ".tar.gz"
		if i > 0 {
			name = baseName + "-" + itoa(i) + ".tar.gz"
		}
		if err := os.WriteFile(filepath.Join(full, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := uniquePath(full, baseName); err == nil {
		t.Fatal("uniquePath should fail after exhausting names")
	}
	// A canceled context aborts collect while copying files.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Create(cctx, Options{DataDir: dir, OutputDir: t.TempDir(), Kind: KindConfig}); err == nil {
		t.Fatal("Create with canceled context should fail")
	}
	// Read-only output dir makes archive creation fail (writeArchive error path).
	if os.Geteuid() != 0 {
		roOut := t.TempDir()
		if err := os.Chmod(roOut, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(roOut, 0o700) })
		if _, err := Create(ctx, Options{DataDir: cm1DataDir(t), OutputDir: roOut, Kind: KindConfig}); err == nil {
			t.Fatal("Create into read-only dir should fail")
		}
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}

func TestCovMid1CollectBranches(t *testing.T) {
	ctx := context.Background()
	staging := t.TempDir()
	dir := cm1DataDir(t)
	// Duplicate paths are only added once; dangling dirs scope is a no-op.
	entries, err := collect(ctx, dir, scope{files: []string{"config.yaml", "config.yaml"}, dirs: []string{"ignored"}}, staging)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Path != "config.yaml" {
		t.Fatalf("duplicate collect = %+v", entries)
	}
	// Non-existent files are skipped silently.
	if entries, err := collect(ctx, dir, scope{files: []string{"missing"}}, t.TempDir()); err != nil || len(entries) != 0 {
		t.Fatalf("missing collect = %+v, %v", entries, err)
	}
	// A file as the data dir makes Lstat report a non-NotExist error.
	fileData := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(fileData, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(ctx, fileData, scope{files: []string{"config.yaml"}}, t.TempDir()); err == nil {
		t.Fatal("collect with file data dir should fail")
	}
	// state.db as a directory is skipped; a non-regular entry is ignored.
	dir2 := cm1DataDir(t)
	if err := os.MkdirAll(filepath.Join(dir2, "state.db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if entries, err := collect(ctx, dir2, scope{files: []string{"state.db"}}, t.TempDir()); err != nil || len(entries) != 0 {
		t.Fatalf("dir state.db collect = %+v, %v", entries, err)
	}
	// Top-level symlinks and symlinks inside walked directories are skipped.
	dir3 := cm1DataDir(t)
	linkTarget := filepath.Join(dir3, "outside-target")
	if err := os.WriteFile(linkTarget, []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTarget, filepath.Join(dir3, "toplink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTarget, filepath.Join(dir3, "sessions", "filelink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir3, "audit"), filepath.Join(dir3, "sessions", "dirlink")); err != nil {
		t.Fatal(err)
	}
	entries, err = collect(ctx, dir3, scope{files: []string{"toplink", "sessions"}}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Path, "link") {
			t.Errorf("symlink leaked into manifest: %+v", e)
		}
	}
	// A staging path below a regular file fails MkdirAll in addFile.
	blocker := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := collect(ctx, dir, scope{files: []string{"config.yaml"}}, filepath.Join(blocker, "stage")); err == nil {
		t.Fatal("collect into blocked staging should fail")
	}
	if os.Geteuid() != 0 {
		// Unreadable directory aborts the walk.
		dir4 := cm1DataDir(t)
		unreadable := filepath.Join(dir4, "sessions", "locked")
		if err := os.MkdirAll(unreadable, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(unreadable, "x"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(unreadable, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(unreadable, 0o700) })
		if _, err := collect(ctx, dir4, scope{files: []string{"sessions"}}, t.TempDir()); err == nil {
			t.Fatal("collect should fail on unreadable directory")
		}
		// Unreadable regular file aborts the copy.
		dir5 := cm1DataDir(t)
		secret := filepath.Join(dir5, "config.yaml")
		if err := os.Chmod(secret, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(secret, 0o600) })
		if _, err := collect(ctx, dir5, scope{files: []string{"config.yaml"}}, t.TempDir()); err == nil {
			t.Fatal("collect should fail on unreadable file")
		}
	}
}

func TestCovMid1SnapshotDBBranches(t *testing.T) {
	ctx := context.Background()
	dir := cm1DataDir(t)
	src := filepath.Join(dir, "state.db")
	cm1WriteDB(t, src)
	if err := snapshotDB(ctx, src, filepath.Join(dir, "missing", "snap.db")); err == nil {
		t.Fatal("snapshot into missing dir should fail")
	}
	// Valid snapshot.
	dst := filepath.Join(t.TempDir(), "snap.db")
	if err := snapshotDB(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Fatal(err)
	}
}

func TestCovMid1FileCopyHashBranches(t *testing.T) {
	ctx := context.Background()
	dir := cm1DataDir(t)
	src := filepath.Join(dir, "config.yaml")
	dst := filepath.Join(t.TempDir(), "out")
	if _, _, err := copyFileHash(ctx, filepath.Join(dir, "missing"), dst, 0o600); err == nil {
		t.Fatal("missing source should fail")
	}
	if _, _, err := copyFileHash(ctx, src, filepath.Join(t.TempDir(), "missing", "out"), 0o600); err == nil {
		t.Fatal("missing destination dir should fail")
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := copyFileHash(cctx, src, dst, 0o600); err == nil {
		t.Fatal("canceled context should fail copy")
	}
	if _, err := (ctxReader{ctx: cctx, r: bytes.NewReader([]byte("x"))}).Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Errorf("ctxReader error = %v, want context.Canceled", err)
	}
	if _, err := hashFile(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("hashFile missing should fail")
	}
	if _, err := hashFile(dir); err == nil {
		t.Fatal("hashFile on directory should fail")
	}
}

func TestCovMid1WriteArchiveBranches(t *testing.T) {
	m := Manifest{Format: FormatVersion, Kind: KindConfig, CreatedAt: time.Unix(0, 0)}
	// Existing destination makes OpenFile fail.
	existing := filepath.Join(t.TempDir(), "exists.tar.gz")
	if err := os.WriteFile(existing, []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := writeArchive(existing, t.TempDir(), m); err == nil {
		t.Fatal("writeArchive over existing file should fail")
	}
	// Missing staging data file is cleaned up.
	bad := Manifest{Format: FormatVersion, Kind: KindConfig, CreatedAt: time.Unix(0, 0), Files: []FileEntry{{Path: "config.yaml", Mode: "0600"}}}
	path := filepath.Join(t.TempDir(), "bad.tar.gz")
	if _, err := writeArchive(path, t.TempDir(), bad); err == nil {
		t.Fatal("writeArchive with missing staged file should fail")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("failed archive not removed: %v", err)
	}
	// An unparsable manifest mode falls back to 0600.
	staging := t.TempDir()
	if err := os.WriteFile(filepath.Join(staging, "config.yaml"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	odd := Manifest{Format: FormatVersion, Kind: KindConfig, CreatedAt: time.Unix(0, 0), Files: []FileEntry{{Path: "config.yaml", Mode: "zz", SHA256: cm1Hash([]byte("x")), Size: 1}}}
	good := filepath.Join(t.TempDir(), "odd.tar.gz")
	res, err := writeArchive(good, staging, odd)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 1 || res.Bytes != 1 {
		t.Errorf("writeArchive result = %+v", res)
	}
}

func TestCovMid1VerifyBranches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// Missing file.
	if _, err := Verify(ctx, filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing archive should fail")
	}
	// Not gzip.
	notGzip := filepath.Join(dir, "plain.tar.gz")
	if err := os.WriteFile(notGzip, []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, notGzip); err == nil {
		t.Fatal("non-gzip archive should fail")
	}
	// Canceled context.
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	valid := filepath.Join(dir, "valid.tar.gz")
	cm1WriteBackup(t, valid, map[string]string{"a.txt": "a"}, cm1ManifestFor(map[string]string{"a.txt": "a"}))
	if _, err := Verify(cctx, valid); err == nil {
		t.Fatal("canceled Verify should fail")
	}

	// Corrupt tar payload inside a valid gzip stream.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write([]byte("this is not a tar archive at all"))
	_ = gz.Close()
	corrupt := filepath.Join(dir, "corrupt.tar.gz")
	if err := os.WriteFile(corrupt, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Verify(ctx, corrupt); err == nil {
		t.Fatal("corrupt tar should fail")
	}

	// Unsupported (directory) entry.
	dirEntry := filepath.Join(dir, "direntry.tar.gz")
	cm1WriteTarGz(t, dirEntry, []cm1Entry{{name: "data/d", typ: tar.TypeDir}})
	if _, err := Verify(ctx, dirEntry); err == nil {
		t.Fatal("non-regular entry should fail")
	}
	// Invalid manifest JSON.
	badManifest := filepath.Join(dir, "badmanifest.tar.gz")
	cm1WriteTarGz(t, badManifest, []cm1Entry{{name: "manifest.json", body: []byte("{not json")}})
	if _, err := Verify(ctx, badManifest); err == nil {
		t.Fatal("invalid manifest should fail")
	}
	// Unexpected entry name.
	unknown := filepath.Join(dir, "unknown.tar.gz")
	cm1WriteTarGz(t, unknown, []cm1Entry{{name: "other.txt", body: []byte("x")}})
	if _, err := Verify(ctx, unknown); err == nil {
		t.Fatal("unknown entry should fail")
	}
	// Unsafe data path.
	escape := filepath.Join(dir, "escape.tar.gz")
	cm1WriteTarGz(t, escape, []cm1Entry{{name: "data/../evil", body: []byte("x")}})
	if _, err := Verify(ctx, escape); err == nil {
		t.Fatal("escaping data path should fail")
	}
	// No manifest.
	noMan := filepath.Join(dir, "nomanifest.tar.gz")
	cm1WriteTarGz(t, noMan, []cm1Entry{{name: "data/a.txt", body: []byte("x")}})
	if _, err := Verify(ctx, noMan); err == nil {
		t.Fatal("archive without manifest should fail")
	}
	// Wrong format version.
	m2 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	m2.Format = 2
	wrongFormat := filepath.Join(dir, "format.tar.gz")
	cm1WriteBackup(t, wrongFormat, map[string]string{"a.txt": "a"}, m2)
	if _, err := Verify(ctx, wrongFormat); err == nil {
		t.Fatal("unsupported format should fail")
	}
	// Wrong kind.
	m3 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	m3.Kind = "bogus"
	wrongKind := filepath.Join(dir, "kind.tar.gz")
	cm1WriteBackup(t, wrongKind, map[string]string{"a.txt": "a"}, m3)
	if _, err := Verify(ctx, wrongKind); err == nil {
		t.Fatal("invalid manifest kind should fail")
	}
	// Manifest path escaping the destination.
	m4 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	m4.Files[0].Path = "../evil"
	badPath := filepath.Join(dir, "badpath.tar.gz")
	cm1WriteBackup(t, badPath, map[string]string{"a.txt": "a"}, m4)
	if _, err := Verify(ctx, badPath); err == nil {
		t.Fatal("manifest path escape should fail")
	}
	// Manifest lists a file absent from the archive.
	m5 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	missing := filepath.Join(dir, "missingfile.tar.gz")
	cm1WriteTarGz(t, missing, []cm1Entry{{name: "manifest.json", body: cm1ManifestBytes(t, m5)}})
	if _, err := Verify(ctx, missing); err == nil {
		t.Fatal("missing listed file should fail")
	}
	// Checksum mismatch.
	m6 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	m6.Files[0].SHA256 = strings.Repeat("0", 64)
	badSum := filepath.Join(dir, "sum.tar.gz")
	cm1WriteBackup(t, badSum, map[string]string{"a.txt": "a"}, m6)
	if _, err := Verify(ctx, badSum); err == nil {
		t.Fatal("checksum mismatch should fail")
	}
	// Size mismatch (checksum matches).
	m7 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	m7.Files[0].Size = 99
	badSize := filepath.Join(dir, "size.tar.gz")
	cm1WriteBackup(t, badSize, map[string]string{"a.txt": "a"}, m7)
	if _, err := Verify(ctx, badSize); err == nil {
		t.Fatal("size mismatch should fail")
	}
	// Unlisted file present in the archive.
	m8 := cm1ManifestFor(map[string]string{"a.txt": "a"})
	extra := filepath.Join(dir, "extra.tar.gz")
	cm1WriteBackup(t, extra, map[string]string{"a.txt": "a", "b.txt": "b"}, m8)
	if _, err := Verify(ctx, extra); err == nil {
		t.Fatal("unlisted file should fail")
	}
}

func TestCovMid1ListBranches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// ReadDir failure (path is a file).
	filePath := filepath.Join(dir, "file")
	if err := os.WriteFile(filePath, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := List(filePath); err == nil {
		t.Fatal("List on file should fail")
	}
	// Missing dir is empty, invalid archives and subdirectories are skipped.
	out := filepath.Join(dir, "backups")
	if err := os.MkdirAll(filepath.Join(out, "subdir.tar.gz"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "bad.tar.gz"), []byte("junk"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if _, err := Create(ctx, Options{DataDir: cm1DataDir(t), OutputDir: out, Kind: KindConfig, Now: func() time.Time { return now }}); err != nil {
		t.Fatal(err)
	}
	list, err := List(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Kind != KindConfig {
		t.Fatalf("List = %+v, want only the valid archive", list)
	}
}

func TestCovMid1RestoreBranches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if _, err := Restore(ctx, RestoreOptions{}); err == nil {
		t.Fatal("Restore without archive should fail")
	}
	// Valid archive with a file and an odd mode string.
	archive := filepath.Join(dir, "good.tar.gz")
	m := cm1ManifestFor(map[string]string{"config.yaml": "v1\n"})
	m.Files[0].Mode = "zz"
	cm1WriteBackup(t, archive, map[string]string{"config.yaml": "v1\n"}, m)

	// Pre-restore snapshot failure: data dir below a regular file.
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, RestoreOptions{Archive: archive, DataDir: filepath.Join(blocker, "data"), BackupDir: filepath.Join(dir, "snap")}); err == nil {
		t.Fatal("restore with blocked data dir should fail at snapshot")
	}

	// Successful restore with invalid mode falls back to 0600.
	dataDir := filepath.Join(dir, "data")
	res, err := Restore(ctx, RestoreOptions{Archive: archive, DataDir: dataDir, BackupDir: filepath.Join(dir, "snaps")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != archive || res.Files != 1 || res.Kind != KindData || res.Snapshot == "" {
		t.Errorf("Restore result = %+v", res)
	}
	info, err := os.Stat(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("restored mode = %o, want 600", info.Mode().Perm())
	}

	// MkdirAll for the target dir fails (read-only parent) after snapshot succeeds.
	if os.Geteuid() != 0 {
		parent := filepath.Join(dir, "ro")
		if err := os.Mkdir(parent, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })
		if _, err := Restore(ctx, RestoreOptions{Archive: archive, DataDir: filepath.Join(parent, "data"), BackupDir: filepath.Join(dir, "snaps")}); err == nil {
			t.Fatal("restore into read-only parent should fail")
		}
	}

	// Parent directory creation fails because a manifest file's parent is a regular file.
	nested := filepath.Join(dir, "nested.tar.gz")
	files := map[string]string{"sessions/a.txt": "row"}
	cm1WriteBackup(t, nested, files, cm1ManifestFor(files))
	nestedData := filepath.Join(dir, "nested-data")
	if err := os.MkdirAll(nestedData, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedData, "sessions"), []byte("file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, RestoreOptions{Archive: nested, DataDir: nestedData, BackupDir: filepath.Join(dir, "snaps")}); err == nil {
		t.Fatal("restore through a file parent should fail")
	}

	// atomicCopy failure surfaces when the destination is an existing directory.
	conflict := filepath.Join(dir, "conflict-data")
	if err := os.MkdirAll(filepath.Join(conflict, "config.yaml"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(ctx, RestoreOptions{Archive: archive, DataDir: conflict, BackupDir: filepath.Join(dir, "snaps")}); err == nil {
		t.Fatal("restore over a directory destination should fail")
	}
}

func TestCovMid1ExtractBranches(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	if err := extract(ctx, filepath.Join(dir, "missing"), t.TempDir()); err == nil {
		t.Fatal("extract missing archive should fail")
	}
	notGzip := filepath.Join(dir, "plain")
	if err := os.WriteFile(notGzip, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extract(ctx, notGzip, t.TempDir()); err == nil {
		t.Fatal("extract non-gzip should fail")
	}
	valid := filepath.Join(dir, "valid.tar.gz")
	cm1WriteBackup(t, valid, map[string]string{"a.txt": "a"}, cm1ManifestFor(map[string]string{"a.txt": "a"}))
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := extract(cctx, valid, t.TempDir()); err == nil {
		t.Fatal("extract with canceled context should fail")
	}
	// Corrupt tar inside gzip.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write([]byte("garbage tar payload"))
	_ = gz.Close()
	corrupt := filepath.Join(dir, "corrupt.tar.gz")
	if err := os.WriteFile(corrupt, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extract(ctx, corrupt, t.TempDir()); err == nil {
		t.Fatal("extract corrupt tar should fail")
	}
	// Non-data entries are skipped.
	mixed := filepath.Join(dir, "mixed.tar.gz")
	cm1WriteTarGz(t, mixed, []cm1Entry{{name: "manifest.json", body: []byte("{}")}, {name: "other.txt", body: []byte("x")}, {name: "data/a.txt", body: []byte("a")}})
	stage := t.TempDir()
	if err := extract(ctx, mixed, stage); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(stage, "a.txt")); err != nil || string(data) != "a" {
		t.Fatalf("extracted a.txt = %q, %v", data, err)
	}
	// Staging path is a file => MkdirAll fails.
	stageFile := filepath.Join(dir, "stagefile")
	if err := os.WriteFile(stageFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := extract(ctx, valid, stageFile); err == nil {
		t.Fatal("extract into file staging should fail")
	}
	// Duplicate entry makes the exclusive create fail.
	dup := filepath.Join(dir, "dup.tar.gz")
	cm1WriteTarGz(t, dup, []cm1Entry{{name: "data/a.txt", body: []byte("a")}, {name: "data/a.txt", body: []byte("b")}})
	if err := extract(ctx, dup, t.TempDir()); err == nil {
		t.Fatal("extract duplicate entry should fail")
	}
}

func TestCovMid1AtomicCopyBranches(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("content"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := atomicCopy(filepath.Join(dir, "missing"), filepath.Join(dir, "dst"), 0o600); err == nil {
		t.Fatal("atomicCopy missing source should fail")
	}
	// Temp path is a directory => OpenFile fails.
	dst1 := filepath.Join(dir, "dst1")
	if err := os.MkdirAll(dst1+".restore.tmp", 0o700); err != nil {
		t.Fatal(err)
	}
	if err := atomicCopy(src, dst1, 0o600); err == nil {
		t.Fatal("atomicCopy with directory temp should fail")
	}
	// Source is a directory => copy fails.
	dirSrc := filepath.Join(dir, "dirsrc")
	if err := os.MkdirAll(dirSrc, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := atomicCopy(dirSrc, filepath.Join(dir, "dst2"), 0o600); err == nil {
		t.Fatal("atomicCopy from directory should fail")
	}
	// Destination is a directory => rename fails.
	dst3 := filepath.Join(dir, "dst3")
	if err := os.MkdirAll(filepath.Join(dst3, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := atomicCopy(src, dst3, 0o600); err == nil {
		t.Fatal("atomicCopy over directory should fail")
	}
	// Successful copy preserves content.
	dst4 := filepath.Join(dir, "dst4")
	if err := atomicCopy(src, dst4, 0o640); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(dst4); err != nil || string(data) != "content" {
		t.Fatalf("atomicCopy content = %q, %v", data, err)
	}
}
