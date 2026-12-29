// Package cred resolves credential references for connection targets and
// owns the lock policy of the credential store (Q11, Q13, Q14, Q134, Q136).
//
// Secrets are bound by the credential store to the actual target, login
// user and authentication stage. This service always fills the binding from
// the resolved target, so an editable label in the configuration can never
// widen where a credential may be used (Q134). Agents receive metadata only
// (Q14); plaintext leaves this package only to the connection layer.
package cred

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"

	"mssh/internal/config"
	"mssh/internal/host"
	"mssh/internal/vault"
)

// Errors reported by the service.
var (
	ErrNoReference   = errors.New("cred: the target has no reference of this kind")
	ErrUnattended    = errors.New("cred: unattended mode refuses interactive unlock")
	ErrNotBound      = errors.New("cred: credential must be bound to a target, user and stage")
	ErrNotTerminal   = errors.New("cred: hidden input requires a terminal")
	ErrLockReason    = errors.New("cred: unknown lock reason")
	ErrAlreadyLocked = errors.New("cred: store is already locked")
)

// Lock reasons.
const (
	ReasonIdle       = "idle"
	ReasonLockScreen = "lock_screen"
	ReasonSuspend    = "suspend"
	ReasonManual     = "manual"
)

// Request selects which credential of a target to resolve.
type Request struct {
	Kind  vault.Kind
	Stage string // e.g. "ssh", "su:app", "sudo", "mfa"
}

// StoreOptions controls Store.
type StoreOptions struct {
	// Bind requires the reference to carry target, user and stage.
	Bind bool
}

// Service wraps a credential store with target binding, rotation and the
// lock policy.
type Service struct {
	store      vault.Store
	policy     config.LockPolicy
	clock      func() time.Time
	unattended bool

	mu           sync.Mutex
	lastActivity time.Time
	lockReason   string
	lockedAt     time.Time
}

// Option configures New.
type Option func(*Service)

// WithClock sets the time source used for the idle policy.
func WithClock(now func() time.Time) Option {
	return func(s *Service) {
		if now != nil {
			s.clock = now
		}
	}
}

// WithUnattended marks the service as running unattended: interactive
// unlocks are refused, only a verified human may unlock (Q136).
func WithUnattended(on bool) Option {
	return func(s *Service) { s.unattended = on }
}

// New creates a service over store.
func New(store vault.Store, policy config.LockPolicy, opts ...Option) *Service {
	s := &Service{store: store, policy: policy, clock: time.Now}
	for _, o := range opts {
		o(s)
	}
	s.lastActivity = s.clock()
	return s
}

// Locked reports whether secrets are currently refused.
func (s *Service) Locked() bool {
	return s.store.Locked()
}

// LockReason returns why the store was locked, or "" while unlocked.
func (s *Service) LockReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lockReason
}

// LockedAt returns when the current lock started.
func (s *Service) LockedAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lockedAt
}

// NoteActivity records use of a credential for the idle policy.
func (s *Service) NoteActivity() error {
	s.mu.Lock()
	s.lastActivity = s.clock()
	s.mu.Unlock()
	return nil
}

// Lock locks the store for a reason. Locking an already locked store is a
// no-op that keeps the original reason.
func (s *Service) Lock(reason string) error {
	switch reason {
	case ReasonIdle, ReasonLockScreen, ReasonSuspend, ReasonManual:
	default:
		return fmt.Errorf("%w: %q", ErrLockReason, reason)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.store.Locked() {
		return ErrAlreadyLocked
	}
	if err := s.store.Lock(); err != nil {
		return err
	}
	s.lockReason = reason
	s.lockedAt = s.clock()
	return nil
}

// Unlock unlocks the store. In unattended mode only a verified human may
// unlock; a failed attempt keeps the lock.
func (s *Service) Unlock(ctx context.Context, passphrase []byte, human bool) error {
	if s.unattended && !human {
		return ErrUnattended
	}
	if err := s.store.Unlock(ctx, passphrase); err != nil {
		return err
	}
	s.mu.Lock()
	s.lockReason = ""
	s.lockedAt = time.Time{}
	s.lastActivity = s.clock()
	s.mu.Unlock()
	return nil
}

// ErrLockedIdle reports that the idle timeout just locked the store.
var ErrLockedIdle = errors.New("cred: credential store locked after idle timeout")

// CheckLock locks the store when the idle timeout has elapsed. It returns
// ErrLockedIdle when the lock was just triggered.

// CheckLock locks the store when the idle timeout has elapsed.
func (s *Service) CheckLock() error {
	if s.policy.Idle.Duration <= 0 || s.store.Locked() {
		return nil
	}
	s.mu.Lock()
	idle := s.clock().Sub(s.lastActivity)
	s.mu.Unlock()
	if idle < s.policy.Idle.Duration {
		return nil
	}
	if err := s.Lock(ReasonIdle); err != nil {
		if errors.Is(err, ErrAlreadyLocked) {
			return nil
		}
		return err
	}
	return ErrLockedIdle
}

// refFor builds the bound reference of a request from the actual target.
// The name comes from the host configuration; target, user and stage always
// come from the resolved connection, never from the label.
func refFor(t host.Target, req Request) (vault.Ref, error) {
	var name string
	switch req.Kind {
	case vault.KindPassword:
		name = t.CredentialRefs.Password
	case vault.KindPrivateKey:
		name = t.CredentialRefs.PrivateKey
	case vault.KindKeyPassphrase:
		name = t.CredentialRefs.KeyPassphrase
	case vault.KindKeyboardInteractive:
		name = t.CredentialRefs.Interactive
	case vault.KindToken:
		// Verification codes (MFA) are resolved from the host's mfa
		// reference, bound to the stage that asked for them.
		name = t.CredentialRefs.MFA
	default:
		return vault.Ref{}, fmt.Errorf("%w: %q", ErrNoReference, req.Kind)
	}
	if name == "" {
		return vault.Ref{}, ErrNoReference
	}
	target := t.Name
	if t.Temporary || target == "" {
		target = t.Address
	}
	if !t.Temporary && t.Host != nil && t.Host.Name != "" {
		target = t.Host.Name
	}
	if target == "" || t.Params.User == "" || req.Stage == "" {
		return vault.Ref{}, ErrNotBound
	}
	return vault.Ref{Name: name, Kind: req.Kind, Target: target, User: t.Params.User, Stage: req.Stage}, nil
}

// Resolve returns the secret bound to the target's user and stage. The
// caller must wipe the returned bytes after use.
func (s *Service) Resolve(ctx context.Context, t host.Target, req Request) ([]byte, error) {
	if err := s.CheckLock(); err != nil && !errors.Is(err, ErrLockedIdle) {
		return nil, err
	}
	ref, err := refFor(t, req)
	if err != nil {
		return nil, err
	}
	secret, err := s.store.Get(ctx, ref)
	if err != nil {
		return nil, err
	}
	_ = s.NoteActivity()
	return secret, nil
}

// ResolveNamed returns the secret stored under an explicit reference name
// for the given user and stage. The vault enforces the binding, so a
// reference issued for another user or stage is refused (Q13, Q135).
func (s *Service) ResolveNamed(ctx context.Context, target, ref string, kind vault.Kind, user, stage string) ([]byte, error) {
	if err := s.CheckLock(); err != nil && !errors.Is(err, ErrLockedIdle) {
		return nil, err
	}
	if target == "" || user == "" || ref == "" {
		return nil, ErrNotBound
	}
	secret, err := s.store.Get(ctx, vault.Ref{Name: ref, Kind: kind, Target: target, User: user, Stage: stage})
	if err != nil {
		return nil, err
	}
	_ = s.NoteActivity()
	return secret, nil
}

// Rotate replaces the secret bound to the target's user and stage. The new
// value is used by every later connection (Q11).
func (s *Service) Rotate(ctx context.Context, t host.Target, req Request, newSecret []byte) error {
	ref, err := refFor(t, req)
	if err != nil {
		return err
	}
	if _, err := s.store.Get(ctx, ref); err != nil {
		return err
	}
	return s.store.Put(ctx, ref, newSecret)
}

// Store adds a credential. With Bind the reference must carry target, user
// and stage (the normal case for host credentials).
func (s *Service) Store(ctx context.Context, ref vault.Ref, secret []byte, opts StoreOptions) error {
	if opts.Bind && (ref.Target == "" || ref.User == "" || ref.Stage == "") {
		return ErrNotBound
	}
	return s.store.Put(ctx, ref, secret)
}

// Describe returns credential metadata; it never contains secrets (Q14).
// A locked store refuses even metadata.
func (s *Service) Describe(ctx context.Context) ([]vault.Metadata, error) {
	return s.store.List(ctx)
}

// DescribeText writes a human-readable listing of credential metadata.
func (s *Service) DescribeText(ctx context.Context, w io.Writer) error {
	metas, err := s.Describe(ctx)
	if err != nil {
		return err
	}
	for _, m := range metas {
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s@%s\tstage %q\tupdated %s\n", m.Ref.Name, m.Ref.Kind, m.Ref.User, m.Ref.Target, m.Ref.Stage, m.UpdatedAt.Format(time.RFC3339)); err != nil {
			return err
		}
	}
	return nil
}

// Wipe zeroes secret bytes.
func Wipe(b []byte) { vault.Wipe(b) }

// RequireTerminal reports ErrNotTerminal unless in is an interactive
// terminal. Credential changes check this before contacting the daemon so a
// piped invocation never reaches a prompt or an operator dialog.
func RequireTerminal(in io.Reader) error {
	f, ok := in.(interface{ Fd() uintptr })
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return ErrNotTerminal
	}
	return nil
}

// ReadSecret reads a secret from in. When in is a terminal the echo is
// disabled while typing (Q13); otherwise a line is read as-is. The trailing
// newline (and \r) is removed; other whitespace is kept.
func ReadSecret(in io.Reader, out io.Writer, prompt string, terminal bool) ([]byte, error) {
	if terminal {
		if err := RequireTerminal(in); err != nil {
			return nil, err
		}
		fd := int(in.(interface{ Fd() uintptr }).Fd())
		if prompt != "" {
			if _, err := io.WriteString(out, prompt); err != nil {
				return nil, err
			}
		}
		line, err := term.ReadPassword(fd)
		if err != nil {
			return nil, err
		}
		return line, nil
	}
	if prompt != "" {
		if _, err := io.WriteString(out, prompt); err != nil {
			return nil, err
		}
	}
	r := bufio.NewReader(in)
	line, err := r.ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) || line == "" && err != nil {
		return nil, err
	}
	return []byte(strings.TrimRight(line, "\r\n")), nil
}

// Open opens the credential store selected by cfg under dataDir. The
// "system" backend fails when the platform has no native secure storage;
// "auto" prefers native storage and falls back to the encrypted file store
// (an existing <dataDir>/vault.enc is always opened as the file store).
func Open(ctx context.Context, dataDir string, cfg config.CredentialStore) (vault.Store, error) {
	var backend vault.Backend
	switch cfg.BackendOrDefault() {
	case config.BackendSystem:
		backend = vault.BackendSystem
	case config.BackendFile:
		backend = vault.BackendFile
	default:
		backend = vault.BackendAuto
	}
	return vault.Open(ctx, dataDir, backend)
}

// OpenService opens the store and wraps it with the configured lock policy.
func OpenService(ctx context.Context, dataDir string, cfg config.Config, opts ...Option) (*Service, error) {
	store, err := Open(ctx, dataDir, cfg.CredentialStore)
	if err != nil {
		return nil, err
	}
	return New(store, cfg.Security.Lock, opts...), nil
}
