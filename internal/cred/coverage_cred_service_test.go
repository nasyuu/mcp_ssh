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

// coverageCredStore is a scriptable vault.Store used to drive the service
// through error and state-transition paths without touching a real vault.
type coverageCredStore struct {
	locked    bool
	lockedFn  func() bool
	lockErr   error
	unlockErr error
	putErr    error
	getErr    error
	listErr   error
	putRef    vault.Ref
	putSecret []byte
	getRef    vault.Ref
	getSecret []byte
	metas     []vault.Metadata
}

func (s *coverageCredStore) Put(_ context.Context, ref vault.Ref, secret []byte) error {
	if s.putErr != nil {
		return s.putErr
	}
	s.putRef = ref
	s.putSecret = append([]byte(nil), secret...)
	return nil
}

func (s *coverageCredStore) Get(_ context.Context, ref vault.Ref) ([]byte, error) {
	s.getRef = ref
	if s.getErr != nil {
		return nil, s.getErr
	}
	if s.getSecret != nil {
		return append([]byte(nil), s.getSecret...), nil
	}
	return []byte("secret"), nil
}

func (s *coverageCredStore) Delete(context.Context, vault.Ref) error { return nil }
func (s *coverageCredStore) List(context.Context) ([]vault.Metadata, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	return s.metas, nil
}
func (s *coverageCredStore) Lock() error {
	if s.lockErr != nil {
		return s.lockErr
	}
	s.locked = true
	return nil
}
func (s *coverageCredStore) Unlock(context.Context, []byte) error {
	if s.unlockErr != nil {
		return s.unlockErr
	}
	s.locked = false
	return nil
}
func (s *coverageCredStore) Locked() bool {
	if s.lockedFn != nil {
		return s.lockedFn()
	}
	return s.locked
}
func (s *coverageCredStore) Close() error { return nil }

type coverageCredErrWriter struct{}

func (coverageCredErrWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

type coverageCredErrReader struct{ err error }

func (r coverageCredErrReader) Read([]byte) (int, error) { return 0, r.err }

func TestCoverageCredLockStateTransitions(t *testing.T) {
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := base
	clock := cred.WithClock(func() time.Time { return now })

	t.Run("invalid reason is rejected", func(t *testing.T) {
		svc := cred.New(&coverageCredStore{}, config.LockPolicy{}, clock)
		if err := svc.Lock("bogus"); !errors.Is(err, cred.ErrLockReason) {
			t.Fatalf("Lock(bogus) = %v, want ErrLockReason", err)
		}
		if !svc.LockedAt().IsZero() || svc.LockReason() != "" {
			t.Fatalf("invalid lock changed state: at=%v reason=%q", svc.LockedAt(), svc.LockReason())
		}
	})

	t.Run("store lock failure leaves service unlocked", func(t *testing.T) {
		boom := errors.New("lock failed")
		svc := cred.New(&coverageCredStore{lockErr: boom}, config.LockPolicy{}, clock)
		if err := svc.Lock(cred.ReasonSuspend); !errors.Is(err, boom) {
			t.Fatalf("Lock = %v, want store error", err)
		}
		if svc.Locked() || !svc.LockedAt().IsZero() || svc.LockReason() != "" {
			t.Fatalf("failed lock changed state: locked=%v at=%v reason=%q", svc.Locked(), svc.LockedAt(), svc.LockReason())
		}
	})

	t.Run("already locked store refuses a second lock", func(t *testing.T) {
		svc := cred.New(&coverageCredStore{locked: true}, config.LockPolicy{}, clock)
		if err := svc.Lock(cred.ReasonManual); !errors.Is(err, cred.ErrAlreadyLocked) {
			t.Fatalf("Lock on locked store = %v, want ErrAlreadyLocked", err)
		}
		if svc.LockReason() != "" || !svc.LockedAt().IsZero() {
			t.Fatalf("unexpected state after refused lock: reason=%q at=%v", svc.LockReason(), svc.LockedAt())
		}
	})

	t.Run("lock records time and unlock clears it", func(t *testing.T) {
		st := &coverageCredStore{}
		svc := cred.New(st, config.LockPolicy{}, clock)
		if !svc.LockedAt().IsZero() {
			t.Fatalf("fresh service has LockedAt %v", svc.LockedAt())
		}
		if err := svc.Lock(cred.ReasonIdle); err != nil {
			t.Fatalf("Lock(Idle): %v", err)
		}
		if !svc.Locked() || !svc.LockedAt().Equal(base) || svc.LockReason() != cred.ReasonIdle {
			t.Fatalf("after lock: locked=%v at=%v reason=%q", svc.Locked(), svc.LockedAt(), svc.LockReason())
		}
		// A second lock while locked is refused and keeps the original stamp.
		if err := svc.Lock(cred.ReasonManual); !errors.Is(err, cred.ErrAlreadyLocked) {
			t.Fatalf("second Lock = %v, want ErrAlreadyLocked", err)
		}
		if !svc.LockedAt().Equal(base) || svc.LockReason() != cred.ReasonIdle {
			t.Fatalf("refused lock changed stamp: at=%v reason=%q", svc.LockedAt(), svc.LockReason())
		}
		if err := svc.Unlock(ctx, []byte("pass"), true); err != nil {
			t.Fatalf("Unlock: %v", err)
		}
		if svc.Locked() || !svc.LockedAt().IsZero() || svc.LockReason() != "" {
			t.Fatalf("after unlock: locked=%v at=%v reason=%q", svc.Locked(), svc.LockedAt(), svc.LockReason())
		}
	})

	t.Run("failed unlock keeps the lock stamp", func(t *testing.T) {
		boom := errors.New("unlock failed")
		st := &coverageCredStore{}
		svc := cred.New(st, config.LockPolicy{}, clock)
		if err := svc.Lock(cred.ReasonManual); err != nil {
			t.Fatalf("Lock: %v", err)
		}
		st.unlockErr = boom
		if err := svc.Unlock(ctx, []byte("bad"), true); !errors.Is(err, boom) {
			t.Fatalf("Unlock = %v, want store error", err)
		}
		if !svc.Locked() || !svc.LockedAt().Equal(base) || svc.LockReason() != cred.ReasonManual {
			t.Fatalf("failed unlock changed state: locked=%v at=%v reason=%q", svc.Locked(), svc.LockedAt(), svc.LockReason())
		}
	})
}

func TestCoverageCredCheckLockBranches(t *testing.T) {
	base := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	policy := config.LockPolicy{Idle: config.Duration{Duration: time.Minute}}

	t.Run("idle policy locks and reports the idle lock", func(t *testing.T) {
		now := base
		st := &coverageCredStore{}
		svc := cred.New(st, policy, cred.WithClock(func() time.Time { return now }))
		now = base.Add(2 * time.Minute)
		if err := svc.CheckLock(); !errors.Is(err, cred.ErrLockedIdle) {
			t.Fatalf("CheckLock = %v, want ErrLockedIdle", err)
		}
		if !svc.Locked() || svc.LockReason() != cred.ReasonIdle {
			t.Fatalf("not locked: locked=%v reason=%q", svc.Locked(), svc.LockReason())
		}
	})

	t.Run("lock error is surfaced", func(t *testing.T) {
		boom := errors.New("lock failed")
		now := base
		st := &coverageCredStore{lockErr: boom}
		svc := cred.New(st, policy, cred.WithClock(func() time.Time { return now }))
		now = base.Add(2 * time.Minute)
		if err := svc.CheckLock(); !errors.Is(err, boom) {
			t.Fatalf("CheckLock = %v, want lock error", err)
		}
		if !svc.LockedAt().IsZero() {
			t.Fatalf("failed check-lock recorded a stamp: %v", svc.LockedAt())
		}
	})

	t.Run("race to already locked is ignored", func(t *testing.T) {
		now := base
		calls := 0
		// First Locked() in CheckLock reports unlocked; the second inside
		// Lock reports locked so the store returns ErrAlreadyLocked.
		st := &coverageCredStore{lockedFn: func() bool {
			calls++
			return calls > 1
		}}
		svc := cred.New(st, policy, cred.WithClock(func() time.Time { return now }))
		now = base.Add(2 * time.Minute)
		if err := svc.CheckLock(); err != nil {
			t.Fatalf("CheckLock = %v, want nil on already-locked race", err)
		}
		if !svc.LockedAt().IsZero() {
			t.Fatalf("race path recorded a stamp: %v", svc.LockedAt())
		}
	})

	t.Run("missing idle policy never locks", func(t *testing.T) {
		now := base.Add(10 * time.Hour)
		svc := cred.New(&coverageCredStore{}, config.LockPolicy{}, cred.WithClock(func() time.Time { return now }))
		if err := svc.CheckLock(); err != nil {
			t.Fatalf("CheckLock: %v", err)
		}
		if svc.Locked() {
			t.Fatal("no-idle policy locked the service")
		}
	})
}

func TestCoverageCredResolveNamedAndResolveErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("named credential resolves with full binding", func(t *testing.T) {
		st := &coverageCredStore{getSecret: []byte("named")}
		svc := cred.New(st, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
		got, err := svc.ResolveNamed(ctx, "app1", "pw", vault.KindPassword, "ops", "ssh")
		if err != nil || string(got) != "named" {
			t.Fatalf("ResolveNamed = %q, %v", got, err)
		}
		want := vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
		if st.getRef != want {
			t.Fatalf("lookup ref = %+v, want %+v", st.getRef, want)
		}
	})

	t.Run("missing binding is refused before lookup", func(t *testing.T) {
		for _, tc := range []struct {
			name, target, user, ref string
		}{
			{"missing target", "", "ops", "pw"},
			{"missing user", "app1", "", "pw"},
			{"missing ref", "app1", "ops", ""},
		} {
			st := &coverageCredStore{}
			svc := cred.New(st, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
			_, err := svc.ResolveNamed(ctx, tc.target, tc.ref, vault.KindPassword, tc.user, "ssh")
			if !errors.Is(err, cred.ErrNotBound) {
				t.Fatalf("%s: err = %v, want ErrNotBound", tc.name, err)
			}
			if st.getRef != (vault.Ref{}) {
				t.Fatalf("%s: store was queried with %+v", tc.name, st.getRef)
			}
		}
	})

	t.Run("store get error propagates", func(t *testing.T) {
		boom := errors.New("get failed")
		st := &coverageCredStore{getErr: boom}
		svc := cred.New(st, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
		if _, err := svc.ResolveNamed(ctx, "app1", "pw", vault.KindPassword, "ops", "ssh"); !errors.Is(err, boom) {
			t.Fatalf("ResolveNamed = %v, want store error", err)
		}
	})

	t.Run("lock error from CheckLock surfaces through ResolveNamed", func(t *testing.T) {
		boom := errors.New("lock failed")
		now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		st := &coverageCredStore{lockErr: boom}
		svc := cred.New(st, config.LockPolicy{Idle: config.Duration{Duration: time.Minute}},
			cred.WithClock(func() time.Time { return now }))
		now = now.Add(time.Hour)
		if _, err := svc.ResolveNamed(ctx, "app1", "pw", vault.KindPassword, "ops", "ssh"); !errors.Is(err, boom) {
			t.Fatalf("ResolveNamed = %v, want lock error", err)
		}
	})

	t.Run("lock error surfaces through Resolve and ResolveNamed not bound", func(t *testing.T) {
		boom := errors.New("lock failed")
		now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
		st := &coverageCredStore{lockErr: boom}
		svc := cred.New(st, config.LockPolicy{Idle: config.Duration{Duration: time.Minute}},
			cred.WithClock(func() time.Time { return now }))
		now = now.Add(time.Hour)
		tgt := host.Target{Name: "app1", Params: host.Params{User: "ops"}, CredentialRefs: config.CredentialRefs{Password: "pw"}}
		_, err := svc.Resolve(ctx, tgt, cred.Request{Kind: vault.KindPassword, Stage: "ssh"})
		if !errors.Is(err, boom) {
			t.Fatalf("Resolve = %v, want lock error", err)
		}
	})
}

func TestCoverageCredStoreAndDescribeText(t *testing.T) {
	ctx := context.Background()
	ref := vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}
	svc := cred.New(&coverageCredStore{}, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))

	t.Run("bind requires a complete reference", func(t *testing.T) {
		for _, bad := range []vault.Ref{
			{Name: "pw", Kind: vault.KindPassword, User: "ops", Stage: "ssh"},
			{Name: "pw", Kind: vault.KindPassword, Target: "app1", Stage: "ssh"},
			{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops"},
		} {
			if err := svc.Store(ctx, bad, []byte("s"), cred.StoreOptions{Bind: true}); !errors.Is(err, cred.ErrNotBound) {
				t.Fatalf("Store(%+v) = %v, want ErrNotBound", bad, err)
			}
		}
	})

	t.Run("put stores secret and propagates errors", func(t *testing.T) {
		st := &coverageCredStore{}
		svc := cred.New(st, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
		if err := svc.Store(ctx, ref, []byte("val"), cred.StoreOptions{Bind: true}); err != nil {
			t.Fatalf("Store: %v", err)
		}
		if st.putRef != ref || string(st.putSecret) != "val" {
			t.Fatalf("put = %+v %q", st.putRef, st.putSecret)
		}
		boom := errors.New("put failed")
		st.putErr = boom
		if err := svc.Store(ctx, ref, []byte("val"), cred.StoreOptions{}); !errors.Is(err, boom) {
			t.Fatalf("Store = %v, want put error", err)
		}
	})

	t.Run("describe text formats metadata and propagates errors", func(t *testing.T) {
		updated := time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC)
		st := &coverageCredStore{metas: []vault.Metadata{{Ref: ref, UpdatedAt: updated, Length: 3}}}
		svc := cred.New(st, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
		var buf bytes.Buffer
		if err := svc.DescribeText(ctx, &buf); err != nil {
			t.Fatalf("DescribeText: %v", err)
		}
		out := buf.String()
		for _, want := range []string{"pw", "password", "app1", "ops", "ssh", "2026-04-05T06:07:08Z"} {
			if !strings.Contains(out, want) {
				t.Fatalf("DescribeText output %q missing %q", out, want)
			}
		}
		if err := svc.DescribeText(ctx, coverageCredErrWriter{}); err == nil {
			t.Fatal("DescribeText with failing writer returned nil")
		}
		st.metas = nil
		if err := svc.DescribeText(ctx, &buf); err != nil {
			t.Fatalf("DescribeText empty: %v", err)
		}
	})

	t.Run("describe text surfaces list errors", func(t *testing.T) {
		boom := errors.New("list failed")
		svc := cred.New(&coverageCredStore{listErr: boom}, config.LockPolicy{}, cred.WithClock(func() time.Time { return time.Unix(0, 0) }))
		var buf bytes.Buffer
		if err := svc.DescribeText(ctx, &buf); !errors.Is(err, boom) {
			t.Fatalf("DescribeText = %v, want list error", err)
		}
	})
}

func TestCoverageCredReadSecretAndTerminal(t *testing.T) {

	t.Run("last line without newline is accepted", func(t *testing.T) {
		var prompt bytes.Buffer
		got, err := cred.ReadSecret(strings.NewReader("abc"), &prompt, "", false)
		if err != nil || string(got) != "abc" {
			t.Fatalf("ReadSecret = %q, %v", got, err)
		}
	})

	t.Run("empty input reports EOF", func(t *testing.T) {
		var prompt bytes.Buffer
		if _, err := cred.ReadSecret(strings.NewReader(""), &prompt, "", false); !errors.Is(err, io.EOF) {
			t.Fatalf("ReadSecret empty = %v, want io.EOF", err)
		}
	})

	t.Run("read failure propagates", func(t *testing.T) {
		boom := errors.New("read failed")
		var prompt bytes.Buffer
		if _, err := cred.ReadSecret(coverageCredErrReader{err: boom}, &prompt, "", false); !errors.Is(err, boom) {
			t.Fatalf("ReadSecret = %v, want read error", err)
		}
	})

	t.Run("prompt write failure propagates", func(t *testing.T) {
		if _, err := cred.ReadSecret(strings.NewReader("abc\n"), coverageCredErrWriter{}, "pass: ", false); err == nil {
			t.Fatal("ReadSecret with failing prompt writer returned nil")
		}
	})

	t.Run("terminal requirement rejects non-terminal readers", func(t *testing.T) {
		if err := cred.RequireTerminal(nil); !errors.Is(err, cred.ErrNotTerminal) {
			t.Fatalf("RequireTerminal(nil) = %v, want ErrNotTerminal", err)
		}
		if err := cred.RequireTerminal(bytes.NewBuffer(nil)); !errors.Is(err, cred.ErrNotTerminal) {
			t.Fatalf("RequireTerminal(buffer) = %v, want ErrNotTerminal", err)
		}
		if _, err := cred.ReadSecret(strings.NewReader("abc\n"), io.Discard, "pass: ", true); !errors.Is(err, cred.ErrNotTerminal) {
			t.Fatalf("ReadSecret(terminal) = %v, want ErrNotTerminal", err)
		}
	})
}

func TestCoverageCredOpenBackendsAndErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("system backend selection is handled", func(t *testing.T) {
		dir := t.TempDir()
		store, err := cred.Open(ctx, dir, config.CredentialStore{Backend: config.BackendSystem})
		if err == nil && store != nil {
			_ = store.Close()
		}
	})

	t.Run("open service reports open failure", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "vault.enc"), 0o700); err != nil {
			t.Fatal(err)
		}
		cfg := config.Defaults()
		cfg.CredentialStore = config.CredentialStore{Backend: config.BackendFile}
		if _, err := cred.OpenService(ctx, dir, cfg); err == nil {
			t.Fatal("OpenService succeeded with an unreadable vault.enc directory")
		}
	})
}

func TestCoverageCredChangeRequestValidationAndWipe(t *testing.T) {
	valid := cred.ChangeRequest{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}}
	if !valid.ValidBinding() {
		t.Fatal("valid request reported invalid")
	}
	bad := []cred.ChangeRequest{
		{Ref: vault.Ref{Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "ssh"}},
		{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, User: "ops", Stage: "ssh"}},
		{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", Stage: "ssh"}},
		{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: "mfa"}},
		{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops"}},
		{Ref: vault.Ref{Name: "pw", Kind: vault.Kind("bogus"), Target: "app1", User: "ops", Stage: "ssh"}},
	}
	for i, req := range bad {
		if req.ValidBinding() {
			t.Fatalf("bad request %d reported valid: %+v", i, req)
		}
	}
	for _, stage := range []string{"ssh", "sudo", "su"} {
		req := cred.ChangeRequest{Ref: vault.Ref{Name: "pw", Kind: vault.KindPassword, Target: "app1", User: "ops", Stage: stage}}
		if !req.ValidBinding() {
			t.Fatalf("stage %q rejected", stage)
		}
	}

	pass := []byte("passphrase")
	secret := []byte("secret")
	req := cred.ChangeRequest{Passphrase: pass, Secret: secret}
	req.Wipe()
	for i, b := range append(append([]byte(nil), pass...), secret...) {
		if b != 0 {
			t.Fatalf("byte %d not wiped: %q / %q", i, pass, secret)
		}
	}
}
