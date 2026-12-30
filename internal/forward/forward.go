// Package forward manages local, remote and SOCKS5 tunnels with loopback-by-
// default listeners, explicit targets/ports and hard TTLs. Remote forwarding
// and SOCKS5 are opt-in and require a bounded scope.
package forward

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mssh/internal/errcode"
)

// Dialer opens a connection through the transport (SSH host or local).
type Dialer func(ctx context.Context, network, addr string) (net.Conn, error)

// RemoteListener opens a listener on the remote server (SSH remote forward).
type RemoteListener func(ctx context.Context, addr string) (net.Listener, error)

// Request describes one tunnel.
type Request struct {
	Mode         string        `json:"mode"`                    // local | remote | socks5
	Target       string        `json:"target,omitempty"`        // host:port dialed for local forwarding
	Listen       string        `json:"listen,omitempty"`        // loopback address; default 127.0.0.1
	LocalTarget  string        `json:"local_target,omitempty"`  // local destination for remote forwarding
	RemoteListen string        `json:"remote_listen,omitempty"` // remote bind address for remote forwarding
	TTL          time.Duration `json:"ttl,omitempty"`
	MaxTTL       time.Duration `json:"max_ttl,omitempty"`
	AllowedHosts []string      `json:"allowed_hosts,omitempty"`
	AllowedPorts []int         `json:"allowed_ports,omitempty"`
	AllowRemote  bool          `json:"allow_remote,omitempty"`
	AllowSOCKS5  bool          `json:"allow_socks5,omitempty"`
	// OnClose, when set, runs once when the tunnel ends (explicit close,
	// TTL expiry or CloseAll). It is used to stop backing processes.
	OnClose func() `json:"-"`
}

// Info is the public state of an open tunnel.
type Info struct {
	ID        string    `json:"id"`
	Mode      string    `json:"mode"`
	Listen    string    `json:"listen"`
	Target    string    `json:"target,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	BytesIn   int64     `json:"bytes_in"`
	BytesOut  int64     `json:"bytes_out"`
	Conns     int64     `json:"conns"`
}

type session struct {
	info      Info
	cancel    context.CancelFunc
	listen    net.Listener
	done      chan struct{}
	mu        sync.Mutex
	bytesIn   int64
	bytesOut  int64
	conns     int64
	onClose   func()
	closeOnce sync.Once
}

func (s *session) cleanup() {
	if s.onClose != nil {
		s.closeOnce.Do(s.onClose)
	}
}

// Manager owns active tunnels.
type Manager struct {
	mu       sync.Mutex
	sessions map[string]*session
}

// NewManager returns an empty manager.
func NewManager() *Manager {
	return &Manager{sessions: map[string]*session{}}
}

// DefaultTTL is the default lifetime of an opened tunnel.
const (
	DefaultTTL = 5 * time.Minute
	MaxTTL     = time.Hour
)

// Open starts a tunnel and returns its info.
func (m *Manager) Open(_ context.Context, dialer Dialer, remote RemoteListener, req Request) (Info, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "local"
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	maxTTL := req.MaxTTL
	if maxTTL <= 0 {
		maxTTL = MaxTTL
	}
	if ttl > maxTTL {
		return Info{}, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("ttl %s exceeds the maximum %s", ttl, maxTTL))
	}
	id := randomID()
	sctx, cancel := context.WithCancel(context.Background())
	_ = sctx
	_ = id
	switch mode {
	case "local":
		if req.Target == "" {
			cancel()
			return Info{}, errcode.New(errcode.CodeInvalidArgument, "local forwarding requires target host:port")
		}
		if err := checkScope(req, req.Target); err != nil {
			cancel()
			return Info{}, err
		}
		ln, err := listenLoopback(req.Listen)
		if err != nil {
			cancel()
			return Info{}, err
		}
		sess := m.newSession(id, mode, ln.Addr().String(), req.Target, ttl, cancel, ln, req.OnClose)
		m.mu.Lock()
		m.sessions[id] = sess
		m.mu.Unlock()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.acceptLoop(sctx, sess, ln, func(c net.Conn) {
				out, err := dialer(sctx, "tcp", req.Target)
				if err != nil {
					_ = c.Close()
					return
				}
				m.pipe(sess, c, out)
			})
		}()
		go func() { <-sctx.Done(); _ = ln.Close(); wg.Wait() }()
		return sess.snapshot(), nil
	case "remote":
		if !req.AllowRemote {
			cancel()
			return Info{}, errcode.New(errcode.CodePermissionDenied, "remote forwarding is disabled by default; enable forwarding.allow_remote with a bounded scope")
		}
		if remote == nil {
			cancel()
			return Info{}, errcode.New(errcode.CodeCapabilityUnavailable, "remote forwarding is only available on SSH targets")
		}
		if req.RemoteListen == "" {
			cancel()
			return Info{}, errcode.New(errcode.CodeInvalidArgument, "remote forwarding requires remote_listen")
		}
		if err := requireScope(req); err != nil {
			cancel()
			return Info{}, err
		}
		if req.LocalTarget == "" {
			cancel()
			return Info{}, errcode.New(errcode.CodeInvalidArgument, "remote forwarding requires local_target")
		}
		if err := checkScope(req, req.LocalTarget); err != nil {
			cancel()
			return Info{}, err
		}
		ln, err := remote(sctx, req.RemoteListen)
		if err != nil {
			cancel()
			return Info{}, errcode.Wrap(errcode.CodeUnavailable, "remote listener failed", err)
		}
		sess := m.newSession(id, mode, ln.Addr().String(), req.LocalTarget, ttl, cancel, ln, req.OnClose)
		m.mu.Lock()
		m.sessions[id] = sess
		m.mu.Unlock()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.acceptLoop(sctx, sess, ln, func(c net.Conn) {
				out, err := net.DialTimeout("tcp", req.LocalTarget, 10*time.Second)
				if err != nil {
					_ = c.Close()
					return
				}
				m.pipe(sess, c, out)
			})
		}()
		go func() { <-sctx.Done(); _ = ln.Close(); wg.Wait() }()
		return sess.snapshot(), nil
	case "socks5":
		if !req.AllowSOCKS5 {
			cancel()
			return Info{}, errcode.New(errcode.CodePermissionDenied, "SOCKS5 is disabled by default; enable forwarding.allow_socks5 with a bounded scope")
		}
		if err := requireScope(req); err != nil {
			cancel()
			return Info{}, err
		}
		ln, err := listenLoopback(req.Listen)
		if err != nil {
			cancel()
			return Info{}, err
		}
		sess := m.newSession(id, mode, ln.Addr().String(), "", ttl, cancel, ln, req.OnClose)
		m.mu.Lock()
		m.sessions[id] = sess
		m.mu.Unlock()
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			m.acceptLoop(sctx, sess, ln, func(c net.Conn) {
				m.serveSOCKS(sctx, sess, c, dialer, req)
			})
		}()
		go func() { <-sctx.Done(); _ = ln.Close(); wg.Wait() }()
		return sess.snapshot(), nil
	default:
		cancel()
		return Info{}, errcode.New(errcode.CodeInvalidArgument, "unknown forwarding mode "+mode)
	}
}

func randomID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "fwd-" + hex.EncodeToString(b[:])
}

func (m *Manager) newSession(id, mode, listen, target string, ttl time.Duration, cancel context.CancelFunc, ln net.Listener, onClose func()) *session {
	sess := &session{info: Info{ID: id, Mode: mode, Listen: listen, Target: target, ExpiresAt: time.Now().Add(ttl)}, cancel: cancel, listen: ln, done: make(chan struct{}), onClose: onClose}
	time.AfterFunc(ttl, func() {
		cancel()
		_ = ln.Close()
		m.mu.Lock()
		delete(m.sessions, id)
		m.mu.Unlock()
		close(sess.done)
		sess.cleanup()
	})
	return sess
}

func (s *session) snapshot() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := s.info
	info.BytesIn = s.bytesIn
	info.BytesOut = s.bytesOut
	info.Conns = s.conns
	return info
}

func listenLoopback(addr string) (net.Listener, error) {
	if strings.TrimSpace(addr) == "" {
		addr = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "invalid listen address "+addr)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if !isLoopback(host) {
		return nil, errcode.New(errcode.CodePermissionDenied, "listen address must be loopback (127.0.0.1 or localhost), got "+host)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(host, portOf(addr)))
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "cannot listen on "+addr, err)
	}
	return ln, nil
}

func portOf(addr string) string {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return "0"
	}
	return p
}

func isLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func requireScope(req Request) error {
	if len(req.AllowedHosts) == 0 || len(req.AllowedPorts) == 0 {
		return errcode.New(errcode.CodePermissionDenied, "this forwarding mode requires explicit allowed hosts and ports")
	}
	return nil
}

func checkScope(req Request, target string) error {
	host, portStr, err := net.SplitHostPort(target)
	if err != nil {
		return errcode.New(errcode.CodeInvalidArgument, "target must be host:port")
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port <= 0 || port > 65535 {
		return errcode.New(errcode.CodeInvalidArgument, "invalid target port")
	}
	if len(req.AllowedPorts) > 0 {
		ok := false
		for _, p := range req.AllowedPorts {
			if p == port {
				ok = true
			}
		}
		if !ok {
			return errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("port %d is not in the allowed forwarding scope", port))
		}
	}
	if len(req.AllowedHosts) > 0 {
		ok := false
		for _, h := range req.AllowedHosts {
			if h == "*" || strings.EqualFold(h, host) {
				ok = true
			}
		}
		if !ok {
			return errcode.New(errcode.CodePermissionDenied, "host "+host+" is not in the allowed forwarding scope")
		}
	}
	return nil
}

func (m *Manager) acceptLoop(ctx context.Context, sess *session, ln net.Listener, handle func(net.Conn)) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		sess.mu.Lock()
		sess.conns++
		sess.mu.Unlock()
		go func() {
			defer func() { _ = c.Close() }()
			handle(c)
		}()
		select {
		case <-ctx.Done():
			return
		default:
		}
	}
}

func (m *Manager) pipe(sess *session, a, b net.Conn) {
	defer func() { _ = a.Close() }()
	defer func() { _ = b.Close() }()
	done := make(chan struct{}, 2)
	go func() {
		n, _ := io.Copy(b, a)
		sess.mu.Lock()
		sess.bytesIn += n
		sess.mu.Unlock()
		done <- struct{}{}
	}()
	go func() {
		n, _ := io.Copy(a, b)
		sess.mu.Lock()
		sess.bytesOut += n
		sess.mu.Unlock()
		done <- struct{}{}
	}()
	<-done
}

// List returns snapshots sorted by ID.
func (m *Manager) List() []Info {
	m.mu.Lock()
	sessions := make([]*session, 0, len(m.sessions))
	for _, s := range m.sessions {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	out := make([]Info, 0, len(sessions))
	for _, s := range sessions {
		out = append(out, s.snapshot())
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Close stops one tunnel; unknown ids are NotFound.
func (m *Manager) Close(id string) error {
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if !ok {
		return errcode.New(errcode.CodeNotFound, "tunnel not found: "+id)
	}
	sess.cancel()
	_ = sess.listen.Close()
	sess.cleanup()
	return nil
}

// CloseAll stops every tunnel.
func (m *Manager) CloseAll() {
	m.mu.Lock()
	all := make([]*session, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	for _, s := range all {
		s.cancel()
		_ = s.listen.Close()
		s.cleanup()
	}
}

// --- minimal SOCKS5 CONNECT server (no auth) ---

func (m *Manager) serveSOCKS(ctx context.Context, sess *session, c net.Conn, dialer Dialer, req Request) {
	_ = c.SetDeadline(time.Now().Add(15 * time.Second))
	hdr := make([]byte, 2)
	if _, err := io.ReadFull(c, hdr); err != nil || hdr[0] != 5 {
		return
	}
	methods := make([]byte, int(hdr[1]))
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	// Only no-authentication is accepted.
	_, _ = c.Write([]byte{5, 0})
	reqHdr := make([]byte, 4)
	if _, err := io.ReadFull(c, reqHdr); err != nil || reqHdr[0] != 5 || reqHdr[1] != 1 {
		_, _ = c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	var host string
	switch reqHdr[3] {
	case 1:
		b := make([]byte, 4)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	case 3:
		l := make([]byte, 1)
		if _, err := io.ReadFull(c, l); err != nil {
			return
		}
		b := make([]byte, int(l[0]))
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = string(b)
	case 4:
		b := make([]byte, 16)
		if _, err := io.ReadFull(c, b); err != nil {
			return
		}
		host = net.IP(b).String()
	default:
		_, _ = c.Write([]byte{5, 8, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(c, pb); err != nil {
		return
	}
	port := int(pb[0])<<8 | int(pb[1])
	target := net.JoinHostPort(host, strconv.Itoa(port))
	if err := checkScope(req, target); err != nil {
		_, _ = c.Write([]byte{5, 2, 0, 1, 0, 0, 0, 0, 0, 0}) // connection not allowed
		return
	}
	out, err := dialer(ctx, "tcp", target)
	if err != nil {
		_, _ = c.Write([]byte{5, 5, 0, 1, 0, 0, 0, 0, 0, 0})
		return
	}
	_, _ = c.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0})
	_ = c.SetDeadline(time.Time{})
	m.pipe(sess, c, out)
}

// ErrClosed is returned when a tunnel listener was closed.
var ErrClosed = errors.New("forwarding listener closed")
