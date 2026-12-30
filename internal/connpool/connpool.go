// Package connpool reuses SSH connections strictly.
//
// A pooled connection is keyed by everything that defines its security
// context: address, port, login user, the path of jump hosts and the
// permissions in force (Q21). Two requests that differ in any of those get
// different connections; a healthy connection with an identical key may be
// shared by several holders. Connections whose idle time exceeded
// IdleTimeout or whose transport has ended are discarded on the next
// acquisition, and each address is limited to MaxPerHost tracked
// connections.
package connpool

import (
	"strconv"
	"sync"
	"time"

	"mssh/internal/sshx"
)

// Key identifies the security context of a connection.
type Key struct {
	Address     string
	Port        int
	User        string
	Path        string // jump chain, e.g. "bastion/ops -> app1/deploy"
	Permissions string // canonical form of the effective permissions
}

// String renders the key for logs.
func (k Key) String() string {
	return k.User + "@" + k.Address + ":" + strconv.Itoa(k.Port) + " via [" + k.Path + "] perms " + k.Permissions
}

// Options configures New.
type Options struct {
	// MaxIdle is the number of pooled connections kept; the least recently
	// used one is closed when exceeded. 0 selects 8.
	MaxIdle int
	// MaxPerHost limits pooled connections per address. 0 selects 4.
	MaxPerHost int
	// IdleTimeout closes pooled connections that were idle longer. 0 keeps
	// them until closed.
	IdleTimeout time.Duration
	// Now is the clock used for idle accounting.
	Now func() time.Time
	// Health optionally probes a connection before it is handed out; an
	// error discards it. By default only the transport state is checked.
	Health func(*sshx.Conn) error
}

type entry struct {
	key   Key
	conn  *sshx.Conn
	refs  int // holders currently using the connection
	since time.Time
	used  time.Time // last acquire or release
}

// Pool is a set of reusable connections. A connection with an identical key
// may be shared by several holders at once (SSH multiplexes channels); it is
// closed when it is discarded, when the pool closes, or when a later
// acquisition finds it expired or dead.
type Pool struct {
	opts    Options
	mu      sync.Mutex
	entries []entry // least recently used first
	closed  bool
}

// New creates a pool.
func New(opts Options) *Pool {
	if opts.MaxIdle <= 0 {
		opts.MaxIdle = 8
	}
	if opts.MaxPerHost <= 0 {
		opts.MaxPerHost = 4
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Pool{opts: opts}
}

func sameKey(a, b Key) bool {
	return a.Address == b.Address && a.Port == b.Port && a.User == b.User && a.Path == b.Path && a.Permissions == b.Permissions
}

// closedConn reports whether the transport already ended.
func closedConn(c *sshx.Conn) bool {
	select {
	case <-c.Done():
		return true
	default:
		return false
	}
}

// SetHealth installs (or removes, with nil) the probe run before a pooled
// connection is handed out again.
func (p *Pool) SetHealth(h func(*sshx.Conn) error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opts.Health = h
}

// healthy reports whether the connection can still be used.
func (p *Pool) healthy(c *sshx.Conn) bool {
	if closedConn(c) {
		return false
	}
	if p.opts.Health == nil {
		return true
	}
	return p.opts.Health(c) == nil
}

func (p *Pool) find(key Key) int {
	for i := range p.entries {
		if sameKey(p.entries[i].key, key) {
			return i
		}
	}
	return -1
}

// expired reports whether the entry exceeded the idle timeout while no
// holder was using it.
func (p *Pool) expired(e *entry, now time.Time) bool {
	return p.opts.IdleTimeout > 0 && e.refs == 0 && now.Sub(e.used) > p.opts.IdleTimeout
}

// Acquire returns a healthy connection with the same key when one exists,
// counting one more holder. Expired or dead entries are discarded on the
// way. The second result reports whether a connection was found.
func (p *Pool) Acquire(key Key) (*sshx.Conn, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	now := p.opts.Now()
	// Sweep transports that already ended or idle entries past the
	// timeout, whatever their key, so dead connections do not linger.
	for i := 0; i < len(p.entries); {
		e := p.entries[i]
		if closedConn(e.conn) || (e.refs == 0 && p.expired(&e, now)) {
			_ = e.conn.Close()
			p.entries = append(p.entries[:i], p.entries[i+1:]...)
			continue
		}
		i++
	}
	i := p.find(key)
	if i < 0 {
		return nil, false
	}
	e := &p.entries[i]
	if p.expired(e, now) || !p.healthy(e.conn) {
		c := e.conn
		p.entries = append(p.entries[:i], p.entries[i+1:]...)
		_ = c.Close()
		return nil, false
	}
	e.refs++
	e.used = now
	// Least recently used first (copy before the slice is rearranged: e
	// points into p.entries).
	moved := *e
	p.entries = append(append(p.entries[:i], p.entries[i+1:]...), moved)
	return moved.conn, true
}

// Track registers a freshly dialled connection with one holder. It returns
// false (and closes the connection) when the pool is closed or the per-host
// limit is reached; the caller then owns an untracked connection.
func (p *Pool) Track(key Key, c *sshx.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || c == nil || !p.healthy(c) {
		if c != nil {
			_ = c.Close()
		}
		return false
	}
	if idx := p.find(key); idx >= 0 {
		if p.entries[idx].conn != c {
			// Another concurrent dial already populated this pool key; close the
			// duplicate connection so it never leaks (CON-3).
			_ = c.Close()
			return false
		}
		return true
	}
	now := p.opts.Now()
	sameHost := 0
	for i := range p.entries {
		if p.entries[i].key.Address == key.Address {
			sameHost++
		}
	}
	if sameHost >= p.opts.MaxPerHost {
		_ = c.Close()
		return false
	}
	p.entries = append(p.entries, entry{key: key, conn: c, refs: 1, since: now, used: now})
	for len(p.entries) > p.opts.MaxIdle {
		oldest := p.entries[0]
		p.entries = p.entries[1:]
		_ = oldest.conn.Close()
	}
	return true
}

// Release gives up one hold on the connection. The connection stays
// available for reuse until it is discarded, expires or the pool closes.
func (p *Pool) Release(key Key, c *sshx.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		_ = c.Close()
		return
	}
	i := p.find(key)
	if i < 0 || p.entries[i].conn != c {
		return
	}
	e := &p.entries[i]
	if e.refs > 0 {
		e.refs--
	}
	e.used = p.opts.Now()
}

// Discard removes the connection from the pool and closes it for every
// holder.
func (p *Pool) Discard(key Key, c *sshx.Conn) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := p.find(key)
	if i >= 0 && p.entries[i].conn == c {
		p.entries = append(p.entries[:i], p.entries[i+1:]...)
	}
	_ = c.Close()
}

// Len returns the number of tracked connections.
func (p *Pool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.entries)
}

// Close closes every tracked connection.
func (p *Pool) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true
	var firstErr error
	for _, e := range p.entries {
		if err := e.conn.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	p.entries = nil
	return firstErr
}
