//go:build unix

package files

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"mssh/internal/errcode"
	"mssh/internal/sshtest"
)

// sftpFixture wires an SFTPFS to the in-process ssh fixture server. Every
// operation stays on the loopback interface with a throwaway home directory.
type sftpFixture struct {
	fs     *SFTPFS
	client *sftp.Client
	home   string
	uid    uint32
}

func newSFTPFSFixture(t *testing.T, roots []string) *sftpFixture {
	t.Helper()
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{
		Hostname: "node",
		Users:    []sshtest.User{{Name: "ops", Password: "ops-pass"}},
	})
	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User:            "ops",
		Auth:            []ssh.AuthMethod{ssh.Password("ops-pass")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         20 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial fixture: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	sess, err := conn.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	if err := sess.RequestSubsystem("sftp"); err != nil {
		t.Fatalf("request sftp: %v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		t.Fatalf("stdin pipe: %v", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	client, err := sftp.NewClientPipe(stdout, stdin)
	if err != nil {
		t.Fatalf("sftp client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	info, err := client.Stat("/")
	if err != nil {
		t.Fatalf("stat fixture root: %v", err)
	}
	st, ok := info.Sys().(*sftp.FileStat)
	if !ok || st == nil {
		t.Fatal("sftp fixture did not report a FileStat")
	}
	if roots == nil {
		roots = []string{"/"}
	}
	fs, err := NewSFTP(client, "node", "ops", roots, st.UID)
	if err != nil {
		t.Fatalf("NewSFTP: %v", err)
	}
	return &sftpFixture{fs: fs, client: client, home: filepath.Join(env.Root(), "home", "ops"), uid: st.UID}
}

func (f *sftpFixture) local(rel string) string { return filepath.Join(f.home, filepath.FromSlash(rel)) }

func (f *sftpFixture) writeLocal(t *testing.T, rel, content string, mode os.FileMode) string {
	t.Helper()
	p := f.local(rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func requireNotAuthorized(t *testing.T, what string, err error) {
	t.Helper()
	if !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("%s: got %v, want ErrNotAuthorized", what, err)
	}
}

func TestCoverageSFTPConstructionAndErrors(t *testing.T) {
	ctx := context.Background()
	if _, err := NewSFTP(nil, "node", "ops", []string{"/"}, 1); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil client: %v", err)
	}
	f := newSFTPFSFixture(t, []string{"/", ".", ""})
	if got := f.fs.Roots(); len(got) != 1 || got[0] != "/" {
		t.Fatalf("roots = %v", got)
	}
	got := f.fs.Roots()
	got[0] = "/mutated"
	if f.fs.Roots()[0] != "/" {
		t.Fatal("Roots returned the internal slice")
	}
	if f.fs.User != "ops" || f.fs.Host != "node" || f.fs.UID != f.uid {
		t.Fatalf("identity = %+v", f.fs)
	}

	// A relative root is anchored at the remote home reported by RealPath.
	rel, err := NewSFTP(f.client, "node", "ops", []string{"sub"}, f.uid)
	if err != nil || len(rel.Roots()) != 1 || rel.Roots()[0] != "/sub" {
		t.Fatalf("relative root: %+v, %v", rel, err)
	}
	// An empty root list resolves to the remote home.
	home, err := NewSFTP(f.client, "node", "ops", nil, f.uid)
	if err != nil || len(home.Roots()) != 1 || home.Roots()[0] != "/" {
		t.Fatalf("home root: %+v, %v", home, err)
	}

	// mapSFTPError keeps unknown errors and maps the rest.
	if mapSFTPError(nil) != nil {
		t.Fatal("mapSFTPError(nil) != nil")
	}
	if errcode.Code(mapSFTPError(os.ErrPermission)) != errcode.CodePermissionDenied {
		t.Fatalf("permission mapping: %v", mapSFTPError(os.ErrPermission))
	}
	sentinel := errors.New("sftp: custom failure")
	if mapSFTPError(sentinel) != sentinel {
		t.Fatalf("unknown mapping changed the error: %v", mapSFTPError(sentinel))
	}

	// A fixture rooted at /sub rejects paths outside the root.
	sub := f.fs
	sub.roots = []string{"/sub"}
	requireNotAuthorized(t, "Stat outside root", func() error { _, err := sub.Stat(ctx, "/outside", true); return err }())
	requireNotAuthorized(t, "ReadDir outside root", func() error { _, err := sub.ReadDir(ctx, "/outside"); return err }())
	requireNotAuthorized(t, "OpenRead outside root", func() error { _, err := sub.OpenRead(ctx, "/outside"); return err }())
	requireNotAuthorized(t, "Write outside root", func() error { _, err := sub.Write(ctx, "/outside", strings.NewReader("x"), WriteOptions{}); return err }())
	requireNotAuthorized(t, "Mkdir outside root", sub.Mkdir(ctx, "/outside", false, 0o755))
	requireNotAuthorized(t, "Remove outside root", sub.Remove(ctx, "/outside", false))
	requireNotAuthorized(t, "Rename src outside root", sub.Rename(ctx, "/outside", "/sub/x"))
	requireNotAuthorized(t, "Rename dst outside root", sub.Rename(ctx, "/sub/x", "/outside"))
	requireNotAuthorized(t, "Symlink outside root", sub.Symlink(ctx, "x", "/outside"))
	requireNotAuthorized(t, "Readlink outside root", func() error { _, err := sub.Readlink(ctx, "/outside"); return err }())
	requireNotAuthorized(t, "Chmod outside root", sub.Chmod(ctx, "/outside", 0o600))
	requireNotAuthorized(t, "Chtimes outside root", sub.Chtimes(ctx, "/outside", time.Now(), time.Now()))
	requireNotAuthorized(t, "RealPath outside root", func() error { _, err := sub.RealPath(ctx, "/outside"); return err }())
	requireNotAuthorized(t, "Free outside root", func() error { _, err := sub.Free(ctx, "/outside"); return err }())

	// Non-absolute paths, cancelled contexts and closed clients.
	if _, err := f.fs.Stat(ctx, "relative", true); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative Stat: %v", err)
	}
	if _, err := f.fs.RealPath(ctx, "relative"); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative RealPath: %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := f.fs.Stat(cancelled, "/", true); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Stat: %v", err)
	}
	if _, err := f.fs.Write(cancelled, "/never", strings.NewReader("x"), WriteOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Write: %v", err)
	}
	if _, err := f.fs.ReadDir(cancelled, "/"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled ReadDir: %v", err)
	}

	// Closing a client makes home resolution fail with ErrUnavailable.
	env := sshtest.NewEnv(t)
	srv := env.Start(t, sshtest.Options{Hostname: "node", Users: []sshtest.User{{Name: "ops", Password: "ops-pass"}}})
	conn, err := ssh.Dial("tcp", srv.Addr(), &ssh.ClientConfig{
		User: "ops", Auth: []ssh.AuthMethod{ssh.Password("ops-pass")},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), Timeout: 20 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial closed fixture: %v", err)
	}
	defer func() { _ = conn.Close() }()
	sess, err := conn.NewSession()
	if err != nil {
		t.Fatalf("session closed fixture: %v", err)
	}
	defer func() { _ = sess.Close() }()
	if err := sess.RequestSubsystem("sftp"); err != nil {
		t.Fatalf("subsystem closed fixture: %v", err)
	}
	stdin, _ := sess.StdinPipe()
	stdout, _ := sess.StdoutPipe()
	client, err := sftp.NewClientPipe(stdout, stdin)
	if err != nil {
		t.Fatalf("client closed fixture: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close fixture client: %v", err)
	}
	if _, err := NewSFTP(client, "node", "ops", []string{"sub"}, f.uid); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed client relative root: %v", err)
	}
	if _, err := NewSFTP(client, "node", "ops", nil, f.uid); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed client home root: %v", err)
	}

	// A nil-client SFTPFS closes cleanly; a real one closes its client.
	if err := (&SFTPFS{}).Close(); err != nil {
		t.Fatalf("nil Close: %v", err)
	}
	closing := &SFTPFS{client: client}
	if err := closing.Close(); err != nil && !errors.Is(err, io.EOF) {
		// Closing an already closed client is allowed to fail; it must still
		// exercise the Close delegation path.
		t.Logf("Close on closed client: %v", err)
	}
}

func TestCoverageSFTPStatReadDirAndOpen(t *testing.T) {
	ctx := context.Background()
	f := newSFTPFSFixture(t, nil)
	f.writeLocal(t, "notes.txt", "hello sftp\n", 0o640)
	if err := os.Mkdir(filepath.Join(f.home, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("notes.txt", filepath.Join(f.home, "link.txt")); err != nil {
		t.Fatal(err)
	}

	// Stat follows symlinks and reports the real file.
	e, err := f.fs.Stat(ctx, "/notes.txt", true)
	if err != nil || e.Kind != KindFile || e.Size != 11 || e.Name != "notes.txt" || e.Path != "/notes.txt" {
		t.Fatalf("Stat file: %+v, %v", e, err)
	}
	if e.Mode != "0640" || e.ModeBits != 0o640 || e.UID != f.uid {
		t.Fatalf("Stat attrs: %+v", e)
	}
	if e.ModTime.IsZero() {
		t.Fatal("Stat lost the modification time")
	}
	e, err = f.fs.Stat(ctx, "/link.txt", true)
	if err != nil || e.Kind != KindFile {
		t.Fatalf("Stat symlink follow: %+v, %v", e, err)
	}
	e, err = f.fs.Stat(ctx, "/link.txt", false)
	if err != nil || e.Kind != KindSymlink || e.LinkTarget != "notes.txt" || e.Size != 0 {
		t.Fatalf("Stat symlink no-follow: %+v, %v", e, err)
	}

	// Missing paths map to NotFound for both follow modes.
	if _, err := f.fs.Stat(ctx, "/missing", true); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Stat missing follow: %v", err)
	}
	if _, err := f.fs.Stat(ctx, "/missing", false); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Stat missing no-follow: %v", err)
	}

	// ReadDir classifies files, directories and symlinks.
	entries, err := f.fs.ReadDir(ctx, "/")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	kinds := map[string]EntryKind{}
	var linkTarget string
	for _, en := range entries {
		kinds[en.Name] = en.Kind
		if en.Name == "link.txt" {
			linkTarget = en.LinkTarget
			if en.Size != 0 {
				t.Fatalf("symlink entry size = %d", en.Size)
			}
		}
		if en.UID != f.uid {
			t.Fatalf("entry %s uid = %d, want %d", en.Name, en.UID, f.uid)
		}
	}
	if kinds["notes.txt"] != KindFile || kinds["dir"] != KindDir || kinds["link.txt"] != KindSymlink {
		t.Fatalf("ReadDir kinds = %v", kinds)
	}
	if linkTarget != "notes.txt" {
		t.Fatalf("ReadDir link target = %q", linkTarget)
	}
	if _, err := f.fs.ReadDir(ctx, "/missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("ReadDir missing: %v", err)
	}
	if _, err := f.fs.ReadDir(ctx, "/notes.txt"); err == nil {
		t.Fatal("ReadDir on a file must fail")
	}

	// OpenRead streams a file and rejects directories and missing paths.
	rc, err := f.fs.OpenRead(ctx, "/notes.txt")
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil || string(data) != "hello sftp\n" {
		t.Fatalf("OpenRead content = %q, %v", data, err)
	}
	if _, err := f.fs.OpenRead(ctx, "/dir"); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("OpenRead dir: %v", err)
	}
	if _, err := f.fs.OpenRead(ctx, "/missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("OpenRead missing: %v", err)
	}

	// RealPath returns the cleaned path for existing entries and errors for
	// missing ones.
	if p, err := f.fs.RealPath(ctx, "/dir"); err != nil || p != "/dir" {
		t.Fatalf("RealPath: %q, %v", p, err)
	}
	if p, err := f.fs.RealPath(ctx, "/missing"); err != nil || p != "/missing" {
		// The in-process server resolves RealPath lexically; a missing path
		// still yields the cleaned name, and subsequent operations report the
		// missing entry.
		t.Fatalf("RealPath missing = %q, %v", p, err)
	}

	// Free falls back to -1 when the server lacks statvfs.
	if n, err := f.fs.Free(ctx, "/notes.txt"); err != nil || n != -1 {
		t.Fatalf("Free existing = %d, %v", n, err)
	}
	if n, err := f.fs.Free(ctx, "/missing"); err != nil || n != -1 {
		t.Fatalf("Free missing = %d, %v", n, err)
	}
	if n, err := f.fs.Free(ctx, "relative"); err != nil || n != -1 {
		t.Fatalf("Free relative = %d, %v", n, err)
	}
}

func TestCoverageSFTPPermissionErrors(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits are not enforced for root")
	}
	ctx := context.Background()
	f := newSFTPFSFixture(t, nil)
	p := f.writeLocal(t, "secret.txt", "private", 0o000)
	t.Cleanup(func() { _ = os.Chmod(p, 0o600) })

	if _, err := f.fs.OpenRead(ctx, "/secret.txt"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("OpenRead unreadable: %v", err)
	}
	if _, err := f.fs.Stat(ctx, "/secret.txt", true); err != nil {
		// Stat only needs directory search permission; it must not fail on
		// the file's own mode bits.
		t.Fatalf("Stat unreadable: %v", err)
	}
	if _, err := f.fs.ReadDir(ctx, "/missing"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("ReadDir missing: %v", err)
	}
	// A directory without execute permission fails ReadDir with a permission
	// error mapped to CodePermissionDenied.
	dir := filepath.Join(f.home, "locked")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := f.fs.ReadDir(ctx, "/locked"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("ReadDir locked: %v", err)
	}
}

func TestCoverageSFTPGuardAndResume(t *testing.T) {
	ctx := context.Background()
	f := newSFTPFSFixture(t, nil)

	// Without a guard, resume is not authorised.
	if err := f.fs.PrepareResume(ctx, "/resume.bin", 0); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("PrepareResume without guard: %v", err)
	}
	checks := 0
	f.fs.GuardStagedWrites(func() error {
		checks++
		return nil
	})

	// A missing target with offset 0 is ready for a fresh write.
	if err := f.fs.PrepareResume(ctx, "/fresh.bin", 0); err != nil {
		t.Fatalf("PrepareResume fresh: %v", err)
	}
	if f.fs.staged != "" || f.fs.resumeOffset != 0 {
		t.Fatalf("resume state after fresh = %q %d", f.fs.staged, f.fs.resumeOffset)
	}
	// A missing target with a non-zero offset is NotFound.
	if err := f.fs.PrepareResume(ctx, "/fresh.bin", 3); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("PrepareResume missing offset: %v", err)
	}
	// Directory targets are not regular files.
	if err := os.Mkdir(filepath.Join(f.home, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.fs.PrepareResume(ctx, "/adir", 0); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("PrepareResume dir: %v", err)
	}
	// A symlink resolves to a different path and is rejected.
	f.writeLocal(t, "real.txt", "12345", 0o644)
	if err := os.Symlink("real.txt", filepath.Join(f.home, "sym.txt")); err != nil {
		t.Fatal(err)
	}
	if err := f.fs.PrepareResume(ctx, "/sym.txt", 0); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("PrepareResume symlink: %v", err)
	}

	// Partial file: wrong offset conflicts, matching offset resumes.
	f.writeLocal(t, "resume.bin", "hello", 0o644)
	if err := f.fs.PrepareResume(ctx, "/resume.bin", 3); !errors.Is(err, ErrConflict) {
		t.Fatalf("PrepareResume wrong offset: %v", err)
	}
	if err := f.fs.PrepareResume(ctx, "/resume.bin", 5); err != nil {
		t.Fatalf("PrepareResume matching offset: %v", err)
	}
	if f.fs.staged != "/resume.bin" || f.fs.resumeOffset != 5 {
		t.Fatalf("resume state = %q %d", f.fs.staged, f.fs.resumeOffset)
	}
	// offset 0 removes an existing file.
	if err := f.fs.PrepareResume(ctx, "/resume.bin", 5); err != nil {
		t.Fatal(err)
	}
	if err := f.fs.PrepareResume(ctx, "/resume.bin", 0); err != nil {
		t.Fatalf("PrepareResume replace: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "resume.bin")); !os.IsNotExist(err) {
		t.Fatalf("replace did not remove the target: %v", err)
	}

	// The guard's error propagates from checkStage.
	guardErr := errors.New("guard refused")
	f.fs.GuardStagedWrites(func() error { return guardErr })
	f.writeLocal(t, "guarded.bin", "old", 0o644)
	if err := f.fs.PrepareResume(ctx, "/guarded.bin", 0); !errors.Is(err, guardErr) {
		t.Fatalf("guard error: %v", err)
	}
	// A uid mismatch in checkStage denies the write.
	wrong := *f.fs
	wrong.UID = f.uid + 1
	wrong.guard = func() error { return nil }
	if err := wrong.PrepareResume(ctx, "/guarded.bin", 0); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("PrepareResume wrong uid: %v", err)
	}

	// A nil-result guard allows staging.
	f.fs.GuardStagedWrites(func() error { checks++; return nil })
	if err := f.fs.PrepareResume(ctx, "/guarded.bin", 0); err != nil {
		t.Fatalf("prepare staged: %v", err)
	}
	checks = 0
	if _, err := f.fs.Write(ctx, "/guarded.bin", strings.NewReader("staged-data"), WriteOptions{Sync: true}); err != nil {
		t.Fatalf("guarded write: %v", err)
	}
	if checks == 0 {
		t.Fatal("guarded write did not call the guard")
	}
	st, err := os.Stat(filepath.Join(f.home, "guarded.bin"))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.home, "guarded.bin"))
	if err != nil || string(data) != "staged-data" || st.Mode().Perm() != 0o644 {
		t.Fatalf("staged file = %q mode %v err %v", data, st.Mode().Perm(), err)
	}

	// Append to the staged file requires PrepareResume first.
	if _, err := f.fs.Write(ctx, "/fresh.bin", strings.NewReader("x"), WriteOptions{Append: true}); !errors.Is(err, ErrConflict) {
		t.Fatalf("append without stage: %v", err)
	}
	if err := f.fs.PrepareResume(ctx, "/guarded.bin", int64(len("staged-data"))); err != nil {
		t.Fatalf("prepare append: %v", err)
	}
	if _, err := f.fs.Write(ctx, "/guarded.bin", strings.NewReader("+more"), WriteOptions{Append: true}); err != nil {
		t.Fatalf("append staged write: %v", err)
	}
	data, err = os.ReadFile(filepath.Join(f.home, "guarded.bin"))
	if err != nil || string(data) != "staged-data+more" {
		t.Fatalf("append content = %q, %v", data, err)
	}

	// Creating a new staged file that already exists fails exclusively.
	f.writeLocal(t, "exists.bin", "old", 0o644)
	if _, err := f.fs.Write(ctx, "/exists.bin", strings.NewReader("new"), WriteOptions{}); err == nil {
		t.Fatal("guarded write must not overwrite an existing file")
	}
	// Resolve/context errors before writing.
	if _, err := f.fs.Write(ctx, "relative", strings.NewReader("x"), WriteOptions{}); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("relative guarded write: %v", err)
	}
}

func TestCoverageSFTPWriteUnguardedAndVerify(t *testing.T) {
	ctx := context.Background()
	f := newSFTPFSFixture(t, nil)

	// Fresh file with default mode.
	n, err := f.fs.Write(ctx, "/u1.txt", strings.NewReader("alpha"), WriteOptions{})
	if err != nil || n != 5 {
		t.Fatalf("Write fresh = %d, %v", n, err)
	}
	data, err := os.ReadFile(filepath.Join(f.home, "u1.txt"))
	if err != nil || string(data) != "alpha" {
		t.Fatalf("fresh content = %q, %v", data, err)
	}
	st, _ := os.Stat(filepath.Join(f.home, "u1.txt"))
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("default mode = %v", st.Mode().Perm())
	}

	// Explicit mode and Sync on a server without fsync exercises read-back
	// verification.
	if _, err := f.fs.Write(ctx, "/u2.txt", strings.NewReader("sync-body"), WriteOptions{Mode: 0o600, Sync: true}); err != nil {
		t.Fatalf("Write sync: %v", err)
	}
	st, _ = os.Stat(filepath.Join(f.home, "u2.txt"))
	data, _ = os.ReadFile(filepath.Join(f.home, "u2.txt"))
	if st.Mode().Perm() != 0o600 || string(data) != "sync-body" {
		t.Fatalf("sync file = %q mode %v", data, st.Mode().Perm())
	}

	// Plain writes truncate.
	if _, err := f.fs.Write(ctx, "/u1.txt", strings.NewReader("gamma"), WriteOptions{}); err != nil {
		t.Fatalf("Write truncate: %v", err)
	}
	data, _ = os.ReadFile(filepath.Join(f.home, "u1.txt"))
	if string(data) != "gamma" {
		t.Fatalf("truncate content = %q", data)
	}

	// Owner verification when no guard is installed: a uid that owns nothing
	// in the fixture is rejected with a permission error.
	foreign := *f.fs
	foreign.UID = f.uid + 1
	if _, err := foreign.Write(ctx, "/foreign.txt", strings.NewReader("x"), WriteOptions{}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("foreign owner write: %v", err)
	}
	if _, err := foreign.Write(ctx, "/nodir/file.txt", strings.NewReader("x"), WriteOptions{}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing parent write: %v", err)
	}

	// verifyStage accepts the exact content and rejects a mismatch or a
	// missing target.
	want := sha256Sum([]byte("verify-me"))
	if err := f.fs.verifyStage("/u1.txt", int64(len("gamma")), want); !errors.Is(err, ErrConflict) {
		t.Fatalf("verifyStage wrong digest: %v", err)
	}
	if err := f.fs.verifyStage("/u1.txt", 5, sha256Sum([]byte("gamma"))); err != nil {
		t.Fatalf("verifyStage correct: %v", err)
	}
	if err := f.fs.verifyStage("/missing-verify", 1, want); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("verifyStage missing: %v", err)
	}
}

func TestCoverageSFTPMutations(t *testing.T) {
	ctx := context.Background()
	f := newSFTPFSFixture(t, nil)

	// Mkdir (recursive and single) and its guard rejection.
	if err := f.fs.Mkdir(ctx, "/single", false, 0o755); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	f.writeLocal(t, "single/inside.txt", "x", 0o644)
	if err := f.fs.Mkdir(ctx, "/single", false, 0o755); err == nil {
		t.Fatal("Mkdir existing must fail")
	}
	if err := f.fs.Mkdir(ctx, "/a/b/c", true, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "a", "b", "c")); err != nil {
		t.Fatalf("MkdirAll tree missing: %v", err)
	}
	if err := f.fs.Mkdir(ctx, "relative", false, 0o755); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("Mkdir relative: %v", err)
	}

	// Remove: file, recursive tree, idempotence of RemoveAll and errors.
	f.writeLocal(t, "rm.txt", "x", 0o644)
	if err := f.fs.Remove(ctx, "/rm.txt", false); err != nil {
		t.Fatalf("Remove file: %v", err)
	}
	if err := f.fs.Remove(ctx, "/rm.txt", false); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Remove missing: %v", err)
	}
	if err := f.fs.Remove(ctx, "/a", true); err != nil {
		t.Fatalf("Remove recursive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "a")); !os.IsNotExist(err) {
		t.Fatalf("recursive remove left tree: %v", err)
	}
	if err := f.fs.Remove(ctx, "/single", false); err == nil {
		t.Fatal("Remove non-empty directory without recursive must fail")
	}

	// Rename a remote file and reject a missing source.
	f.writeLocal(t, "rename-src.txt", "payload", 0o644)
	if err := f.fs.Rename(ctx, "/rename-src.txt", "/rename-dst.txt"); err != nil {
		t.Fatalf("Rename: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(f.home, "rename-dst.txt"))
	if string(data) != "payload" {
		t.Fatalf("renamed content = %q", data)
	}
	if err := f.fs.Rename(ctx, "/missing-src", "/dst"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Rename missing src: %v", err)
	}
	if err := f.fs.Rename(ctx, "relative", "/dst"); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("Rename relative src: %v", err)
	}
	if err := f.fs.Rename(ctx, "/rename-dst.txt", "relative"); !errors.Is(err, ErrNotAbsolute) {
		t.Fatalf("Rename relative dst: %v", err)
	}

	// Symlink/Readlink and the recursive remove path for symlinks.
	if err := f.fs.Symlink(ctx, "rename-dst.txt", "/sym.txt"); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	target, err := f.fs.Readlink(ctx, "/sym.txt")
	if err != nil || target != "rename-dst.txt" {
		t.Fatalf("Readlink = %q, %v", target, err)
	}
	if _, err := f.fs.Readlink(ctx, "/missing-link"); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Readlink missing: %v", err)
	}
	if err := f.fs.Remove(ctx, "/sym.txt", true); err != nil {
		t.Fatalf("Remove recursive symlink: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.home, "sym.txt")); !os.IsNotExist(err) {
		t.Fatalf("symlink was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "rename-dst.txt")); err != nil {
		t.Fatalf("recursive symlink removal followed the link: %v", err)
	}

	// Chmod and Chtimes.
	if err := f.fs.Chmod(ctx, "/rename-dst.txt", 0o600); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	st, _ := os.Stat(filepath.Join(f.home, "rename-dst.txt"))
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("Chmod mode = %v", st.Mode().Perm())
	}
	when := time.Unix(1700000000, 0)
	if err := f.fs.Chtimes(ctx, "/rename-dst.txt", when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
	st, _ = os.Stat(filepath.Join(f.home, "rename-dst.txt"))
	if !st.ModTime().Equal(when) {
		t.Fatalf("Chtimes mtime = %v, want %v", st.ModTime(), when)
	}
	if err := f.fs.Chmod(ctx, "/missing-mode", 0o600); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Chmod missing: %v", err)
	}
	if err := f.fs.Chtimes(ctx, "/missing-time", when, when); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("Chtimes missing: %v", err)
	}

	// Guarded mutations: only the staged file in its own directory may be
	// removed or renamed, and mkdir is refused while a guard is installed.
	guard := func() error { return nil }
	f.fs.GuardStagedWrites(guard)
	if err := f.fs.Mkdir(ctx, "/blocked", false, 0o755); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("guarded Mkdir: %v", err)
	}
	f.writeLocal(t, "stage.txt", "staged", 0o644)
	if err := f.fs.PrepareResume(ctx, "/stage.txt", int64(len("staged"))); err != nil {
		t.Fatalf("prepare stage: %v", err)
	}
	if err := f.fs.Remove(ctx, "/other.txt", false); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("guarded Remove other: %v", err)
	}
	if err := f.fs.Remove(ctx, "/stage.txt", true); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("guarded recursive Remove: %v", err)
	}
	if err := f.fs.Rename(ctx, "/other.txt", "/other2.txt"); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("guarded Rename other: %v", err)
	}
	f.writeLocal(t, "other.txt", "other", 0o644)
	f.writeLocal(t, "other2.txt", "other2", 0o644)
	if err := f.fs.Rename(ctx, "/other.txt", "/other2.txt"); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("guarded Rename unstaged: %v", err)
	}
	if err := f.fs.Rename(ctx, "/stage.txt", "/sub/stage-relocated.txt"); !errors.Is(err, errcode.ErrPermissionDenied) {
		t.Fatalf("guarded Rename outside dir: %v", err)
	}
	if err := f.fs.Rename(ctx, "/stage.txt", "/stage-new.txt"); err != nil {
		t.Fatalf("guarded Rename staged: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.home, "stage-new.txt")); err != nil {
		t.Fatalf("guarded rename result missing: %v", err)
	}

	// A guard refusing publication blocks Rename at checkStage.
	f.writeLocal(t, "stage2.txt", "staged", 0o644)
	if err := f.fs.PrepareResume(ctx, "/stage2.txt", int64(len("staged"))); err != nil {
		t.Fatal(err)
	}
	guardErr := errors.New("lease revoked")
	f.fs.GuardStagedWrites(func() error { return guardErr })
	if err := f.fs.Rename(ctx, "/stage2.txt", "/stage3.txt"); !errors.Is(err, guardErr) {
		t.Fatalf("guarded Rename guard error: %v", err)
	}
	f.fs.GuardStagedWrites(func() error { return nil })
	f.writeLocal(t, "rm-stage.txt", "staged", 0o644)
	if err := f.fs.PrepareResume(ctx, "/rm-stage.txt", int64(len("staged"))); err != nil {
		t.Fatal(err)
	}
	if err := f.fs.Remove(ctx, "/rm-stage.txt", false); err != nil {
		t.Fatalf("staged Remove: %v", err)
	}
}

func sha256Sum(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}
