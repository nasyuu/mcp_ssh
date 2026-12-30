package files

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ExecCall runs a POSIX shell script inside a container or Pod. argv receives
// the script and positional arguments only; the caller supplies the runtime
// wrapper (for example `docker exec` or `kubectl exec`). stdin may be nil.
type ExecCall func(ctx context.Context, script string, args []string, stdin []byte) (stdout, stderr []byte, exit int, err error)

// ReadOnlyCheck reports whether realPath is on a read-only mount. A non-empty
// reason is returned to the user when a write is rejected.
type ReadOnlyCheck func(ctx context.Context, realPath string) (readOnly bool, reason string, err error)

// ExecFS exposes a container or Pod filesystem through the same FS contract
// as local and SFTP stores (Q92). Unlike SFTP it requires a POSIX shell and
// core utilities inside the target; when they are missing the error is
// explicitly ErrUnavailable rather than an empty success. Read-only mounts
// are rejected through ReadOnlyCheck before any mutating command runs.
type ExecFS struct {
	exec     ExecCall
	roots    []string
	readOnly ReadOnlyCheck
}

// NewExec creates an ExecFS. roots are absolute paths inside the container or
// Pod; an empty list defaults to "/". readOnly may be nil.
func NewExec(exec ExecCall, roots []string, readOnly ReadOnlyCheck) *ExecFS {
	if exec == nil {
		return nil
	}
	clean := make([]string, 0, len(roots))
	for _, r := range roots {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if !strings.HasPrefix(r, "/") {
			r = "/" + r
		}
		r = path.Clean(r)
		if !withinRoots(r, clean) {
			clean = append(clean, r)
		}
	}
	if len(clean) == 0 {
		clean = []string{"/"}
	}
	return &ExecFS{exec: exec, roots: clean, readOnly: readOnly}
}

// execError translates the shell sentinels emitted by ExecFS scripts into
// the package's stable errors (and os errors understood by the app layer).
func execError(exit int, stderr []byte) error {
	msg := strings.TrimSpace(string(stderr))
	switch {
	case strings.Contains(msg, "MSSH_E_NOTAUTHORIZED"):
		return fmt.Errorf("%w: symlink write rejected", ErrNotAuthorized)
	case strings.Contains(msg, "MSSH_E_NOTFOUND"):
		return os.ErrNotExist
	case strings.Contains(msg, "MSSH_E_PERMISSION"):
		return os.ErrPermission
	case strings.Contains(msg, "MSSH_E_EXIST"):
		return os.ErrExist
	case strings.Contains(msg, "MSSH_E_NOTREGULAR"):
		return ErrNotRegular
	case strings.Contains(msg, "MSSH_E_TOOL"):
		return fmt.Errorf("%w: %s", ErrUnavailable, msg)
	case strings.Contains(msg, "MSSH_E_NOTDIR"):
		return fmt.Errorf("%w: not a directory", ErrValidation)
	case strings.Contains(msg, "MSSH_E_INVALID"):
		return fmt.Errorf("%w: invalid operation", ErrValidation)
	}
	if msg == "" {
		msg = fmt.Sprintf("command exited with code %d", exit)
	}
	return fmt.Errorf("%w: %s", ErrUnavailable, msg)
}

func (f *ExecFS) run(ctx context.Context, script string, args []string, stdin []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out, errOut, exit, err := f.exec(ctx, script, args, stdin)
	if err != nil {
		return nil, err
	}
	if exit != 0 {
		return nil, execError(exit, errOut)
	}
	return out, nil
}

func (f *ExecFS) checkRoots(real string) error {
	if !withinRoots(real, f.roots) {
		return ErrNotAuthorized
	}
	return nil
}

const execRealPathScript = `if [ -e "$1" ] || [ -L "$1" ]; then
  rp=$(readlink -f -- "$1" 2>/dev/null) || rp=""
  if [ -n "$rp" ]; then printf '%s' "$rp"; exit 0; fi
fi
dir=$(dirname -- "$1"); base=$(basename -- "$1")
rp=$(cd -P -- "$dir" 2>/dev/null && pwd -P) || { echo MSSH_E_NOTFOUND >&2; exit 44; }
if [ "$rp" = "/" ]; then printf '/%s' "$base"; else printf '%s/%s' "$rp" "$base"; fi`

const execRealParentScript = `dir=$(dirname -- "$1"); base=$(basename -- "$1")
rp=$(cd -P -- "$dir" 2>/dev/null && pwd -P) || { echo MSSH_E_NOTFOUND >&2; exit 44; }
if [ "$rp" = "/" ]; then printf '/%s' "$base"; else printf '%s/%s' "$rp" "$base"; fi`

// resolve validates a path against roots. follow resolves the final symlink;
// otherwise only the parent directory is resolved so the final component can
// be inspected, replaced or removed without following it.
func (f *ExecFS) resolve(ctx context.Context, p string, follow bool) (string, error) {
	p, err := normalisePath(p)
	if err != nil {
		return "", err
	}
	if !withinRoots(p, f.roots) {
		return "", ErrNotAuthorized
	}
	script := execRealParentScript
	if follow {
		script = execRealPathScript
	}
	out, err := f.run(ctx, script, []string{p}, nil)
	if err != nil {
		return "", err
	}
	real := strings.TrimSpace(string(out))
	if real == "" {
		return "", os.ErrNotExist
	}
	if err := f.checkRoots(real); err != nil {
		return "", err
	}
	return real, nil
}

func (f *ExecFS) ensureWritable(ctx context.Context, real string) error {
	if f.readOnly == nil {
		return nil
	}
	ro, reason, err := f.readOnly(ctx, real)
	if err != nil {
		return err
	}
	if ro {
		if reason == "" {
			reason = "read-only mount"
		}
		return fmt.Errorf("%w: %s", ErrReadOnly, reason)
	}
	return nil
}

const execStatScript = `p="$1"; follow="$2"
if [ ! -e "$p" ] && [ ! -L "$p" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
if ! command -v stat >/dev/null 2>&1; then echo MSSH_E_TOOL:stat >&2; exit 43; fi
if [ -L "$p" ]; then kind=symlink; elif [ -d "$p" ]; then kind=dir; elif [ -f "$p" ]; then kind=file; else kind=other; fi
sflag=""
if [ "$follow" = 1 ] && [ -L "$p" ]; then
  if [ ! -e "$p" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
  if [ -d "$p" ]; then kind=dir; elif [ -f "$p" ]; then kind=file; else kind=other; fi
  sflag="-L"
fi
meta=$(stat $sflag -c '%s|%a|%u|%g|%Y' -- "$p" 2>/dev/null) || meta=$(stat $sflag -f '%z|%Lp|%u|%g|%m' -- "$p" 2>/dev/null) || { echo MSSH_E_PERMISSION >&2; exit 45; }
size=${meta%%|*}; rest=${meta#*|}; mode=${rest%%|*}; rest=${rest#*|}
uid=${rest%%|*}; rest=${rest#*|}; gid=${rest%%|*}; mtime=${rest#*|}
link=""
if [ "$kind" = symlink ]; then link=$(readlink -- "$p" 2>/dev/null || true); fi
printf '%s\0%s\0%s\0%s\0%s\0%s\0%s\0' "$kind" "$size" "$mode" "$uid" "$gid" "$mtime" "$link"`

func parseModeText(s string) fs.FileMode {
	v, _ := strconv.ParseUint(s, 8, 32)
	return fs.FileMode(v)
}

func entryKindText(kind string) EntryKind {
	switch kind {
	case "file":
		return KindFile
	case "dir":
		return KindDir
	case "symlink":
		return KindSymlink
	default:
		return KindOther
	}
}

func parseExecEntry(fields [][]byte, name, p string) (Entry, error) {
	if len(fields) == 8 && len(fields[7]) == 0 {
		fields = fields[:7]
	}
	if len(fields) != 7 {
		return Entry{}, fmt.Errorf("%w: malformed stat output", ErrUnavailable)
	}
	size, _ := strconv.ParseInt(string(fields[1]), 10, 64)
	mode := parseModeText(string(fields[2]))
	uid, _ := strconv.ParseUint(string(fields[3]), 10, 32)
	gid, _ := strconv.ParseUint(string(fields[4]), 10, 32)
	sec, _ := strconv.ParseInt(string(fields[5]), 10, 64)
	kind := entryKindText(string(fields[0]))
	e := Entry{
		Name: name, Path: p, Kind: kind, Size: size,
		Mode: fmt.Sprintf("%04o", mode.Perm()), ModeBits: mode.Perm(),
		ModTime: time.Unix(sec, 0), UID: uint32(uid), GID: uint32(gid),
	}
	if kind == KindSymlink {
		e.Size = 0
		e.LinkTarget = string(fields[6])
	}
	return e, nil
}

// Stat returns attributes of p. follow=false never follows the final link.
func (f *ExecFS) Stat(ctx context.Context, p string, follow bool) (Entry, error) {
	real, err := f.resolve(ctx, p, follow)
	if err != nil {
		return Entry{}, err
	}
	arg := "0"
	if follow {
		arg = "1"
	}
	out, err := f.run(ctx, execStatScript, []string{real, arg}, nil)
	if err != nil {
		return Entry{}, err
	}
	fields := bytes.Split(out, []byte{0})
	return parseExecEntry(fields, path.Base(real), real)
}

const execReadDirScript = `d="$1"
if [ ! -e "$d" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
if [ ! -d "$d" ]; then echo MSSH_E_NOTDIR >&2; exit 48; fi
if ! command -v stat >/dev/null 2>&1; then echo MSSH_E_TOOL:stat >&2; exit 43; fi
emit() {
  e="$1"
  if [ -L "$e" ]; then kind=symlink; elif [ -d "$e" ]; then kind=dir; elif [ -f "$e" ]; then kind=file; else kind=other; fi
  meta=$(stat -c '%s|%a|%u|%g|%Y' -- "$e" 2>/dev/null) || meta=$(stat -f '%z|%Lp|%u|%g|%m' -- "$e" 2>/dev/null) || return 0
  sz=${meta%%|*}; rest=${meta#*|}; md=${rest%%|*}; rest=${rest#*|}
  ui=${rest%%|*}; rest=${rest#*|}; gi=${rest%%|*}; mt=${rest#*|}
  lk=""; [ "$kind" = symlink ] && lk=$(readlink -- "$e" 2>/dev/null || true)
  printf '%s\0%s\0%s\0%s\0%s\0%s\0%s\0%s\0' "${e##*/}" "$kind" "$sz" "$md" "$ui" "$gi" "$mt" "$lk"
}
for e in "$d"/* "$d"/.[!.]* "$d"/..?*; do
  if [ -e "$e" ] || [ -L "$e" ]; then emit "$e"; fi
done`

// ReadDir lists a directory inside the roots.
func (f *ExecFS) ReadDir(ctx context.Context, p string) ([]Entry, error) {
	real, err := f.resolve(ctx, p, true)
	if err != nil {
		return nil, err
	}
	out, err := f.run(ctx, execReadDirScript, []string{real}, nil)
	if err != nil {
		return nil, err
	}
	var entries []Entry
	fields := bytes.Split(out, []byte{0})
	for len(fields) >= 8 && len(fields[0]) > 0 {
		name := string(fields[0])
		e, perr := parseExecEntry(fields[1:8], name, path.Join(real, name))
		if perr != nil {
			return nil, perr
		}
		entries = append(entries, e)
		fields = fields[8:]
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	return entries, nil
}

const execReadScript = `p="$1"
if [ ! -e "$p" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
if [ -d "$p" ] || [ ! -f "$p" ]; then echo MSSH_E_NOTREGULAR >&2; exit 46; fi
cat -- "$p"`

// OpenRead opens a regular file for reading.
func (f *ExecFS) OpenRead(ctx context.Context, p string) (io.ReadCloser, error) {
	real, err := f.resolve(ctx, p, true)
	if err != nil {
		return nil, err
	}
	out, err := f.run(ctx, execReadScript, []string{real}, nil)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(bytes.NewReader(out)), nil
}

const execWriteScript = `p="$1"; mode="$2"; append="$3"
if [ -L "$p" ]; then echo MSSH_E_NOTAUTHORIZED >&2; exit 42; fi
if [ -d "$p" ]; then echo MSSH_E_NOTREGULAR >&2; exit 46; fi
existed=0; { [ -e "$p" ] || [ -L "$p" ]; } && existed=1
if [ "$append" = 1 ]; then cat >> "$p"; else cat > "$p"; fi || { echo MSSH_E_PERMISSION >&2; exit 45; }
if [ "$existed" = 0 ] && [ -n "$mode" ]; then chmod "$mode" "$p" 2>/dev/null || true; fi`

// Write creates or truncates p, writing r. Parent directories must exist.
func (f *ExecFS) Write(ctx context.Context, p string, r io.Reader, opt WriteOptions) (int64, error) {
	real, err := f.resolve(ctx, p, false)
	if err != nil {
		return 0, err
	}
	if err := f.ensureWritable(ctx, real); err != nil {
		return 0, err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	mode := ""
	if opt.Mode != 0 {
		mode = fmt.Sprintf("%o", opt.Mode.Perm())
	}
	app := "0"
	if opt.Append {
		app = "1"
	}
	if _, err := f.run(ctx, execWriteScript, []string{real, mode, app}, data); err != nil {
		return 0, err
	}
	return int64(len(data)), nil
}

const execMkdirScript = `p="$1"; all="$2"; mode="$3"
if [ -d "$p" ]; then
  if [ "$all" = 1 ]; then exit 0; fi
  echo MSSH_E_EXIST >&2; exit 47
fi
if [ "$all" = 1 ]; then mkdir -p -- "$p"; else mkdir -- "$p"; fi || { echo MSSH_E_PERMISSION >&2; exit 45; }
if [ -n "$mode" ]; then chmod "$mode" "$p" 2>/dev/null || true; fi`

// Mkdir creates a directory.
func (f *ExecFS) Mkdir(ctx context.Context, p string, all bool, mode fs.FileMode) error {
	real, err := f.resolve(ctx, p, false)
	if err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, real); err != nil {
		return err
	}
	if mode == 0 {
		mode = 0o755
	}
	a := "0"
	if all {
		a = "1"
	}
	_, err = f.run(ctx, execMkdirScript, []string{real, a, fmt.Sprintf("%o", mode.Perm())}, nil)
	return err
}

const execRemoveScript = `p="$1"; rec="$2"
if [ "$p" = "/" ]; then echo MSSH_E_PERMISSION >&2; exit 45; fi
if [ ! -e "$p" ] && [ ! -L "$p" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
if [ -d "$p" ] && [ ! -L "$p" ]; then
  if [ "$rec" = 1 ]; then rm -rf -- "$p"; else rmdir -- "$p"; fi
else
  rm -f -- "$p"
fi || { echo MSSH_E_PERMISSION >&2; exit 45; }`

// Remove deletes a file or, recursively, a directory.
func (f *ExecFS) Remove(ctx context.Context, p string, recursive bool) error {
	real, err := f.resolve(ctx, p, false)
	if err != nil {
		return err
	}
	if real == "/" {
		return ErrNotAuthorized
	}
	if err := f.ensureWritable(ctx, real); err != nil {
		return err
	}
	rec := "0"
	if recursive {
		rec = "1"
	}
	_, err = f.run(ctx, execRemoveScript, []string{real, rec}, nil)
	return err
}

const execRenameScript = `mv -f -- "$1" "$2" || { echo MSSH_E_PERMISSION >&2; exit 45; }`

// Rename moves oldPath to newPath.
func (f *ExecFS) Rename(ctx context.Context, oldPath, newPath string) error {
	src, err := f.resolve(ctx, oldPath, false)
	if err != nil {
		return err
	}
	dst, err := f.resolve(ctx, newPath, false)
	if err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, src); err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, dst); err != nil {
		return err
	}
	_, err = f.run(ctx, execRenameScript, []string{src, dst}, nil)
	return err
}

const execSymlinkScript = `ln -s -- "$1" "$2" 2>/dev/null || { [ -e "$2" ] || [ -L "$2" ] && { echo MSSH_E_EXIST >&2; exit 47; }; echo MSSH_E_PERMISSION >&2; exit 45; }`

// Symlink creates a symbolic link at link pointing to target.
func (f *ExecFS) Symlink(ctx context.Context, target, link string) error {
	dst, err := f.resolve(ctx, link, false)
	if err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, dst); err != nil {
		return err
	}
	_, err = f.run(ctx, execSymlinkScript, []string{target, dst}, nil)
	return err
}

const execReadlinkScript = `if [ ! -L "$1" ]; then
  if [ ! -e "$1" ]; then echo MSSH_E_NOTFOUND >&2; exit 44; fi
  echo MSSH_E_INVALID >&2; exit 49
fi
readlink -- "$1"`

// Readlink returns the target of a symbolic link.
func (f *ExecFS) Readlink(ctx context.Context, p string) (string, error) {
	real, err := f.resolve(ctx, p, false)
	if err != nil {
		return "", err
	}
	out, err := f.run(ctx, execReadlinkScript, []string{real}, nil)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

const execChmodScript = `chmod "$2" "$1" 2>/dev/null || { echo MSSH_E_PERMISSION >&2; exit 45; }`

// Chmod changes permissions.
func (f *ExecFS) Chmod(ctx context.Context, p string, mode fs.FileMode) error {
	real, err := f.resolve(ctx, p, true)
	if err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, real); err != nil {
		return err
	}
	_, err = f.run(ctx, execChmodScript, []string{real, fmt.Sprintf("%o", mode.Perm())}, nil)
	return err
}

const execChtimesScript = `if ! command -v touch >/dev/null 2>&1; then echo MSSH_E_TOOL:touch >&2; exit 43; fi
ts=$(date -u -d "@$2" +%Y%m%d%H%M.%S 2>/dev/null) || ts=$(date -u -r "$2" +%Y%m%d%H%M.%S 2>/dev/null) || { echo MSSH_E_TOOL:date >&2; exit 43; }
TZ=UTC0 touch -t "$ts" -- "$1" 2>/dev/null || { echo MSSH_E_PERMISSION >&2; exit 45; }`

// Chtimes changes the modification time (and, where touch supports it, the
// access time shares the same timestamp).
func (f *ExecFS) Chtimes(ctx context.Context, p string, atime, mtime time.Time) error {
	real, err := f.resolve(ctx, p, true)
	if err != nil {
		return err
	}
	if err := f.ensureWritable(ctx, real); err != nil {
		return err
	}
	if mtime.IsZero() {
		mtime = atime
	}
	_, err = f.run(ctx, execChtimesScript, []string{real, strconv.FormatInt(mtime.Unix(), 10)}, nil)
	return err
}

const execFreeScript = `p="$1"
if [ ! -e "$p" ]; then p=$(dirname -- "$p"); fi
if command -v df >/dev/null 2>&1; then
  df -Pk -- "$p" 2>/dev/null | tail -n 1 | awk '{print $4}' 2>/dev/null
fi`

// RealPath resolves symlinks inside the roots.
func (f *ExecFS) RealPath(ctx context.Context, p string) (string, error) {
	return f.resolve(ctx, p, true)
}

// Free returns free bytes at p, or -1 when unknown.
func (f *ExecFS) Free(ctx context.Context, p string) (int64, error) {
	real, err := f.resolve(ctx, p, false)
	if err != nil {
		real = path.Dir(path.Clean(p))
	}
	out, err := f.run(ctx, execFreeScript, []string{real}, nil)
	if err != nil {
		return -1, nil
	}
	kb, perr := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if perr != nil || kb < 0 {
		return -1, nil
	}
	return kb * 1024, nil
}

// Close implements FS.
func (f *ExecFS) Close() error { return nil }

// compile-time assertion that ExecFS implements FS.
var _ FS = (*ExecFS)(nil)
