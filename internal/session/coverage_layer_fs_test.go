//go:build unix

package session_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/sshtest"
)

func layerFixture(t *testing.T) (*fixture, *session.Manager, *session.Session, *host.Target, string, context.Context) {
	t.Helper()
	home := fhome(t)
	f := newFixture(t, map[string]sshtest.SuProfile{"appuser": {Password: "app-secret", Home: home}})
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	m := newManager(t, f)
	t.Cleanup(func() { _ = m.Close() })
	ctx := context.Background()
	s, err := m.Open(ctx, session.OpenRequest{Spec: "node", Client: "cli/tester", ClientInfo: human, Name: "layer"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := s.EnterLayer(ctx, session.EnterRequest{Kind: "su", User: "appuser", CredentialRef: "app-pw"}); err != nil {
		t.Fatalf("enter layer: %v", err)
	}
	cfg := config.Defaults()
	cfg.Mode = config.ModeOperations
	cfg.Hosts = []config.Host{{Name: "node", Address: "127.0.0.1", Port: f.srv.Port(), User: "ops", Credentials: config.CredentialRefs{Password: "node-pw"}}}
	reg, err := host.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	target, err := reg.Resolve("node", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	return f, m, s, target, home, ctx
}

func layerControl(t *testing.T, m *session.Manager, s *session.Session) func() error {
	t.Helper()
	if _, err := m.AcquireControl(s.ID, human); err != nil {
		t.Fatalf("acquire control: %v", err)
	}
	pin, err := s.PinLoginLease(human)
	if err != nil {
		t.Fatalf("pin login lease: %v", err)
	}
	return pin
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCoverageLayerFileMetaReadWrite(t *testing.T) {
	_, m, s, target, home, ctx := layerFixture(t)
	pin := layerControl(t, m, s)
	top := s.Layers()[1]
	path := filepath.Join(home, "layer.txt")

	meta, err := s.LayerFileMeta(ctx, target, top, path, pin)
	if err != nil || meta.Exists || meta.Size != 0 || meta.Mode != 0 {
		t.Fatalf("missing meta = %+v, %v", meta, err)
	}

	first := []byte("layer-content")
	create := session.LayerWriteRequest{
		Path: path, Create: true, Mode: 0o600,
		AfterSHA256: strings.ToUpper(shaHex(first)), Content: first,
	}
	if err := s.WriteLayerFile(ctx, target, top, create, pin); err != nil {
		t.Fatalf("create: %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, first) {
		t.Fatalf("created content = %q, %v", got, err)
	}
	meta, err = s.LayerFileMeta(ctx, target, top, path, pin)
	if err != nil || !meta.Exists || meta.Size != int64(len(first)) || meta.Mode != 0o600 {
		t.Fatalf("meta after create = %+v, %v", meta, err)
	}
	got, err := s.ReadLayerFile(ctx, target, top, path, 1024, pin)
	if err != nil || !bytes.Equal(got, first) {
		t.Fatalf("read = %q, %v", got, err)
	}

	// Creating over an existing file is a conflict with the file unchanged.
	if err := s.WriteLayerFile(ctx, target, top, create, pin); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("create existing = %v", err)
	}
	// Replacing with a stale digest is a conflict and leaves the file intact.
	stale := session.LayerWriteRequest{
		Path: path, Mode: 0o644, BeforeSHA256: shaHex([]byte("other")),
		AfterSHA256: shaHex([]byte("new")), Content: []byte("new"),
	}
	if err := s.WriteLayerFile(ctx, target, top, stale, pin); errcode.Code(err) != errcode.CodeFileConflict {
		t.Fatalf("stale replace = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, first) {
		t.Fatalf("stale replace changed content: %q", got)
	}
	replacement := []byte("second")
	replace := session.LayerWriteRequest{
		Path: path, Mode: 0o644, BeforeSHA256: shaHex(first),
		AfterSHA256: shaHex(replacement), Content: replacement,
	}
	if err := s.WriteLayerFile(ctx, target, top, replace, pin); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, replacement) {
		t.Fatalf("replaced content = %q", got)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("replaced mode = %v, %v", info, err)
	}

	// A digest that does not match the staged content fails verification.
	badAfter := session.LayerWriteRequest{
		Path: path, Mode: 0o644, BeforeSHA256: shaHex(replacement),
		AfterSHA256: shaHex([]byte("not-the-content")), Content: []byte("bad"),
	}
	if err := s.WriteLayerFile(ctx, target, top, badAfter, pin); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("bad after digest = %v", err)
	}
	if got, _ := os.ReadFile(path); !bytes.Equal(got, replacement) {
		t.Fatalf("failed verification changed content: %q", got)
	}

	// Invalid requests are rejected before any probe.
	tooBig := make([]byte, session.MaxLayerEditBytes+1)
	invalid := []session.LayerWriteRequest{
		{Path: path, AfterSHA256: "zz", Content: []byte("x")},
		{Path: path, Create: true, AfterSHA256: "xyz", Content: []byte("x")},
		{Path: path, Create: true, Mode: 0o1000, AfterSHA256: shaHex(nil)},
		{Path: path, Create: true, AfterSHA256: shaHex(tooBig), Content: tooBig},
		{Path: "bad\x00path", Create: true, AfterSHA256: shaHex(nil)},
		{Path: "", Create: true, AfterSHA256: shaHex(nil)},
	}
	for i, req := range invalid {
		if err := s.WriteLayerFile(ctx, target, top, req, pin); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Errorf("invalid request %d = %v", i, err)
		}
	}
	if err := s.WriteLayerFile(ctx, target, top, session.LayerWriteRequest{Path: "relative", Create: true, AfterSHA256: shaHex([]byte("x")), Content: []byte("x")}, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("relative write = %v", err)
	}
	// A pin failure is propagated before writing.
	pinErr := errors.New("pin failed")
	if err := s.WriteLayerFile(ctx, target, top, replace, func() error { return pinErr }); !errors.Is(err, pinErr) {
		t.Fatalf("pin error = %v", err)
	}

	// Read limit, bad argument, target and layer mismatches.
	if _, err := s.ReadLayerFile(ctx, target, top, path, 2, pin); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("over limit = %v", err)
	}
	if _, err := s.ReadLayerFile(ctx, target, top, "rel", 1024, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("relative read = %v", err)
	}
	if _, err := s.ReadLayerFile(ctx, target, top, "bad\x00x", 1024, pin); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("control-char read = %v", err)
	}
	if _, err := s.ReadLayerFile(ctx, target, top, filepath.Join(home, "missing"), 1024, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("missing read = %v", err)
	}
	other := *target
	other.Name = "other"
	if _, err := s.ReadLayerFile(ctx, &other, top, path, 1024, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("mismatched target read = %v", err)
	}
	if _, err := s.ReadLayerFile(ctx, target, top, path, 1024, func() error { return pinErr }); !errors.Is(err, pinErr) {
		t.Fatalf("read pin error = %v", err)
	}
	wrongTop := top
	wrongTop.User = "someone-else"
	if _, err := s.ReadLayerFile(ctx, target, wrongTop, path, 1024, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong layer read = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, wrongTop, path, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong layer meta = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, top, "relative", pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("relative meta = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, top, "bad\x00path", pin); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("control-char meta = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, top, path, func() error { return pinErr }); !errors.Is(err, pinErr) {
		t.Fatalf("meta pin error = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, top, home, pin); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("directory meta = %v", err)
	}
	if _, err := s.LayerFileMeta(ctx, target, top, filepath.Join(home, "no-such"), pin); err != nil {
		t.Fatalf("missing meta error = %v", err)
	}

	// Leaving the layer invalidates every later layer operation.
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatalf("exit: %v", err)
	}
	if _, err := s.ReadLayerFile(ctx, target, top, path, 1024, pin); err == nil {
		t.Fatal("read after exit succeeded")
	}
	if _, err := s.LayerFileMeta(ctx, target, top, path, pin); err == nil {
		t.Fatal("meta after exit succeeded")
	}
	if err := s.WriteLayerFile(ctx, target, top, replace, pin); err == nil {
		t.Fatal("write after exit succeeded")
	}
}

func TestCoverageLayerFSOperations(t *testing.T) {
	_, m, s, target, home, ctx := layerFixture(t)
	pin := layerControl(t, m, s)
	top := s.Layers()[1]
	lfs := s.LayerFS(target, top, pin)
	file := filepath.Join(home, "fs.txt")
	content := bytes.Repeat([]byte("0123456789"), 4000) // 40000 bytes: multiple chunks

	if err := os.WriteFile(file, content, 0o600); err != nil {
		t.Fatal(err)
	}

	entry, err := lfs.Stat(ctx, file, false)
	if err != nil || entry.Kind != files.KindFile || entry.Size != int64(len(content)) || entry.ModeBits != 0o600 || entry.Mode != "0600" || entry.Name != "fs.txt" || entry.ModTime.IsZero() {
		t.Fatalf("stat file = %+v, %v", entry, err)
	}
	dirEntry, err := lfs.Stat(ctx, home, false)
	if err != nil || dirEntry.Kind != files.KindDir {
		t.Fatalf("stat dir = %+v, %v", dirEntry, err)
	}
	if _, err := lfs.Stat(ctx, "relative", false); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("stat relative = %v", err)
	}
	if _, err := lfs.Stat(ctx, filepath.Join(home, "missing"), false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("stat missing = %v", err)
	}
	if _, err := lfs.Stat(ctx, "bad\x00path", false); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("stat control char = %v", err)
	}

	rc, err := lfs.OpenRead(ctx, file)
	if err != nil {
		t.Fatalf("open read: %v", err)
	}
	if n, err := rc.Read(nil); n != 0 || err != nil {
		t.Fatalf("zero-length read = %d, %v", n, err)
	}
	got, err := io.ReadAll(rc)
	if err != nil || !bytes.Equal(got, content) {
		t.Fatalf("read all: %d bytes, %v", len(got), err)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("close reader: %v", err)
	}
	if _, err := rc.Read(make([]byte, 1)); !errors.Is(err, fs.ErrClosed) {
		t.Fatalf("read after close = %v", err)
	}
	if _, err := lfs.OpenRead(ctx, home); !errors.Is(err, files.ErrNotRegular) {
		t.Fatalf("open dir = %v", err)
	}
	if _, err := lfs.OpenRead(ctx, filepath.Join(home, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("open missing = %v", err)
	}

	// Unsupported directory/symlink surfaces.
	if _, err := lfs.ReadDir(ctx, home); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("read dir = %v", err)
	}
	if err := lfs.Symlink(ctx, file, file+".link"); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("symlink = %v", err)
	}
	if _, err := lfs.Readlink(ctx, file); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("readlink = %v", err)
	}
	if lfs.Chtimes(ctx, file, entry.ModTime, entry.ModTime) != nil {
		t.Fatal("chtimes must be a no-op")
	}
	if p, err := lfs.RealPath(ctx, "/"); err != nil || p != "/" {
		t.Fatalf("realpath root = %q, %v", p, err)
	}
	if p, err := lfs.RealPath(ctx, file); err != nil || p != file {
		t.Fatalf("realpath file = %q, %v", p, err)
	}
	if _, err := lfs.RealPath(ctx, filepath.Join(home, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("realpath missing = %v", err)
	}
	if free, err := lfs.Free(ctx, home); err != nil || free != -1 {
		t.Fatalf("free = %d, %v", free, err)
	}

	// Write streams chunks, verifies sizes and returns ErrConflict when the
	// first chunk targets an existing path.
	if _, err := lfs.Write(ctx, file, strings.NewReader("x"), files.WriteOptions{}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("write existing = %v", err)
	}
	out := filepath.Join(home, "written.bin")
	n, err := lfs.Write(ctx, out, bytes.NewReader(content), files.WriteOptions{Mode: 0o640})
	if err != nil || n != int64(len(content)) {
		t.Fatalf("write = %d, %v", n, err)
	}
	if info, err := os.Stat(out); err != nil || info.Mode().Perm() != 0o640 || info.Size() != int64(len(content)) {
		t.Fatalf("written stat = %+v, %v", info, err)
	}
	b, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(b, content) {
		t.Fatalf("written content differs")
	}
	// Empty file: first chunk has zero length and no payload.
	empty := filepath.Join(home, "empty")
	if n, err := lfs.Write(ctx, empty, strings.NewReader(""), files.WriteOptions{Mode: 0}); err != nil || n != 0 {
		t.Fatalf("write empty = %d, %v", n, err)
	}
	if info, err := os.Stat(empty); err != nil || info.Size() != 0 || info.Mode().Perm() != 0o600 {
		t.Fatalf("empty stat = %+v, %v", info, err)
	}
	if _, err := lfs.Write(ctx, filepath.Join(home, "badmode"), strings.NewReader("x"), files.WriteOptions{Mode: 0o1700}); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("invalid mode = %v", err)
	}

	// Resume/append: binding a zero offset clears the partial; a bound offset
	// must match the file size and lets the append continue with verification.
	if err := lfs.PrepareResume(ctx, out, -1); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("negative resume = %v", err)
	}
	if err := lfs.PrepareResume(ctx, out, 0); err != nil {
		t.Fatalf("resume zero: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("resume zero did not clear partial: %v", err)
	}
	if _, err := lfs.Write(ctx, out, strings.NewReader("tail"), files.WriteOptions{Append: true}); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("append without bind = %v", err)
	}
	head := []byte("head-")
	if _, err := lfs.Write(ctx, out, bytes.NewReader(head), files.WriteOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if err := lfs.PrepareResume(ctx, out, int64(len(head))); err != nil {
		t.Fatalf("resume bind: %v", err)
	}
	if _, err := lfs.Write(ctx, out, strings.NewReader("more"), files.WriteOptions{Append: true}); err != nil {
		t.Fatalf("append: %v", err)
	}
	if b, _ := os.ReadFile(out); string(b) != "head-more" {
		t.Fatalf("append content = %q", b)
	}
	if err := lfs.PrepareResume(ctx, out, int64(len("head-more"))); err != nil {
		t.Fatalf("resume bind again: %v", err)
	}
	if err := os.WriteFile(out, []byte("head"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := lfs.Write(ctx, out, strings.NewReader("x"), files.WriteOptions{Append: true}); !errors.Is(err, files.ErrConflict) {
		t.Fatalf("append with changed partial = %v", err)
	}

	// Mkdir, Chmod, Rename and Remove.
	sub := filepath.Join(home, "dir")
	if err := lfs.Mkdir(ctx, sub, false, 0); err != nil {
		t.Fatalf("mkdir default: %v", err)
	}
	if info, err := os.Stat(sub); err != nil || !info.IsDir() {
		t.Fatalf("mkdir stat = %+v, %v", info, err)
	}
	if err := lfs.Mkdir(ctx, filepath.Join(sub, "nested", "leaf"), false, 0o700); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := lfs.Mkdir(ctx, "relative", false, 0o755); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("mkdir relative = %v", err)
	}
	if err := lfs.Chmod(ctx, file, 0o644); err != nil {
		t.Fatalf("chmod: %v", err)
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o644 {
		t.Fatalf("chmod mode = %v", info.Mode())
	}
	if err := lfs.Chmod(ctx, filepath.Join(home, "missing"), 0o644); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("chmod missing = %v", err)
	}

	// Rename of a tracked write uses the recorded size and digest.
	if err := lfs.Rename(ctx, out, out+".renamed"); err != nil {
		t.Fatalf("rename tracked: %v", err)
	}
	if b, _ := os.ReadFile(out + ".renamed"); string(b) != "head" {
		t.Fatalf("renamed content = %q", b)
	}
	// Rename directly after a tracked write publishes with the recorded digest.
	tracked := filepath.Join(home, "tracked")
	if _, err := lfs.Write(ctx, tracked, strings.NewReader("tracked-content"), files.WriteOptions{Mode: 0o600}); err != nil {
		t.Fatal(err)
	}
	if err := lfs.Rename(ctx, tracked, tracked+".moved"); err != nil {
		t.Fatalf("rename tracked: %v", err)
	}
	if b, _ := os.ReadFile(tracked + ".moved"); string(b) != "tracked-content" {
		t.Fatalf("tracked rename content = %q", b)
	}
	// Rename of a file unknown to the tracker falls back to Stat.
	plain := filepath.Join(home, "plain")
	if err := os.WriteFile(plain, []byte("plain"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := lfs.Rename(ctx, plain, plain+".moved"); err != nil {
		t.Fatalf("rename untracked: %v", err)
	}
	if b, _ := os.ReadFile(plain + ".moved"); string(b) != "plain" {
		t.Fatalf("untracked rename content = %q", b)
	}
	if err := lfs.Rename(ctx, home, home+".dir"); !errors.Is(err, files.ErrNotRegular) {
		t.Fatalf("rename dir = %v", err)
	}

	// Remove file, missing, non-empty dir non-recursively, then recursively.
	if err := lfs.Remove(ctx, file, false); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("remove file left it: %v", err)
	}
	if err := lfs.Remove(ctx, file, false); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("remove missing = %v", err)
	}
	if err := lfs.Remove(ctx, sub, false); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("remove non-empty dir = %v", err)
	}
	if err := lfs.Remove(ctx, sub, true); err != nil {
		t.Fatalf("remove recursive: %v", err)
	}
	if _, err := os.Stat(sub); !os.IsNotExist(err) {
		t.Fatalf("recursive remove left dir: %v", err)
	}
	if err := lfs.Remove(ctx, "relative", false); !errors.Is(err, files.ErrNotAuthorized) {
		t.Fatalf("remove relative = %v", err)
	}

	// Context cancellation and reader errors drop the transfer state.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := lfs.Write(cancelCtx, filepath.Join(home, "cancelled"), strings.NewReader("x"), files.WriteOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write = %v", err)
	}
	boom := errors.New("reader boom")
	if _, err := lfs.Write(ctx, filepath.Join(home, "reader-error"), &failingReader{data: []byte("abc"), err: boom}, files.WriteOptions{}); !errors.Is(err, boom) {
		t.Fatalf("reader error = %v", err)
	}

	// A cancelled pin and an incomplete probe response map to files errors.
	if _, err := s.LayerFS(target, top, func() error { return errors.New("pin done") }).Stat(ctx, file, false); err == nil {
		t.Fatal("pin failure was ignored")
	}
	if _, err := s.LayerFS(target, top, nil).Stat(ctx, file, false); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("nil pin = %v", err)
	}
	if _, err := s.LayerFS(target, top, pin).Stat(ctx, filepath.Join(home, strings.Repeat("a", 300<<10)), false); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("oversized argument = %v", err)
	}

	if err := lfs.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := lfs.Stat(ctx, file, false); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("stat after close = %v", err)
	}
}

func TestCoverageLayerFSStaleSession(t *testing.T) {
	_, m, s, target, home, ctx := layerFixture(t)
	pin := layerControl(t, m, s)
	top := s.Layers()[1]
	lfs := s.LayerFS(target, top, pin)
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatal(err)
	}
	// The old top layer is no longer active: every probe is refused.
	if _, err := lfs.Stat(ctx, home, false); err == nil {
		t.Fatal("stale stat succeeded")
	}
	if err := lfs.PrepareResume(ctx, filepath.Join(home, "x"), 0); err == nil {
		t.Fatal("stale prepare succeeded")
	}
}

func TestCoverageLoginFilesAccess(t *testing.T) {
	_, m, s, target, _, ctx := layerFixture(t)
	pin := layerControl(t, m, s)
	_ = pin
	// While a switched layer is active the login session files are unavailable.
	if err := m.ReadLoginFiles(ctx, s.ID, human, target, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("read with layer = %v", err)
	}
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatal(err)
	}
	// Access checks: unknown session, lost access, no lease, temporary/wrong target.
	if err := m.ReadLoginFiles(ctx, "missing", human, target, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown session = %v", err)
	}
	other := *target
	other.Name = "elsewhere"
	if err := m.ReadLoginFiles(ctx, s.ID, human, &other, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong target = %v", err)
	}
	tmp := *target
	tmp.Temporary = true
	if err := m.ReadLoginFiles(ctx, s.ID, human, &tmp, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("temporary target = %v", err)
	}
	if err := m.CheckAccess(s.ID, human); err != nil {
		t.Fatalf("owner access = %v", err)
	}
	// A second non-human client cannot read until handed access.
	stranger := policy.ClientInfo{Kind: "api", Name: "stranger"}
	if err := m.CheckAccess(s.ID, stranger); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("stranger access = %v", err)
	}
	if err := m.ReadLoginFiles(ctx, s.ID, stranger, target, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("stranger read = %v", err)
	}

	// Successful read callback, then a write callback that sees the session uid.
	called := false
	if err := m.ReadLoginFiles(ctx, s.ID, human, target, func(ch *sftp.Client) error {
		if _, err := ch.Stat("/"); err != nil {
			return err
		}
		called = true
		return nil
	}); err != nil || !called {
		t.Fatalf("read login files = %v called=%v", err, called)
	}
	if err := m.WithLoginFiles(ctx, s.ID, human, target, true, func(ch *sftp.Client, uid uint32, check func() error) error {
		if uid != uint32(os.Getuid()) {
			t.Errorf("uid = %d, want %d", uid, os.Getuid())
		}
		if err := check(); err != nil {
			return err
		}
		w, err := ch.Create("/written")
		if err != nil {
			return err
		}
		defer func() { _ = w.Close() }()
		_, err = w.Write([]byte("via-login"))
		return err
	}); err != nil {
		t.Fatalf("write login files = %v", err)
	}
	if err := m.WithLoginFiles(ctx, s.ID, human, target, false, func(*sftp.Client, uint32, func() error) error {
		return errors.New("callback failed")
	}); err == nil || err.Error() != "callback failed" {
		t.Fatalf("callback error = %v", err)
	}

	// Revoking the lease fails closed before and inside the callback.
	m.RevokeAllLeases("test")
	if err := m.ReadLoginFiles(ctx, s.ID, human, target, func(*sftp.Client) error { return nil }); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("after revoke = %v", err)
	}
	if _, err := s.PinLoginLease(human); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("pin after revoke = %v", err)
	}
}

func TestCoverageControlWriteResizeAndAccess(t *testing.T) {
	_, m, s, _, _, ctx := layerFixture(t)
	if err := s.ExitLayer(ctx); err != nil {
		t.Fatal(err)
	}
	l, err := m.AcquireControl(s.ID, human)
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if m.CheckAccess(s.ID, human) != nil {
		t.Fatal("owner access failed")
	}
	stranger := policy.ClientInfo{Kind: "api", Name: "stranger"}
	if err := m.CheckAccess(s.ID, stranger); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("stranger access = %v", err)
	}
	if err := s.Write(human.Name, l.Epoch, []byte("echo lease-write\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := s.Resize(human.Name, l.Epoch, 24, 80); err != nil {
		t.Fatalf("resize: %v", err)
	}
	// A stale epoch or wrong holder is refused.
	if err := s.Write(human.Name, l.Epoch+1, []byte("x")); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("stale epoch write = %v", err)
	}
	if err := s.Write("someone-else", l.Epoch, []byte("x")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong holder write = %v", err)
	}
	if err := s.Resize(human.Name, l.Epoch+1, 24, 80); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("stale epoch resize = %v", err)
	}
	if err := s.Resize("someone-else", l.Epoch, 24, 80); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("wrong holder resize = %v", err)
	}
	if pending := m.PendingControllers(s.ID); len(pending) != 0 {
		t.Fatalf("pending controllers = %v", pending)
	}
	// Requesting control from another human queues a take-over that is listed.
	other := policy.ClientInfo{Kind: "api", Name: "other-agent"}
	req, err := m.RequestControl(s.ID, other, "want it")
	if err != nil {
		t.Fatalf("request control: %v", err)
	}
	if req == nil {
		t.Fatal("no control request returned")
	}
	_ = req
	// Revoking all leases makes writes fail.
	m.RevokeAllLeases("test")
	if err := s.Write(human.Name, l.Epoch, []byte("x")); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("write after revoke = %v", err)
	}
	if err := s.Resize(human.Name, l.Epoch, 24, 80); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Fatalf("resize after revoke = %v", err)
	}
}

type failingReader struct {
	data []byte
	err  error
	done bool
}

func (r *failingReader) Read(b []byte) (int, error) {
	if !r.done && len(r.data) > 0 {
		n := copy(b, r.data)
		r.data = r.data[n:]
		if len(r.data) == 0 {
			r.done = true
		}
		return n, nil
	}
	return 0, r.err
}
