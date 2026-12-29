package cred_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/host"
	"mssh/internal/vault"
)

func TestCoverageCredLockLifecycle(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	now := time.Unix(1000, 0)
	clock := func() time.Time { return now }
	svc := cred.New(f.store, config.LockPolicy{Idle: config.Duration{Duration: time.Minute}}, cred.WithClock(clock), cred.WithClock(nil))
	if svc.Locked() {
		t.Fatal("store opened through the fixture is already unlocked")
	}
	if err := svc.Lock("bogus"); !errors.Is(err, cred.ErrLockReason) {
		t.Fatalf("Lock(bogus) = %v, want ErrLockReason", err)
	}
	if err := svc.Lock(cred.ReasonManual); err != nil {
		t.Fatalf("Lock(manual) = %v", err)
	}
	if svc.LockReason() != cred.ReasonManual {
		t.Fatalf("LockReason = %q", svc.LockReason())
	}
	if !svc.LockedAt().Equal(now) {
		t.Fatalf("LockedAt = %v, want %v", svc.LockedAt(), now)
	}
	for _, reason := range []string{cred.ReasonIdle, cred.ReasonLockScreen, cred.ReasonSuspend} {
		if err := svc.Lock(reason); !errors.Is(err, cred.ErrAlreadyLocked) {
			t.Fatalf("Lock(%s) while locked = %v, want ErrAlreadyLocked", reason, err)
		}
	}
	if svc.LockReason() != cred.ReasonManual {
		t.Fatalf("LockReason changed to %q", svc.LockReason())
	}
	if err := svc.CheckLock(); err != nil {
		t.Fatalf("CheckLock while locked = %v, want nil", err)
	}
	if err := svc.Unlock(ctx, []byte("wrong"), true); !errors.Is(err, vault.ErrWrongPassphrase) {
		t.Fatalf("Unlock(wrong) = %v, want ErrWrongPassphrase", err)
	}
	if !svc.Locked() || svc.LockReason() != cred.ReasonManual || !svc.LockedAt().Equal(now) {
		t.Fatalf("failed unlock changed state: locked=%v reason=%q at=%v", svc.Locked(), svc.LockReason(), svc.LockedAt())
	}
	if _, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("Resolve while locked = %v, want vault.ErrLocked", err)
	}
	if _, err := svc.ResolveNamed(ctx, "app1", "ops-password", vault.KindPassword, "ops", "ssh"); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("ResolveNamed while locked = %v, want vault.ErrLocked", err)
	}
	if err := svc.Unlock(ctx, []byte("master"), true); err != nil {
		t.Fatalf("Unlock(correct) = %v", err)
	}
	if svc.Locked() || svc.LockReason() != "" || !svc.LockedAt().IsZero() {
		t.Fatalf("unlock state: locked=%v reason=%q at=%v", svc.Locked(), svc.LockReason(), svc.LockedAt())
	}

	// A nil clock option is ignored, so the injected clock stays active.
	now = now.Add(30 * time.Second)
	if err := svc.CheckLock(); err != nil {
		t.Fatalf("CheckLock before idle = %v", err)
	}
	if svc.Locked() {
		t.Fatal("store locked before the idle deadline")
	}
	now = now.Add(30 * time.Second)
	if err := svc.CheckLock(); !errors.Is(err, cred.ErrLockedIdle) {
		t.Fatalf("CheckLock at idle = %v, want ErrLockedIdle", err)
	}
	if !svc.Locked() || svc.LockReason() != cred.ReasonIdle || !svc.LockedAt().Equal(now) {
		t.Fatalf("idle lock state: locked=%v reason=%q at=%v", svc.Locked(), svc.LockReason(), svc.LockedAt())
	}
	if err := svc.CheckLock(); err != nil {
		t.Fatalf("CheckLock after idle lock = %v", err)
	}
}

func TestCoverageCredReferencesAndBindings(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	svc := cred.New(f.store, config.LockPolicy{})

	noRefs := host.Target{Name: "app1", Address: "10.1.0.11", Params: host.Params{User: "ops"}}
	if _, err := svc.Resolve(ctx, noRefs, cred.Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, cred.ErrNoReference) {
		t.Fatalf("Resolve without reference = %v, want ErrNoReference", err)
	}
	if _, err := svc.Resolve(ctx, noRefs, cred.Request{Kind: vault.Kind("bogus"), Stage: "ssh"}); !errors.Is(err, cred.ErrNoReference) {
		t.Fatalf("Resolve unknown kind = %v, want ErrNoReference", err)
	}
	noName := target("ops")
	noName.Name = ""
	noName.Address = ""
	if _, err := svc.Resolve(ctx, noName, cred.Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, cred.ErrNotBound) {
		t.Fatalf("Resolve without target = %v, want ErrNotBound", err)
	}
	noUser := target("")
	if _, err := svc.Resolve(ctx, noUser, cred.Request{Kind: vault.KindPassword, Stage: "ssh"}); !errors.Is(err, cred.ErrNotBound) {
		t.Fatalf("Resolve without user = %v, want ErrNotBound", err)
	}
	if _, err := svc.Resolve(ctx, target("ops"), cred.Request{Kind: vault.KindPassword}); !errors.Is(err, cred.ErrNotBound) {
		t.Fatalf("Resolve without stage = %v, want ErrNotBound", err)
	}

	// A registered target uses its host name, not its address.
	withHost := target("ops")
	withHost.Name = ""
	withHost.Address = "10.9.9.9"
	withHost.Host = &config.Host{Name: "registered"}
	withHost.CredentialRefs.Password = "registered-password"
	if err := svc.Store(ctx, vault.Ref{Name: "registered-password", Kind: vault.KindPassword, Target: "registered", User: "ops", Stage: "ssh"}, []byte("registered-secret"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatalf("Store registered = %v", err)
	}
	got, err := svc.Resolve(ctx, withHost, cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if err != nil || string(got) != "registered-secret" {
		t.Fatalf("Resolve registered = %q, %v", got, err)
	}

	// A temporary target binds to its address instead of a registry name.
	temp := target("ops")
	temp.Temporary = true
	temp.Address = "10.0.0.77"
	temp.CredentialRefs.Password = "temp-password"
	if err := svc.Store(ctx, vault.Ref{Name: "temp-password", Kind: vault.KindPassword, Target: "10.0.0.77", User: "ops", Stage: "ssh"}, []byte("temp-secret"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatalf("Store temp = %v", err)
	}
	got, err = svc.Resolve(ctx, temp, cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
	if err != nil || string(got) != "temp-secret" {
		t.Fatalf("Resolve temp = %q, %v", got, err)
	}

	// Bound stores require target, user and stage.
	for _, ref := range []vault.Ref{
		{Name: "n", Kind: vault.KindPassword, User: "u", Stage: "ssh"},
		{Name: "n", Kind: vault.KindPassword, Target: "t", Stage: "ssh"},
		{Name: "n", Kind: vault.KindPassword, Target: "t", User: "u"},
	} {
		if err := svc.Store(ctx, ref, []byte("x"), cred.StoreOptions{Bind: true}); !errors.Is(err, cred.ErrNotBound) {
			t.Fatalf("Store(bind) ref=%+v err=%v, want ErrNotBound", ref, err)
		}
	}
	if err := svc.Store(ctx, vault.Ref{Name: "unbound", Kind: vault.KindToken, Target: "t", User: "u", Stage: "ssh"}, []byte("x"), cred.StoreOptions{}); err != nil {
		t.Fatalf("Store without bind = %v", err)
	}

	// ResolveNamed checks its arguments, enforces the vault binding and
	// records activity on success. Seed the app1 credential first.
	if err := svc.Store(ctx, vault.Ref{Name: "ops-password", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}, []byte("app1-secret"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatalf("Store app1 = %v", err)
	}
	for _, args := range [][5]string{{"", "r", "ops", "ssh", ""}, {"t", "", "ops", "ssh", ""}, {"t", "r", "", "ssh", ""}} {
		if _, err := svc.ResolveNamed(ctx, args[0], args[1], vault.KindPassword, args[2], args[3]); !errors.Is(err, cred.ErrNotBound) {
			t.Fatalf("ResolveNamed%v = %v, want ErrNotBound", args, err)
		}
	}
	if _, err := svc.ResolveNamed(ctx, "app1", "ops-password", vault.KindPassword, "other", "ssh"); err == nil {
		t.Fatal("ResolveNamed for another user must be refused by the vault")
	}
	got, err = svc.ResolveNamed(ctx, "app1", "ops-password", vault.KindPassword, "ops", "ssh")
	if err != nil || string(got) != "app1-secret" {
		t.Fatalf("ResolveNamed = %q, %v", got, err)
	}

	// Rotate replaces the secret for the computed reference and reports
	// missing references.
	if err := svc.Rotate(ctx, noRefs, cred.Request{Kind: vault.KindPassword, Stage: "ssh"}, []byte("new")); !errors.Is(err, cred.ErrNoReference) {
		t.Fatalf("Rotate without reference = %v, want ErrNoReference", err)
	}
	if err := svc.Rotate(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "sudo"}, []byte("new")); !errors.Is(err, vault.ErrUnbound) {
		t.Fatalf("Rotate with a mismatched binding = %v, want vault.ErrUnbound", err)
	}
	if err := svc.Rotate(ctx, target("ops"), cred.Request{Kind: vault.KindPassword, Stage: "ssh"}, []byte("rotated-secret")); err != nil {
		t.Fatalf("Rotate = %v", err)
	}
	got, err = svc.ResolveNamed(ctx, "app1", "ops-password", vault.KindPassword, "ops", "ssh")
	if err != nil || string(got) != "rotated-secret" {
		t.Fatalf("Resolve after rotate = %q, %v", got, err)
	}
	if err := svc.NoteActivity(); err != nil {
		t.Fatalf("NoteActivity = %v", err)
	}
}

type failingWriter struct{ err error }

func (w failingWriter) Write([]byte) (int, error) { return 0, w.err }

func TestCoverageCredDescribeTextAndSecretInput(t *testing.T) {
	f := open(t)
	ctx := context.Background()
	svc := cred.New(f.store, config.LockPolicy{})
	writeErr := errors.New("sink full")

	var empty bytes.Buffer
	if err := svc.DescribeText(ctx, &empty); err != nil {
		t.Fatalf("DescribeText empty = %v", err)
	}
	if empty.Len() != 0 {
		t.Fatalf("DescribeText empty wrote %q", empty.String())
	}
	ref := vault.Ref{Name: "meta", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	if err := svc.Store(ctx, ref, []byte("secret"), cred.StoreOptions{Bind: true}); err != nil {
		t.Fatalf("Store = %v", err)
	}
	var out bytes.Buffer
	if err := svc.DescribeText(ctx, &out); err != nil {
		t.Fatalf("DescribeText = %v", err)
	}
	text := out.String()
	if !strings.Contains(text, "meta") || !strings.Contains(text, "stage \"ssh\"") {
		t.Fatalf("DescribeText = %q", text)
	}
	if strings.Contains(text, "secret") {
		t.Fatalf("DescribeText leaked a secret: %q", text)
	}
	if err := svc.DescribeText(ctx, failingWriter{err: writeErr}); !errors.Is(err, writeErr) {
		t.Fatalf("DescribeText failing writer = %v, want %v", err, writeErr)
	}
	if err := svc.Lock(cred.ReasonSuspend); err != nil {
		t.Fatalf("Lock = %v", err)
	}
	if err := svc.DescribeText(ctx, io.Discard); !errors.Is(err, vault.ErrLocked) {
		t.Fatalf("DescribeText locked = %v, want vault.ErrLocked", err)
	}

	if err := cred.RequireTerminal(strings.NewReader("")); !errors.Is(err, cred.ErrNotTerminal) {
		t.Fatalf("RequireTerminal(buffer) = %v, want ErrNotTerminal", err)
	}
	if err := cred.RequireTerminal(os.Stdin); err != nil {
		// A test binary may run without controlling terminal; only the
		// non-terminal reader assertion above is portable. Accept a nil
		// result when stdin really is a terminal.
		t.Logf("RequireTerminal(stdin) = %v", err)
	}

	var prompt bytes.Buffer
	got, err := cred.ReadSecret(strings.NewReader("  spaced  \nsecond\n"), &prompt, "Secret: ", false)
	if err != nil || string(got) != "  spaced  " {
		t.Fatalf("ReadSecret = %q, %v", got, err)
	}
	if prompt.String() != "Secret: " {
		t.Fatalf("ReadSecret prompt = %q", prompt.String())
	}
	got, err = cred.ReadSecret(strings.NewReader("crlf\r\n"), io.Discard, "", false)
	if err != nil || string(got) != "crlf" {
		t.Fatalf("ReadSecret CRLF = %q, %v", got, err)
	}
	got, err = cred.ReadSecret(strings.NewReader("tail"), io.Discard, "", false)
	if err != nil || string(got) != "tail" {
		t.Fatalf("ReadSecret EOF without newline = %q, %v", got, err)
	}
	if _, err := cred.ReadSecret(strings.NewReader(""), io.Discard, "", false); !errors.Is(err, io.EOF) {
		t.Fatalf("ReadSecret empty = %v, want io.EOF", err)
	}
	if _, err := cred.ReadSecret(strings.NewReader("x\n"), failingWriter{err: writeErr}, "Prompt: ", false); !errors.Is(err, writeErr) {
		t.Fatalf("ReadSecret failing prompt writer = %v, want %v", err, writeErr)
	}
	if _, err := cred.ReadSecret(strings.NewReader("x\n"), io.Discard, "Prompt: ", true); !errors.Is(err, cred.ErrNotTerminal) {
		t.Fatalf("ReadSecret terminal mode without terminal = %v, want ErrNotTerminal", err)
	}

	buf := []byte("wipe-me")
	cred.Wipe(buf)
	for i, b := range buf {
		if b != 0 {
			t.Fatalf("Wipe left byte %d = %d", i, b)
		}
	}
	change := cred.ChangeRequest{Passphrase: []byte("pass"), Secret: []byte("secret")}
	change.Wipe()
	for _, b := range append(append([]byte{}, change.Passphrase...), change.Secret...) {
		if b != 0 {
			t.Fatal("ChangeRequest.Wipe left secret bytes")
		}
	}

	valid := vault.Ref{Name: "n", Kind: vault.KindPassword, Target: "t", User: "u", Stage: "ssh"}
	if !(cred.ChangeRequest{Ref: valid}).ValidBinding() {
		t.Fatal("ValidBinding rejected a complete ssh binding")
	}
	for _, stage := range []string{"sudo", "su"} {
		ref := valid
		ref.Stage = stage
		if !(cred.ChangeRequest{Ref: ref}).ValidBinding() {
			t.Fatalf("ValidBinding rejected stage %q", stage)
		}
	}
	for _, mutate := range []func(*vault.Ref){
		func(r *vault.Ref) { r.Name = "" },
		func(r *vault.Ref) { r.Target = "" },
		func(r *vault.Ref) { r.User = "" },
		func(r *vault.Ref) { r.Kind = vault.Kind("bogus") },
		func(r *vault.Ref) { r.Stage = "mfa" },
		func(r *vault.Ref) { r.Stage = "su:app" },
	} {
		ref := valid
		mutate(&ref)
		if (cred.ChangeRequest{Ref: ref}).ValidBinding() {
			t.Fatalf("ValidBinding accepted %+v", ref)
		}
	}

	// OpenService propagates a store-open failure.
	fileAsDir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.CredentialStore.Backend = config.BackendFile
	if _, err := cred.OpenService(ctx, fileAsDir, cfg); err == nil {
		t.Fatal("OpenService with a file as data directory must fail")
	}
}
