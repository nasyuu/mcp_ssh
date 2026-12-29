package session

import (
	"context"
	"strconv"
	"strings"

	"github.com/pkg/sftp"

	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
)

// ReadLoginFiles lends a separate SFTP channel on the verified login
// connection. The callback must buffer results until the final lease check.
func (m *Manager) ReadLoginFiles(ctx context.Context, id ID, who policy.ClientInfo, target *host.Target, read func(*sftp.Client) error) error {
	return m.WithLoginFiles(ctx, id, who, target, false, func(ch *sftp.Client, _ uint32, _ func() error) error { return read(ch) })
}

// WithLoginFiles verifies a login-layer connection and supplies a guard
// for rechecking the same lease and identity before each file commit.
func (m *Manager) WithLoginFiles(ctx context.Context, id ID, who policy.ClientInfo, target *host.Target, writing bool, use func(*sftp.Client, uint32, func() error) error) error {
	if err := m.CheckAccess(id, who); err != nil {
		return err
	}
	s, err := m.Get(id)
	if err != nil {
		return err
	}
	l, ok := s.Lease()
	if !ok || who.Name == "" || l.Holder != who.Name {
		return errcode.ErrPermissionDenied
	}
	s.mu.Lock()
	conn, h, revision := s.conn, s.holder, s.loginRevision
	s.mu.Unlock()
	check := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if conn == nil || h == nil || s.conn != conn || s.holder != h || s.status != StatusReady || (!s.rec.ExpiresAt.IsZero() && !m.Now().Before(s.rec.ExpiresAt)) {
			return errcode.New(errcode.CodeSessionExpired, "session expired")
		}
		if err := s.canAccessLocked(who); err != nil {
			return err
		}
		if s.leases.Validate(string(id), who.Name, l.Epoch) != nil {
			return errcode.ErrPermissionDenied
		}
		t := conn.Target
		if target.Temporary || t.Name != target.Name || t.Address != target.Address || t.Params.Port != target.Params.Port || t.Params.User != target.Params.User {
			return errcode.ErrPermissionDenied
		}
		if s.loginRevision != revision || s.changingLayer != 0 || s.paused || s.active != 0 || len(s.layers) != 1 || s.layers[0].Kind != "ssh" || !s.layers[0].IdentityKnown || s.layers[0].User != target.Params.User {
			return errcode.New(errcode.CodeCapabilityUnavailable, "verified login layer required")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	verify := func() error {
		if err := check(); err != nil {
			return err
		}
		live, err := s.verify(ctx, h.Shell(), target.Params.User)
		layers := s.Layers()
		if err != nil || len(layers) != 1 || live.Host != layers[0].Host {
			return errcode.ErrPermissionDenied
		}
		return check()
	}
	if err := verify(); err != nil {
		return err
	}
	var uid uint64
	if writing {
		res, e := conn.Exec(ctx, "id -u", nil)
		if e != nil || res.ExitCode == nil || *res.ExitCode != 0 || res.StdoutTruncated {
			return errcode.ErrPermissionDenied
		}
		uid, e = strconv.ParseUint(strings.TrimSpace(res.Stdout), 10, 32)
		if e != nil {
			return errcode.ErrPermissionDenied
		}
	}
	ch, err := sftp.NewClient(conn.Conn.Client())
	if err != nil {
		return errcode.New(errcode.CodeCapabilityUnavailable, "session SFTP unavailable")
	}
	defer func() { _ = ch.Close() }()
	if err := check(); err != nil {
		return err
	}
	readErr := use(ch, uint32(uid), verify)
	if err := check(); err != nil {
		return err
	}
	return readErr
}

// Mark both boundaries so a request started during a transition cannot
// become valid merely because the session returns to the original user.
func (s *Session) beginLayerChange() func() {
	s.mu.Lock()
	s.loginRevision++
	s.changingLayer++
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		s.loginRevision++
		s.changingLayer--
		s.mu.Unlock()
	}
}

// PinLoginLease returns a check for one uninterrupted login and lease.
func (s *Session) PinLoginLease(who policy.ClientInfo) (func() error, error) {
	s.mu.Lock()
	l, ok := s.leases.Current(string(s.ID))
	revision := s.loginRevision
	s.mu.Unlock()
	if !ok || l == nil || who.Name == "" || l.Holder != who.Name {
		return nil, errcode.ErrPermissionDenied
	}
	epoch := l.Epoch
	check := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.status != StatusReady || s.loginRevision != revision || s.changingLayer != 0 || s.paused || (!s.rec.ExpiresAt.IsZero() && !s.m.Now().Before(s.rec.ExpiresAt)) {
			return errcode.New(errcode.CodeSessionExpired, "session identity changed or expired")
		}
		if err := s.canAccessLocked(who); err != nil {
			return err
		}
		if s.leases.Validate(string(s.ID), who.Name, epoch) != nil {
			return errcode.ErrPermissionDenied
		}
		return nil
	}
	return check, check()
}
