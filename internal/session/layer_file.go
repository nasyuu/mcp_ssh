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

// The identity checks and read run inside the same foreground shell.
// A bounded base64 response keeps binary data out of PTY control sequences.
const layerReadScript = `[ "$(whoami)" = "$1" ] && [ "$(hostname)" = "$2" ] || exit 41
[ -f "$3" ] && [ "$(readlink -f -- "$3")" = "$3" ] || exit 42
n=$(wc -c < "$3") || exit 43
[ "$n" -le "$4" ] || exit 44
printf '%s\n' "$n"
head -c "$(($4+1))" < "$3" | base64`

// ReadLayerFile reads a small regular file through the verified active layer.
func (s *Session) ReadLayerFile(ctx context.Context, target *host.Target, top Layer, p string, limit int64, pin func() error) ([]byte, error) {
	if err := pin(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	h, c := s.holder, s.conn
	ready := h != nil && c != nil && s.active == 0 && !s.paused && len(s.layers) > 1 && s.layers[len(s.layers)-1] == top && s.layers[0].Host == top.Host
	s.mu.Unlock()
	if !ready || c.Target.Name != target.Name || c.Target.Address != target.Address || c.Target.Params.Port != target.Params.Port || c.Target.Params.User != target.Params.User {
		return nil, errcode.New(errcode.CodePermissionDenied, "session does not match the verified layer")
	}
	command := "sh -c " + shellQuote(layerReadScript) + " mssh"
	for _, v := range []string{top.User, top.Host, p, strconv.FormatInt(limit, 10)} {
		if v == "" || len(v) > 4096 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
			return nil, errcode.ErrInvalidArgument
		}
		command += " " + shellQuote(v)
	}
	res, err := h.Shell().RunFileProbe(ctx, command, 512<<10)
	if err := pin(); err != nil {
		return nil, err
	}
	if err != nil || res.Unknown || res.Truncated || res.TimedOut || res.Cancelled || res.Recovered || res.ExitCode == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "incomplete session file response")
	}
	if *res.ExitCode == 44 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "file exceeds session preview limit")
	}
	if *res.ExitCode != 0 {
		return nil, errcode.New(errcode.CodePermissionDenied, "layer probe refused the file")
	}
	count, encoded, ok := strings.Cut(res.Output, "\n")
	n, err := strconv.ParseInt(strings.TrimSpace(count), 10, 64)
	if !ok || err != nil || n < 0 || n > limit {
		return nil, errcode.New(errcode.CodePermissionDenied, "unexpected layer response")
	}
	b, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || int64(len(b)) != n {
		clear(b)
		return nil, errcode.New(errcode.CodeUnavailable, "invalid session file response")
	}
	return b, nil
}
