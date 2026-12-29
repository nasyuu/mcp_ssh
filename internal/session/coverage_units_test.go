package session

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/lease"
)

func TestCoverageLayerExitMapping(t *testing.T) {
	cases := []struct {
		code int
		want error
	}{
		{40, files.ErrNotAuthorized},
		{41, files.ErrNotAuthorized},
		{42, files.ErrNotAuthorized},
		{43, files.ErrValidation},
		{44, files.ErrLimit},
		{45, files.ErrConflict},
		{46, files.ErrConflict},
		{47, fs.ErrNotExist},
		{48, files.ErrConflict},
		{49, files.ErrUnavailable},
		{0, files.ErrUnavailable},
	}
	for _, tc := range cases {
		err := layerFSExit(tc.code)
		if !errors.Is(err, tc.want) {
			t.Errorf("layerFSExit(%d) = %v, want %v", tc.code, err, tc.want)
		}
	}
}

func TestCoverageLayerArgumentValidation(t *testing.T) {
	if cmd, err := layerFSArgs("a", "b c"); err != nil || !strings.Contains(cmd, `'b c'`) {
		t.Fatalf("layerFSArgs = %q, %v", cmd, err)
	}
	for _, bad := range []string{"", "x\x01y", strings.Repeat("a", 256<<10+1)} {
		if _, err := layerFSArgs(bad); !errors.Is(err, files.ErrValidation) {
			t.Errorf("layerFSArgs(%q) = %v", bad, err)
		}
	}
	if cmd, err := layerArgs("a", "b c"); err != nil || !strings.Contains(cmd, `'b c'`) {
		t.Fatalf("layerArgs = %q, %v", cmd, err)
	}
	for _, bad := range []string{"", "x\x01y", strings.Repeat("a", 4097)} {
		if _, err := layerArgs(bad); !errors.Is(err, errcode.ErrInvalidArgument) {
			t.Errorf("layerArgs(%q) = %v", bad, err)
		}
	}
}

func TestCoverageValidSHA256(t *testing.T) {
	if !validSHA256(strings.Repeat("a", 64)) {
		t.Fatal("lowercase hex digest rejected")
	}
	for _, bad := range []string{"", strings.Repeat("a", 63), strings.Repeat("A", 64), strings.Repeat("g", 64)} {
		if validSHA256(bad) {
			t.Errorf("validSHA256(%q) = true", bad)
		}
	}
}

func TestCoverageLeaseErrorMapping(t *testing.T) {
	if leaseDenied(nil) != nil {
		t.Fatal("nil lease error must stay nil")
	}
	if err := leaseDenied(lease.ErrTaken); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Errorf("taken = %v", err)
	}
	if err := leaseDenied(lease.ErrNotHolder); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Errorf("not holder = %v", err)
	}
	if err := leaseDenied(lease.ErrStale); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Errorf("stale = %v", err)
	}
	if err := leaseDenied(lease.ErrExpired); errcode.Code(err) != errcode.CodeSessionTakenOver {
		t.Errorf("expired = %v", err)
	}
	if err := leaseDenied(lease.ErrReleased); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Errorf("released = %v", err)
	}
	other := errors.New("other")
	if err := leaseDenied(other); !errors.Is(err, other) {
		t.Errorf("other = %v", err)
	}
}

func TestCoverageSessionTimingDefaults(t *testing.T) {
	m := &Manager{}
	if m.leaseTTL() != DefaultLeaseTTL || m.queueTTL() != DefaultTakeoverQueueTTL || m.transferTTL() != DefaultTransferTTL {
		t.Fatal("default timings mismatch")
	}
	m.opts.LeaseTTL = time.Second
	m.opts.TakeoverQueueTTL = 2 * time.Second
	m.opts.TransferTTL = 3 * time.Second
	if m.leaseTTL() != time.Second || m.queueTTL() != 2*time.Second || m.transferTTL() != 3*time.Second {
		t.Fatal("configured timings not returned")
	}
}

func TestCoverageReadOnlyAttachmentSecret(t *testing.T) {
	a := &Attachment{}
	if err := a.WriteSecret([]byte("secret")); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("read-only secret = %v", err)
	}
}

type failingStore struct{ err error }

func (f failingStore) Save(Record) error       { return f.err }
func (f failingStore) List() ([]Record, error) { return nil, f.err }
func (f failingStore) Delete(ID) error         { return f.err }

func TestCoverageFileStoreSaveListDelete(t *testing.T) {
	dir := t.TempDir()
	store := NewFileStore(dir)
	if got, err := store.List(); err != nil || len(got) != 0 {
		t.Fatalf("empty list = %v, %v", got, err)
	}
	rec := Record{ID: "s-one", Client: "cli/tester", Status: StatusReady}
	if err := store.Save(rec); err != nil {
		t.Fatalf("save: %v", err)
	}
	// Non-JSON files and directories inside the sessions dir are ignored.
	sessions := filepath.Join(dir, "sessions")
	if err := os.WriteFile(filepath.Join(sessions, "notes.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(sessions, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	got, err := store.List()
	if err != nil || len(got) != 1 || got[0].ID != "s-one" {
		t.Fatalf("list = %+v, %v", got, err)
	}
	if err := store.Delete("missing"); err != nil {
		t.Fatalf("delete missing: %v", err)
	}
	if err := store.Delete("s-one"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, err := store.List(); err != nil || len(got) != 0 {
		t.Fatalf("list after delete = %v, %v", got, err)
	}
	// A corrupt record is reported.
	if err := os.WriteFile(filepath.Join(sessions, "bad.json"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil || !strings.Contains(err.Error(), "decode bad.json") {
		t.Fatalf("corrupt list = %v", err)
	}
	if err := os.Remove(filepath.Join(sessions, "bad.json")); err != nil {
		t.Fatal(err)
	}
	// A read error on a record is reported.
	if err := os.Mkdir(filepath.Join(sessions, "unreadable.json"), 0o700); err != nil {
		t.Fatal(err)
	}
	// Directories with a .json suffix are still skipped by IsDir, so force a
	// read error through a sessions path that is a file.
	if err := os.RemoveAll(sessions); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessions, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.List(); err == nil {
		t.Fatal("list with sessions-as-file must fail")
	}
	if err := store.Save(rec); err == nil {
		t.Fatal("save with sessions-as-file must fail")
	}
	if err := os.Remove(sessions); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageManagerStoreFailures(t *testing.T) {
	boom := errors.New("store boom")
	m := NewManager(Options{Store: failingStore{err: boom}})
	if err := m.Forget("missing"); !errors.Is(err, boom) {
		t.Fatalf("forget = %v", err)
	}
	// saveRecord logs and continues when the store rejects a record.
	m.saveRecord(Record{ID: "s-one"})
	if err := m.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	// A nil store is accepted.
	if err := NewManager(Options{}).Forget("missing"); err != nil {
		t.Fatalf("nil store forget = %v", err)
	}
}
