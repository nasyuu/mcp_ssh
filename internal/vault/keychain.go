package vault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"sort"
	"strings"
	"sync"
)

// runner executes a platform tool. stdout and stderr hold what the tool
// wrote. exitCode is only meaningful when err is nil and is -1 when the
// process could not be run or was killed by a cancelled context; err then
// carries the cause.
type runner func(ctx context.Context, stdin []byte, name string, args ...string) (stdout, stderr []byte, exitCode int, err error)

// KeychainBackend adapts one operating system's secure storage.
type KeychainBackend interface {
	// available reports whether the platform tool can be used.
	Available() bool
	// put stores payload under account, replacing an existing item.
	Put(ctx context.Context, account string, payload []byte) error
	// get returns the stored payload or ErrNotFound.
	Get(ctx context.Context, account string) ([]byte, error)
	// delete removes the item or returns ErrNotFound.
	Delete(ctx context.Context, account string) error
	// list returns every account of this service. Backends without
	// enumeration return an error wrapping ErrUnsupportedList.
	List(ctx context.Context) ([]string, error)
}

// keychainState is the mutable part of KeychainStore; it lives behind a
// pointer so copying a KeychainStore value never copies a lock.
type keychainState struct {
	mu     sync.Mutex
	closed bool
}

// KeychainStore stores credentials in the operating system's secure storage
// (macOS Keychain, Linux Secret Service, Windows Credential Manager). The
// platform grants access to the logged-in user only, so there is no
// passphrase: Lock is a no-op and Unlock accepts any passphrase.
//
// On macOS and Linux the secret is stored base64-encoded because
// `security -w` and secret-tool handle text; on Windows the raw bytes go
// into the credential blob.
type KeychainStore struct {
	service string
	backend KeychainBackend
	state   *keychainState
	logger  *slog.Logger

	operator OperatorVerifier
	// changeMu serialises Add, Rotate and Remove so the operator
	// verification, the existence check and the write form one step.
	changeMu sync.Mutex
}

// KeychainOption configures a KeychainStore in OpenKeychainStore.
type KeychainOption func(*KeychainStore)

// WithKeychainLogger attaches a logger that receives an entry per operation.
// Only references and lengths are logged, never secrets.
func WithKeychainLogger(logger *slog.Logger) KeychainOption {
	return func(s *KeychainStore) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithKeychainBackend substitutes the secure-storage backend. It exists for
// isolated tests and embedders that provide their own storage; normal code
// uses the operating system backend selected by OpenKeychainStore.
func WithKeychainBackend(backend KeychainBackend) KeychainOption {
	return func(s *KeychainStore) {
		if backend != nil {
			s.backend = backend
		}
	}
}

// newKeychainStore wires a backend into a KeychainStore after validating
// the service name and applying the default operator verification.
func newKeychainStore(service string, backend KeychainBackend, opts ...KeychainOption) (*KeychainStore, error) {
	if err := validateService(service); err != nil {
		return nil, err
	}
	s := &KeychainStore{service: service, backend: backend, state: &keychainState{}}
	for _, opt := range opts {
		opt(s)
	}
	if s.backend == nil {
		return nil, fmt.Errorf("%w: keychain backend is required", ErrBackendUnavailable)
	}
	if s.operator == nil {
		s.operator = newSystemOperatorVerifier()
	}
	return s, nil
}

// OpenKeychainStore opens the system secure storage under service. It does
// not contact the keychain; the first Put, Get, Delete or List does.
func OpenKeychainStore(service string, opts ...KeychainOption) (*KeychainStore, error) {
	if err := validateService(service); err != nil {
		return nil, err
	}
	// Apply options to the store itself so an injected backend (tests) is
	// usable without a platform backend; fall back to the operating system.
	s := &KeychainStore{service: service, state: &keychainState{}}
	for _, opt := range opts {
		opt(s)
	}
	if s.backend == nil {
		s.backend = newSystemBackend(service)
	}
	if s.backend == nil {
		return nil, fmt.Errorf("%w: no keychain backend for %s", ErrBackendUnavailable, runtime.GOOS)
	}
	if s.operator == nil {
		s.operator = newSystemOperatorVerifier()
	}
	return s, nil
}

func validateService(service string) error {
	switch {
	case service == "":
		return fmt.Errorf("%w: service name must not be empty", ErrInvalidService)
	case len(service) > maxFieldLen:
		return fmt.Errorf("%w: service name is longer than %d bytes", ErrInvalidService, maxFieldLen)
	case strings.ContainsAny(service, "/|\\"):
		return fmt.Errorf("%w: service name must not contain '/', '|' or '\\'", ErrInvalidService)
	case hasControl(service):
		return fmt.Errorf("%w: service name must not contain control characters", ErrInvalidService)
	}
	return nil
}

// Service returns the keychain service name.
func (s *KeychainStore) Service() string { return s.service }

func (s *KeychainStore) ready(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if s.state.closed {
		return ErrClosed
	}
	return nil
}

// Put stores secret under ref in the keychain. ref must be bound to a
// target and a user (Q134); Get and Delete accept any structurally valid
// ref so entries stored without a binding remain readable and deletable.
func (s *KeychainStore) Put(ctx context.Context, ref Ref, secret []byte) error {
	if err := validateBoundRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return ErrEmptySecret
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	account := accountFor(ref)
	payload := encodePayload(secret)
	defer Wipe(payload)
	if err := s.backend.Put(ctx, account, payload); err != nil {
		return fmt.Errorf("vault: keychain put %q: %w", account, err)
	}
	s.log("credential stored", ref, len(secret))
	return nil
}

// Get returns the secret bound to exactly ref.
func (s *KeychainStore) Get(ctx context.Context, ref Ref) ([]byte, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	account := accountFor(ref)
	payload, err := s.backend.Get(ctx, account)
	if errors.Is(err, ErrNotFound) {
		return nil, s.unboundOrNotFound(ctx, ref)
	}
	defer Wipe(payload)
	if err != nil {
		return nil, fmt.Errorf("vault: keychain get %q: %w", account, err)
	}
	secret, err := decodePayload(payload)
	if err != nil {
		return nil, fmt.Errorf("vault: keychain get %q: %w", account, err)
	}
	s.log("credential read", ref, len(secret))
	return secret, nil
}

// Delete removes the entry bound to exactly ref.
func (s *KeychainStore) Delete(ctx context.Context, ref Ref) error {
	if err := validateRef(ref); err != nil {
		return err
	}
	if err := s.ready(ctx); err != nil {
		return err
	}
	account := accountFor(ref)
	err := s.backend.Delete(ctx, account)
	if errors.Is(err, ErrNotFound) {
		return s.unboundOrNotFound(ctx, ref)
	}
	if err != nil {
		return fmt.Errorf("vault: keychain delete %q: %w", account, err)
	}
	s.log("credential deleted", ref, 0)
	return nil
}

// verifyOperator asks the configured verifier to confirm the change. Any
// non-nil error, including cancellation, refuses the change.
func (s *KeychainStore) verifyOperator(ctx context.Context, action OperatorAction, ref Ref) error {
	if s.operator == nil {
		return fmt.Errorf("%w: no operator verifier configured", ErrOperatorUnavailable)
	}
	if err := s.operator.Verify(ctx, OperatorRequest{Action: action, Ref: ref}); err != nil {
		return err
	}
	return nil
}

// Add creates a new binding after the operator confirms. It refuses to
// overwrite an existing entry, including one with the same Name and Kind
// under a different binding when the backend can enumerate entries.
func (s *KeychainStore) Add(ctx context.Context, ref Ref, secret []byte) error {
	if err := validateBoundRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return ErrEmptySecret
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := s.verifyOperator(ctx, OperatorAdd, ref); err != nil {
		return err
	}
	account := accountFor(ref)
	if err := s.ensureAbsent(ctx, account, ref); err != nil {
		return err
	}
	payload := encodePayload(secret)
	defer Wipe(payload)
	if err := s.backend.Put(ctx, account, payload); err != nil {
		return fmt.Errorf("vault: keychain add %q: %w", account, err)
	}
	s.log("credential stored", ref, len(secret))
	return nil
}

// ensureAbsent reports ErrExists when account is stored or when the same
// Name and Kind exists under another binding. A backend that cannot list
// only allows the exact-account check.
func (s *KeychainStore) ensureAbsent(ctx context.Context, account string, ref Ref) error {
	payload, err := s.backend.Get(ctx, account)
	switch {
	case err == nil:
		Wipe(payload)
		return fmt.Errorf("%w: %q (%s)", ErrExists, ref.Name, ref.Kind)
	case !errors.Is(err, ErrNotFound):
		return fmt.Errorf("vault: keychain check %q: %w", account, err)
	}
	accounts, err := s.backend.List(ctx)
	if err != nil {
		return nil
	}
	for _, other := range accounts {
		stored, err := refFromAccount(other)
		if err != nil || stored.Name != ref.Name || stored.Kind != ref.Kind {
			continue
		}
		return fmt.Errorf("%w: %q (%s) is already bound to %s@%s stage %q", ErrExists, ref.Name, ref.Kind, stored.User, stored.Target, stored.Stage)
	}
	return nil
}

// Rotate replaces the secret of an exact existing binding after the operator
// confirms. Missing bindings return ErrUnbound when the same Name and Kind
// is bound elsewhere, and ErrNotFound otherwise.
func (s *KeychainStore) Rotate(ctx context.Context, ref Ref, secret []byte) error {
	if err := validateBoundRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return ErrEmptySecret
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := s.verifyOperator(ctx, OperatorRotate, ref); err != nil {
		return err
	}
	account := accountFor(ref)
	existing, err := s.backend.Get(ctx, account)
	Wipe(existing)
	if errors.Is(err, ErrNotFound) {
		return s.unboundOrNotFound(ctx, ref)
	}
	if err != nil {
		return fmt.Errorf("vault: keychain rotate %q: %w", account, err)
	}
	payload := encodePayload(secret)
	defer Wipe(payload)
	if err := s.backend.Put(ctx, account, payload); err != nil {
		return fmt.Errorf("vault: keychain rotate %q: %w", account, err)
	}
	s.log("credential stored", ref, len(secret))
	return nil
}

// Remove deletes an exact existing binding after the operator confirms
// (Q143). An entry still referenced by the active configuration is reported
// as ErrReferenced and kept; the operator is asked before any conflict is
// revealed.
func (s *KeychainStore) Remove(ctx context.Context, ref Ref, inUse bool) error {
	if err := validateRef(ref); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.changeMu.Lock()
	defer s.changeMu.Unlock()
	if err := s.ready(ctx); err != nil {
		return err
	}
	if err := s.verifyOperator(ctx, OperatorRemove, ref); err != nil {
		return err
	}
	account := accountFor(ref)
	existing, err := s.backend.Get(ctx, account)
	Wipe(existing)
	if errors.Is(err, ErrNotFound) {
		return s.unboundOrNotFound(ctx, ref)
	}
	if err != nil {
		return fmt.Errorf("vault: keychain remove %q: %w", account, err)
	}
	if inUse {
		return fmt.Errorf("%w: %q is used by the active configuration", ErrReferenced, ref.Name)
	}
	if err := s.backend.Delete(ctx, account); err != nil {
		return fmt.Errorf("vault: keychain remove %q: %w", account, err)
	}
	s.log("credential deleted", ref, 0)
	return nil
}

// unboundOrNotFound turns a missing account into ErrUnbound when an entry
// with the same Name and Kind exists under a different binding, and into
// ErrNotFound otherwise. Backends that cannot enumerate report ErrNotFound.
func (s *KeychainStore) unboundOrNotFound(ctx context.Context, ref Ref) error {
	accounts, err := s.backend.List(ctx)
	if err != nil {
		return fmt.Errorf("%w: %q", ErrNotFound, ref.Name)
	}
	for _, account := range accounts {
		stored, err := refFromAccount(account)
		if err != nil || stored.Name != ref.Name || stored.Kind != ref.Kind {
			continue
		}
		return unboundError(ref, stored)
	}
	return fmt.Errorf("%w: %q (%s)", ErrNotFound, ref.Name, ref.Kind)
}

// List returns metadata for every entry of this service. Length is the
// number of runes of the stored secret; the secret itself is decoded only
// to be counted and is wiped, together with its payload, before the next
// entry is read.
func (s *KeychainStore) List(ctx context.Context) ([]Metadata, error) {
	if err := s.ready(ctx); err != nil {
		return nil, err
	}
	accounts, err := s.backend.List(ctx)
	if err != nil {
		return nil, err
	}
	var meta []Metadata
	for _, account := range accounts {
		m, err := s.metadata(ctx, account)
		if errors.Is(err, errSkipAccount) {
			s.logDebug("skipping malformed or vanished keychain account", account)
			continue
		}
		if err != nil {
			return nil, err
		}
		meta = append(meta, m)
	}
	sort.Slice(meta, func(i, j int) bool {
		if meta[i].Ref.Name != meta[j].Ref.Name {
			return meta[i].Ref.Name < meta[j].Ref.Name
		}
		return meta[i].Ref.Kind < meta[j].Ref.Kind
	})
	return meta, nil
}

// errSkipAccount marks a keychain item that List must ignore: an account
// name this version cannot parse, or an item removed between list and get.
var errSkipAccount = errors.New("vault: skip keychain account")

// metadata reads one item and returns its metadata. The payload and the
// decoded secret are wiped before returning, whatever the outcome.
func (s *KeychainStore) metadata(ctx context.Context, account string) (Metadata, error) {
	stored, err := refFromAccount(account)
	if err != nil {
		return Metadata{}, errSkipAccount
	}
	payload, err := s.backend.Get(ctx, account)
	if errors.Is(err, ErrNotFound) {
		return Metadata{}, errSkipAccount // removed between list and get
	}
	if err != nil {
		return Metadata{}, fmt.Errorf("vault: keychain get %q: %w", account, err)
	}
	defer Wipe(payload)
	secret, err := decodePayload(payload)
	if err != nil {
		return Metadata{}, fmt.Errorf("vault: keychain get %q: %w", account, err)
	}
	defer Wipe(secret)
	return Metadata{Ref: stored, Length: runeCount(secret)}, nil
}

// Lock is a no-op: the keychain is protected by the user session.
func (s *KeychainStore) Lock() error {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if s.state.closed {
		return ErrClosed
	}
	return nil
}

// Unlock is a no-op that accepts any non-empty passphrase; access is granted
// by the operating system's user session.
func (s *KeychainStore) Unlock(ctx context.Context, passphrase []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(passphrase) == 0 {
		return ErrEmptyPassphrase
	}
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if s.state.closed {
		return ErrClosed
	}
	return nil
}

// Locked always reports false while the store is open.
func (s *KeychainStore) Locked() bool {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	return s.state.closed
}

// Close marks the store unusable; it does not remove any keychain item.
func (s *KeychainStore) Close() error {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	s.state.closed = true
	return nil
}

// String renders the store without touching the keychain.
func (s *KeychainStore) String() string {
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	return fmt.Sprintf("KeychainStore{service:%q closed:%t}", s.service, s.state.closed)
}

// GoString implements fmt.GoStringer.
func (s *KeychainStore) GoString() string { return s.String() }

func runeCount(b []byte) int {
	n := 0
	for range string(b) {
		n++
	}
	return n
}

func (s *KeychainStore) log(msg string, ref Ref, length int) {
	if s.logger == nil {
		return
	}
	s.logger.LogAttrs(context.Background(), slog.LevelInfo, "vault: "+msg,
		slog.String("name", ref.Name), slog.String("kind", string(ref.Kind)),
		slog.String("target", ref.Target), slog.String("user", ref.User),
		slog.String("stage", ref.Stage), slog.Int("length", length))
}

func (s *KeychainStore) logDebug(msg, account string) {
	if s.logger == nil {
		return
	}
	s.logger.Debug("vault: "+msg, slog.String("account", account))
}
