package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"mssh/internal/peercred"
)

// DefaultDialTimeout bounds connecting plus the handshake when DialOptions
// Timeout is zero.
const DefaultDialTimeout = 5 * time.Second

// eventQueueLen is the number of events buffered for Events before the
// oldest are dropped.
const eventQueueLen = 64

// DialOptions configures Dial.
type DialOptions struct {
	// Timeout bounds connecting and the handshake. Zero selects
	// DefaultDialTimeout.
	Timeout time.Duration
	// MaxFrame is the largest frame the client accepts from the daemon.
	// Zero selects DefaultMaxFrame; values above HardMaxFrame are clamped.
	MaxFrame int
	// PeerIdentityFunc reports the identity of the process behind the
	// connection. Nil uses the kernel-reported credentials of the platform
	// (peercred); tests inject one to exercise the rejection paths.
	PeerIdentityFunc func(net.Conn) PeerIdentity
}

// Client is a connected, authenticated client of the daemon. Calls are
// multiplexed on one connection and may be issued concurrently.
type Client struct {
	conn    *Conn
	welcome Welcome
	peer    PeerIdentity

	nextID   atomic.Uint64
	pending  sync.Map // string id -> *pendingCall
	events   chan Frame
	dropped  atomic.Uint64
	readDone chan struct{}
	readErr  atomic.Pointer[error]
}

type pendingCall struct {
	done   chan struct{}
	result json.RawMessage
	err    error
}

// DialTransport connects to the endpoint at path without handshaking. Most
// callers want Dial.
func DialTransport(ctx context.Context, path string, timeout time.Duration) (*Conn, error) {
	if path == "" {
		return nil, errors.New("ipc: endpoint path is required")
	}
	if timeout <= 0 {
		timeout = DefaultDialTimeout
	}
	nc, err := dialEndpoint(ctx, path, timeout)
	if err != nil {
		return nil, err
	}
	return NewConn(nc, DefaultMaxFrame), nil
}

// Dial connects to the daemon at path, performs the handshake and returns a
// Client. A rejection by the daemon is returned as an *Error; the connection
// is closed in that case.
func Dial(ctx context.Context, path string, hello Hello, opts DialOptions) (*Client, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultDialTimeout
	}
	if opts.MaxFrame <= 0 {
		opts.MaxFrame = DefaultMaxFrame
	}
	if opts.MaxFrame > HardMaxFrame {
		opts.MaxFrame = HardMaxFrame
	}
	if hello.Protocol <= 0 {
		hello.Protocol = ProtocolVersion
	}
	if hello.MaxFrame <= 0 {
		hello.MaxFrame = DefaultMaxFrame
	}
	if hello.MaxFrame > HardMaxFrame {
		hello.MaxFrame = HardMaxFrame
	}
	hctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	nc, err := dialEndpoint(hctx, path, opts.Timeout)
	if err != nil {
		return nil, err
	}
	conn := NewConn(nc, opts.MaxFrame)
	peer := peerIdentityOf(nc)
	if opts.PeerIdentityFunc != nil {
		peer = opts.PeerIdentityFunc(nc)
	}
	if err := verifyPeer(path, peer); err != nil {
		_ = conn.Close()
		return nil, err
	}

	if err := conn.WriteFrame(hctx, Frame{Type: TypeHello, Params: mustJSON(hello)}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ipc: sending hello: %w", err)
	}
	welcome, err := conn.ReadFrame(hctx)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ipc: reading welcome: %w", err)
	}
	if welcome.Type != TypeWelcome {
		_ = conn.Close()
		return nil, protocolError(CodeProtocol, "expected a %q frame, got %q", TypeWelcome, welcome.Type)
	}
	if welcome.Error != nil {
		_ = conn.Close()
		return nil, welcome.Error
	}
	var w Welcome
	if err := json.Unmarshal(welcome.Result, &w); err != nil {
		_ = conn.Close()
		return nil, protocolError(CodeInvalidFrame, "malformed welcome: %v", err)
	}
	negotiated := negotiatedFrame(opts.MaxFrame, w.MaxFrame)
	if err := conn.SetMaxFrame(negotiated, negotiated); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ipc: applying negotiated frame size %d: %w", negotiated, err)
	}
	w.MaxFrame = negotiated

	c := &Client{
		conn:     conn,
		welcome:  w,
		peer:     peer,
		events:   make(chan Frame, eventQueueLen),
		readDone: make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// verifyPeer rejects a daemon that does not belong to the calling user before
// Dial sends anything, so the token never reaches a foreign process. On
// platforms with kernel peer credentials the daemon must have reported a
// valid identity running as the current uid, and the endpoint must be owned
// by the current user. Elsewhere (peercred.Supported is false) the check is
// skipped: there is no identity to compare and the transport owns the
// guarantee.
func verifyPeer(path string, peer PeerIdentity) error {
	if !peercred.Supported {
		return nil
	}
	switch {
	case !peer.OK:
		return peerRejected("peer credentials unavailable")
	case int(peer.UID) != os.Getuid():
		return peerRejected("daemon runs as a different user")
	case !endpointOwnedByCurrentUser(path):
		return peerRejected("endpoint is not owned by the current user")
	}
	return nil
}

func peerRejected(reason string) *Error {
	return &Error{Code: CodePeerRejected, Message: reason}
}

// Welcome returns the handshake the daemon answered with.
func (c *Client) Welcome() Welcome { return c.welcome }

// Peer returns the kernel-reported identity of the daemon process.
func (c *Client) Peer() PeerIdentity { return c.peer }

// Events returns the stream of "event" frames pushed by the daemon. Events
// are buffered; when the buffer is full newer events are dropped and counted
// by DroppedEvents.
func (c *Client) Events() <-chan Frame { return c.events }

// DroppedEvents reports how many events were discarded because the Events
// buffer was full.
func (c *Client) DroppedEvents() uint64 { return c.dropped.Load() }

// Done is closed when the connection to the daemon has ended.
func (c *Client) Done() <-chan struct{} { return c.readDone }

// Call sends a request and waits for the matching response, decoding the
// result into result when it is non-nil. A daemon-side failure is returned
// as *Error; a lost connection yields ErrClosed (retryable); ctx expiry
// yields ctx.Err().
func (c *Client) Call(ctx context.Context, method string, params, result any) error {
	id := strconv.FormatUint(c.nextID.Add(1), 10)
	p := &pendingCall{done: make(chan struct{})}
	c.pending.Store(id, p)
	defer c.pending.Delete(id)

	raw, err := encodeParams(params)
	if err != nil {
		return err
	}
	if err := c.write(ctx, Frame{ID: id, Type: TypeRequest, Method: method, Params: raw}); err != nil {
		return err
	}
	select {
	case <-p.done:
		if p.err != nil {
			return p.err
		}
		if result != nil {
			if err := json.Unmarshal(p.result, result); err != nil {
				return fmt.Errorf("%w: decoding result of %s: %v", ErrInvalidFrame, method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pending.Delete(id)
		return ctx.Err()
	}
}

// Notify sends a request that expects no response. It returns once the
// frame has been written.
func (c *Client) Notify(ctx context.Context, method string, params any) error {
	raw, err := encodeParams(params)
	if err != nil {
		return err
	}
	return c.write(ctx, Frame{Type: TypeRequest, Method: method, Params: raw})
}

// Close closes the connection. Pending calls fail with ErrClosed.
func (c *Client) Close() error {
	_ = c.conn.Close()
	return nil
}

func (c *Client) write(ctx context.Context, f Frame) error {
	select {
	case <-c.readDone:
		return c.closedError()
	default:
	}
	return c.conn.WriteFrame(ctx, f)
}

// readLoop dispatches responses to pending calls and events to the queue.
// It exits on the first read error and fails every pending call.
func (c *Client) readLoop() {
	defer close(c.readDone)
	for {
		frame, err := c.conn.ReadFrame(context.Background())
		if err != nil {
			c.failPending(closedCause(err))
			return
		}
		switch frame.Type {
		case TypeResponse:
			if v, ok := c.pending.LoadAndDelete(frame.ID); ok {
				if p, ok := v.(*pendingCall); ok {
					p.result = frame.Result
					if frame.Error != nil {
						p.err = frame.Error
					}
					close(p.done)
				}
			}
		case TypeEvent:
			select {
			case c.events <- frame:
			default:
				c.dropped.Add(1)
			}
		default:
			c.failPending(protocolError(CodeProtocol, "unexpected %q frame from daemon", frame.Type))
			_ = c.conn.Close()
			return
		}
	}
}

// failPending fails every outstanding call with err and records it for
// calls issued afterwards.
func (c *Client) failPending(err error) {
	e := err
	c.readErr.Store(&e)
	c.pending.Range(func(_, v any) bool {
		if p, ok := v.(*pendingCall); ok {
			p.err = err
			close(p.done)
		}
		return true
	})
}

func (c *Client) closedError() error {
	if e := c.readErr.Load(); e != nil {
		return *e
	}
	return ErrClosed
}

// closedCause maps a read-loop failure to the error pending calls receive.
func closedCause(err error) error {
	if errors.Is(err, ErrFrameTooLarge) || errors.Is(err, ErrInvalidFrame) {
		return fmt.Errorf("%w: %v", ErrClosed, err)
	}
	return ErrClosed
}

func encodeParams(params any) (json.RawMessage, error) {
	if params == nil {
		return nil, nil
	}
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, fmt.Errorf("%w: encoding params: %v", ErrInvalidFrame, err)
	}
	return raw, nil
}
