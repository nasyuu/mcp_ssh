package session

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"mssh/internal/files"
	"mssh/internal/host"
)

// The switched-layer filesystem streams binary content through bounded
// foreground shell probes as the verified su/sudo user. No operation ever
// opens an SFTP channel or a new SSH connection with the login identity.
const (
	layerFSReadChunk  = 16 << 10
	layerFSWriteChunk = 16 << 10
)

const layerFSHeader = `uid=$(id -u) || exit 40
[ "$(whoami)" = "$1" ] && [ "$(hostname)" = "$2" ] || exit 41
owner() { stat -c %u "$1" 2>/dev/null || stat -f %u "$1"; }
bytes() { wc -c < "$1" | tr -d ' '; }
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'; else shasum -a 256 "$1" | awk '{print $1}'; fi; }
`

const layerFSStatScript = layerFSHeader + `p=$3
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
if [ ! -e "$p" ] && [ ! -L "$p" ]; then exit 47; fi
[ -L "$p" ] && exit 42
if [ -f "$p" ]; then kind=file; elif [ -d "$p" ]; then kind=dir; else kind=other; fi
[ "$(owner "$p")" = "$uid" ] || exit 40
mode=$(stat -c %a "$p" 2>/dev/null || stat -f %Lp "$p") || exit 43
if [ "$kind" = file ]; then size=$(bytes "$p") || exit 43; else size=0; fi
mtime=$(stat -c %Y "$p" 2>/dev/null || stat -f %m "$p" 2>/dev/null || echo 0)
printf '%s %s %s %s\n' "$kind" "$mode" "$size" "$mtime"
`

const layerFSReadScript = layerFSHeader + `p=$3; off=$4; n=$5
case "$p" in /*) ;; *) exit 42;; esac
[ -f "$p" ] && [ ! -L "$p" ] || exit 43
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
[ "$(owner "$p")" = "$uid" ] || exit 40
[ "$(readlink -f -- "$p")" = "$p" ] || exit 42
size=$(bytes "$p") || exit 43
printf '%s\n' "$size"
tail -c +$((off + 1)) < "$p" | head -c "$n" | base64
`

const layerFSWriteScript = layerFSHeader + `p=$3; mode=$4; before=$5; after=$6; payload=$7; first=$8
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
if [ "$first" = 1 ]; then
  if [ -e "$p" ] || [ -L "$p" ]; then exit 45; fi
  ( umask 077; : > "$p" ) || exit 43
  chmod "$mode" "$p" || exit 43
else
  [ -f "$p" ] && [ ! -L "$p" ] || exit 42
  [ "$(owner "$p")" = "$uid" ] || exit 40
  [ "$(readlink -f -- "$p")" = "$p" ] || exit 42
  [ "$(bytes "$p")" = "$before" ] || exit 45
fi
if [ "$payload" != "-" ]; then
  if base64 -d < /dev/null > /dev/null 2>&1; then dec="base64 -d"; else dec="base64 -D"; fi
  printf '%s' "$payload" | $dec >> "$p" || exit 46
fi
[ "$(bytes "$p")" = "$after" ] || exit 48
printf 'ok\n'
`

const layerFSMkdirScript = layerFSHeader + `p=$3; mode=$4
case "$p" in /*) ;; *) exit 42;; esac
a=$p
while [ ! -d "$a" ] && [ "$a" != "/" ]; do a=$(dirname -- "$a") || exit 42; done
[ -d "$a" ] || exit 47
[ "$(cd "$a" && pwd -P)" = "$a" ] || exit 42
[ "$(owner "$a")" = "$uid" ] || exit 40
mkdir -p -m "$mode" -- "$p" 2>/dev/null || mkdir -p -- "$p" || exit 43
[ -d "$p" ] && [ ! -L "$p" ] || exit 42
[ "$(cd "$p" && pwd -P)" = "$p" ] || exit 42
[ "$(owner "$p")" = "$uid" ] || exit 40
printf 'ok\n'
`

const layerFSRemoveScript = layerFSHeader + `p=$3; rec=$4
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
if [ ! -e "$p" ] && [ ! -L "$p" ]; then exit 47; fi
if [ -L "$p" ]; then rm -f -- "$p" || exit 43; printf 'ok\n'; exit 0; fi
[ "$(owner "$p")" = "$uid" ] || exit 40
if [ -d "$p" ]; then
  [ "$rec" = 1 ] || exit 43
  [ "$(cd "$p" && pwd -P)" = "$p" ] || exit 42
  rm -rf -- "$p" || exit 43
else
  rm -f -- "$p" || exit 43
fi
printf 'ok\n'
`

const layerFSRenameScript = layerFSHeader + `p=$3; q=$4; want=$5; size=$6
case "$p" in /*) ;; *) exit 42;; esac
case "$q" in /*) ;; *) exit 42;; esac
dp=$(dirname -- "$p") || exit 42
dq=$(dirname -- "$q") || exit 42
[ -d "$dp" ] && [ -d "$dq" ] || exit 47
[ "$(cd "$dp" && pwd -P)" = "$dp" ] || exit 42
[ "$(cd "$dq" && pwd -P)" = "$dq" ] || exit 42
[ "$(owner "$dp")" = "$uid" ] || exit 40
[ "$(owner "$dq")" = "$uid" ] || exit 40
[ -f "$p" ] && [ ! -L "$p" ] || exit 42
[ "$(owner "$p")" = "$uid" ] || exit 40
[ "$(readlink -f -- "$p")" = "$p" ] || exit 42
[ "$(bytes "$p")" = "$size" ] || exit 45
if [ "$want" != "-" ]; then
  [ "$(sha "$p")" = "$want" ] || exit 46
fi
if [ -e "$q" ] || [ -L "$q" ]; then
  [ -f "$q" ] && [ ! -L "$q" ] || exit 42
  [ "$(owner "$q")" = "$uid" ] || exit 40
fi
mv -f -- "$p" "$q" || exit 47
[ -f "$q" ] && [ ! -L "$q" ] || exit 42
[ "$(owner "$q")" = "$uid" ] || exit 40
[ "$(bytes "$q")" = "$size" ] || exit 48
if [ "$want" != "-" ]; then
  [ "$(sha "$q")" = "$want" ] || exit 48
fi
printf 'ok\n'
`

const layerFSPrepareScript = layerFSHeader + `p=$3; want=$4
case "$p" in /*) ;; *) exit 42;; esac
if [ ! -e "$p" ] && [ ! -L "$p" ]; then
  [ "$want" = 0 ] || exit 47
  printf 'ok\n'; exit 0
fi
[ -f "$p" ] && [ ! -L "$p" ] || exit 43
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
[ "$(owner "$p")" = "$uid" ] || exit 40
[ "$(readlink -f -- "$p")" = "$p" ] || exit 42
if [ "$want" = 0 ]; then
  rm -f -- "$p" || exit 43
  printf 'ok\n'; exit 0
fi
[ "$(bytes "$p")" = "$want" ] || exit 45
printf 'ok\n'
`

const layerFSChmodScript = layerFSHeader + `p=$3; mode=$4
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 47
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
[ "$(owner "$d")" = "$uid" ] || exit 40
[ -e "$p" ] && [ ! -L "$p" ] || exit 42
[ "$(owner "$p")" = "$uid" ] || exit 40
[ "$(readlink -f -- "$p")" = "$p" ] || exit 42
chmod "$mode" "$p" || exit 43
printf 'ok\n'
`

// layerFSExit maps a probe exit code to the shared files error vocabulary.
func layerFSExit(code int) error {
	switch code {
	case 40, 41, 42:
		return fmt.Errorf("%w: switched layer refused the path", files.ErrNotAuthorized)
	case 43:
		return fmt.Errorf("%w: switched layer operation failed", files.ErrValidation)
	case 44:
		return fmt.Errorf("%w: switched layer limit exceeded", files.ErrLimit)
	case 45, 46, 48:
		return fmt.Errorf("%w: switched layer content changed", files.ErrConflict)
	case 47:
		return fmt.Errorf("%w: switched layer path missing", fs.ErrNotExist)
	default:
		return fmt.Errorf("%w: switched layer probe failed", files.ErrUnavailable)
	}
}

// layerFSArgs quotes positional probe arguments. Unlike layerArgs it allows
// the base64 payload of one bounded write chunk, which may exceed the small
// literal limit used by single-shot layer edits.
func layerFSArgs(vals ...string) (string, error) {
	command := ""
	for _, v := range vals {
		if v == "" || len(v) > 256<<10 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return "", fmt.Errorf("%w: invalid switched layer probe argument", files.ErrValidation)
		}
		command += " " + shellQuote(v)
	}
	return command, nil
}

// LayerFS exposes the active su/sudo layer as a bounded files.FS. Every
// probe re-checks the pinned lease and the active layer identity; nothing
// here ever borrows the original SSH login channel or user.
type LayerFS struct {
	session *Session
	target  *host.Target
	top     Layer
	pin     func() error

	mu     sync.Mutex
	resume map[string]int64
	writes map[string]*layerFSWrite
	closed bool
}

type layerFSWrite struct {
	size   int64
	hasher hash.Hash
	known  bool
}

// LayerFS returns a filesystem view of the verified top su/sudo layer. The
// caller supplies the lease pin captured before authorisation.
func (s *Session) LayerFS(target *host.Target, top Layer, pin func() error) *LayerFS {
	return &LayerFS{
		session: s, target: target, top: top, pin: pin,
		resume: map[string]int64{}, writes: map[string]*layerFSWrite{},
	}
}

func (l *LayerFS) probe(ctx context.Context, script string, extra int, args ...string) (string, error) {
	if l.closed {
		return "", fmt.Errorf("%w: switched layer filesystem is closed", files.ErrUnavailable)
	}
	if l.pin == nil {
		return "", fmt.Errorf("%w: switched layer lease check missing", files.ErrUnavailable)
	}
	if err := l.pin(); err != nil {
		return "", err
	}
	if err := l.session.layerProbeReady(l.target, l.top); err != nil {
		return "", err
	}
	l.session.mu.Lock()
	h := l.session.holder
	l.session.mu.Unlock()
	if h == nil {
		return "", fmt.Errorf("%w: switched layer shell unavailable", files.ErrUnavailable)
	}
	quoted, err := layerFSArgs(args...)
	if err != nil {
		return "", err
	}
	command := "sh -c " + shellQuote(script) + " mssh" + quoted
	limit := len(command) + extra + 4096
	if limit < 512<<10 {
		limit = 512 << 10
	}
	if limit > 8<<20 {
		return "", fmt.Errorf("%w: switched layer probe exceeds the foreground shell limit", files.ErrLimit)
	}
	res, err := h.Shell().RunFileProbe(ctx, command, limit)
	if perr := l.pin(); perr != nil {
		return "", perr
	}
	if err != nil || res.Unknown || res.Truncated || res.TimedOut || res.Cancelled || res.Recovered || res.ExitCode == nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", fmt.Errorf("%w: incomplete switched layer response", files.ErrUnavailable)
	}
	if *res.ExitCode != 0 {
		return "", layerFSExit(*res.ExitCode)
	}
	return res.Output, nil
}

// Stat reports a file as the active layer user; symlinks and files owned by
// another account are refused.
func (l *LayerFS) Stat(ctx context.Context, p string, _ bool) (files.Entry, error) {
	out, err := l.probe(ctx, layerFSStatScript, 1024, l.top.User, l.top.Host, p)
	if err != nil {
		return files.Entry{}, err
	}
	fields := strings.Fields(out)
	if len(fields) != 4 {
		return files.Entry{}, fmt.Errorf("%w: unexpected switched layer stat response", files.ErrUnavailable)
	}
	mode, merr := strconv.ParseUint(fields[1], 8, 32)
	size, serr := strconv.ParseInt(fields[2], 10, 64)
	mtime, terr := strconv.ParseInt(fields[3], 10, 64)
	if merr != nil || serr != nil || terr != nil || size < 0 {
		return files.Entry{}, fmt.Errorf("%w: unexpected switched layer stat response", files.ErrUnavailable)
	}
	kind := files.KindOther
	switch fields[0] {
	case "file":
		kind = files.KindFile
	case "dir":
		kind = files.KindDir
	}
	return files.Entry{
		Name: path.Base(p), Path: p, Kind: kind, Size: size,
		Mode: fmt.Sprintf("%04o", mode&0o777), ModeBits: fs.FileMode(mode & 0o777),
		ModTime: time.Unix(mtime, 0),
	}, nil
}

// ReadDir is not offered through the switched layer.
func (l *LayerFS) ReadDir(context.Context, string) ([]files.Entry, error) {
	return nil, fmt.Errorf("%w: directory listing is not available through the switched layer", files.ErrUnavailable)
}

// OpenRead streams a regular file in bounded base64 chunks. The returned
// reader keeps the context it was opened with so cancellation interrupts a
// probe in flight.
func (l *LayerFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	meta, err := l.Stat(ctx, p, true)
	if err != nil {
		return nil, err
	}
	if meta.Kind != files.KindFile {
		return nil, fmt.Errorf("%w: switched layer path is not a regular file", files.ErrNotRegular)
	}
	return &layerFileReader{fsys: l, ctx: ctx, p: p, size: meta.Size}, nil
}

type layerFileReader struct {
	fsys   *LayerFS
	ctx    context.Context
	p      string
	size   int64
	off    int64
	buf    []byte
	closed bool
}

func (r *layerFileReader) Read(b []byte) (int, error) {
	if r.closed {
		return 0, fs.ErrClosed
	}
	if len(b) == 0 {
		return 0, nil
	}
	for len(r.buf) == 0 {
		if r.off >= r.size {
			return 0, io.EOF
		}
		n := int64(layerFSReadChunk)
		if rem := r.size - r.off; n > rem {
			n = rem
		}
		extra := int(n)*4/3 + int(n)/50 + 2048
		out, err := r.fsys.probe(r.ctx, layerFSReadScript, extra, r.fsys.top.User, r.fsys.top.Host, r.p, strconv.FormatInt(r.off, 10), strconv.FormatInt(n, 10))
		if err != nil {
			return 0, err
		}
		count, encoded, ok := strings.Cut(out, "\n")
		if !ok {
			return 0, fmt.Errorf("%w: unexpected switched layer read response", files.ErrUnavailable)
		}
		size, serr := strconv.ParseInt(strings.TrimSpace(count), 10, 64)
		if serr != nil {
			return 0, fmt.Errorf("%w: unexpected switched layer read response", files.ErrUnavailable)
		}
		if size != r.size {
			return 0, fmt.Errorf("%w: switched layer file changed while reading", files.ErrConflict)
		}
		chunk, derr := base64.StdEncoding.DecodeString(encoded)
		if derr != nil || int64(len(chunk)) != n {
			clear(chunk)
			return 0, fmt.Errorf("%w: invalid switched layer read response", files.ErrUnavailable)
		}
		r.buf = chunk
		r.off += n
	}
	n := copy(b, r.buf)
	r.buf = r.buf[n:]
	return n, nil
}

func (r *layerFileReader) Close() error {
	r.closed = true
	clear(r.buf)
	r.buf = nil
	return nil
}

// Write streams content in bounded chunks. With Append set, the resume offset
// must have been bound by PrepareResume and the partial must still have that
// size; every chunk is verified for length before the next one is sent.
func (l *LayerFS) Write(ctx context.Context, p string, r io.Reader, opt files.WriteOptions) (int64, error) {
	mode := opt.Mode.Perm()
	if opt.Mode&^fs.ModePerm != 0 || mode > 0o777 {
		return 0, fmt.Errorf("%w: invalid file mode", files.ErrValidation)
	}
	if mode == 0 {
		mode = 0o600
	}
	var size int64
	var hasher hash.Hash
	first := !opt.Append
	if first {
		hasher = sha256.New()
		l.mu.Lock()
		delete(l.resume, p)
		l.writes[p] = &layerFSWrite{size: 0, hasher: hasher, known: true}
		l.mu.Unlock()
	} else {
		l.mu.Lock()
		off, ok := l.resume[p]
		st := l.writes[p]
		l.mu.Unlock()
		if !ok {
			return 0, fmt.Errorf("%w: switched layer resume offset is not bound", files.ErrUnavailable)
		}
		size = off
		if st != nil && st.size == off && st.known {
			hasher = st.hasher
		}
		meta, err := l.Stat(ctx, p, false)
		if err != nil {
			return 0, err
		}
		if meta.Kind != files.KindFile || meta.Size != size {
			return 0, fmt.Errorf("%w: switched layer partial changed", files.ErrConflict)
		}
	}
	drop := func() {
		l.mu.Lock()
		delete(l.writes, p)
		delete(l.resume, p)
		l.mu.Unlock()
	}
	send := func(chunk []byte, isFirst bool) error {
		before := size
		after := size + int64(len(chunk))
		payload := "-"
		if len(chunk) > 0 {
			payload = base64.StdEncoding.EncodeToString(chunk)
		}
		firstArg := "0"
		if isFirst {
			firstArg = "1"
		}
		_, err := l.probe(ctx, layerFSWriteScript, 4096, l.top.User, l.top.Host, p,
			strconv.FormatUint(uint64(mode), 8), strconv.FormatInt(before, 10), strconv.FormatInt(after, 10), payload, firstArg)
		if err != nil {
			return err
		}
		if len(chunk) > 0 && hasher != nil {
			_, _ = hasher.Write(chunk)
		}
		size = after
		l.mu.Lock()
		l.writes[p] = &layerFSWrite{size: size, hasher: hasher, known: hasher != nil}
		l.mu.Unlock()
		return nil
	}
	buf := make([]byte, layerFSWriteChunk)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			drop()
			return written, err
		}
		n, rerr := r.Read(buf)
		if n > 0 || (rerr == io.EOF && first) {
			if err := send(buf[:n], first); err != nil {
				drop()
				return written, err
			}
			first = false
			written += int64(n)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return written, nil
			}
			drop()
			return written, rerr
		}
	}
}

// PrepareResume binds a partial file's size for a later append. An offset of
// zero clears any stale partial so the next Write starts fresh.
func (l *LayerFS) PrepareResume(ctx context.Context, p string, offset int64) error {
	if offset < 0 {
		return fmt.Errorf("%w: invalid resume offset", files.ErrValidation)
	}
	if _, err := l.probe(ctx, layerFSPrepareScript, 1024, l.top.User, l.top.Host, p, strconv.FormatInt(offset, 10)); err != nil {
		return err
	}
	l.mu.Lock()
	delete(l.writes, p)
	if offset == 0 {
		delete(l.resume, p)
	} else {
		l.resume[p] = offset
	}
	l.mu.Unlock()
	return nil
}

// Mkdir creates a directory (and missing parents) owned by the layer user.
func (l *LayerFS) Mkdir(ctx context.Context, p string, _ bool, mode fs.FileMode) error {
	m := mode.Perm()
	if m == 0 {
		m = 0o755
	}
	_, err := l.probe(ctx, layerFSMkdirScript, 1024, l.top.User, l.top.Host, p, strconv.FormatUint(uint64(m), 8))
	return err
}

// Remove deletes a file or, with recursive set, a directory tree of the layer user.
func (l *LayerFS) Remove(ctx context.Context, p string, recursive bool) error {
	rec := "0"
	if recursive {
		rec = "1"
	}
	_, err := l.probe(ctx, layerFSRemoveScript, 1024, l.top.User, l.top.Host, p, rec)
	if err == nil {
		l.mu.Lock()
		delete(l.writes, p)
		delete(l.resume, p)
		l.mu.Unlock()
	}
	return err
}

// Rename publishes a staged file after re-verifying the expected size and,
// when known, the full digest. If the target exists it must belong to the layer user.
func (l *LayerFS) Rename(ctx context.Context, oldPath, newPath string) error {
	l.mu.Lock()
	st := l.writes[oldPath]
	size := int64(-1)
	sum := "-"
	if st != nil {
		size = st.size
		if st.known && st.hasher != nil {
			sum = hex.EncodeToString(st.hasher.Sum(nil))
		}
	}
	l.mu.Unlock()
	if size < 0 {
		meta, err := l.Stat(ctx, oldPath, false)
		if err != nil {
			return err
		}
		if meta.Kind != files.KindFile {
			return fmt.Errorf("%w: switched layer path is not a regular file", files.ErrNotRegular)
		}
		size = meta.Size
	}
	if _, err := l.probe(ctx, layerFSRenameScript, 1024, l.top.User, l.top.Host, oldPath, newPath, sum, strconv.FormatInt(size, 10)); err != nil {
		return err
	}
	l.mu.Lock()
	delete(l.writes, oldPath)
	delete(l.resume, oldPath)
	delete(l.resume, newPath)
	l.mu.Unlock()
	return nil
}

// Symlink is not offered through the switched layer.
func (l *LayerFS) Symlink(context.Context, string, string) error {
	return fmt.Errorf("%w: symlinks are not available through the switched layer", files.ErrNotAuthorized)
}

// Readlink is not offered through the switched layer.
func (l *LayerFS) Readlink(context.Context, string) (string, error) {
	return "", fmt.Errorf("%w: symlinks are not available through the switched layer", files.ErrNotAuthorized)
}

// Chmod changes the mode of a file owned by the layer user.
func (l *LayerFS) Chmod(ctx context.Context, p string, mode fs.FileMode) error {
	_, err := l.probe(ctx, layerFSChmodScript, 1024, l.top.User, l.top.Host, p, strconv.FormatUint(uint64(mode.Perm()), 8))
	return err
}

// Chtimes is a no-op: the switched-layer shell has no portable timestamp setter.
func (l *LayerFS) Chtimes(context.Context, string, time.Time, time.Time) error {
	return nil
}

// RealPath verifies that p is owned by the layer user and returns it unchanged.
func (l *LayerFS) RealPath(ctx context.Context, p string) (string, error) {
	if p == "/" {
		return "/", nil
	}
	if _, err := l.Stat(ctx, p, true); err != nil {
		return "", err
	}
	return p, nil
}

// Free is unknown through the switched layer.
func (l *LayerFS) Free(context.Context, string) (int64, error) {
	return -1, nil
}

// Close releases the filesystem view. The session itself stays open.
func (l *LayerFS) Close() error {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	return nil
}
