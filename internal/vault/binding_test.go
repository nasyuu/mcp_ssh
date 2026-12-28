package vault

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A credential is bound to a target and a user (Q134). Put must refuse a
// ref that would store a secret usable for any target or any user.
func TestPOC10_PutRejectsUnboundRef(t *testing.T) {
	ctx := context.Background()
	unbound := map[string]Ref{
		"empty target": ref("db", KindPassword, "", "bob", "ssh"),
		"blank target": ref("db", KindPassword, " \t", "bob", "ssh"),
		"empty user":   ref("db", KindPassword, "h.example.com", "", "ssh"),
		"blank user":   ref("db", KindPassword, "h.example.com", "\n", "ssh"),
		"nothing":      ref("db", KindPassword, "", "", ""),
	}
	for name, r := range unbound {
		t.Run(name, func(t *testing.T) {
			fs := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
			mustUnlock(t, fs, storePass)
			if err := fs.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrInvalidRef) {
				t.Errorf("FileStore.Put = %v, want ErrInvalidRef", err)
			}
			if list, err := fs.List(ctx); err != nil || len(list) != 0 {
				t.Errorf("FileStore kept %d entries of an unbound Put (%v)", len(list), err)
			}
			if err := fs.Close(); err != nil {
				t.Fatal(err)
			}

			fake := &fakeKeychain{items: map[string]string{}}
			ks, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
			if err != nil {
				t.Fatal(err)
			}
			if err := ks.Put(ctx, r, []byte(sentinel)); !errors.Is(err, ErrInvalidRef) {
				t.Errorf("KeychainStore.Put = %v, want ErrInvalidRef", err)
			}
			if len(fake.calls) != 0 {
				t.Errorf("unbound Put reached the keychain: %+v", fake.calls)
			}
			if err := ks.Close(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// The stage is optional: a credential may be valid for every step of an
// authentication, but it is still bound to one target and one user.
func TestPOC10_PutAcceptsEmptyStage(t *testing.T) {
	ctx := context.Background()
	r := ref("db", KindToken, "h.example.com", "bob", "")

	fs := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"))
	mustUnlock(t, fs, storePass)
	if err := fs.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("FileStore.Put with empty stage: %v", err)
	}
	if got, err := fs.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("FileStore.Get = %q, %v", got, err)
	}
	if _, err := fs.Get(ctx, ref("db", KindToken, "h.example.com", "bob", "sudo")); !errors.Is(err, ErrUnbound) {
		t.Errorf("Get with another stage = %v, want ErrUnbound", err)
	}
	if err := fs.Close(); err != nil {
		t.Fatal(err)
	}

	fake := &fakeKeychain{items: map[string]string{}}
	ks, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	if err := ks.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatalf("KeychainStore.Put with empty stage: %v", err)
	}
	if got, err := ks.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("KeychainStore.Get = %q, %v", got, err)
	}
	if err := ks.Close(); err != nil {
		t.Fatal(err)
	}
}

// Legacy entries stored without a binding stay readable and deletable so
// the user can migrate them; they just cannot be created any more.
func TestPOC10_LegacyUnboundEntryStaysReadable(t *testing.T) {
	ctx := context.Background()
	legacy := ref("legacy", KindPassword, "", "", "")

	fake := &fakeKeychain{items: map[string]string{}}
	fake.items["mssh|"+accountFor(legacy)] = encodeTextPayload(t, sentinel)
	ks, err := newKeychainStore("mssh", newFakeSecurityBackend("mssh", fake))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ks.Get(ctx, legacy); err != nil || string(got) != sentinel {
		t.Fatalf("Get of a legacy unbound entry = %q, %v", got, err)
	}
	if err := ks.Delete(ctx, legacy); err != nil {
		t.Fatalf("Delete of a legacy unbound entry: %v", err)
	}
	if _, err := ks.Get(ctx, legacy); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get after Delete = %v, want ErrNotFound", err)
	}
	if err := ks.Close(); err != nil {
		t.Fatal(err)
	}
}

// encodeTextPayload builds what a previous version of the store would have
// written for secret: the same payload encoding the tool receives.
func encodeTextPayload(t *testing.T, secret string) string {
	t.Helper()
	return string(encodePayload([]byte(secret)))
}

// BackendAuto must not hide credentials that already live in
// <dataDir>/vault.enc: an existing file wins over the system keychain.
func TestPOC10_Open_AutoPrefersExistingFileStore(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// Nothing stored yet: the keychain is used when the platform tool is
	// present, the file store otherwise.
	if s, err := openAuto(ctx, dir, true); err != nil {
		t.Fatal(err)
	} else if _, ok := s.(*KeychainStore); !ok {
		t.Errorf("empty data dir with a system store returned %T, want *KeychainStore", s)
	} else if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if s, err := openAuto(ctx, dir, false); err != nil {
		t.Fatal(err)
	} else if _, ok := s.(*FileStore); !ok {
		t.Errorf("empty data dir without a system store returned %T, want *FileStore", s)
	} else if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FileStoreName)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("opening BackendAuto must not create the file before the first Unlock: %v", err)
	}

	// A file written earlier (possibly by a machine without a keychain)
	// holds a credential that BackendAuto must still see.
	fs, err := openAuto(ctx, dir, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := fs.(*FileStore); !ok {
		t.Fatalf("pre-requisite: dir without a system store returned %T", fs)
	}
	mustUnlock(t, fs, storePass)
	r := ref("db", KindPassword, "h.example.com", "bob", "ssh")
	if err := fs.Put(ctx, r, []byte(sentinel)); err != nil {
		t.Fatal(err)
	}
	if err := fs.Close(); err != nil {
		t.Fatal(err)
	}

	auto, err := openAuto(ctx, dir, true)
	if err != nil {
		t.Fatalf("openAuto with existing vault.enc: %v", err)
	}
	t.Cleanup(func() { _ = auto.Close() })
	if _, ok := auto.(*FileStore); !ok {
		t.Fatalf("openAuto with existing vault.enc returned %T, want *FileStore", auto)
	}
	mustUnlock(t, auto, storePass)
	if got, err := auto.Get(ctx, r); err != nil || string(got) != sentinel {
		t.Fatalf("credential in vault.enc became invisible under BackendAuto: %q, %v", got, err)
	}

	// A damaged file is an error, not a silent fall back to the keychain.
	path := filepath.Join(dir, FileStoreName)
	if err := os.WriteFile(path, append([]byte("MSHV1\n"), bytes.Repeat([]byte("x"), 64)...), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openAuto(ctx, dir, true); !errors.Is(err, ErrCorrupt) {
		t.Errorf("openAuto with a corrupt vault.enc = %v, want ErrCorrupt", err)
	}
}
