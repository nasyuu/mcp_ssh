package vault

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// File layout (version 1):
//
//	"MSHV1\n"                       magic line
//	<JSON header>\n                 kdf name/params/salt and cipher name
//	<12-byte nonce><ciphertext>     AES-256-GCM over the JSON entry set,
//	                                authenticated with the header line as AAD
//
// The passphrase never touches the file. The key is derived with Argon2id
// using the salt in the header, so a wrong passphrase fails GCM
// authentication (ErrWrongPassphrase) instead of yielding garbage.
const (
	fileMagic                    = "MSHV1\n"
	fileVersion                  = 1
	fileKeyBytes                 = 32
	fileNonceBytes               = 12
	fileSaltBytes                = 16
	fileKDFName                  = "argon2id"
	fileKDFTime                  = 1
	fileKDFMemoryKiB             = 64 * 1024
	fileKDFThreads               = 2
	fileCipherName               = "aes-256-gcm"
	maxKDFTime                   = 10
	maxKDFMemoryKiB              = 1 << 20 // 1 GiB
	maxKDFThreads                = 16
	maxKDFSaltBytes              = 64
	filePerm         os.FileMode = 0o600
	dirPerm          os.FileMode = 0o700
)

type fileKDF struct {
	Name      string `json:"name"`
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memory_kib"`
	Threads   uint8  `json:"threads"`
	Salt      string `json:"salt"`
}

type fileHeader struct {
	Version int     `json:"version"`
	KDF     fileKDF `json:"kdf"`
	Cipher  string  `json:"cipher"`
}

// fileEntry is one secret. The secret is held as bytes so it can be wiped on
// Lock; encoding/json stores it as base64.
type fileEntry struct {
	Ref       Ref       `json:"ref"`
	Secret    []byte    `json:"secret"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type fileBody struct {
	Version int         `json:"version"`
	Entries []fileEntry `json:"entries"`
}

// fileState holds everything that must be wiped on Lock.
type fileState struct {
	mu      sync.Mutex
	key     []byte
	aead    cipher.AEAD
	entries map[string]fileEntry
	body    []byte // nonce ‖ ciphertext of the last save or load
	closed  bool
}

// FileStore is the portable encrypted file store. It starts locked; Unlock
// derives the key from a passphrase, Lock zeroes the key and drops all
// decrypted entries. The zero value is not usable.
type FileStore struct {
	path       string
	header     fileHeader // zero until the first unlock of a new store
	headerLine []byte     // exact header bytes, also the GCM AAD
	persisted  bool       // header and body exist on disk
	state      *fileState
	logger     *slog.Logger
}

// FileOption configures a FileStore in OpenFileStore.
type FileOption func(*FileStore)

// WithFileLogger attaches a logger that receives an entry per operation.
// Only references and lengths are logged, never secrets or passphrases.
func WithFileLogger(logger *slog.Logger) FileOption {
	return func(s *FileStore) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// OpenFileStore opens the encrypted file at path, creating it on the first
// Unlock when it does not exist. The store is locked when returned.
func OpenFileStore(ctx context.Context, path string, opts ...FileOption) (*FileStore, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if path == "" {
		return nil, errors.New("vault: store path must not be empty")
	}
	s := &FileStore{path: path, state: &fileState{}}
	for _, opt := range opts {
		opt(s)
	}
	raw, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		// New store: header and salt are created at the first Unlock.
	case err != nil:
		return nil, fmt.Errorf("vault: read %s: %w", path, err)
	default:
		if err := s.load(raw); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// load parses the magic line, the header and the encrypted body.
func (s *FileStore) load(raw []byte) error {
	if !bytes.HasPrefix(raw, []byte(fileMagic)) {
		return fmt.Errorf("%w: missing magic header in %s", ErrCorrupt, s.path)
	}
	rest := raw[len(fileMagic):]
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 {
		return fmt.Errorf("%w: header line not terminated", ErrCorrupt)
	}
	s.headerLine = append(s.headerLine[:0], rest[:nl+1]...)
	if err := json.Unmarshal(rest[:nl], &s.header); err != nil {
		return fmt.Errorf("%w: header: %v", ErrCorrupt, err)
	}
	if err := s.validateHeader(); err != nil {
		return err
	}
	s.state.body = append(s.state.body[:0], rest[nl+1:]...)
	if len(s.state.body) < fileNonceBytes+aes.BlockSize {
		return fmt.Errorf("%w: truncated ciphertext", ErrCorrupt)
	}
	s.persisted = true
	return nil
}

func (s *FileStore) validateHeader() error {
	k := s.header.KDF
	switch {
	case s.header.Version != fileVersion:
		return fmt.Errorf("%w: unsupported version %d", ErrCorrupt, s.header.Version)
	case s.header.Cipher != fileCipherName:
		return fmt.Errorf("%w: unsupported cipher %q", ErrCorrupt, s.header.Cipher)
	case k.Name != fileKDFName:
		return fmt.Errorf("%w: unsupported kdf %q", ErrCorrupt, k.Name)
	case k.Time == 0 || k.Time > maxKDFTime:
		return fmt.Errorf("%w: kdf time %d out of range", ErrCorrupt, k.Time)
	case k.MemoryKiB == 0 || k.MemoryKiB > maxKDFMemoryKiB:
		return fmt.Errorf("%w: kdf memory %d KiB out of range", ErrCorrupt, k.MemoryKiB)
	case k.Threads == 0 || k.Threads > maxKDFThreads:
		return fmt.Errorf("%w: kdf threads %d out of range", ErrCorrupt, k.Threads)
	}
	salt, err := base64.StdEncoding.DecodeString(k.Salt)
	if err != nil || len(salt) < 8 || len(salt) > maxKDFSaltBytes {
		return fmt.Errorf("%w: kdf salt", ErrCorrupt)
	}
	return nil
}

// derive computes the file key from the passphrase and the header salt.
func (s *FileStore) derive(passphrase []byte) ([]byte, cipher.AEAD, error) {
	salt, err := base64.StdEncoding.DecodeString(s.header.KDF.Salt)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: kdf salt: %v", ErrCorrupt, err)
	}
	key := argon2.IDKey(passphrase, salt, s.header.KDF.Time, s.header.KDF.MemoryKiB, s.header.KDF.Threads, fileKeyBytes)
	block, err := aes.NewCipher(key)
	if err != nil {
		Wipe(key)
		return nil, nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		Wipe(key)
		return nil, nil, err
	}
	return key, aead, nil
}

// newHeader builds the header for a store created by this process.
func newHeader() (fileHeader, error) {
	salt := make([]byte, fileSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return fileHeader{}, fmt.Errorf("vault: salt: %w", err)
	}
	return fileHeader{
		Version: fileVersion,
		KDF: fileKDF{
			Name:      fileKDFName,
			Time:      fileKDFTime,
			MemoryKiB: fileKDFMemoryKiB,
			Threads:   fileKDFThreads,
			Salt:      base64.StdEncoding.EncodeToString(salt),
		},
		Cipher: fileCipherName,
	}, nil
}

// Unlock derives the key for passphrase. For a brand-new store the first
// Unlock defines the passphrase and writes the file; afterwards Unlock
// verifies the passphrase against the stored data and fails with
// ErrWrongPassphrase when it does not match. Unlocking an already unlocked
// store re-verifies the passphrase.
func (s *FileStore) Unlock(ctx context.Context, passphrase []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(passphrase) == 0 {
		return ErrEmptyPassphrase
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return ErrClosed
	}
	created := false
	if !s.persisted {
		header, err := newHeader()
		if err != nil {
			return err
		}
		line, err := json.Marshal(header)
		if err != nil {
			return err
		}
		s.header = header
		s.headerLine = append(append(make([]byte, 0, len(line)+1), line...), '\n')
		s.persisted = true
		created = true
	}
	key, aead, err := s.derive(passphrase)
	if err != nil {
		return err
	}
	if created {
		s.wipeLocked()
		st.entries = map[string]fileEntry{}
		st.key, st.aead = key, aead
		s.logLocked("unlocked", slog.Bool("created", true))
		if err := s.saveLocked(ctx); err != nil {
			// Nothing was persisted: the next Unlock defines the passphrase.
			s.wipeLocked()
			s.persisted = false
			s.header = fileHeader{}
			s.headerLine = nil
			return err
		}
		return nil
	}
	if len(st.body) < fileNonceBytes+aes.BlockSize {
		return fmt.Errorf("%w: truncated ciphertext", ErrCorrupt)
	}
	plain, err := aead.Open(nil, st.body[:fileNonceBytes], st.body[fileNonceBytes:], s.headerLine)
	if err != nil {
		Wipe(key)
		return fmt.Errorf("%w: authentication failed", ErrWrongPassphrase)
	}
	defer Wipe(plain)
	entries, err := decodeBody(plain)
	if err != nil {
		Wipe(key)
		return err
	}
	s.wipeLocked()
	st.entries = entries
	st.key, st.aead = key, aead
	s.logLocked("unlocked", slog.Bool("created", false), slog.Int("entries", len(entries)))
	return nil
}

// Lock zeroes the derived key and wipes every decrypted entry. The file on
// disk is not changed.
func (s *FileStore) Lock() error {
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return ErrClosed
	}
	s.wipeLocked()
	s.logLocked("locked")
	return nil
}

// Close locks the store and makes every other method fail with ErrClosed.
// Close is idempotent.
func (s *FileStore) Close() error {
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return nil
	}
	s.wipeLocked()
	st.closed = true
	s.logLocked("closed")
	return nil
}

// Locked reports whether the store is locked or closed.
func (s *FileStore) Locked() bool {
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.closed || st.key == nil
}

// Put stores secret under ref. The store must be unlocked. ref must be
// bound to a target and a user (Q134); Get and Delete accept any
// structurally valid ref so entries stored without a binding remain
// readable and deletable.
func (s *FileStore) Put(ctx context.Context, ref Ref, secret []byte) error {
	return s.put(ctx, ref, secret, nil, putAny)
}

// ErrExists prevents an add operation from overwriting an existing entry.
var ErrExists = errors.New("vault: credential already exists")

// Add reauthenticates and creates a new binding under the same lock.
func (s *FileStore) Add(ctx context.Context, ref Ref, secret, pass []byte) error {
	return s.put(ctx, ref, secret, pass, putNew)
}

// Rotate verifies the operator and replaces only an exact existing binding.
func (s *FileStore) Rotate(ctx context.Context, ref Ref, secret, pass []byte) error {
	return s.put(ctx, ref, secret, pass, putExisting)
}

type putMode int

const (
	putAny putMode = iota
	putNew
	putExisting
)

func (s *FileStore) verifyLocked(pass []byte) error {
	if len(pass) == 0 {
		return ErrWrongPassphrase
	}
	key, _, err := s.derive(pass)
	if err != nil {
		return err
	}
	defer Wipe(key)
	if subtle.ConstantTimeCompare(s.state.key, key) != 1 {
		return ErrWrongPassphrase
	}
	return nil
}

func (s *FileStore) put(ctx context.Context, ref Ref, secret, pass []byte, mode putMode) error {
	if err := validateBoundRef(ref); err != nil {
		return err
	}
	if len(secret) == 0 {
		return ErrEmptySecret
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := s.readyLocked(ctx); err != nil {
		return err
	}
	if mode != putAny {
		if err := s.verifyLocked(pass); err != nil {
			return err
		}
		if mode == putExisting {
			if _, err := s.lookupLocked(ref); err != nil {
				return err
			}
		} else if _, ok := st.entries[refKey(ref)]; ok {
			return ErrExists
		}
	}
	now := time.Now().UTC()
	key := refKey(ref)
	entry := fileEntry{Ref: ref, Secret: bytes.Clone(secret), CreatedAt: now, UpdatedAt: now}
	old, existed := st.entries[key]
	if existed {
		entry.CreatedAt = old.CreatedAt
	}
	st.entries[key] = entry
	if err := s.saveLocked(ctx); err != nil {
		// Keep the previous entry when the new one could not be persisted.
		Wipe(entry.Secret)
		if existed {
			st.entries[key] = old
		} else {
			delete(st.entries, key)
		}
		return err
	}
	if existed {
		Wipe(old.Secret)
	}
	s.logLocked("credential stored",
		slog.String("name", ref.Name), slog.String("kind", string(ref.Kind)),
		slog.String("target", ref.Target), slog.String("user", ref.User), slog.String("stage", ref.Stage),
		slog.Int("length", len(secret)))
	return nil
}

// Get returns a copy of the secret bound to exactly ref.
func (s *FileStore) Get(ctx context.Context, ref Ref) ([]byte, error) {
	if err := validateRef(ref); err != nil {
		return nil, err
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := s.readyLocked(ctx); err != nil {
		return nil, err
	}
	entry, err := s.lookupLocked(ref)
	if err != nil {
		return nil, err
	}
	s.logLocked("credential read",
		slog.String("name", ref.Name), slog.String("kind", string(ref.Kind)),
		slog.String("target", ref.Target), slog.String("user", ref.User), slog.String("stage", ref.Stage))
	return bytes.Clone(entry.Secret), nil
}

// Delete removes the entry bound to exactly ref.
func (s *FileStore) Delete(ctx context.Context, ref Ref) error {
	return s.remove(ctx, ref, nil, false)
}

// ErrReferenced marks a binding still needed by the active configuration.
var ErrReferenced = errors.New("vault: credential in use")

// Remove authenticates the operator before reporting conflicts or deleting.
func (s *FileStore) Remove(ctx context.Context, ref Ref, pass []byte, inUse bool) error {
	return s.remove(ctx, ref, &pass, inUse)
}

func (s *FileStore) remove(ctx context.Context, ref Ref, pass *[]byte, inUse bool) error {
	if err := validateRef(ref); err != nil {
		return err
	}
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := s.readyLocked(ctx); err != nil {
		return err
	}
	if pass != nil {
		if err := s.verifyLocked(*pass); err != nil {
			return err
		}
	}
	entry, err := s.lookupLocked(ref)
	if err != nil {
		return err
	}
	if inUse {
		return ErrReferenced
	}
	key := refKey(ref)
	delete(st.entries, key)
	if err := s.saveLocked(ctx); err != nil {
		st.entries[key] = entry
		return err
	}
	Wipe(entry.Secret)
	s.logLocked("credential deleted",
		slog.String("name", ref.Name), slog.String("kind", string(ref.Kind)),
		slog.String("target", ref.Target), slog.String("user", ref.User), slog.String("stage", ref.Stage))
	return nil
}

// List returns metadata for every entry, sorted by Name then Kind.
func (s *FileStore) List(ctx context.Context) ([]Metadata, error) {
	st := s.state
	st.mu.Lock()
	defer st.mu.Unlock()
	if err := s.readyLocked(ctx); err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(st.entries))
	for k := range st.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]Metadata, 0, len(keys))
	for _, k := range keys {
		e := st.entries[k]
		out = append(out, Metadata{Ref: e.Ref, CreatedAt: e.CreatedAt, UpdatedAt: e.UpdatedAt, Length: runeCount(e.Secret)})
	}
	return out, nil
}

// readyLocked reports ErrClosed, the context error or ErrLocked, in that
// order, when the store cannot serve an operation.
func (s *FileStore) readyLocked(ctx context.Context) error {
	if s.state.closed {
		return ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.state.key == nil {
		return ErrLocked
	}
	return nil
}

// lookupLocked finds the entry for ref and distinguishes a missing entry from
// an entry stored under another binding.
func (s *FileStore) lookupLocked(ref Ref) (fileEntry, error) {
	st := s.state
	entry, ok := st.entries[refKey(ref)]
	if !ok {
		return fileEntry{}, fmt.Errorf("%w: %q (%s)", ErrNotFound, ref.Name, ref.Kind)
	}
	if !sameBinding(entry.Ref, ref) {
		return fileEntry{}, unboundError(ref, entry.Ref)
	}
	return entry, nil
}

// saveLocked encrypts the current entries with a fresh nonce and replaces
// the file atomically. The caller holds the state lock and the store must be
// unlocked.
func (s *FileStore) saveLocked(ctx context.Context) error {
	st := s.state
	if err := ctx.Err(); err != nil {
		return err
	}
	keys := make([]string, 0, len(st.entries))
	for k := range st.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	body := fileBody{Version: fileVersion, Entries: make([]fileEntry, 0, len(keys))}
	for _, k := range keys {
		body.Entries = append(body.Entries, st.entries[k])
	}
	plain, err := json.Marshal(body)
	if err != nil {
		return err
	}
	defer Wipe(plain)
	nonce := make([]byte, fileNonceBytes)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("vault: nonce: %w", err)
	}
	sealed := st.aead.Seal(nonce, nonce, plain, s.headerLine)

	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("vault: create %s: %w", dir, err)
	}
	_ = os.Chmod(dir, dirPerm) // best effort: some file systems ignore modes
	tmp, err := os.CreateTemp(dir, ".vault-*.tmp")
	if err != nil {
		return fmt.Errorf("vault: temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = tmp.Close(); _ = os.Remove(tmpName) }
	if _, err := tmp.Write([]byte(fileMagic)); err != nil {
		cleanup()
		return fmt.Errorf("vault: write %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(s.headerLine); err != nil {
		cleanup()
		return fmt.Errorf("vault: write %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(sealed); err != nil {
		cleanup()
		return fmt.Errorf("vault: write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("vault: sync %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("vault: close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, s.path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("vault: rename %s: %w", s.path, err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	st.body = append(st.body[:0], sealed...)
	return nil
}

// decodeBody parses and validates the decrypted entry set.
func decodeBody(plain []byte) (map[string]fileEntry, error) {
	var body fileBody
	if err := json.Unmarshal(plain, &body); err != nil {
		return nil, fmt.Errorf("%w: entry set: %v", ErrCorrupt, err)
	}
	if body.Version != fileVersion {
		return nil, fmt.Errorf("%w: entry set version %d", ErrCorrupt, body.Version)
	}
	entries := make(map[string]fileEntry, len(body.Entries))
	for _, e := range body.Entries {
		if err := validateRef(e.Ref); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if len(e.Secret) == 0 || e.CreatedAt.IsZero() || e.UpdatedAt.IsZero() {
			return nil, fmt.Errorf("%w: incomplete entry %q", ErrCorrupt, e.Ref.Name)
		}
		entries[refKey(e.Ref)] = e
	}
	return entries, nil
}

// wipeLocked zeroes the key and every decrypted secret. The expanded
// cipher.AEAD holds its own key schedule that Go exposes no way to zero;
// dropping the reference is the best effort available (see SECURITY.md).
func (s *FileStore) wipeLocked() {
	st := s.state
	for k, e := range st.entries {
		Wipe(e.Secret)
		delete(st.entries, k)
	}
	if st.key != nil {
		Wipe(st.key)
	}
	st.key, st.aead, st.entries = nil, nil, nil
}

func (s *FileStore) logLocked(msg string, attrs ...slog.Attr) {
	if s.logger != nil {
		s.logger.LogAttrs(context.Background(), slog.LevelInfo, "vault: "+msg, attrs...)
	}
}

// Path returns the file backing the store.
func (s *FileStore) Path() string { return s.path }

// String renders the store without secrets; fmt prints it for %v and %+v.
// It never waits for the store lock: the store logs while holding that
// lock, and a log handler that renders the store would otherwise deadlock
// the operation. When the lock is busy the rendering says so instead.
func (s FileStore) String() string {
	st := s.state
	if st == nil {
		return "FileStore{uninitialized}"
	}
	if !st.mu.TryLock() {
		return fmt.Sprintf("FileStore{path:%q busy}", s.path)
	}
	defer st.mu.Unlock()
	return fmt.Sprintf("FileStore{path:%q locked:%t entries:%d}", s.path, st.closed || st.key == nil, len(st.entries))
}

// GoString renders the store without secrets for %#v.
func (s FileStore) GoString() string { return s.String() }
