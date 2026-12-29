package session

import (
	"context"

	"github.com/pkg/sftp"

	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
)

// ReadLoginFiles lends a separate SFTP channel on the verified login
// connection. The callback must buffer results until the final lease check.
func (m *Manager) ReadLoginFiles(ctx context.Context, id ID, who policy.ClientInfo, target *host.Target, read func(*sftp.Client) error) error {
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
	conn, h := s.conn, s.holder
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
		if s.paused || s.active != 0 || len(s.layers) != 1 || s.layers[0].Kind != "ssh" || !s.layers[0].IdentityKnown || s.layers[0].User != target.Params.User {
			return errcode.New(errcode.CodeCapabilityUnavailable, "verified login layer required")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	live, err := s.verify(ctx, h.Shell(), target.Params.User)
	layers := s.Layers()
	if err != nil || len(layers) != 1 || live.Host != layers[0].Host {
		return errcode.ErrPermissionDenied
	}
	if err := check(); err != nil {
		return err
	}
	ch, err := sftp.NewClient(conn.Conn.Client())
	if err != nil {
		return errcode.New(errcode.CodeCapabilityUnavailable, "session SFTP unavailable")
	}
	defer func() { _ = ch.Close() }()
	if err := check(); err != nil {
		return err
	}
	readErr := read(ch)
	if err := check(); err != nil {
		return err
	}
	return readErr
}
