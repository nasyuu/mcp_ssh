// Package files implements host, container and Pod file management behind a
// single filesystem interface (Q77–Q84, Q93, Q96). Every operation is bound
// to an execution identity and confined to authorised roots; symlinks are
// resolved and re-checked before access, and reads/writes are bounded.
package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/pkg/sftp"

	"mssh/internal/errcode"
)

// EntryKind is the type of a directory entry.
type EntryKind string

// Entry kinds classify filesystem entries.
const (
	KindFile    EntryKind = "file"
	KindDir     EntryKind = "dir"
	KindSymlink EntryKind = "symlink"
	KindOther   EntryKind = "other"
)

// Entry describes one file or directory (Q78).
type Entry struct {
	Name       string      `json:"name"`
	Path       string      `json:"path"`
	Kind       EntryKind   `json:"kind"`
	Size       int64       `json:"size"`
	Mode       string      `json:"mode"`
	ModeBits   fs.FileMode `json:"-"`
	ModTime    time.Time   `json:"mod_time"`
	UID        uint32      `json:"uid,omitempty"`
	GID        uint32      `json:"gid,omitempty"`
	LinkTarget string      `json:"link_target,omitempty"`
}

// WriteOptions controls a write.
type WriteOptions struct {
	Mode   fs.FileMode
	Append bool
	Sync   bool
	// Size is the number of bytes the reader announces when HasSize is set.
	// Channels such as SCP must declare the length before sending data.
	Size int64
	// HasSize reports whether Size is meaningful; a zero-size file still sets it.
	HasSize bool
}

// FS is the minimal filesystem contract shared by local, SFTP and future
// container/Pod stores (Q92). Paths are always absolute inside the store.
// Implementations enforce authorised roots and resolve symlinks.
type FS interface {
	Stat(ctx context.Context, p string, follow bool) (Entry, error)
	ReadDir(ctx context.Context, p string) ([]Entry, error)
	OpenRead(ctx context.Context, p string) (io.ReadCloser, error)
	Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (int64, error)
	Mkdir(ctx context.Context, p string, all bool, mode fs.FileMode) error
	Remove(ctx context.Context, p string, recursive bool) error
	Rename(ctx context.Context, oldPath, newPath string) error
	Symlink(ctx context.Context, target, link string) error
	Readlink(ctx context.Context, p string) (string, error)
	Chmod(ctx context.Context, p string, mode fs.FileMode) error
	Chtimes(ctx context.Context, p string, atime, mtime time.Time) error
	RealPath(ctx context.Context, p string) (string, error)
	// Free returns the free bytes available at p, or -1 when unknown.
	Free(ctx context.Context, p string) (int64, error)
	Close() error
}

// Errors returned by the file layer. They carry stable error codes through
// the app layer (see errcode).
var (
	ErrNotAuthorized = errors.New("files: path is outside the authorised roots")
	ErrNotAbsolute   = errors.New("files: path must be absolute")
	ErrNotRegular    = errors.New("files: not a regular file")
	ErrConflict      = errors.New("files: file changed concurrently")
	ErrValidation    = errors.New("files: validation failed")
	ErrLimit         = errors.New("files: limit exceeded")
	ErrUnavailable   = errors.New("files: capability unavailable")
	ErrReadOnly      = errors.New("files: path is on a read-only mount")
)

// kindOf maps a file mode to an EntryKind.
func kindOf(m fs.FileMode) EntryKind {
	switch {
	case m&fs.ModeSymlink != 0:
		return KindSymlink
	case m.IsDir():
		return KindDir
	case m.IsRegular():
		return KindFile
	default:
		return KindOther
	}
}

// normalisePath validates that p is absolute and cleans it.
func normalisePath(p string) (string, error) {
	if p == "" || !strings.HasPrefix(p, "/") {
		return "", ErrNotAbsolute
	}
	return path.Clean(p), nil
}

// CheckProbePath rejects ambiguous paths before a terminal-based read.
func CheckProbePath(p string, roots []string) error {
	clean, err := normalisePath(p)
	if err != nil || clean != p || !withinRoots(p, roots) {
		return ErrNotAuthorized
	}
	return nil
}

// withinRoots reports whether p is equal to or under one of roots in
// lexical form (roots are cleaned absolute paths).
func withinRoots(p string, roots []string) bool {
	for _, r := range roots {
		if pathHasRoot(p, path.Clean(r)) {
			return true
		}
	}
	return false
}

// pathHasRoot reports whether the absolute path p lies at or below root r.
// The filesystem root "/" is special: its prefix is "/" rather than "//".
func pathHasRoot(p, r string) bool {
	if p == r {
		return true
	}
	if r == "/" {
		return strings.HasPrefix(p, "/")
	}
	return strings.HasPrefix(p, r+"/")
}

// ---- LocalFS ---------------------------------------------------------------

// LocalFS is the daemon's local filesystem confined to authorised roots.
type LocalFS struct {
	roots []string
	home  string
}

// NewLocal opens a local filesystem confined to roots. Roots must be
// absolute directories; relative roots are resolved against home.
func NewLocal(roots []string, home string) (*LocalFS, error) {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	clean := make([]string, 0, len(roots))
	for _, r := range roots {
		if r == "" {
			continue
		}
		if !strings.HasPrefix(r, "/") {
			r = path.Join(home, r)
		}
		r = path.Clean(r)
		if resolved, err := filepath.EvalSymlinks(r); err == nil {
			r = filepath.Clean(resolved)
		}
		clean = append(clean, r)
	}
	if len(clean) == 0 {
		clean = []string{"/"}
	}
	return &LocalFS{roots: clean, home: home}, nil
}

// Roots returns a copy of the authorised roots.
func (l *LocalFS) Roots() []string { return append([]string(nil), l.roots...) }

// resolve follows symlinks for existing paths and checks containment.
func (l *LocalFS) resolve(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	clean, err := normalisePath(p)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", mapOSError(err)
	}
	real = filepath.Clean(real)
	if !withinRoots(real, l.roots) {
		return "", ErrNotAuthorized
	}
	return real, nil
}

// resolveParent resolves the parent of a non-existing (or new) path and
// checks that the resulting path stays inside the roots.
func (l *LocalFS) resolveParent(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	clean, err := normalisePath(p)
	if err != nil {
		return "", err
	}
	// Walk up to the nearest existing ancestor and resolve it.
	dir := path.Dir(clean)
	base := path.Base(clean)
	suffix := []string{base}
	cur := dir
	for cur != "/" && cur != "." {
		if _, err := os.Lstat(cur); err == nil {
			break
		}
		suffix = append([]string{path.Base(cur)}, suffix...)
		cur = path.Dir(cur)
	}
	real, err := filepath.EvalSymlinks(cur)
	if err != nil {
		return "", mapOSError(err)
	}
	real = filepath.Clean(real)
	full := filepath.Join(append([]string{real}, suffix...)...)
	if !withinRoots(full, l.roots) {
		return "", ErrNotAuthorized
	}
	return full, nil
}

func mapOSError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return errcode.Wrap(errcode.CodeNotFound, "file not found", err)
	}
	if errors.Is(err, os.ErrPermission) {
		return errcode.Wrap(errcode.CodePermissionDenied, "permission denied", err)
	}
	return err
}

func entryFromFileInfo(name, p string, info fs.FileInfo) Entry {
	e := Entry{
		Name:     name,
		Path:     p,
		Kind:     kindOf(info.Mode()),
		Size:     info.Size(),
		Mode:     fmt.Sprintf("%04o", info.Mode().Perm()),
		ModeBits: info.Mode().Perm(),
		ModTime:  info.ModTime(),
	}
	if st, ok := info.Sys().(interface {
		Uid() uint32
	}); ok {
		_ = st
	}
	return e
}

// Stat returns attributes of p. follow=false never follows the final link.
func (l *LocalFS) Stat(ctx context.Context, p string, follow bool) (Entry, error) {
	if err := ctx.Err(); err != nil {
		return Entry{}, err
	}
	var target string
	var err error
	if follow {
		target, err = l.resolve(ctx, p)
	} else {
		target, err = l.resolveParent(ctx, p)
	}
	if err != nil {
		return Entry{}, err
	}
	var info fs.FileInfo
	if follow {
		info, err = os.Stat(target)
	} else {
		info, err = os.Lstat(target)
	}
	if err != nil {
		return Entry{}, mapOSError(err)
	}
	e := entryFromFileInfo(path.Base(target), target, info)
	if !follow && e.Kind == KindSymlink {
		if t, err := os.Readlink(target); err == nil {
			e.LinkTarget = t
		}
		e.Size = 0
	}
	return e, nil
}

// ReadDir lists a directory inside the roots.
func (l *LocalFS) ReadDir(ctx context.Context, p string) ([]Entry, error) {
	target, err := l.resolve(ctx, p)
	if err != nil {
		return nil, err
	}
	des, err := os.ReadDir(target)
	if err != nil {
		return nil, mapOSError(err)
	}
	out := make([]Entry, 0, len(des))
	for _, d := range des {
		info, err := d.Info()
		if err != nil {
			continue
		}
		full := path.Join(target, d.Name())
		e := entryFromFileInfo(d.Name(), full, info)
		if e.Kind == KindSymlink {
			e.Size = 0
			if t, err := os.Readlink(full); err == nil {
				e.LinkTarget = t
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// OpenRead opens a regular file for reading.
func (l *LocalFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	target, err := l.resolve(ctx, p)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, mapOSError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, mapOSError(err)
	}
	return f, nil
}

// Write creates or truncates p, writing r. Parent directories must exist.
func (l *LocalFS) Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	target, err := l.resolveParent(ctx, p)
	if err != nil {
		return 0, err
	}
	if info, lerr := os.Lstat(target); lerr == nil && info.Mode()&os.ModeSymlink != 0 {
		return 0, ErrNotAuthorized
	}
	flags := os.O_CREATE | os.O_WRONLY
	if opt.Append {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	mode := opt.Mode
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(target, flags, mode)
	if err != nil {
		return 0, mapOSError(err)
	}
	n, err := io.Copy(f, r)
	if err == nil && opt.Sync {
		err = f.Sync()
	}
	cerr := f.Close()
	if err != nil {
		return n, err
	}
	if cerr != nil {
		return n, mapOSError(cerr)
	}
	return n, nil
}

// Mkdir creates a directory.
func (l *LocalFS) Mkdir(ctx context.Context, p string, all bool, mode fs.FileMode) error {
	target, err := l.resolveParent(ctx, p)
	if err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o755
	}
	if all {
		return mapOSError(os.MkdirAll(target, mode))
	}
	return mapOSError(os.Mkdir(target, mode))
}

// Remove deletes a file or, recursively, a directory.
func (l *LocalFS) Remove(ctx context.Context, p string, recursive bool) error {
	target, err := l.resolveParent(ctx, p)
	if err != nil {
		return err
	}
	if target == "/" {
		return ErrNotAuthorized
	}
	if recursive {
		// Never remove through a symlinked directory: RemoveAll follows the
		// final component only after Lstat, so check it first.
		info, err := os.Lstat(target)
		if err == nil && info.Mode()&os.ModeSymlink != 0 {
			return mapOSError(os.Remove(target))
		}
		return mapOSError(os.RemoveAll(target))
	}
	return mapOSError(os.Remove(target))
}

// Rename moves oldPath to newPath.
func (l *LocalFS) Rename(ctx context.Context, oldPath, newPath string) error {
	src, err := l.resolveParent(ctx, oldPath)
	if err != nil {
		return err
	}
	dst, err := l.resolveParent(ctx, newPath)
	if err != nil {
		return err
	}
	return mapOSError(os.Rename(src, dst))
}

// Symlink creates a symbolic link at link pointing to target.
func (l *LocalFS) Symlink(ctx context.Context, target, link string) error {
	dst, err := l.resolveParent(ctx, link)
	if err != nil {
		return err
	}
	return mapOSError(os.Symlink(target, dst))
}

// Readlink returns the target of a symbolic link.
func (l *LocalFS) Readlink(ctx context.Context, p string) (string, error) {
	target, err := l.resolveParent(ctx, p)
	if err != nil {
		return "", err
	}
	return mapOSError2(os.Readlink(target))
}

func mapOSError2(t string, err error) (string, error) {
	if err != nil {
		return "", mapOSError(err)
	}
	return t, nil
}

// Chmod changes permissions.
func (l *LocalFS) Chmod(ctx context.Context, p string, mode fs.FileMode) error {
	target, err := l.resolve(ctx, p)
	if err != nil {
		return err
	}
	return mapOSError(os.Chmod(target, mode))
}

// Chtimes changes access and modification times.
func (l *LocalFS) Chtimes(ctx context.Context, p string, atime, mtime time.Time) error {
	target, err := l.resolve(ctx, p)
	if err != nil {
		return err
	}
	return mapOSError(os.Chtimes(target, atime, mtime))
}

// RealPath resolves symlinks inside the roots.
func (l *LocalFS) RealPath(ctx context.Context, p string) (string, error) {
	return l.resolve(ctx, p)
}

// Free reports free bytes on the filesystem holding p, or -1 if unknown.
func (l *LocalFS) Free(_ context.Context, p string) (int64, error) {
	target := path.Clean(p)
	if _, err := os.Stat(target); err != nil {
		target = path.Dir(target)
	}
	free, ok := freeBytes(target)
	if !ok {
		return -1, nil
	}
	return free, nil
}

// Close implements FS.
func (l *LocalFS) Close() error { return nil }

// ---- SFTPFS ----------------------------------------------------------------

// SFTPFS exposes a remote SFTP channel confined to authorised roots and an
// execution identity. UID is the remote user's uid; when non-zero writes
// verify that the parent directory is owned by it.
type SFTPFS struct {
	resumeOffset int64
	staged       string
	guard        func() error
	client       *sftp.Client
	roots        []string
	UID          uint32
	User         string
	Host         string
}

// NewSFTP opens a remote filesystem over an existing SFTP client. Roots
// must be absolute remote paths; an empty list means the remote home only.
func NewSFTP(client *sftp.Client, host, user string, roots []string, uid uint32) (*SFTPFS, error) {
	if client == nil {
		return nil, ErrUnavailable
	}
	clean := make([]string, 0, len(roots))
	for _, r := range roots {
		r = path.Clean(r)
		if r == "." || r == "" {
			continue
		}
		if !strings.HasPrefix(r, "/") {
			home, err := client.RealPath(".")
			if err != nil {
				return nil, fmt.Errorf("%w: resolve remote home: %v", ErrUnavailable, err)
			}
			r = path.Join(home, r)
		}
		clean = append(clean, r)
	}
	if len(clean) == 0 {
		home, err := client.RealPath(".")
		if err != nil {
			return nil, fmt.Errorf("%w: resolve remote home: %v", ErrUnavailable, err)
		}
		clean = []string{home}
	}
	return &SFTPFS{client: client, roots: clean, UID: uid, User: user, Host: host}, nil
}

// GuardStagedWrites requires a verified parent and a live session for
// temporary writes and publication. Configure before sharing the channel.
func (s *SFTPFS) GuardStagedWrites(guard func() error) { s.guard = guard }

func (s *SFTPFS) checkStage(target string) error {
	info, err := s.client.Stat(path.Dir(target))
	if err != nil {
		return mapSFTPError(err)
	}
	st, ok := info.Sys().(*sftp.FileStat)
	if !ok || st == nil || st.UID != s.UID {
		return errcode.ErrPermissionDenied
	}
	return s.guard()
}

// Roots returns the authorised remote roots.
func (s *SFTPFS) Roots() []string { return append([]string(nil), s.roots...) }

func (s *SFTPFS) resolve(ctx context.Context, p string, mustExist bool) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	clean, err := normalisePath(p)
	if err != nil {
		return "", err
	}
	if !withinRoots(clean, s.roots) {
		return "", ErrNotAuthorized
	}
	// Resolve the deepest existing ancestor so a symlinked directory cannot
	// escape the authorised roots.
	cur := clean
	var suffix []string
	for {
		real, err := s.client.RealPath(cur)
		if err == nil {
			real = path.Clean(real)
			full := real
			for i := len(suffix) - 1; i >= 0; i-- {
				full = path.Join(full, suffix[i])
			}
			if !withinRoots(full, s.roots) {
				return "", ErrNotAuthorized
			}
			if mustExist && len(suffix) > 0 {
				return "", errcode.New(errcode.CodeNotFound, clean)
			}
			return full, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", mapSFTPError(err)
		}
		parent := path.Dir(cur)
		if parent == cur {
			return "", mapSFTPError(err)
		}
		suffix = append(suffix, path.Base(cur))
		cur = parent
	}
}

func mapSFTPError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return errcode.Wrap(errcode.CodeNotFound, "file not found", err)
	}
	if errors.Is(err, os.ErrPermission) {
		return errcode.Wrap(errcode.CodePermissionDenied, "permission denied", err)
	}
	return err
}

// Stat returns attributes of p.
func (s *SFTPFS) Stat(ctx context.Context, p string, follow bool) (Entry, error) {
	target, err := s.resolve(ctx, p, follow)
	if err != nil {
		return Entry{}, err
	}
	// Lstat does not follow the final symlink.
	if !follow {
		clean, _ := normalisePath(p)
		if !withinRoots(clean, s.roots) {
			return Entry{}, ErrNotAuthorized
		}
		// Resolve the parent only.
		parent, err := s.resolve(ctx, path.Dir(clean), true)
		if err != nil {
			return Entry{}, err
		}
		target = path.Join(parent, path.Base(clean))
	}
	var info os.FileInfo
	if follow {
		info, err = s.client.Stat(target)
	} else {
		info, err = s.client.Lstat(target)
	}
	if err != nil {
		return Entry{}, mapSFTPError(err)
	}
	e := Entry{
		Name:     path.Base(target),
		Path:     target,
		Kind:     kindOf(info.Mode()),
		Size:     info.Size(),
		Mode:     fmt.Sprintf("%04o", info.Mode().Perm()),
		ModeBits: info.Mode().Perm(),
		ModTime:  info.ModTime(),
	}
	if st, ok := info.Sys().(*sftp.FileStat); ok && st != nil {
		e.UID = st.UID
		e.GID = st.GID
	}
	if e.Kind == KindSymlink {
		if t, err := s.client.ReadLink(target); err == nil {
			e.LinkTarget = t
		}
		e.Size = 0
	}
	return e, nil
}

// ReadDir lists a remote directory.
func (s *SFTPFS) ReadDir(ctx context.Context, p string) ([]Entry, error) {
	target, err := s.resolve(ctx, p, true)
	if err != nil {
		return nil, err
	}
	des, err := s.client.ReadDir(target)
	if err != nil {
		return nil, mapSFTPError(err)
	}
	out := make([]Entry, 0, len(des))
	for _, d := range des {
		full := path.Join(target, d.Name())
		e := Entry{Name: d.Name(), Path: full, Kind: kindOf(d.Mode()), Size: d.Size(), Mode: fmt.Sprintf("%04o", d.Mode().Perm()), ModeBits: d.Mode().Perm(), ModTime: d.ModTime()}
		if st, ok := d.Sys().(*sftp.FileStat); ok && st != nil {
			e.UID = st.UID
			e.GID = st.GID
		}
		if e.Kind == KindSymlink {
			e.Size = 0
			if t, err := s.client.ReadLink(full); err == nil {
				e.LinkTarget = t
			}
		}
		out = append(out, e)
	}
	return out, nil
}

// OpenRead opens a remote regular file.
func (s *SFTPFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	target, err := s.resolve(ctx, p, true)
	if err != nil {
		return nil, err
	}
	info, err := s.client.Stat(target)
	if err != nil {
		return nil, mapSFTPError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, ErrNotRegular
	}
	f, err := s.client.Open(target)
	if err != nil {
		return nil, mapSFTPError(err)
	}
	return f, nil
}

// PrepareResume binds a previously verified job-specific partial file.
// An invalid prefix is replaced with a freshly created exclusive file.
func (s *SFTPFS) PrepareResume(ctx context.Context, p string, offset int64) error {
	if s.guard == nil {
		return ErrNotAuthorized
	}
	s.staged = ""
	s.resumeOffset = 0
	target, err := s.resolve(ctx, p, false)
	if err != nil {
		return err
	}
	if target != path.Clean(p) {
		return ErrNotAuthorized
	}
	info, err := s.client.Lstat(target)
	if errors.Is(err, os.ErrNotExist) && offset == 0 {
		return nil
	}
	if err != nil {
		return mapSFTPError(err)
	}
	st, ok := info.Sys().(*sftp.FileStat)
	if !ok || st == nil || st.UID != s.UID || !info.Mode().IsRegular() {
		return ErrNotAuthorized
	}
	if err := s.checkStage(target); err != nil {
		return err
	}
	if offset == 0 {
		return mapSFTPError(s.client.Remove(target))
	}
	if info.Size() != offset {
		return ErrConflict
	}
	s.staged = target
	s.resumeOffset = offset
	return nil
}

// Write streams r into a remote file.
func (s *SFTPFS) Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	target, err := s.resolve(ctx, p, false)
	if err != nil {
		return 0, err
	}
	if s.guard != nil {
		if err := s.checkStage(target); err != nil {
			return 0, err
		}
	} else {
		if linfo, lerr := s.client.Lstat(target); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
			return 0, ErrNotAuthorized
		}
		if s.UID != 0 {
			parent := path.Dir(target)
			info, err := s.client.Stat(parent)
			if err != nil {
				return 0, mapSFTPError(err)
			}
			if st, ok := info.Sys().(*sftp.FileStat); ok && st != nil && st.UID != s.UID {
				return 0, errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("file: directory %s is owned by uid %d, not %d", parent, st.UID, s.UID))
			}
		}
	}
	mode := opt.Mode
	if mode == 0 {
		mode = 0o644
	}
	flags := os.O_CREATE | os.O_WRONLY
	if opt.Append {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	if s.guard != nil && opt.Append {
		if target != s.staged || s.resumeOffset <= 0 {
			return 0, ErrConflict
		}
		flags = os.O_WRONLY
	} else if s.guard != nil {
		flags |= os.O_EXCL
	}
	f, err := s.client.OpenFile(target, flags)
	if err != nil {
		return 0, mapSFTPError(err)
	}
	digest := sha256.New()
	teed := false
	if s.guard != nil {
		s.staged = target
		if opt.Append {
			if _, err := f.Seek(s.resumeOffset, io.SeekStart); err != nil {
				_ = f.Close()
				return 0, err
			}
		}
		if err := s.client.Chmod(target, 0600); err != nil {
			_ = f.Close()
			return 0, mapSFTPError(err)
		}
		r = io.TeeReader(r, digest)
		teed = true
	}
	if opt.Sync && !teed {
		// Keep the digest of the staged bytes for the read-back check used
		// when the server does not implement fsync (Q87).
		r = io.TeeReader(r, digest)
	}
	n, err := io.Copy(f, r)
	verify := false
	if err == nil && opt.Sync {
		err = f.Sync()
		var status *sftp.StatusError
		if errors.As(err, &status) && status.FxCode() == sftp.ErrSSHFxOpUnsupported {
			// Servers without the fsync extension still get read-back
			// verification of the whole stage before publication (Q87).
			verify = !opt.Append
			err = nil
		}
	}
	cerr := f.Close()
	if err != nil {
		return n, err
	}
	if cerr != nil {
		return n, mapSFTPError(cerr)
	}
	if verify {
		if err := s.verifyStage(target, n, digest.Sum(nil)); err != nil {
			return n, err
		}
	}
	if !opt.Append || s.guard != nil {
		if err := s.client.Chmod(target, mode); err != nil && s.guard != nil {
			return n, mapSFTPError(err)
		}
	}
	return n, nil
}

// Read-back detects partial writes on servers without fsync. It cannot
// guarantee persistence after a remote power failure.
func (s *SFTPFS) verifyStage(target string, n int64, want []byte) error {
	f, err := s.client.Open(target)
	if err != nil {
		return mapSFTPError(err)
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	got, err := io.Copy(h, io.LimitReader(f, n+1))
	if err != nil {
		return err
	}
	if got != n || !bytes.Equal(h.Sum(nil), want) {
		return ErrConflict
	}
	return nil
}

// Mkdir creates a remote directory.
func (s *SFTPFS) Mkdir(ctx context.Context, p string, all bool, mode fs.FileMode) error {
	if s.guard != nil {
		return errcode.New(errcode.CodePermissionDenied, "session copy requires an existing destination directory")
	}
	target, err := s.resolve(ctx, p, false)
	if err != nil {
		return err
	}
	_ = mode
	if all {
		return mapSFTPError(s.client.MkdirAll(target))
	}
	return mapSFTPError(s.client.Mkdir(target))
}

// Remove deletes a remote file or directory.
func (s *SFTPFS) Remove(ctx context.Context, p string, recursive bool) error {
	target, err := s.resolve(ctx, p, false)
	if err != nil {
		return err
	}
	if s.guard != nil && (target != s.staged || recursive) {
		return errcode.ErrPermissionDenied
	}
	if recursive {
		info, lerr := s.client.Lstat(target)
		if lerr == nil && info.Mode()&os.ModeSymlink != 0 {
			return mapSFTPError(s.client.Remove(target))
		}
		return mapSFTPError(s.client.RemoveAll(target))
	}
	return mapSFTPError(s.client.Remove(target))
}

// Rename moves a remote file.
func (s *SFTPFS) Rename(ctx context.Context, oldPath, newPath string) error {
	src, err := s.resolve(ctx, oldPath, true)
	if err != nil {
		return err
	}
	dst, err := s.resolve(ctx, newPath, false)
	if err != nil {
		return err
	}
	if s.guard != nil {
		if src != s.staged || path.Dir(src) != path.Dir(dst) {
			return errcode.ErrPermissionDenied
		}
		if err := s.checkStage(dst); err != nil {
			return err
		}
		if _, ok := s.client.HasExtension("posix-rename@openssh.com"); ok {
			return mapSFTPError(s.client.PosixRename(src, dst))
		}
	}
	return mapSFTPError(s.client.Rename(src, dst))
}

// Symlink creates a remote symbolic link.
func (s *SFTPFS) Symlink(ctx context.Context, target, link string) error {
	dst, err := s.resolve(ctx, link, false)
	if err != nil {
		return err
	}
	return mapSFTPError(s.client.Symlink(target, dst))
}

// Readlink returns the target of a remote symbolic link.
func (s *SFTPFS) Readlink(ctx context.Context, p string) (string, error) {
	target, err := s.resolve(ctx, p, false)
	if err != nil {
		return "", err
	}
	t, err := s.client.ReadLink(target)
	return t, mapSFTPError(err)
}

// Chmod changes remote permissions.
func (s *SFTPFS) Chmod(ctx context.Context, p string, mode fs.FileMode) error {
	target, err := s.resolve(ctx, p, true)
	if err != nil {
		return err
	}
	return mapSFTPError(s.client.Chmod(target, mode))
}

// Chtimes changes remote access and modification times.
func (s *SFTPFS) Chtimes(ctx context.Context, p string, atime, mtime time.Time) error {
	target, err := s.resolve(ctx, p, true)
	if err != nil {
		return err
	}
	return mapSFTPError(s.client.Chtimes(target, atime, mtime))
}

// RealPath resolves symlinks on the remote host.
func (s *SFTPFS) RealPath(ctx context.Context, p string) (string, error) {
	return s.resolve(ctx, p, true)
}

// Free reports remote free bytes via StatVFS, or -1 when unavailable.
func (s *SFTPFS) Free(ctx context.Context, p string) (int64, error) {
	clean, err := normalisePath(p)
	if err != nil {
		return -1, nil
	}
	if !withinRoots(clean, s.roots) {
		return -1, ErrNotAuthorized
	}
	vfs, err := s.client.StatVFS(clean)
	if err != nil {
		if _, serr := s.Stat(ctx, clean, false); serr != nil {
			clean = path.Dir(clean)
		}
		vfs, err = s.client.StatVFS(clean)
		if err != nil {
			return -1, nil
		}
	}
	if vfs == nil {
		return -1, nil
	}
	return int64(vfs.Bavail) * int64(vfs.Frsize), nil
}

// Close closes the underlying SFTP client.
func (s *SFTPFS) Close() error {
	if s.client == nil {
		return nil
	}
	return s.client.Close()
}
