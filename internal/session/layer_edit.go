package session

import (
	"context"
	"encoding/base64"
	"strconv"
	"strings"
	"unicode"

	"mssh/internal/errcode"
	"mssh/internal/host"
)

// MaxLayerEditBytes bounds one switched-layer edit. The payload travels
// through the foreground shell (bounded command echo) and never through
// SFTP or any channel that would use the original login identity.
const MaxLayerEditBytes = 256 << 10

// The metadata probe only reports what the active layer user owns. Owner
// checks use the numeric uid so two users with the same name cannot mix.
const layerMetaScript = `uid=$(id -u) || exit 40
[ "$(whoami)" = "$1" ] && [ "$(hostname)" = "$2" ] || exit 41
p=$3
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 43
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
owner() { stat -c %u "$1" 2>/dev/null || stat -f %u "$1"; }
[ "$(owner "$d")" = "$uid" ] || exit 40
if [ -e "$p" ] || [ -L "$p" ]; then
  [ -f "$p" ] && [ ! -L "$p" ] || exit 42
  [ "$(readlink -f -- "$p")" = "$p" ] || exit 42
  [ "$(owner "$p")" = "$uid" ] || exit 40
  mode=$(stat -c %a "$p" 2>/dev/null || stat -f %Lp "$p") || exit 43
  size=$(wc -c < "$p") || exit 43
  printf 'exists %s %s\n' "$mode" "$size"
else
  printf 'missing\n'
fi`

// The write probe stages a sibling, verifies its digest and mode, then
// re-verifies identity, ownership and the original digest immediately
// before the atomic replacement. The payload only appears in the bounded
// foreground command (excluded from stream history/replay) and in argv.
const layerWriteScript = `uid=$(id -u) || exit 40
[ "$(whoami)" = "$1" ] && [ "$(hostname)" = "$2" ] || exit 41
p=$3; op=$4; before=$5; after=$6; mode=$7; payload=$8
case "$p" in /*) ;; *) exit 42;; esac
d=$(dirname -- "$p") || exit 42
[ -d "$d" ] || exit 43
[ "$(cd "$d" && pwd -P)" = "$d" ] || exit 42
owner() { stat -c %u "$1" 2>/dev/null || stat -f %u "$1"; }
sha() { if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'; else shasum -a 256 "$1" | awk '{print $1}'; fi; }
[ "$(owner "$d")" = "$uid" ] || exit 40
tmp="$d/.mssh-layer.$$.${RANDOM:-0}"
cleanup() { rm -f "$tmp" 2>/dev/null; }
trap cleanup EXIT
if [ "$op" = create ]; then
  [ ! -e "$p" ] && [ ! -L "$p" ] || exit 45
else
  [ -f "$p" ] && [ ! -L "$p" ] || exit 42
  [ "$(readlink -f -- "$p")" = "$p" ] || exit 42
  [ "$(owner "$p")" = "$uid" ] || exit 40
  [ "$(sha "$p")" = "$before" ] || exit 45
fi
( umask 077; : > "$tmp" ) || exit 43
[ -f "$tmp" ] && [ ! -L "$tmp" ] || exit 43
printf '%s' "$payload" | (base64 -d 2>/dev/null || base64 -D) >> "$tmp" || exit 46
[ "$(sha "$tmp")" = "$after" ] || exit 46
chmod "$mode" "$tmp" || exit 43
[ "$(whoami)" = "$1" ] && [ "$(hostname)" = "$2" ] || exit 41
[ "$(owner "$d")" = "$uid" ] || exit 40
if [ "$op" = create ]; then
  [ ! -e "$p" ] && [ ! -L "$p" ] || exit 45
  ln "$tmp" "$p" 2>/dev/null || exit 45
  rm -f "$tmp" 2>/dev/null
else
  [ -f "$p" ] && [ ! -L "$p" ] || exit 42
  [ "$(owner "$p")" = "$uid" ] || exit 40
  [ "$(sha "$p")" = "$before" ] || exit 45
  mv -f "$tmp" "$p" || exit 47
fi
[ "$(sha "$p")" = "$after" ] || exit 48
printf 'ok\n'`

// LayerFileMeta describes a file as the active layer user.
type LayerFileMeta struct {
	Exists bool
	Mode   uint32
	Size   int64
}

// LayerWriteRequest is one bounded replacement or creation as the active layer.
type LayerWriteRequest struct {
	Path         string
	Create       bool
	Mode         uint32
	BeforeSHA256 string
	AfterSHA256  string
	Content      []byte
}

func (s *Session) layerProbeReady(target *host.Target, top Layer) error {
	s.mu.Lock()
	h, c := s.holder, s.conn
	ready := h != nil && c != nil && s.active == 0 && !s.paused && len(s.layers) > 1 && s.layers[len(s.layers)-1] == top && s.layers[0].Host == top.Host
	s.mu.Unlock()
	if !ready || c.Target.Name != target.Name || c.Target.Address != target.Address || c.Target.Params.Port != target.Params.Port || c.Target.Params.User != target.Params.User {
		return errcode.New(errcode.CodePermissionDenied, "session does not match the verified layer")
	}
	return nil
}

func layerArgs(vals ...string) (string, error) {
	command := ""
	for _, v := range vals {
		if v == "" || len(v) > 4096 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return "", errcode.ErrInvalidArgument
		}
		command += " " + shellQuote(v)
	}
	return command, nil
}

// LayerFileMeta probes a file through the verified active layer and checks
// that the layer user owns its directory and (when present) the file.
func (s *Session) LayerFileMeta(ctx context.Context, target *host.Target, top Layer, p string, pin func() error) (LayerFileMeta, error) {
	var meta LayerFileMeta
	if err := pin(); err != nil {
		return meta, err
	}
	if err := s.layerProbeReady(target, top); err != nil {
		return meta, err
	}
	s.mu.Lock()
	h := s.holder
	s.mu.Unlock()
	args, err := layerArgs(top.User, top.Host, p)
	if err != nil {
		return meta, err
	}
	command := "sh -c " + shellQuote(layerMetaScript) + " mssh" + args
	res, err := h.Shell().RunFileProbe(ctx, command, max(512<<10, len(command)+64<<10))
	if perr := pin(); perr != nil {
		return meta, perr
	}
	if err != nil || res.Unknown || res.Truncated || res.TimedOut || res.Cancelled || res.Recovered || res.ExitCode == nil {
		return meta, errcode.New(errcode.CodeUnavailable, "incomplete session file response")
	}
	if *res.ExitCode != 0 {
		return meta, errcode.New(errcode.CodePermissionDenied, "layer probe refused the file")
	}
	line := strings.TrimSpace(res.Output)
	if line == "missing" {
		return meta, nil
	}
	fields := strings.Fields(line)
	if len(fields) != 3 || fields[0] != "exists" {
		return meta, errcode.New(errcode.CodeUnavailable, "unexpected layer response")
	}
	mode, merr := strconv.ParseUint(fields[1], 8, 32)
	size, serr := strconv.ParseInt(fields[2], 10, 64)
	if merr != nil || serr != nil || size < 0 {
		return meta, errcode.New(errcode.CodeUnavailable, "unexpected layer response")
	}
	meta.Exists = true
	meta.Mode = uint32(mode) & 0o777
	meta.Size = size
	return meta, nil
}

// WriteLayerFile replaces (or creates) a bounded file as the active layer
// user. The caller has already authorised the exact before/after digests.
func (s *Session) WriteLayerFile(ctx context.Context, target *host.Target, top Layer, req LayerWriteRequest, pin func() error) error {
	if err := pin(); err != nil {
		return err
	}
	if err := s.layerProbeReady(target, top); err != nil {
		return err
	}
	if len(req.Content) > MaxLayerEditBytes {
		return errcode.New(errcode.CodeInvalidArgument, "switched-layer edit exceeds 256 KiB")
	}
	op := "replace"
	before := strings.ToLower(req.BeforeSHA256)
	if req.Create {
		op = "create"
		before = "-"
	} else if !validSHA256(before) {
		return errcode.ErrInvalidArgument
	}
	after := strings.ToLower(req.AfterSHA256)
	if !validSHA256(after) {
		return errcode.ErrInvalidArgument
	}
	if req.Mode > 0o777 {
		return errcode.ErrInvalidArgument
	}
	payload := base64.StdEncoding.EncodeToString(req.Content)
	s.mu.Lock()
	h := s.holder
	s.mu.Unlock()
	args, err := layerArgs(top.User, top.Host, req.Path, op, before, after, strconv.FormatUint(uint64(req.Mode), 8))
	if err != nil {
		return err
	}
	command := "sh -c " + shellQuote(layerWriteScript) + " mssh" + args + " " + shellQuote(payload)
	limit := len(command) + 64<<10
	if limit > 8<<20 {
		return errcode.New(errcode.CodeInvalidArgument, "switched-layer edit exceeds the foreground shell limit")
	}
	res, err := h.Shell().RunFileProbe(ctx, command, limit)
	if perr := pin(); perr != nil {
		return perr
	}
	if err != nil || res.Unknown || res.Truncated || res.TimedOut || res.Cancelled || res.Recovered || res.ExitCode == nil {
		return errcode.New(errcode.CodeUnavailable, "incomplete session write response")
	}
	switch *res.ExitCode {
	case 0:
		if strings.TrimSpace(res.Output) != "ok" {
			return errcode.New(errcode.CodeUnavailable, "unexpected session write response")
		}
		return nil
	case 45:
		return errcode.New(errcode.CodeFileConflict, "file changed since approval")
	case 40, 41, 42:
		return errcode.New(errcode.CodePermissionDenied, "layer probe refused the replacement")
	case 43, 47:
		return errcode.New(errcode.CodeNotFound, "layer replacement path unavailable")
	case 46, 48:
		return errcode.New(errcode.CodeUnavailable, "layer write verification failed")
	default:
		return errcode.New(errcode.CodeUnavailable, "incomplete session write response")
	}
}

func validSHA256(v string) bool {
	if len(v) != 64 {
		return false
	}
	for _, c := range v {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
