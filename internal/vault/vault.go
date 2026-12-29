// Package vault stores credentials (passwords, private keys, key passphrases,
// tokens, keyboard-interactive answers) either in the operating system's
// secure storage (macOS Keychain, Linux Secret Service, Windows Credential
// Manager) or in a portable encrypted file (POC-10, docs/plans/poc-plan.md).
//
// Every entry is bound to a target host, a user name and an authentication
// stage (Q134). A Get or Delete must present the same binding as the stored
// entry; otherwise ErrUnbound is returned and the secret stays unread. List
// returns metadata only (Q14): references, timestamps and the secret length.
package vault

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
)

// Kind classifies a stored secret.
type Kind string

// Kind classifies a stored secret.
const (
	KindPassword            Kind = "password"
	KindPrivateKey          Kind = "private_key"
	KindKeyPassphrase       Kind = "key_passphrase"
	KindToken               Kind = "token"
	KindKeyboardInteractive Kind = "keyboard_interactive"
)

// Valid reports whether k is one of the kinds defined by this package.
func (k Kind) Valid() bool {
	switch k {
	case KindPassword, KindPrivateKey, KindKeyPassphrase, KindToken, KindKeyboardInteractive:
		return true
	}
	return false
}

// Ref identifies a credential. Name and Kind select the entry; Target, User
// and Stage bind it to the host, login and authentication step it may be used
// for. Labels chosen by a user never extend the binding.
type Ref struct {
	Name   string `json:"name"`
	Kind   Kind   `json:"kind"`
	Target string `json:"target"`
	User   string `json:"user"`
	Stage  string `json:"stage"`
}

// String renders the reference as it is safe to log; it never contains a
// secret.
func (r Ref) String() string {
	return fmt.Sprintf("%s (%s) for %s@%s stage %q", r.Name, r.Kind, r.User, r.Target, r.Stage)
}

// Metadata describes a stored credential without revealing it. Length is
// the number of runes of the secret; it is the only hint about the value.
type Metadata struct {
	Ref       Ref       `json:"ref"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Length    int       `json:"length"`
}

// Store is the credential store contract shared by the system keychain and
// the encrypted file store. All methods are safe for concurrent use.
type Store interface {
	// Put stores secret under ref, replacing an existing entry with the same
	// Name and Kind. ref must carry a target and a user (see validateBoundRef);
	// otherwise the error wraps ErrInvalidRef.
	Put(ctx context.Context, ref Ref, secret []byte) error
	// Get returns a copy of the secret bound to exactly ref.
	Get(ctx context.Context, ref Ref) ([]byte, error)
	// Delete removes the entry bound to exactly ref.
	Delete(ctx context.Context, ref Ref) error
	// List returns metadata for every entry, sorted by Name and Kind.
	List(ctx context.Context) ([]Metadata, error)
	// Lock makes secrets inaccessible until the next Unlock.
	Lock() error
	// Unlock derives or verifies access with passphrase.
	Unlock(ctx context.Context, passphrase []byte) error
	// Locked reports whether Get, Put, Delete and List are refused.
	Locked() bool
	// Close locks the store and releases it.
	Close() error
}

// Errors reported by the stores. They wrap with errors.Is.
var (
	ErrLocked             = errors.New("vault: store is locked")
	ErrWrongPassphrase    = errors.New("vault: wrong passphrase")
	ErrUnbound            = errors.New("vault: credential is bound to a different target, user or stage")
	ErrNotFound           = errors.New("vault: credential not found")
	ErrInvalidRef         = errors.New("vault: invalid credential reference")
	ErrEmptySecret        = errors.New("vault: secret must not be empty")
	ErrEmptyPassphrase    = errors.New("vault: passphrase must not be empty")
	ErrClosed             = errors.New("vault: store is closed")
	ErrCorrupt            = errors.New("vault: store file is corrupt")
	ErrBackendUnavailable = errors.New("vault: system credential store is not available")
	ErrInvalidBackend     = errors.New("vault: unknown credential store backend")
	ErrInvalidService     = errors.New("vault: invalid keychain service name")
	ErrUnsupportedList    = errors.New("vault: this keychain backend cannot list entries")
)

// DefaultService is the keychain service name used when none is given.
const DefaultService = "mssh"

// maxFieldLen bounds each Ref field so keychain account names stay within
// the limits of every supported platform.
const maxFieldLen = 256

// Wipe zeroes b so the secret does not linger in memory after use.
func Wipe(b []byte) {
	clear(b)
}

// validateRef enforces the rules that keep keychain account names unambiguous.
func validateRef(r Ref) error {
	if r.Name == "" {
		return fmt.Errorf("%w: name must not be empty", ErrInvalidRef)
	}
	if !r.Kind.Valid() {
		return fmt.Errorf("%w: unknown kind %q", ErrInvalidRef, string(r.Kind))
	}
	fields := []struct{ label, value string }{
		{"name", r.Name}, {"target", r.Target}, {"user", r.User}, {"stage", r.Stage},
	}
	for _, f := range fields {
		if len(f.value) > maxFieldLen {
			return fmt.Errorf("%w: %s is longer than %d bytes", ErrInvalidRef, f.label, maxFieldLen)
		}
		if strings.ContainsRune(f.value, '|') {
			return fmt.Errorf("%w: %s must not contain '|'", ErrInvalidRef, f.label)
		}
		if hasControl(f.value) {
			return fmt.Errorf("%w: %s must not contain control characters", ErrInvalidRef, f.label)
		}
	}
	return nil
}

// validateBoundRef is validateRef plus the binding rule of Q134: a secret is
// stored only for a concrete target and user. Stage may be empty when the
// credential applies to every step of an authentication. Get, Delete and
// List only need validateRef so entries written before this rule existed
// can still be read, listed and deleted.
func validateBoundRef(r Ref) error {
	if err := validateRef(r); err != nil {
		return err
	}
	if strings.TrimSpace(r.Target) == "" {
		return fmt.Errorf("%w: target must not be empty; a credential is bound to one target", ErrInvalidRef)
	}
	if strings.TrimSpace(r.User) == "" {
		return fmt.Errorf("%w: user must not be empty; a credential is bound to one user", ErrInvalidRef)
	}
	return nil
}

func hasControl(s string) bool {
	return strings.ContainsFunc(s, unicode.IsControl)
}

// accountFor encodes ref as the keychain account name
// name|kind|target|user|stage.
func accountFor(r Ref) string {
	return strings.Join([]string{r.Name, string(r.Kind), r.Target, r.User, r.Stage}, "|")
}

// refFromAccount decodes an account produced by accountFor. It fails when the
// account does not have exactly five fields or describes an invalid ref.
func refFromAccount(account string) (Ref, error) {
	parts := strings.Split(account, "|")
	if len(parts) != 5 {
		return Ref{}, fmt.Errorf("vault: malformed keychain account %q", account)
	}
	r := Ref{Name: parts[0], Kind: Kind(parts[1]), Target: parts[2], User: parts[3], Stage: parts[4]}
	if err := validateRef(r); err != nil {
		return Ref{}, err
	}
	return r, nil
}

// refKey is the in-store identity of an entry: Name and Kind.
func refKey(r Ref) string {
	return r.Name + "\x00" + string(r.Kind)
}

// sameBinding reports whether a and b carry the same target, user and stage.
func sameBinding(a, b Ref) bool {
	return a.Target == b.Target && a.User == b.User && a.Stage == b.Stage
}

// unboundError describes a binding mismatch without revealing anything about
// the stored secret.
func unboundError(requested, stored Ref) error {
	return fmt.Errorf("%w: %q (%s) is bound to target %q user %q stage %q, requested target %q user %q stage %q",
		ErrUnbound, stored.Name, stored.Kind, stored.Target, stored.User, stored.Stage,
		requested.Target, requested.User, requested.Stage)
}

// Backend selects the credential store implementation.
type Backend string

const (
	// BackendAuto uses the encrypted file store when <dataDir>/vault.enc
	// already exists, otherwise the system keychain when available, otherwise
	// the encrypted file store (Q13).
	BackendAuto Backend = "auto"
	// BackendSystem uses the operating system's secure storage only.
	BackendSystem Backend = "system"
	// BackendFile uses the portable encrypted file store only.
	BackendFile Backend = "file"
)

// FileStoreName is the file name of the encrypted store inside the data
// directory.
const FileStoreName = "vault.enc"

// Open returns the store selected by backend for dataDir. An empty backend
// means BackendAuto.
func Open(ctx context.Context, dataDir string, backend Backend) (Store, error) {
	if backend == "" {
		backend = BackendAuto
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch backend {
	case BackendSystem:
		if !IsAvailable() {
			return nil, fmt.Errorf("%w on %s", ErrBackendUnavailable, runtime.GOOS)
		}
		return OpenKeychainStore(DefaultService)
	case BackendFile:
		return openFileStoreIn(ctx, dataDir)
	case BackendAuto:
		return openAuto(ctx, dataDir, IsAvailable())
	}
	return nil, fmt.Errorf("%w: %q", ErrInvalidBackend, string(backend))
}

// openAuto implements BackendAuto. An encrypted file that already exists in
// dataDir wins: credentials written earlier, perhaps on a machine without a
// keychain, must not become invisible because this machine has one. Only a
// data directory without a file falls back to the system keychain (when
// systemAvailable) or to a new file store.
func openAuto(ctx context.Context, dataDir string, systemAvailable bool) (Store, error) {
	if dataDir == "" {
		return nil, errors.New("vault: data directory must not be empty")
	}
	_, err := os.Stat(filepath.Join(dataDir, FileStoreName))
	switch {
	case err == nil || !errors.Is(err, os.ErrNotExist):
		// The file is there, or it cannot be inspected (a directory of that
		// name, a permission problem): the file store reports the real error.
		return openFileStoreIn(ctx, dataDir)
	case systemAvailable:
		return OpenKeychainStore(DefaultService)
	}
	return openFileStoreIn(ctx, dataDir)
}

func openFileStoreIn(ctx context.Context, dataDir string) (*FileStore, error) {
	if dataDir == "" {
		return nil, errors.New("vault: data directory must not be empty")
	}
	return OpenFileStore(ctx, filepath.Join(dataDir, FileStoreName))
}

// IsAvailable reports whether the operating system's secure storage can be
// used on this machine. It only checks that the platform tool exists; it
// never reads or writes the keychain.
func IsAvailable() (system bool) {
	b := newSystemBackend(DefaultService)
	return b != nil && b.Available()
}
