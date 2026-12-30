package ipc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"mssh/internal/peercred"
)

// ServerVersion is reported in Welcome.ServerVersion when ServerOptions
// ServerVersion is empty.
const ServerVersion = "mssh-poc"

// DefaultAuthTimeout bounds the time a new connection may take to send its
// hello frame.
const DefaultAuthTimeout = 5 * time.Second

// DefaultMaxConcurrentHandlers is the handler limit used when
// ServerOptions.MaxConcurrentHandlers is zero.
const DefaultMaxConcurrentHandlers = 256

// DefaultCloseGrace is how long Close waits for running handlers when
// ServerOptions.CloseGrace is zero.
const DefaultCloseGrace = 5 * time.Second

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
	// allows the daemon's own uid. On platforms without peer credentials
	// (peercred.Supported is false, such as Windows) the check is skipped
	// and the endpoint's own protections stand in; where credentials are
	// supported but cannot be read the client is rejected.
	AllowedUID *int
	// PeerIdentityFunc overrides how the kernel identity of a connection is
	// read. Nil uses the platform's peer credentials. It exists for tests
	// and for transports with their own credential channel.
	PeerIdentityFunc func(net.Conn) PeerIdentity
	// Redact is applied to handler and authenticator error text before it
	// reaches the daemon log. Nil logs the text unchanged. Error text is
	// never sent to the client.
	Redact func(string) string
	// MaxConcurrentHandlers bounds the handlers running at once; further
	// requests are answered with SERVER_BUSY. Zero selects
	// DefaultMaxConcurrentHandlers.
	MaxConcurrentHandlers int
	// CloseGrace bounds how long Close waits for running handlers. Zero
	// selects DefaultCloseGrace.
	CloseGrace time.Duration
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

	afterResponse []func()
}

// AfterResponse registers fn to run once the response frame has been written
// (or after a notification has been handled). Handlers that must tear down
// the server (for example daemon.stop) use this so their reply is not cut off
// by Server.Close closing the session concurrently. fn runs on the handler
// goroutine and must not call Server.Close synchronously.
func (r *Request) AfterResponse(fn func()) {
	if fn != nil {
		r.afterResponse = append(r.afterResponse, fn)
	}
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
	// wg tracks connection goroutines; handlerWG tracks request handlers.
	wg        sync.WaitGroup
	handlerWG sync.WaitGroup
	// handlerSem caps concurrently running handlers; see dispatch.
	handlerSem chan struct{}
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
	if opts.MaxConcurrentHandlers <= 0 {
		opts.MaxConcurrentHandlers = DefaultMaxConcurrentHandlers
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
		handlerSem: make(chan struct{}, opts.MaxConcurrentHandlers),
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
// idempotent, waits for connection goroutines to exit and then for running
// handlers, giving up after the close grace.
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
	s.waitHandlers()
	return err
}

// waitHandlers waits for in-flight handlers for at most the close grace. A
// handler still running after the grace is abandoned with a warning; it can
// no longer reach its client because every session is already closed.
func (s *Server) waitHandlers() {
	grace := s.opts.CloseGrace
	if grace <= 0 {
		grace = DefaultCloseGrace
	}
	done := make(chan struct{})
	go func() {
		s.handlerWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(grace):
		s.log.Warn("ipc: handlers still running after close grace", "grace", grace)
	}
}

func (s *Server) serveConn(ctx context.Context, nc net.Conn) {
	defer s.wg.Done()
	conn := NewConn(nc, s.maxFrame)
	defer func() { _ = conn.Close() }()

	peer := s.peerIdentity(nc)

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
	if allowed, reason := s.peerAllowed(peer); !allowed {
		s.log.Warn("ipc: rejected peer", "reason", reason, "uid", peer.UID, "pid", peer.PID, "addr", nc.RemoteAddr())
		s.reject(ctx, conn, protocolError(CodePeerRejected, "%s", reason))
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
			// An authenticator's plain error may quote the token or other
			// secrets; the details stay in the daemon log.
			s.log.Warn("ipc: authenticator error", "client", safeClientID(hello.ClientID), "err", s.redact(err.Error()))
			protoErr = protocolError(CodeUnauthorized, "client rejected")
		}
		s.log.Warn("ipc: client rejected", "client", safeClientID(hello.ClientID), "code", protoErr.Code, "uid", peer.UID)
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
	client := safeClientID(hello.ClientID)
	s.log.Info("ipc: client connected", "client", client, "version", hello.ClientVersion, "uid", peer.UID, "pid", peer.PID)

	defer func() {
		s.mu.Lock()
		delete(s.sessions, sess)
		s.mu.Unlock()
		scancel()
		s.log.Info("ipc: client disconnected", "client", client)
	}()

	for {
		frame, err := conn.ReadFrame(sctx)
		if err != nil {
			if sctx.Err() == nil {
				s.log.Debug("ipc: connection read ended", "client", client, "err", err.Error())
			}
			return
		}
		switch frame.Type {
		case TypeRequest:
			if !s.dispatch(sess, frame) {
				return
			}
		default:
			s.log.Warn("ipc: unexpected frame", "client", client, "type", frame.Type)
			_ = conn.WriteFrame(sctx, Frame{Type: TypeResponse, ID: frame.ID,
				Error: protocolError(CodeProtocol, "unexpected %q frame after handshake", frame.Type)})
			return
		}
	}
}

// dispatch starts handleRequest for frame in a tracked goroutine, or answers
// the client itself when the handler limit is reached. It reports whether
// the server is still running; a closed server ends the session instead of
// starting new work.
func (s *Server) dispatch(sess *Session, frame Frame) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.handlerWG.Add(1)
	s.mu.Unlock()
	select {
	case s.handlerSem <- struct{}{}:
		go func() {
			defer s.handlerWG.Done()
			defer func() { <-s.handlerSem }()
			s.handleRequest(sess, frame)
		}()
		return true
	default:
		s.handlerWG.Done()
	}
	// Full: shed load instead of queueing unboundedly. Notifications are
	// fire-and-forget; requests get a retryable answer.
	if frame.ID == "" {
		s.log.Debug("ipc: notification dropped at handler limit", "method", frame.Method)
		return true
	}
	err := &Error{Code: CodeBusy, Message: "server is at its handler limit", Retryable: true}
	_ = sess.conn.WriteFrame(sess.ctx, Frame{ID: frame.ID, Type: TypeResponse, Error: err})
	return true
}

func (s *Server) handleRequest(sess *Session, frame Frame) {
	req := &Request{Method: frame.Method, Params: frame.Params, Session: sess}
	defer func() {
		for _, fn := range req.afterResponse {
			fn()
		}
	}()
	var (
		result any
		err    error
	)
	if s.opts.Handler == nil {
		err = protocolError(CodeMethodNotFound, "no request handler configured")
	} else {
		func() {
			defer func() {
				if r := recover(); r != nil {
					s.log.Error("ipc: handler panic recovered", "method", frame.Method, "panic", fmt.Sprint(r))
					err = protocolError(CodeInternal, "internal server error")
				}
			}()
			result, err = s.opts.Handler.Handle(sess.ctx, req)
		}()
	}
	if frame.ID == "" {
		// Notifications never get a response, not even for errors.
		if err != nil && !errors.Is(err, context.Canceled) {
			s.log.Warn("ipc: notification failed", "method", frame.Method, "err", s.redact(err.Error()))
		}
		return
	}
	resp := Frame{ID: frame.ID, Type: TypeResponse}
	if err != nil {
		resp.Error = s.callError(sess.ctx, frame.Method, err)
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

func (s *Server) callError(ctx context.Context, method string, err error) *Error {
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
	// The handler's text may quote user input or secrets: it goes to the
	// daemon log (through the redaction hook) and the client gets a generic
	// INTERNAL_ERROR.
	s.log.Error("ipc: handler error", "method", method, "err", s.redact(err.Error()))
	return protocolError(CodeInternal, "internal error")
}

// safeClientID renders a client id for the log. The id arrives before
// authentication, so it is untrusted: control characters and invalid bytes
// become '?' and the value is cut to maxLoggedClientID runes to keep log
// lines readable. The authenticator still sees the original value.
const maxLoggedClientID = 64

func safeClientID(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := 0
	for _, r := range s {
		if r == utf8.RuneError {
			// Invalid UTF-8 (or a literal replacement character): both are
			// reduced to a placeholder.
			r = '?'
		} else if r < 0x20 || r == 0x7f {
			r = '?'
		}
		b.WriteRune(r)
		n++
		if n == maxLoggedClientID {
			break
		}
	}
	return b.String()
}

// reject sends the refusal as a welcome frame carrying the error and closes
// the connection.
func (s *Server) reject(ctx context.Context, conn *Conn, e *Error) {
	_ = conn.WriteFrame(ctx, Frame{Type: TypeWelcome, Error: e})
}

// redact applies ServerOptions.Redact when configured.
func (s *Server) redact(text string) string {
	if s.opts.Redact == nil {
		return text
	}
	return s.opts.Redact(text)
}

// peerIdentity reads the kernel identity of nc through the configured hook
// or the platform's peer credentials.
func (s *Server) peerIdentity(nc net.Conn) PeerIdentity {
	if s.opts.PeerIdentityFunc != nil {
		return s.opts.PeerIdentityFunc(nc)
	}
	return peerIdentityOf(nc)
}

// peerAllowed applies the uid allow-list. It fails closed: on platforms with
// peer credentials a connection whose credentials could not be read is
// rejected, because allowing it would let any local user bypass the check
// by making the lookup fail. Platforms without the feature allow everyone
// and rely on the endpoint's own protections.
func (s *Server) peerAllowed(peer PeerIdentity) (allowed bool, reason string) {
	if !peercred.Supported {
		return true, ""
	}
	if !peer.OK {
		return false, "peer credentials unavailable"
	}
	allowedUID := os.Getuid()
	if s.opts.AllowedUID != nil {
		allowedUID = *s.opts.AllowedUID
	}
	if int(peer.UID) != allowedUID {
		return false, fmt.Sprintf("peer uid %d is not allowed", peer.UID)
	}
	return true, ""
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic("ipc: encoding welcome: " + err.Error())
	}
	return b
}
