package cred_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/vault"
)

func TestOpenSelectsBackendFromConfiguration(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	// File backend: an encrypted file store is created on first unlock.
	store, err := cred.Open(ctx, dir, config.CredentialStore{Backend: config.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Unlock(ctx, []byte("master")); err != nil {
		t.Fatal(err)
	}
	ref := vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "h", User: "u", Stage: "ssh"}
	if err := store.Put(ctx, ref, []byte("secret")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "vault.enc")); err != nil {
		t.Fatalf("file store not created: %v", err)
	}
	_ = store.Close()

	// Auto backend with an existing file store keeps using it (the native
	// store is never consulted for a file that already holds secrets).
	store, err = cred.Open(ctx, dir, config.CredentialStore{})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Unlock(ctx, []byte("master")); err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(ctx, ref)
	if err != nil || string(got) != "secret" {
		t.Fatalf("auto backend did not open the existing file store: %q %v", got, err)
	}
	_ = store.Close()

	// OpenService applies the configured lock policy.
	cfg := config.Defaults()
	cfg.Security.Lock.Idle = config.Duration{Duration: 0}
	svc, err := cred.OpenService(ctx, dir, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// A freshly opened store is always locked until it is unlocked.
	if !svc.Locked() {
		t.Fatal("service must start locked")
	}
	if err := svc.Unlock(ctx, []byte("master"), true); err != nil {
		t.Fatalf("unlock through the service: %v", err)
	}
	if svc.Locked() {
		t.Fatal("service must be unlocked after a successful unlock")
	}
}
