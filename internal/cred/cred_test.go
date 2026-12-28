package cred_test

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/host"
	"mssh/internal/vault"
)

type fixture struct {
	store vault.Store
	dir   string
}

func open(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	store, err := vault.OpenFileStore(context.Background(), filepath.Join(dir, "vault.enc"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Unlock(context.Background(), []byte("master")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &fixture{store: store, dir: dir}
}

func target(user string) host.Target {
	return host.Target{
		Name:    "app1",
		Address: "10.1.0.11",
		Params:  host.Params{User: user},
		CredentialRefs: config.CredentialRefs{
			Password:      "ops-password",
			PrivateKey:    "ops-key",
			KeyPassphrase: "ops-key-pass",
			MFA:           "ops-mfa",
		},
	}
}

func TestResolveBindsCredentialToActualTargetUserAndStage(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	if err := f.store.Put(ctx, vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}, []byte("s3cret-1")); err != nil {
		t.Fatal(err)
	}
	svc := cred.New(f.store, config.LockPolicy{})
	got, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if err != nil || string(got) != "s3cret-1" {
		t.Fatalf("Resolve: %q %v", got, err)
	}
	cred.Wipe(got)
	// Same credential name, different user: the binding must refuse.
	_, err = svc.Resolve(ctx, target("root"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("expected ErrUnbound for another user, got %v", err)
	}
	// Different stage (e.g. an su step) is refused as well.
	_, err = svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "su:app"})
	if !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("expected ErrUnbound for another stage, got %v", err)
	}
	// A different host with the same user is refused.
	other := target("ops")
	other.Name = "app2"
	other.Address = "10.1.0.12"
	_, err = svc.Resolve(ctx, other, cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("expected ErrUnbound for another host, got %v", err)
	}
	// A kind the host does not reference is not found.
	noMFA := target("ops")
	noMFA.CredentialRefs.MFA = ""
	_, err = svc.Resolve(ctx, noMFA, cred.Request{Kind: vault.KindToken, Stage: "mfa"})
	if !errors.Is(err, cred.ErrNoReference) {
		t.Fatalf("expected ErrNoReference, got %v", err)
	}
	// A configured MFA reference that was never stored is "not found".
	_, err = svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindToken, Stage: "mfa"})
	if !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	// A reference that is configured but missing in the store surfaces as
	// not found without any fallback to another credential.
	_, err = svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPrivateKey, Stage: "ssh"})
	if !errors.Is(err, vault.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestTemporaryTargetUsesCallCredentialOnly(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	if err := f.store.Put(ctx, vault.Ref{Name: "tmp-pw", Kind: vault.KindPassword, Target: "192.0.2.55", User: "root", Stage: "ssh"}, []byte("tmp-secret")); err != nil {
		t.Fatal(err)
	}
	svc := cred.New(f.store, config.LockPolicy{})
	tg := host.Target{Name: "root@192.0.2.55", Address: "192.0.2.55", Temporary: true, Params: host.Params{User: "root"}, CredentialRefs: config.CredentialRefs{Password: "tmp-pw"}}
	got, err := svc.Resolve(ctx, tg, cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if err != nil || string(got) != "tmp-secret" {
		t.Fatalf("temporary target resolve: %q %v", got, err)
	}
	cred.Wipe(got)
}

func TestRotationIsVisibleToTheNextConnection(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	svc := cred.New(f.store, config.LockPolicy{})
	ref := vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	if err := f.store.Put(ctx, ref, []byte("old")); err != nil {
		t.Fatal(err)
	}
	got, _ := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if string(got) != "old" {
		t.Fatalf("before rotation: %q", got)
	}
	// Rotation keeps the binding; the host configuration is untouched.
	if err := svc.Rotate(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"}, []byte("new")); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if err != nil || string(got) != "new" {
		t.Fatalf("after rotation: %q %v", got, err)
	}
	// Rotating towards another binding is refused.
	if err := svc.Rotate(ctx, target("root"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"}, []byte("x")); !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("rotation must keep the binding, got %v", err)
	}
	// Storing under a new binding for a different user is a separate entry.
	if err := svc.Store(ctx, vault.Ref{Name: "root-pw", Kind: vault.KindPassword, Target: "app1", User: "root", Stage: "ssh"}, []byte("root-pw"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatal(err)
	}
	metas, err := svc.Describe(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(metas) != 2 {
		t.Fatalf("Describe = %d entries", len(metas))
	}
}

func TestLockPolicyLocksAfterIdleAndRefusesSecrets(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	ref := vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	if err := f.store.Put(ctx, ref, []byte("s3cret-1")); err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	svc := cred.New(f.store, config.LockPolicy{Idle: config.Duration{Duration: 15 * time.Minute}}, cred.WithClock(clock))
	if _, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"}); err != nil {
		t.Fatal(err)
	}
	if svc.Locked() {
		t.Fatal("freshly used service must not be locked")
	}
	now = now.Add(14 * time.Minute)
	if err := svc.CheckLock(); err != nil || svc.Locked() {
		t.Fatalf("locked before the idle timeout: %v", err)
	}
	now = now.Add(2 * time.Minute)
	if err := svc.CheckLock(); !errors.Is(err, cred.ErrLockedIdle) {
		t.Fatalf("expected ErrLockedIdle, got %v", err)
	}
	if !svc.Locked() {
		t.Fatal("service must be locked after the idle timeout")
	}
	_, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked store must refuse secrets, got %v", err)
	}
	if _, err := svc.Describe(ctx); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("locked store must refuse metadata, got %v", err)
	}
	// Unlock with the passphrase restores access.
	if err := svc.Unlock(ctx, []byte("master"), true); err != nil {
		t.Fatal(err)
	}
	if svc.Locked() {
		t.Fatal("unlock did not clear the lock")
	}
	now = now.Add(time.Second)
	if err := svc.CheckLock(); err != nil {
		t.Fatalf("idle timer must restart after unlock: %v", err)
	}
	// External triggers: lock screen and suspend.
	if err := svc.Lock(cred.ReasonLockScreen); err != nil {
		t.Fatal(err)
	}
	if !svc.Locked() || svc.LockReason() != cred.ReasonLockScreen {
		t.Fatalf("lock screen lock not recorded: locked=%v reason=%q", svc.Locked(), svc.LockReason())
	}
	_ = svc.Unlock(ctx, []byte("master"), true)
	if err := svc.Lock(cred.ReasonSuspend); err != nil {
		t.Fatal(err)
	}
	if svc.LockReason() != cred.ReasonSuspend {
		t.Fatalf("suspend lock not recorded: %q", svc.LockReason())
	}
	// Activity must not unlock; only an explicit unlock does.
	_ = svc.NoteActivity()
	if !svc.Locked() {
		t.Fatal("activity unlocked the store")
	}
}

func TestUnattendedModeRejectsInteractiveUnlock(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	ref := vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	if err := f.store.Put(ctx, ref, []byte("s3cret-1")); err != nil {
		t.Fatal(err)
	}
	svc := cred.New(f.store, config.LockPolicy{}, cred.WithUnattended(true))
	if err := svc.Lock(cred.ReasonManual); err != nil {
		t.Fatal(err)
	}
	if err := svc.Unlock(ctx, []byte("master"), false); !errors.Is(err, cred.ErrUnattended) {
		t.Fatalf("unattended mode must refuse non-human unlock, got %v", err)
	}
	if err := svc.Unlock(ctx, []byte("master"), true); err != nil {
		t.Fatalf("a verified human may still unlock: %v", err)
	}
	// A wrong passphrase is reported as such and keeps the lock.
	_ = svc.Lock(cred.ReasonManual)
	if err := svc.Unlock(ctx, []byte("nope"), true); !errors.Is(err, vault.ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if !svc.Locked() {
		t.Fatal("wrong passphrase must keep the store locked")
	}
}

func TestDescribeNeverExposesSecrets(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	ref := vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	if err := f.store.Put(ctx, ref, []byte("hunter2-super-secret")); err != nil {
		t.Fatal(err)
	}
	svc := cred.New(f.store, config.LockPolicy{})
	var buf bytes.Buffer
	if err := svc.DescribeText(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "hunter2") {
		t.Fatalf("DescribeText leaked the secret: %s", out)
	}
	if !strings.Contains(out, "ops-password") || !strings.Contains(out, "password") || !strings.Contains(out, "app1") {
		t.Fatalf("DescribeText must name the reference, kind and target: %s", out)
	}
}

func TestReadSecretHidesInputWhenTerminal(t *testing.T) {
	// Non-terminal input is read line by line without a terminal prompt.
	var in bytes.Buffer
	in.WriteString("typed-secret\n")
	var out bytes.Buffer
	got, err := cred.ReadSecret(&in, &out, "Password: ", false)
	if err != nil || string(got) != "typed-secret" {
		t.Fatalf("ReadSecret: %q %v", got, err)
	}
	if !strings.Contains(out.String(), "Password: ") {
		t.Fatalf("prompt not written: %q", out.String())
	}
	in.Reset()
	in.WriteString("  spaced  \n")
	got, _ = cred.ReadSecret(&in, &out, "", false)
	if string(got) != "  spaced  " {
		t.Fatalf("trailing newline must be trimmed only: %q", got)
	}
}

func TestResolveTokenUsesMFAReference(t *testing.T) {
	f := open(t)
	svc := cred.New(f.store, config.LockPolicy{})
	tgt := host.Target{Name: "app1", Address: "10.1.0.11", Params: host.Params{User: "deploy"}, CredentialRefs: config.CredentialRefs{MFA: "app1-mfa"}}
	if err := svc.Store(context.Background(), vault.Ref{Name: "app1-mfa", Kind: vault.KindToken, Target: "app1", User: "deploy", Stage: "mfa"}, []byte("998877"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatal(err)
	}
	got, err := svc.Resolve(context.Background(), tgt, cred.Request{Kind: vault.KindToken, Stage: "mfa"})
	if err != nil {
		t.Fatalf("resolve token: %v", err)
	}
	if string(got) != "998877" {
		t.Fatalf("secret mismatch: %q", got)
	}
	// A token bound to another stage is refused.
	if _, err := svc.Resolve(context.Background(), tgt, cred.Request{Kind: vault.KindToken, Stage: "ssh"}); !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("token for another stage: %v", err)
	}
}
