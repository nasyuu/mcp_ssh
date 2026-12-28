package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"time"
)

// ServerVersion is reported in Welcome.ServerVersion when ServerOptions
// ServerVersion is empty.
const ServerVersion = "mssh-poc"

// DefaultAuthTimeout bounds the time a new connection may take to send its
// hello frame.
const DefaultAuthTimeout = 5 * time.Second

// ServerOptions configures a Server. The zero value is not usable: Path and
// an Authenticator are required.
type ServerOptions struct {
	// Path is the unix socket path or the Windows named pipe name.
	Path string
	// MaxFrame is the largest frame the daemon accepts. Zero selects
	// DefaultMaxFrame; values above HardMaxFrame are clamped.
	MaxFrame int
	// Protocol is the protocol version the daemon speaks. Zero selects
	// ProtocolVersion.
	Protocol int
	// Authenticator validates client registrations. A nil Authenticator
	// rejects every client (UNAUTHORIZED).
	Authenticator Authenticator
	// Logger receives connection lifecycle events. Nil disables logging.
	Logger *slog.Logger
	// AuthTimeout bounds the wait for the hello frame. Zero selects
	// DefaultAuthTimeout.
	AuthTimeout time.Duration
	// AllowedUID is the only uid that may connect on unix platforms. Nil
	// allows the daemon's own uid. Peer credentials are unavailable or
	// mismatched on Windows and on other platforms; the check is skipped
	// there and first-instance semantics protect the endpoint instead.
	AllowedUID *int
	// Handler serves requests. A nil Handler answers METHOD_NOT_FOUND.
	Handler Handler
	// Features lists the features the daemon supports. A nil slice echoes
	// the client's feature list unchanged.
	Features []string
	// ServerVersion overrides the version string in Welcome.
	ServerVersion string
}

// Handler serves a request on an authenticated session. Handle is called
// concurrently, one goroutine per request; implementations must be safe for
// concurrent use.
type Handler interface {
	Handle(ctx context.Context, req *Request) (any, error)
}

// HandlerFunc adapts a function to Handler.
type HandlerFunc func(ctx context.Context, req *Request) (any, error)

// Handle implements Handler.
func (h HandlerFunc) Handle(ctx context.Context, req *Request) (any, error) {
	return h(ctx, req)
}

// Request is one "request" frame received on a Session.
type Request struct {
	Method  string
	Params  json.RawMessage
	Session *Session
}

// Session is an authenticated connection to one client. Its context is
// cancelled and Done is closed when the connection ends.
type Session struct {
	conn    *Conn
	hello   Hello
	welcome Welcome
	peer    PeerIdentity

	ctx    context.Context
	cancel context.CancelFunc
	log    *slog.Logger
}

// Hello returns the handshake the client sent, including its token. Treat
// it as sensitive.
func (s *Session) Hello() Hello { return s.hello }

// Welcome returns the handshake the daemon answered with.
func (s *Session) Welcome() Welcome { return s.welcome }

// Peer returns the kernel-reported identity of the client process.
func (s *Session) Peer() PeerIdentity { return s.peer }

// Context is cancelled when the session ends.
func (s *Session) Context() context.Context { return s.ctx }

// Done is closed when the session ends.
func (s *Session) Done() <-chan struct{} { return s.ctx.Done() }

// Close closes the client connection.
func (s *Session) Close() error { return s.conn.Close() }

// SendEvent pushes an "event" frame with method and params to the client.
// It fails when the session has ended.
func (s *Session) SendEvent(ctx context.Context, method string, params any) error {
	if ctx == nil {
		ctx = s.ctx
	}
	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("%w: encoding event params: %v", ErrInvalidFrame, err)
		}
		raw = b
	}
	return s.conn.WriteFrame(ctx, Frame{Type: TypeEvent, Method: method, Params: raw})
}

// Server is the daemon-side endpoint. Call Listen, then Serve (in its own
// goroutine or the main goroutine), and Close to stop.
type Server struct {
	opts       ServerOptions
	log        *slog.Logger
	protocol   int
	maxFrame   int
	instanceID string

	mu       sync.Mutex
	ln       net.Listener
	closed   bool
	sessions map[*Session]struct{}
	shutdown chan struct{}
	wg       sync.WaitGroup
}

// NewServer prepares a Server. The instance id is generated now so it stays
// stable across Listen/Serve cycles of the same Server value.
func NewServer(opts ServerOptions) *Server {
	if opts.MaxFrame <= 0 {
		opts.MaxFrame = DefaultMaxFrame
	}
	if opts.MaxFrame > HardMaxFrame {
		opts.MaxFrame = HardMaxFrame
	}
	if opts.Protocol <= 0 {
		opts.Protocol = ProtocolVersion
	}
	if opts.AuthTimeout <= 0 {
		opts.AuthTimeout = DefaultAuthTimeout
	}
	if opts.ServerVersion == "" {
		opts.ServerVersion = ServerVersion
	}
	log := opts.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Server{
		opts:       opts,
		log:        log,
		protocol:   opts.Protocol,
		maxFrame:   opts.MaxFrame,
		instanceID: newInstanceID(),
		sessions:   make(map[*Session]struct{}),
		shutdown:   make(chan struct{}),
	}
}

// InstanceID returns the random identifier reported in every Welcome.
func (s *Server) InstanceID() string { return s.instanceID }

// Addr returns the listener address once listening, nil otherwise.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Listen binds the endpoint. It fails with ErrAlreadyRunning when a live
// daemon already owns the path; a socket file left behind by a dead process
// is replaced.
func (s *Server) Listen() error {
	if s.opts.Path == "" {
		return errors.New("ipc: ServerOptions.Path is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrServerClosed
	}
	if s.ln != nil {
		return errors.New("ipc: server is already listening")
	}
	ln, err := listenEndpoint(s.opts.Path)
	if err != nil {
		return err
	}
	s.ln = ln
	return nil
}

// Serve accepts connections until Close is called or ctx is cancelled. Each
// connection is served in its own goroutine. It returns ErrServerClosed
// after Close, ctx.Err() when ctx is cancelled, or ErrNotListening when
// Listen was not called.
func (s *Server) Serve(ctx context.Context) error {
	s.mu.Lock()
	ln := s.ln
	s.mu.Unlock()
	if ln == nil {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			return ErrServerClosed
		}
		return ErrNotListening
	}

	// Closing the listener on ctx cancellation makes Accept return. The
	// watcher is deliberately not tracked by wg: Close waits on wg, and the
	// watcher calls Close.
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-s.shutdown:
		}
	}()

	for {
		nc, err := ln.Accept()
		if err != nil {
			select {
			case <-s.shutdown:
				s.wg.Wait()
				return ErrServerClosed
			default:
			}
			if ctx.Err() != nil {
				_ = s.Close()
				s.wg.Wait()
				return ctx.Err()
			}
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			return fmt.Errorf("ipc: accept: %w", err)
		}
		// Register the connection under the same lock Close uses to set
		// closed, so Close never waits on a WaitGroup that Serve is about
		// to increment.
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			_ = nc.Close()
			s.wg.Wait()
			return ErrServerClosed
		}
		s.wg.Add(1)
		s.mu.Unlock()
		go s.serveConn(ctx, nc)
	}
}

// Close stops accepting, ends every session and releases the endpoint. It is
// idempotent and waits for connection goroutines to exit.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	close(s.shutdown)
	ln := s.ln
	s.ln = nil
	sessions := make([]*Session, 0, len(s.sessions))
	for sess := range s.sessions {
		sessions = append(sessions, sess)
	}
	s.mu.Unlock()

	var err error
	if ln != nil {
		err = ln.Close()
	}
	for _, sess := range sessions {
		_ = sess.Close()
	}
	s.wg.Wait()
	return err
}

func (s *Server) serveConn(ctx context.Context, nc net.Conn) {
	defer s.wg.Done()
	conn := NewConn(nc, s.maxFrame)
	defer func() { _ = conn.Close() }()

	peer := peerIdentityOf(nc)

	hctx, cancel := context.WithTimeout(ctx, s.opts.AuthTimeout)
	defer cancel()
	frame, err := conn.ReadFrame(hctx)
	if err != nil {
		s.log.Debug("ipc: handshake read failed", "err", err.Error(), "uid", peer.UID)
		return
	}
	if frame.Type != TypeHello {
		s.reject(ctx, conn, protocolError(CodeProtocol, "expected a %q frame, got %q", TypeHello, frame.Type))
		return
	}
	// The peer is checked only once its hello has been consumed, so the
	// rejection frame is written to a client that is already reading.
	if !s.peerAllowed(peer) {
		s.log.Warn("ipc: rejected peer", "uid", peer.UID, "pid", peer.PID, "addr", nc.RemoteAddr())
		s.reject(ctx, conn, protocolError(CodePeerRejected, "peer uid %d is not allowed", peer.UID))
		return
	}
	var hello Hello
	if err := json.Unmarshal(frame.Params, &hello); err != nil {
		s.reject(ctx, conn, protocolError(CodeInvalidFrame, "malformed hello: %v", err))
		return
	}
	if hello.Protocol != s.protocol {
		s.reject(ctx, conn, &Error{
			Code:    CodeVersionMismatch,
			Message: fmt.Sprintf("protocol %d is not supported", hello.Protocol),
			Data:    map[string]int{"expected": s.protocol, "got": hello.Protocol},
		})
		return
	}
	if s.opts.Authenticator == nil {
		s.reject(ctx, conn, protocolError(CodeUnauthorized, "no authenticator configured"))
		return
	}
	welcome, err := s.opts.Authenticator.Authenticate(hctx, hello, peer)
	if err != nil {
		var protoErr *Error
		if !errors.As(err, &protoErr) {
			protoErr = protocolError(CodeUnauthorized, "%v", err)
		}
		s.log.Warn("ipc: client rejected", "client", hello.ClientID, "code", protoErr.Code, "uid", peer.UID)
		s.reject(ctx, conn, protoErr)
		return
	}

	negotiated := negotiatedFrame(s.maxFrame, hello.MaxFrame)
	welcome.Protocol = s.protocol
	welcome.ServerVersion = s.opts.ServerVersion
	welcome.InstanceID = s.instanceID
	welcome.MaxFrame = negotiated
	welcome.Features = negotiateFeatures(hello.Features, s.opts.Features)
	if err := conn.SetMaxFrame(negotiated, negotiated); err != nil {
		s.reject(ctx, conn, protocolError(CodeInternal, "invalid negotiated frame size %d", negotiated))
		return
	}
	if err := conn.WriteFrame(ctx, Frame{Type: TypeWelcome, Result: mustJSON(welcome)}); err != nil {
		return
	}

	sctx, scancel := context.WithCancel(ctx)
	sess := &Session{
		conn:    conn,
		hello:   hello,
		welcome: welcome,
		peer:    peer,
		ctx:     sctx,
		cancel:  scancel,
		log:     s.log,
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		scancel()
		return
	}
	s.sessions[sess] = struct{}{}
	s.mu.Unlock()
	s.log.Info("ipc: client connected", "client", hello.ClientID, "version", hello.ClientVersion, "uid", peer.UID, "pid", peer.PID)

	defer func() {
		s.mu.Lock()
		delete(s.sessions, sess)
		s.mu.Unlock()
		scancel()
		s.log.Info("ipc: client disconnected", "client", hello.ClientID)
	}()

	for {
		frame, err := conn.ReadFrame(sctx)
		if err != nil {
			if sctx.Err() == nil {
				s.log.Debug("ipc: connection read ended", "client", hello.ClientID, "err", err.Error())
			}
			return
		}
		switch frame.Type {
		case TypeRequest:
			go s.handleRequest(sess, frame)
		default:
			s.log.Warn("ipc: unexpected frame", "client", hello.ClientID, "type", frame.Type)
			_ = conn.WriteFrame(sctx, Frame{Type: TypeResponse, ID: frame.ID,
				Error: protocolError(CodeProtocol, "unexpected %q frame after handshake", frame.Type)})
			return
		}
	}
}

func (s *Server) handleRequest(sess *Session, frame Frame) {
	req := &Request{Method: frame.Method, Params: frame.Params, Session: sess}
	var (
		result any
		err    error
	)
	if s.opts.Handler == nil {
		err = protocolError(CodeMethodNotFound, "no request handler configured")
	} else {
		result, err = s.opts.Handler.Handle(sess.ctx, req)
	}
	if frame.ID == "" {
		// Notifications never get a response, not even for errors.
		if err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("ipc: notification failed", "method", frame.Method, "err", err.Error())
		}
		return
	}
	resp := Frame{ID: frame.ID, Type: TypeResponse}
	if err != nil {
		resp.Error = s.callError(sess.ctx, err)
	} else if result != nil {
		raw, merr := json.Marshal(result)
		if merr != nil {
			resp.Error = protocolError(CodeInternal, "encoding result: %v", merr)
		} else {
			resp.Result = raw
		}
	}
	_ = sess.conn.WriteFrame(sess.ctx, resp)
}

func (s *Server) callError(ctx context.Context, err error) *Error {
	var protoErr *Error
	if errors.As(err, &protoErr) {
		return protoErr
	}
	switch {
	case errors.Is(err, context.Canceled), errors.Is(ctx.Err(), context.Canceled):
		return &Error{Code: CodeCanceled, Message: "request canceled", Retryable: true}
	case errors.Is(err, context.DeadlineExceeded), errors.Is(ctx.Err(), context.DeadlineExceeded):
		return &Error{Code: CodeTimeout, Message: "request timed out", Retryable: true}
	}
	s.log.Error("ipc: handler error", "err", err.Error())
	return protocolError(CodeInternal, "internal error: %v", err)
}

// reject sends the refusal as a welcome frame carrying the error and closes
// the connection.
func (s *Server) reject(ctx context.Context, conn *Conn, e *Error) {
	_ = conn.WriteFrame(ctx, Frame{Type: TypeWelcome, Error: e})
}

// peerAllowed applies the uid allow-list on platforms with peer credentials.
func (s *Server) peerAllowed(peer PeerIdentity) bool {
	if !peer.OK {
		return true
	}
	allowed := os.Getuid()
	if s.opts.AllowedUID != nil {
		allowed = *s.opts.AllowedUID
	}
	return int(peer.UID) == allowed
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("ipc: encoding welcome: " + err.Error())
	}
	return b
}
