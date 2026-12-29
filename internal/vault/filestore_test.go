package vault

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/redact"
)

// Fake secrets only. Never use a real credential in a test (SECURITY.md).
const (
	sentinel     = "S3ntinel-Pw-for-POC10!"
	sentinelKey  = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUg\n-----END OPENSSH PRIVATE KEY-----"
	storePass    = "correct horse battery staple"
	wrongPass    = "not the passphrase"
	defaultPass  = "vault-test-passphrase"
	kbPassphrase = "123456"
)

func ref(name string, kind Kind, target, user, stage string) Ref {
	return Ref{Name: name, Kind: kind, Target: target, User: user, Stage: stage}
}

func mustOpenFileStore(t *testing.T, path string, opts ...FileOption) *FileStore {
	t.Helper()
	s, err := OpenFileStore(context.Background(), path, opts...)
	if err != nil {
		t.Fatalf("OpenFileStore(%q): %v", path, err)
	}
	return s
}

func mustUnlock(t *testing.T, s Store, pass string) {
	t.Helper()
	if err := s.Unlock(context.Background(), []byte(pass)); err != nil {
		t.Fatalf("Unlock: %v", err)
	}
}

func TestPOC10_FileStore_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)

	if !s.Locked() {
		t.Fatal("a freshly opened file store must start locked")
	}
	if err := s.Put(context.Background(), ref("prod-db", KindPassword, "db.example.com", "deploy", "ssh"), []byte(sentinel)); !errors.Is(err, ErrLocked) {
		t.Fatalf("Put while locked = %v, want ErrLocked", err)
	}
	mustUnlock(t, s, storePass)

	r := ref("prod-db", KindPassword, "db.example.com", "deploy", "ssh")
	if err := s.Put(context.Background(), r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if s.Locked() {
		t.Fatal("store must be unlocked after a successful Unlock")
	}
	got, err := s.Get(context.Background(), r)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if string(got) != sentinel {
		t.Fatalf("Get returned %q", got)
	}
	// The returned slice must be a copy: wiping it must not affect the store.
	Wipe(got)
	again, err := s.Get(context.Background(), r)
	if err != nil {
		t.Fatalf("Get after wipe: %v", err)
	}
	if string(again) != sentinel {
		t.Fatalf("Get after wiping the previous result returned %q", again)
	}

	if err := s.Delete(context.Background(), r); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.Get(context.Background(), r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := s.Delete(context.Background(), r); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_AllKindsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	kinds := map[Kind]string{
		KindPassword:            sentinel,
		KindPrivateKey:          sentinelKey,
		KindKeyPassphrase:       "key-pass-" + sentinel,
		KindToken:               "tok_" + sentinel,
		KindKeyboardInteractive: "kbd-" + sentinel,
	}
	for kind, secret := range kinds {
		r := ref("entry-"+string(kind), kind, "h.example.com", "bob", "ssh")
		if err := s.Put(context.Background(), r, []byte(secret)); err != nil {
			t.Fatalf("Put(%s): %v", kind, err)
		}
		got, err := s.Get(context.Background(), r)
		if err != nil {
			t.Fatalf("Get(%s): %v", kind, err)
		}
		if string(got) != secret {
			t.Fatalf("Get(%s) = %q", kind, got)
		}
	}
	list, err := s.List(context.Background())
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != len(kinds) {
		t.Fatalf("List returned %d entries, want %d", len(list), len(kinds))
	}
	for _, m := range list {
		if m.Length == 0 {
			t.Errorf("Length must be the secret length for %s", m.Ref.Name)
		}
		if m.CreatedAt.IsZero() || m.UpdatedAt.IsZero() {
			t.Errorf("timestamps must be set for %s", m.Ref.Name)
		}
	}
}

func TestPOC10_FileStore_LockedRejectsOperations(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	r := ref("x", KindPassword, "h", "u", "ssh")
	ctx := context.Background()
	if err := s.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrLocked) {
		t.Errorf("Put = %v, want ErrLocked", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrLocked) {
		t.Errorf("Get = %v, want ErrLocked", err)
	}
	if err := s.Delete(ctx, r); !errors.Is(err, ErrLocked) {
		t.Errorf("Delete = %v, want ErrLocked", err)
	}
	if _, err := s.List(ctx); !errors.Is(err, ErrLocked) {
		t.Errorf("List = %v, want ErrLocked", err)
	}
	if err := s.Lock(); err != nil {
		t.Errorf("Lock on a locked store = %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_WrongPassphraseThenCorrect(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	r := ref("db", KindPassword, "h.example.com", "deploy", "ssh")
	if err := s.Put(context.Background(), r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2 := mustOpenFileStore(t, path)
	err := s2.Unlock(context.Background(), []byte(wrongPass))
	if !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with wrong passphrase = %v, want ErrWrongPassphrase", err)
	}
	if !s2.Locked() {
		t.Fatal("a failed Unlock must leave the store locked")
	}
	if _, err := s2.Get(context.Background(), r); !errors.Is(err, ErrLocked) {
		t.Fatalf("Get after failed Unlock = %v, want ErrLocked", err)
	}
	mustUnlock(t, s2, storePass)
	got, err := s2.Get(context.Background(), r)
	if err != nil {
		t.Fatalf("Get after correct Unlock: %v", err)
	}
	if string(got) != sentinel {
		t.Fatalf("Get = %q", got)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_EmptyPassphraseRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	if err := s.Unlock(context.Background(), []byte("")); !errors.Is(err, ErrEmptyPassphrase) {
		t.Fatalf("Unlock with empty passphrase = %v, want ErrEmptyPassphrase", err)
	}
	if !s.Locked() {
		t.Fatal("store must stay locked")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_FirstUnlockSetsPassphrase(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	ctx := context.Background()
	// A brand-new file has no passphrase yet: the first unlock defines it.
	mustUnlock(t, s, "first-"+storePass)
	// Unlocking an already unlocked store re-verifies instead of switching keys.
	if err := s.Unlock(ctx, []byte("other-"+storePass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("second Unlock with another passphrase = %v, want ErrWrongPassphrase", err)
	}
	if err := s.Put(ctx, ref("db", KindPassword, "h", "u", "ssh"), []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	s2 := mustOpenFileStore(t, path)
	if err := s2.Unlock(ctx, []byte("other-"+storePass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with another passphrase = %v, want ErrWrongPassphrase", err)
	}
	mustUnlock(t, s2, "first-"+storePass)
	if err := s2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_ReopenAfterFirstUnlockWithoutPut(t *testing.T) {
	// Unlocking a new store persists it immediately so the passphrase
	// is fixed even before the first Put.
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("store file should exist after the first unlock: %v", err)
	}
	s2 := mustOpenFileStore(t, path)
	if err := s2.Unlock(context.Background(), []byte(wrongPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with wrong passphrase = %v, want ErrWrongPassphrase", err)
	}
	mustUnlock(t, s2, storePass)
	list, err := s2.List(context.Background())
	if err != nil || len(list) != 0 {
		t.Fatalf("List on fresh store = %v, %d", err, len(list))
	}
	if err := s2.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestPOC10_FileStore_PersistenceAcrossRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	a := ref("alpha", KindPassword, "a.example.com", "alice", "ssh")
	b := ref("beta", KindPrivateKey, "b.example.com", "bob", "ssh")

	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	if err := s.Put(context.Background(), a, []byte(sentinel)); err != nil {
		t.Fatalf("Put a: %v", err)
	}
	if err := s.Put(context.Background(), b, []byte(sentinelKey)); err != nil {
		t.Fatalf("Put b: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2 := mustOpenFileStore(t, path)
	if !s2.Locked() {
		t.Fatal("reopened store must start locked")
	}
	if _, err := s2.Get(context.Background(), a); !errors.Is(err, ErrLocked) {
		t.Fatalf("Get before re-unlock = %v, want ErrLocked", err)
	}
	mustUnlock(t, s2, storePass)
	for _, r := range []Ref{a, b} {
		if _, err := s2.Get(context.Background(), r); err != nil {
			t.Errorf("Get(%s) after restart: %v", r.Name, err)
		}
	}
	list, err := s2.List(context.Background())
	if err != nil || len(list) != 2 {
		t.Fatalf("List after restart = %v (%d entries)", err, len(list))
	}
	// A wrong passphrase is still rejected after the restart.
	if err := s2.Lock(); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if err := s2.Unlock(context.Background(), []byte(wrongPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with wrong passphrase after restart = %v, want ErrWrongPassphrase", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_ErrUnbound(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	stored := ref("prod-db", KindPassword, "db.example.com", "deploy", "ssh")
	if err := s.Put(context.Background(), stored, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	ctx := context.Background()
	cases := map[string]Ref{
		"target":    ref("prod-db", KindPassword, "staging.example.com", "deploy", "ssh"),
		"user":      ref("prod-db", KindPassword, "db.example.com", "root", "ssh"),
		"stage":     ref("prod-db", KindPassword, "db.example.com", "deploy", "sudo"),
		"empty":     ref("prod-db", KindPassword, "", "", ""),
		"different": ref("prod-db", KindPassword, "db.example.com", "deploy", "other"),
	}
	for name, r := range cases {
		got, err := s.Get(ctx, r)
		if !errors.Is(err, ErrUnbound) {
			t.Errorf("Get with %s binding mismatch = %v (secret %q), want ErrUnbound", name, err, got)
			continue
		}
		if strings.Contains(err.Error(), sentinel) {
			t.Errorf("ErrUnbound message leaks the secret: %q", err)
		}
		if !strings.Contains(err.Error(), stored.Target) {
			t.Errorf("ErrUnbound message should name the stored binding for debugging: %q", err)
		}
	}
	// A different name or kind is simply another, missing entry.
	if _, err := s.Get(ctx, ref("other", KindPassword, "db.example.com", "deploy", "ssh")); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get with another name = %v, want ErrNotFound", err)
	}
	if _, err := s.Get(ctx, ref("prod-db", KindToken, "db.example.com", "deploy", "ssh")); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get with another kind = %v, want ErrNotFound", err)
	}
	// Delete is bound as well: the wrong binding must not remove the entry.
	if err := s.Delete(ctx, ref("prod-db", KindPassword, "staging.example.com", "deploy", "ssh")); !errors.Is(err, ErrUnbound) {
		t.Errorf("Delete with mismatched binding = %v, want ErrUnbound", err)
	}
	if _, err := s.Get(ctx, stored); err != nil {
		t.Errorf("entry must survive an unbound Delete: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_ListMetadataOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	ctx := context.Background()
	secrets := map[string]string{"db": sentinel, "key": sentinelKey}
	for name, secret := range secrets {
		if err := s.Put(ctx, ref(name, KindPassword, "h.example.com", "bob", "ssh"), []byte(secret)); err != nil {
			t.Fatalf("Put %s: %v", name, err)
		}
	}
	list, err := s.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(list) != len(secrets) {
		t.Fatalf("List returned %d entries", len(list))
	}
	for _, m := range list {
		if want := len(secrets[m.Ref.Name]); m.Length != want {
			t.Errorf("Length = %d, want %d", m.Length, want)
		}
		if m.Ref.Kind != KindPassword || m.Ref.Target != "h.example.com" || m.Ref.User != "bob" || m.Ref.Stage != "ssh" {
			t.Errorf("metadata lost the binding: %+v", m.Ref)
		}
		for _, repr := range []string{fmt.Sprintf("%v", m), fmt.Sprintf("%+v", m), fmt.Sprintf("%#v", m)} {
			if strings.Contains(repr, sentinel) || strings.Contains(repr, "b3BlbnNza") {
				t.Errorf("Metadata formatting leaks a secret: %q", repr)
			}
		}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if bytes.Contains(raw, []byte(sentinel)) || bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString([]byte(sentinel)))) {
		t.Fatalf("json.Marshal(List) leaks a secret: %s", raw)
	}
	if !bytes.Contains(raw, []byte(`"name":"db"`)) {
		t.Fatalf("json.Marshal(List) must keep the reference: %s", raw)
	}
	// Sorted by name for stable output.
	if list[0].Ref.Name != "db" || list[1].Ref.Name != "key" {
		t.Errorf("List is not sorted by name: %v, %v", list[0].Ref.Name, list[1].Ref.Name)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_FileBytesEncrypted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	if err := s.Put(context.Background(), ref("db", KindPassword, "h.example.com", "bob", "ssh"), []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.HasPrefix(raw, []byte("MSHV1\n")) {
		t.Fatalf("file must start with the MSHV1 magic, got %q", raw[:min(len(raw), 16)])
	}
	for _, needle := range []string{sentinel, "h.example.com", storePass, base64.StdEncoding.EncodeToString([]byte(sentinel))} {
		if bytes.Contains(raw, []byte(needle)) {
			t.Fatalf("file bytes contain %q", needle)
		}
	}
	// Header: magic line + JSON header line.
	nl := bytes.IndexByte(raw[len("MSHV1\n"):], '\n')
	if nl < 0 {
		t.Fatal("header line not terminated")
	}
	var header struct {
		Version int `json:"version"`
		KDF     struct {
			Name      string `json:"name"`
			Time      int    `json:"time"`
			MemoryKiB int    `json:"memory_kib"`
			Threads   int    `json:"threads"`
			Salt      string `json:"salt"`
		} `json:"kdf"`
		Cipher string `json:"cipher"`
	}
	if err := json.Unmarshal(raw[len("MSHV1\n"):len("MSHV1\n")+nl], &header); err != nil {
		t.Fatalf("header line is not JSON: %v (%s)", err, raw[:nl+8])
	}
	if header.Version != 1 || header.KDF.Name != "argon2id" || header.KDF.Time != 1 || header.KDF.MemoryKiB != 64*1024 || header.KDF.Threads != 2 || header.Cipher != "aes-256-gcm" {
		t.Errorf("unexpected header: %+v", header)
	}
	salt, err := base64.StdEncoding.DecodeString(header.KDF.Salt)
	if err != nil || len(salt) != 16 {
		t.Errorf("salt must decode to 16 bytes, got %d (%v)", len(salt), err)
	}
	body := raw[len("MSHV1\n")+nl+1:]
	if len(body) < 12+16 {
		t.Errorf("body must hold nonce + GCM ciphertext, got %d bytes", len(body))
	}
	if bytes.Equal(body[12:12+16], []byte(sentinel)) {
		t.Fatal("ciphertext starts with plaintext")
	}

	assertOwnerOnly(t, "vault file", path, 0o600)
	assertOwnerOnly(t, "store directory", dir, 0o700)
	// No temporary files left behind.
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 || entries[0].Name() != "vault.enc" {
		t.Errorf("unexpected files in the store directory: %v", entries)
	}
}

func TestPOC10_FileStore_TamperedFileRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	if err := s.Put(context.Background(), ref("db", KindPassword, "h", "u", "ssh"), []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Flip one ciphertext byte: GCM authentication must fail.
	raw[len(raw)-1] ^= 0x01
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	s2 := mustOpenFileStore(t, path)
	if err := s2.Unlock(context.Background(), []byte(storePass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock on tampered file = %v, want ErrWrongPassphrase", err)
	}
	if err := s2.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_GarbageFileRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	if err := os.WriteFile(path, []byte("this is not a vault file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenFileStore(context.Background(), path); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("OpenFileStore on garbage = %v, want ErrCorrupt", err)
	}
}

func TestPOC10_FileStore_LockClearsAndReunlock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	r := ref("db", KindPassword, "h", "u", "ssh")
	if err := s.Put(context.Background(), r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Lock(); err != nil {
		t.Fatalf("Lock: %v", err)
	}
	if !s.Locked() {
		t.Fatal("Locked() must be true after Lock")
	}
	if _, err := s.Get(context.Background(), r); !errors.Is(err, ErrLocked) {
		t.Fatalf("Get after Lock = %v, want ErrLocked", err)
	}
	if err := s.Unlock(context.Background(), []byte(wrongPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with wrong passphrase after Lock = %v, want ErrWrongPassphrase", err)
	}
	mustUnlock(t, s, storePass)
	got, err := s.Get(context.Background(), r)
	if err != nil || string(got) != sentinel {
		t.Fatalf("Get after re-unlock = %q, %v", got, err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_CloseThenUseRejected(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	r := ref("db", KindPassword, "h", "u", "ssh")
	if err := s.Put(context.Background(), r, []byte(sentinel)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !s.Locked() {
		t.Fatal("a closed store reports itself as locked")
	}
	if err := s.Close(); err != nil {
		t.Errorf("Close twice = %v, want nil", err)
	}
	ctx := context.Background()
	if err := s.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrClosed) {
		t.Errorf("Put after Close = %v, want ErrClosed", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, ErrClosed) {
		t.Errorf("Get after Close = %v, want ErrClosed", err)
	}
	if _, err := s.List(ctx); !errors.Is(err, ErrClosed) {
		t.Errorf("List after Close = %v, want ErrClosed", err)
	}
	if err := s.Unlock(ctx, []byte(storePass)); !errors.Is(err, ErrClosed) {
		t.Errorf("Unlock after Close = %v, want ErrClosed", err)
	}
}

func TestPOC10_FileStore_CancelledContext(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Unlock(ctx, []byte(storePass)); !errors.Is(err, context.Canceled) {
		t.Fatalf("Unlock with cancelled context = %v, want context.Canceled", err)
	}
	mustUnlock(t, s, storePass)
	r := ref("db", KindPassword, "h", "u", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); !errors.Is(err, context.Canceled) {
		t.Errorf("Put = %v, want context.Canceled", err)
	}
	if _, err := s.Get(ctx, r); !errors.Is(err, context.Canceled) {
		t.Errorf("Get = %v, want context.Canceled", err)
	}
	if err := s.Delete(ctx, r); !errors.Is(err, context.Canceled) {
		t.Errorf("Delete = %v, want context.Canceled", err)
	}
	if _, err := s.List(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("List = %v, want context.Canceled", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_InvalidRef(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	ctx := context.Background()
	bad := map[string]Ref{
		"empty name":   ref("", KindPassword, "h", "u", "ssh"),
		"unknown kind": ref("x", Kind("certificate"), "h", "u", "ssh"),
		"empty kind":   ref("x", Kind(""), "h", "u", "ssh"),
		"pipe in name": ref("a|b", KindPassword, "h", "u", "ssh"),
		"pipe in user": ref("x", KindPassword, "h", "u|v", "ssh"),
		"control char": ref("x\n", KindPassword, "h", "u", "ssh"),
		"too long":     ref(strings.Repeat("n", 300), KindPassword, "h", "u", "ssh"),
	}
	for name, r := range bad {
		if err := s.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("Put with %s = %v, want ErrInvalidRef", name, err)
		}
	}
	if err := s.Put(ctx, ref("empty-secret", KindPassword, "h", "u", "ssh"), []byte("")); !errors.Is(err, ErrEmptySecret) {
		t.Errorf("Put with empty secret = %v, want ErrEmptySecret", err)
	}
	list, err := s.List(ctx)
	if err != nil || len(list) != 0 {
		t.Errorf("invalid puts must not create entries: %v, %d", err, len(list))
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_OverwriteKeepsCreatedAt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	ctx := context.Background()
	r := ref("db", KindPassword, "h", "u", "ssh")
	if err := s.Put(ctx, r, []byte("first-"+sentinel)); err != nil {
		t.Fatal(err)
	}
	first, _ := s.List(ctx)
	time.Sleep(2 * time.Millisecond)
	if err := s.Put(ctx, r, []byte("second-"+sentinel)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, r)
	if err != nil || string(got) != "second-"+sentinel {
		t.Fatalf("Get after overwrite = %q, %v", got, err)
	}
	list, _ := s.List(ctx)
	if len(list) != 1 {
		t.Fatalf("overwrite created a second entry: %d", len(list))
	}
	if !list[0].CreatedAt.Equal(first[0].CreatedAt) {
		t.Errorf("CreatedAt changed on overwrite: %v -> %v", first[0].CreatedAt, list[0].CreatedAt)
	}
	if list[0].UpdatedAt.Before(first[0].UpdatedAt) {
		t.Errorf("UpdatedAt did not advance: %v", list[0].UpdatedAt)
	}
	if list[0].Length != len("second-"+sentinel) {
		t.Errorf("Length = %d", list[0].Length)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestPOC10_FileStore_ConcurrentAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	ctx := context.Background()
	const n = 8
	for i := range n {
		if err := s.Put(ctx, ref(fmt.Sprintf("item-%d", i), KindPassword, "h", "u", "ssh"), []byte(fmt.Sprintf("%s-%d", sentinel, i))); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 3*n)
	for i := range n {
		wg.Add(3)
		r := ref(fmt.Sprintf("item-%d", i), KindPassword, "h", "u", "ssh")
		want := fmt.Sprintf("%s-%d", sentinel, i)
		go func() {
			defer wg.Done()
			got, err := s.Get(ctx, r)
			if err != nil || string(got) != want {
				errs <- fmt.Errorf("Get(%s) = %q, %v", r.Name, got, err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := s.List(ctx); err != nil {
				errs <- err
			}
		}()
		go func() {
			defer wg.Done()
			if err := s.Put(ctx, r, []byte(want)); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// captureHandler records every slog record so tests can scan for leaks.
type captureHandler struct {
	mu       sync.Mutex
	records  []string
	attrvals []any
}

func (h *captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, rec slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.records = append(h.records, rec.Message)
	rec.Attrs(func(a slog.Attr) bool {
		h.attrvals = append(h.attrvals, a.Value.Resolve().Any())
		return true
	})
	return nil
}

func (h *captureHandler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *captureHandler) WithGroup(string) slog.Handler        { return h }

func (h *captureHandler) leak(secrets ...string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range secrets {
		for _, m := range h.records {
			if strings.Contains(m, s) {
				return "message " + m
			}
		}
		for _, v := range h.attrvals {
			if fmt.Sprint(v) == s {
				return "attr " + fmt.Sprint(v)
			}
		}
	}
	return ""
}

func TestPOC10_FileStore_NoSecretInLogsOrStringFormatting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "vault.enc")
	h := &captureHandler{}
	s := mustOpenFileStore(t, path, WithFileLogger(slog.New(h)))
	ctx := context.Background()
	r := ref("db", KindPassword, "h.example.com", "bob", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrLocked) {
		t.Fatalf("Put while locked = %v", err)
	}
	mustUnlock(t, s, defaultPass) // new file: this defines the passphrase
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, r); err != nil {
		t.Fatal(err)
	}
	if _, err := s.List(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := s.Get(ctx, ref("db", KindPassword, "other", "bob", "ssh"))
	if err == nil {
		t.Fatal("expected an unbound error")
	}
	if err := s.Delete(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := s.Lock(); err != nil {
		t.Fatal(err)
	}
	if err := s.Unlock(ctx, []byte(wrongPass)); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("Unlock with wrong passphrase = %v, want ErrWrongPassphrase", err)
	}
	mustUnlock(t, s, defaultPass)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	for _, secret := range []string{sentinel, defaultPass, wrongPass} {
		if where := h.leak(secret); where != "" {
			t.Errorf("log output contains the secret (%s)", where)
		}
		for _, repr := range []string{fmt.Sprintf("%v", s), fmt.Sprintf("%v", *s), fmt.Sprintf("%+v", s), fmt.Sprintf("%#v", s), fmt.Sprintf("%v", h)} {
			if strings.Contains(repr, secret) {
				t.Errorf("formatting the store leaks a secret: %q", repr)
			}
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("error message leaks a secret: %q", err)
		}
	}
	if len(h.records) == 0 {
		t.Error("expected the store to log its operations")
	}
	// The redactor must also see every value the store could ever print.
	red := redact.New()
	for _, m := range h.records {
		if red.ContainsSecret(m) {
			t.Errorf("log message matches a sensitive pattern: %q", m)
		}
	}
}

func TestPOC10_Metadata_NeverHoldsSecret(t *testing.T) {
	m := Metadata{Ref: ref("db", KindPassword, "h", "u", "ssh"), CreatedAt: time.Now(), UpdatedAt: time.Now(), Length: len(sentinel)}
	raw, _ := json.Marshal(m)
	if strings.Contains(string(raw), sentinel) {
		t.Fatal("metadata leaked the secret")
	}
	if m.Length != len(sentinel) {
		t.Fatalf("Length = %d", m.Length)
	}
}

func TestPOC10_FileStore_CreatesParentDirectory(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "nested", "vault.enc")
	s := mustOpenFileStore(t, path)
	mustUnlock(t, s, storePass)
	if err := s.Put(context.Background(), ref("db", KindPassword, "h", "u", "ssh"), []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	assertOwnerOnly(t, "created directory", filepath.Join(root, "nested"), 0o700)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRotateRollbackOnWriteFailure(t *testing.T) {
	ctx := t.Context()
	s := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	mustUnlock(t, s, storePass)
	r := ref("item", KindPassword, "node", "ops", "ssh")
	if err := s.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	s.path = t.TempDir()
	if err := s.Rotate(ctx, r, []byte("replacement"), []byte(storePass)); err == nil {
		t.Fatal("replaced directory")
	}
	got, err := s.Get(ctx, r)
	defer Wipe(got)
	if err != nil || string(got) != sentinel {
		t.Fatal("lost prior value on failed save")
	}
}
