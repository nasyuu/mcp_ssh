package vault

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCoverageFileStoreAddRemoveAndPath(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.enc")
	s := mustOpenFileStore(t, path)
	if s.Path() != path {
		t.Fatalf("Path = %q, want %q", s.Path(), path)
	}
	mustUnlock(t, s, storePass)
	r := ref("added", KindPassword, "db.example.com", "deploy", "ssh")

	// Add authenticates the passphrase before writing.
	if err := s.Add(ctx, r, []byte(sentinel), []byte(wrongPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Add wrong pass = %v", err)
	}
	if err := s.Add(ctx, r, []byte(sentinel), nil); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Add empty pass = %v", err)
	}
	if err := s.Add(ctx, r, []byte(sentinel), []byte(storePass)); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if got, err := s.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("Get after Add = %q, %v", got, err)
	}
	// Adding an existing binding must not overwrite it.
	if err := s.Add(ctx, r, []byte("replacement"), []byte(storePass)); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate Add = %v, want ErrExists", err)
	}
	if got, err := s.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("Get after duplicate Add = %q, %v", got, err)
	}
	// Remove authenticates first and refuses while the binding is in use.
	if err := s.Remove(ctx, r, []byte(wrongPass), false); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Remove wrong pass = %v", err)
	}
	if err := s.Remove(ctx, r, []byte(storePass), true); !errors.Is(err, ErrReferenced) {
		t.Fatalf("Remove in use = %v, want ErrReferenced", err)
	}
	if _, err := s.Get(ctx, r); err != nil {
		t.Fatalf("binding lost after refused Remove: %v", err)
	}
	if err := s.Remove(ctx, r, []byte(storePass), false); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Remove = %v, want ErrNotFound", err)
	}
	if err := s.Remove(ctx, r, []byte(storePass), false); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Remove missing = %v, want ErrNotFound", err)
	}
	// The deletion survives reopening the store.
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened := mustOpenFileStore(t, path)
	mustUnlock(t, reopened, storePass)
	if _, err := reopened.Get(ctx, r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed entry reappeared: %v", err)
	}
	if list, err := reopened.List(ctx); err != nil || len(list) != 0 {
		t.Fatalf("List after Remove = %v, %v", list, err)
	}
}

func validCoverageHeader() fileHeader {
	return fileHeader{
		Version: fileVersion,
		KDF: fileKDF{
			Name:      fileKDFName,
			Time:      fileKDFTime,
			MemoryKiB: fileKDFMemoryKiB,
			Threads:   fileKDFThreads,
			Salt:      base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, fileSaltBytes)),
		},
		Cipher: fileCipherName,
	}
}

func writeCoverageVaultFile(t *testing.T, h fileHeader, body []byte) string {
	t.Helper()
	line, err := json.Marshal(h)
	if err != nil {
		t.Fatal(err)
	}
	raw := append([]byte(fileMagic), line...)
	raw = append(raw, '\n')
	raw = append(raw, body...)
	path := filepath.Join(t.TempDir(), "vault.enc")
	if err := os.WriteFile(path, raw, filePerm); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCoverageFileStoreHeaderValidation(t *testing.T) {
	// A structurally valid header with a body long enough to pass the
	// truncated-ciphertext check must load fine.
	body := make([]byte, fileNonceBytes+32)
	if _, err := rand.Read(body); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileStore(context.Background(), writeCoverageVaultFile(t, validCoverageHeader(), body)); err != nil {
		t.Fatalf("valid header rejected: %v", err)
	}
	saltTooLong := base64.StdEncoding.EncodeToString(make([]byte, maxKDFSaltBytes+1))
	saltTooShort := base64.StdEncoding.EncodeToString(make([]byte, 4))
	for name, mutate := range map[string]func(*fileHeader){
		"version":         func(h *fileHeader) { h.Version = 2 },
		"cipher":          func(h *fileHeader) { h.Cipher = "chacha20" },
		"kdf name":        func(h *fileHeader) { h.KDF.Name = "scrypt" },
		"time zero":       func(h *fileHeader) { h.KDF.Time = 0 },
		"time huge":       func(h *fileHeader) { h.KDF.Time = maxKDFTime + 1 },
		"memory zero":     func(h *fileHeader) { h.KDF.MemoryKiB = 0 },
		"memory huge":     func(h *fileHeader) { h.KDF.MemoryKiB = maxKDFMemoryKiB + 1 },
		"threads zero":    func(h *fileHeader) { h.KDF.Threads = 0 },
		"threads huge":    func(h *fileHeader) { h.KDF.Threads = maxKDFThreads + 1 },
		"salt bad base64": func(h *fileHeader) { h.KDF.Salt = "%%%" },
		"salt short":      func(h *fileHeader) { h.KDF.Salt = saltTooShort },
		"salt long":       func(h *fileHeader) { h.KDF.Salt = saltTooLong },
	} {
		h := validCoverageHeader()
		mutate(&h)
		if _, err := OpenFileStore(context.Background(), writeCoverageVaultFile(t, h, body)); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: OpenFileStore = %v, want ErrCorrupt", name, err)
		}
	}
}

// covKeychainBackend is an isolated in-memory KeychainBackend; it never
// invokes a platform tool.
type covKeychainBackend struct {
	mu        sync.Mutex
	items     map[string][]byte
	available bool
	list      []string
}

func (b *covKeychainBackend) Available() bool { return b.available }

func (b *covKeychainBackend) Put(_ context.Context, account string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.items == nil {
		b.items = map[string][]byte{}
	}
	b.items[account] = bytes.Clone(payload)
	return nil
}

func (b *covKeychainBackend) Get(_ context.Context, account string) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	payload, ok := b.items[account]
	if !ok {
		return nil, ErrNotFound
	}
	return bytes.Clone(payload), nil
}

func (b *covKeychainBackend) Delete(_ context.Context, account string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[account]; !ok {
		return ErrNotFound
	}
	delete(b.items, account)
	return nil
}

func (b *covKeychainBackend) List(context.Context) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.list...), nil
}

func TestCoverageKeychainOpenWithInjectedBackendAndListDebug(t *testing.T) {
	ctx := context.Background()
	backend := &covKeychainBackend{available: true, items: map[string][]byte{}}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ks, err := OpenKeychainStore("mssh-cov", WithKeychainBackend(backend), WithKeychainLogger(logger))
	if err != nil {
		t.Fatalf("OpenKeychainStore with backend: %v", err)
	}
	if ks.Service() != "mssh-cov" {
		t.Fatalf("Service = %q", ks.Service())
	}
	r := ref("listed", KindPassword, "h.example.com", "bob", "ssh")
	if err := ks.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got, err := ks.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("Get = %q, %v", got, err)
	}
	// List skips accounts it cannot parse and items that vanished between
	// list and get, logging each skip at debug level.
	gone := accountFor(ref("gone", KindPassword, "h.example.com", "bob", "ssh"))
	backend.list = []string{accountFor(r), "not-a-valid-account", gone}
	metas, err := ks.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 || metas[0].Ref.Name != "listed" {
		t.Fatalf("List = %+v", metas)
	}
	if !bytes.Contains(logBuf.Bytes(), []byte("skipping malformed or vanished keychain account")) {
		t.Fatalf("skip was not logged: %s", logBuf.String())
	}
	if err := ks.Close(); err != nil {
		t.Fatal(err)
	}
}
