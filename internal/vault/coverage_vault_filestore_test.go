package vault

import (
	"context"
	"crypto/aes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCoverageFileStoreOpenFailures covers context, empty-path, unreadable
// path and malformed header/body branches of OpenFileStore.
func TestCoverageFileStoreOpenFailures(t *testing.T) {
	ctx := context.Background()
	if _, err := OpenFileStore(canceledCoverageCtx(t), filepath.Join(t.TempDir(), "vault.enc")); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled OpenFileStore = %v", err)
	}
	if _, err := OpenFileStore(ctx, ""); err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("empty path = %v", err)
	}
	dir := t.TempDir()
	if _, err := OpenFileStore(ctx, dir); err == nil {
		t.Fatal("opening a directory must fail")
	}

	body := make([]byte, fileNonceBytes+aes.BlockSize)
	// Invalid JSON after the magic line.
	badJSON := filepath.Join(t.TempDir(), "bad-json.enc")
	raw := append([]byte(fileMagic), []byte("{not-json}\n")...)
	raw = append(raw, body...)
	if err := os.WriteFile(badJSON, raw, filePerm); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileStore(ctx, badJSON); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("bad header JSON = %v, want ErrCorrupt", err)
	}

	// Valid header but a body shorter than nonce + GCM tag.
	line, err := json.Marshal(validCoverageHeader())
	if err != nil {
		t.Fatal(err)
	}
	short := append([]byte(fileMagic), line...)
	short = append(short, '\n')
	short = append(short, make([]byte, 4)...)
	shortPath := filepath.Join(t.TempDir(), "short.enc")
	if err := os.WriteFile(shortPath, short, filePerm); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileStore(ctx, shortPath); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("truncated body = %v, want ErrCorrupt", err)
	}
}

// TestCoverageFileStoreUnlockSaveFailureCreatesLater covers a brand-new store
// whose first Unlock cannot persist the file: the store rolls back to the
// unlocked-never-created state and the next Unlock on a writable path works.
func TestCoverageFileStoreUnlockSaveFailureCreatesLater(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	realPath := filepath.Join(dir, "vault.enc")
	s := mustOpenFileStore(t, realPath)
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), filePerm); err != nil {
		t.Fatal(err)
	}
	s.path = filepath.Join(blocker, "vault.enc")
	if err := s.Unlock(ctx, []byte(storePass)); err == nil {
		t.Fatal("Unlock succeeded although the parent path is a regular file")
	}
	if !s.Locked() || s.persisted || len(s.headerLine) != 0 {
		t.Fatalf("failed first Unlock did not reset state: locked=%v persisted=%v header=%d", s.Locked(), s.persisted, len(s.headerLine))
	}
	s.path = realPath
	if err := s.Unlock(ctx, []byte(storePass)); err != nil {
		t.Fatalf("retry Unlock: %v", err)
	}
	r := ref("created", KindPassword, "h.example.com", "ops", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("Put after retry: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

// TestCoverageFileStoreDecodeBodyRejectsCorruptBody seals well-formed
// ciphertext containing malformed entry sets and checks Unlock reports
// ErrCorrupt for each.
func TestCoverageFileStoreDecodeBodyRejectsCorruptBody(t *testing.T) {
	ctx := context.Background()
	validRef := Ref{Name: "ok", Kind: KindPassword, Target: "h.example.com", User: "ops"}
	cases := map[string]string{
		"invalid json":    `{not-json`,
		"wrong version":   `{"version":2,"entries":[]}`,
		"invalid entry":   `{"version":1,"entries":[{"ref":{"name":"","kind":"password"}}]}`,
		"missing secret":  `{"version":1,"entries":[{"ref":{"name":"ok","kind":"password","target":"h.example.com","user":"ops"},"secret":""}]}`,
		"missing created": `{"version":1,"entries":[{"ref":{"name":"ok","kind":"password","target":"h.example.com","user":"ops"},"secret":"qQ==","updated_at":"2026-01-01T00:00:00Z"}]}`,
	}
	_ = validRef
	for name, plain := range cases {
		path := writeSealedCoverageVault(t, []byte(plain))
		s, err := OpenFileStore(ctx, path)
		if err != nil {
			t.Fatalf("%s: OpenFileStore: %v", name, err)
		}
		if err := s.Unlock(ctx, []byte(storePass)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: Unlock = %v, want ErrCorrupt", name, err)
		}
	}
}

func canceledCoverageCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func writeSealedCoverageVault(t *testing.T, plain []byte) string {
	t.Helper()
	header := validCoverageHeader()
	line, err := json.Marshal(header)
	if err != nil {
		t.Fatal(err)
	}
	headerLine := append(append([]byte(nil), line...), '\n')
	fs := &FileStore{header: header}
	key, aead, err := fs.derive([]byte(storePass))
	if err != nil {
		t.Fatal(err)
	}
	defer Wipe(key)
	nonce := make([]byte, fileNonceBytes)
	sealed := aead.Seal(nonce, nonce, plain, headerLine)
	raw := append([]byte(fileMagic), headerLine...)
	raw = append(raw, sealed...)
	path := filepath.Join(t.TempDir(), "sealed.enc")
	if err := os.WriteFile(path, raw, filePerm); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestCoverageFileStoreSaveFailureRollsBack puts a new entry into a store
// whose save fails at rename time and checks the in-memory state is rolled
// back and the failure is reported.
func TestCoverageFileStoreSaveFailureRollsBack(t *testing.T) {
	ctx := context.Background()
	s := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
	if err := s.Unlock(ctx, []byte(storePass)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	r := ref("new-item", KindPassword, "h.example.com", "ops", "ssh")
	s.path = t.TempDir() // rename(tmpfile, directory) fails
	if err := s.Put(ctx, r, []byte(sentinel)); err == nil {
		t.Fatal("Put succeeded with a directory as the store path")
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("failed Put left the entry behind: %v", err)
	}
	if list, err := s.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("List after failed Put = %v, %v", list, err)
	}
}

// TestCoverageFileStoreRemoveSaveFailureRestoresEntry checks a failed delete
// keeps the entry available.
func TestCoverageFileStoreRemoveSaveFailureRestoresEntry(t *testing.T) {
	ctx := context.Background()
	s := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
	if err := s.Unlock(ctx, []byte(storePass)); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	r := ref("keep", KindPassword, "h.example.com", "ops", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	s.path = t.TempDir()
	if err := s.Delete(ctx, r); err == nil {
		t.Fatal("Delete succeeded with a directory as the store path")
	}
	got, err := s.Get(ctx, r)
	if err != nil || string(got) != sentinel {
		t.Fatalf("Get after failed Delete = %q, %v", got, err)
	}
}

// TestCoverageFileStoreRemainingMethods covers Rotate on a missing binding,
// invalid references to Get/Delete, Lock after Close, and String on a zero
// FileStore.
func TestCoverageFileStoreRemainingMethods(t *testing.T) {
	ctx := context.Background()
	s := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
	if err := s.Unlock(ctx, []byte(storePass)); err != nil {
		t.Fatal(err)
	}
	r := ref("exists", KindPassword, "h.example.com", "ops", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	if err := s.Rotate(ctx, ref("missing", KindPassword, "h.example.com", "ops", "ssh"), []byte("new"), []byte(storePass)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Rotate missing = %v, want ErrNotFound", err)
	}
	if _, err := s.Get(ctx, Ref{}); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Get invalid ref = %v, want ErrInvalidRef", err)
	}
	if err := s.Delete(ctx, Ref{}); !errors.Is(err, ErrInvalidRef) {
		t.Fatalf("Delete invalid ref = %v, want ErrInvalidRef", err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Lock(); !errors.Is(err, ErrClosed) {
		t.Fatalf("Lock after Close = %v, want ErrClosed", err)
	}
	if got := (FileStore{}).String(); got != "FileStore{uninitialized}" {
		t.Fatalf("zero FileStore String = %q", got)
	}
	if got := (FileStore{}).GoString(); got != "FileStore{uninitialized}" {
		t.Fatalf("zero FileStore GoString = %q", got)
	}
}
