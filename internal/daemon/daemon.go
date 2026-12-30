// Package daemon hosts the long-running per-user daemon (Q2, Q3, Q175,
// Q177, Q188). It owns the local IPC endpoint, client registration and
// authentication, the approval queue and graceful shutdown. Business
// services are registered on it by the application wiring; the CLI, MCP
// server and TUI are thin clients that keep no state of their own.
package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"mssh/internal/approval"
	"mssh/internal/errcode"
	"mssh/internal/ipc"
)

// Errors reported by the daemon and its stores.
var (
	ErrAlreadyRunning = errors.New("daemon: another instance is already running")
	ErrNotRunning     = errors.New("daemon: not running")
	ErrClientNotFound = errors.New("daemon: client not found")
)

// LockDir is the directory holding the single-instance lock and pid file.
func LockDir(dataDir string) string { return filepath.Join(dataDir, "run") }

// ClientRecord is a registered client. Only the SHA-256 of the token is kept.
type ClientRecord struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Kind       string    `json:"kind"` // mcp | cli | tui | repl
	Human      bool      `json:"human"`
	TokenHash  string    `json:"-"`
	CreatedAt  time.Time `json:"created_at"`
	LastSeenAt time.Time `json:"last_seen_at"`
	RevokedAt  time.Time `json:"revoked_at,omitzero"`
}

// Active reports whether the client may still connect.
func (r ClientRecord) Active() bool { return r.RevokedAt.IsZero() }

// ClientStore persists registered clients.
type ClientStore interface {
	Create(ctx context.Context, rec ClientRecord) (ClientRecord, error)
	ByTokenHash(ctx context.Context, hash string) (ClientRecord, error)
	List(ctx context.Context) ([]ClientRecord, error)
	Revoke(ctx context.Context, id string, at time.Time) error
	Touch(ctx context.Context, id string, at time.Time) error
}

// MemoryClientStore is an in-memory ClientStore (tests, portable mode).
type MemoryClientStore struct {
	mu     sync.Mutex
	byID   map[string]ClientRecord
	byHash map[string]string
}

// NewMemoryClientStore returns an empty store.
func NewMemoryClientStore() *MemoryClientStore {
	return &MemoryClientStore{byID: map[string]ClientRecord{}, byHash: map[string]string{}}
}

// Create stores a record; the token hash must be unique.
func (m *MemoryClientStore) Create(_ context.Context, rec ClientRecord) (ClientRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec.ID == "" {
		return ClientRecord{}, errors.New("daemon: client id required")
	}
	if _, dup := m.byID[rec.ID]; dup {
		return ClientRecord{}, errors.New("daemon: duplicate client")
	}
	if other, dup := m.byHash[rec.TokenHash]; dup && m.byID[other].Active() {
		return ClientRecord{}, errors.New("daemon: duplicate token")
	}
	m.byID[rec.ID] = rec
	m.byHash[rec.TokenHash] = rec.ID
	return rec, nil
}

// ByTokenHash finds the active client owning a token digest.
func (m *MemoryClientStore) ByTokenHash(_ context.Context, hash string) (ClientRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.byHash[hash]
	if !ok {
		return ClientRecord{}, ErrClientNotFound
	}
	rec := m.byID[id]
	if !rec.Active() {
		return ClientRecord{}, fmt.Errorf("%w: client revoked", ErrClientNotFound)
	}
	return rec, nil
}

// List returns every record ordered by creation time.
func (m *MemoryClientStore) List(_ context.Context) ([]ClientRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ClientRecord, 0, len(m.byID))
	for _, r := range m.byID {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out, nil
}

// Revoke marks a client revoked.
func (m *MemoryClientStore) Revoke(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.byID[id]
	if !ok {
		return ErrClientNotFound
	}
	r.RevokedAt = at
	m.byID[id] = r
	return nil
}

// Touch records activity.
func (m *MemoryClientStore) Touch(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.byID[id]
	if !ok {
		return ErrClientNotFound
	}
	r.LastSeenAt = at
	m.byID[id] = r
	return nil
}

// Options configures a daemon.
type Options struct {
	DataDir    string
	SocketPath string // default <DataDir>/run/mssh.sock
	Version    string
	Logger     *slog.Logger
	Clients    ClientStore
	// VerifyHuman is a trusted, daemon-side proof for this request only.
	// A nil hook grants no human authority, including to legacy tokens.
	VerifyHuman func(context.Context, string, bool) bool
	// Approvals is optional; approval methods are refused when nil.
	Approvals *approval.Service
	Redact    func(string) string
	// RegisterHandler adds business methods; see Router.
	Handler func(Router)
	// OnClientRevoked is called after a client is revoked and its IPC
	// sessions are closed. Its returned fields are merged into the
	// client.revoke response (Q133).
	OnClientRevoked func(ctx context.Context, rec ClientRecord) map[string]any
	// OnClientDisconnected is called when the last live IPC session of an
	// active client ends without the client being revoked or the daemon
	// stopping (Q133).
	OnClientDisconnected func(ctx context.Context, rec ClientRecord)
	// OnClientConnected is called when a new live IPC session is first
	// tracked for an authenticated client (Q133). It runs before that
	// session's request is dispatched.
	OnClientConnected func(ctx context.Context, rec ClientRecord)
	// StopGrace bounds how long shutdown waits for in-flight handlers.
	StopGrace time.Duration
}

// Router lets the application register additional IPC methods.
type Router interface {
	// Handle registers a method. HumanOnly methods refuse automation clients.
	Handle(method string, humanOnly bool, fn func(ctx context.Context, req *ipc.Request, params json.RawMessage) (any, error))
	// OnClientRevoked installs the post-revocation hook (Q133).
	OnClientRevoked(fn func(ctx context.Context, rec ClientRecord) map[string]any)
	// OnClientDisconnected installs the last-session-closed hook (Q133).
	OnClientDisconnected(fn func(ctx context.Context, rec ClientRecord))
	// OnClientConnected installs the new-session hook (Q133).
	OnClientConnected(fn func(ctx context.Context, rec ClientRecord))
}

type route struct {
	humanOnly bool
	fn        func(ctx context.Context, req *ipc.Request, params json.RawMessage) (any, error)
}

// Daemon is the running instance.
type Daemon struct {
	opts    Options
	srv     *ipc.Server
	release func()
	routes  map[string]route
	start   time.Time
	done    chan struct{}

	mu       sync.Mutex
	sessions map[string][]*ipc.Session // client id → live sessions
	closing  bool
}

// New prepares a daemon without starting it.
func New(opts Options) (*Daemon, error) {
	if opts.DataDir == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "data directory is required")
	}
	if opts.SocketPath == "" {
		opts.SocketPath = SocketPath(opts.DataDir)
	}
	if opts.Logger == nil {
		opts.Logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	}
	if opts.Clients == nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "client store is required")
	}
	if opts.StopGrace <= 0 {
		opts.StopGrace = 5 * time.Second
	}
	d := &Daemon{opts: opts, routes: map[string]route{}, done: make(chan struct{}), sessions: map[string][]*ipc.Session{}}
	d.route("ping", false, d.handlePing)
	d.route("daemon.status", false, d.handleStatus)
	d.route("daemon.stop", true, d.handleStop)
	d.route("client.register", false, d.handleRegister)
	d.route("client.list", true, d.handleClientList)
	d.route("client.revoke", true, d.handleRevoke)
	d.route("approval.request", false, d.handleApprovalRequest)
	d.route("approval.list", false, d.handleApprovalList)
	d.route("approval.get", false, d.handleApprovalGet)
	d.route("approval.decide", true, d.handleApprovalDecide)
	d.route("approval.revoke", true, d.handleApprovalRevoke)
	d.route("approval.cancel", false, d.handleApprovalCancel)
	d.route("approval.wait", false, d.handleApprovalWait)
	d.route("approval.consume", false, d.handleApprovalConsume)
	if opts.Handler != nil {
		opts.Handler(d)
	}
	return d, nil
}

// OnClientRevoked implements Router.
func (d *Daemon) OnClientRevoked(fn func(ctx context.Context, rec ClientRecord) map[string]any) {
	d.opts.OnClientRevoked = fn
}

// OnClientDisconnected implements Router.
func (d *Daemon) OnClientDisconnected(fn func(ctx context.Context, rec ClientRecord)) {
	d.opts.OnClientDisconnected = fn
}

// OnClientConnected implements Router.
func (d *Daemon) OnClientConnected(fn func(ctx context.Context, rec ClientRecord)) {
	d.opts.OnClientConnected = fn
}

// Handle implements Router.
func (d *Daemon) Handle(method string, humanOnly bool, fn func(ctx context.Context, req *ipc.Request, params json.RawMessage) (any, error)) {
	d.route(method, humanOnly, fn)
}

func (d *Daemon) route(method string, humanOnly bool, fn func(ctx context.Context, req *ipc.Request, params json.RawMessage) (any, error)) {
	d.routes[method] = route{humanOnly: humanOnly, fn: fn}
}

// Start acquires the single-instance lock, binds the socket and serves
// until Stop or ctx ends.
func (d *Daemon) Start(ctx context.Context) error {
	if err := os.MkdirAll(LockDir(d.opts.DataDir), 0o700); err != nil {
		return errcode.Wrap(errcode.CodeInternal, err.Error(), err)
	}
	release, err := ipc.AcquireSingleInstance(LockDir(d.opts.DataDir))
	if err != nil {
		if errors.Is(err, ipc.ErrAlreadyRunning) {
			return fmt.Errorf("daemon: already running for %s: %w", d.opts.DataDir, ErrAlreadyRunning)
		}
		return errcode.Wrap(errcode.CodeInternal, err.Error(), err)
	}
	d.release = release
	d.start = time.Now()
	d.srv = ipc.NewServer(ipc.ServerOptions{
		Path:          d.opts.SocketPath,
		Authenticator: &authenticator{d: d},
		Handler:       ipc.HandlerFunc(d.handle),
		Logger:        d.opts.Logger,
		AllowedUID:    nil, // own uid only
		Redact:        d.opts.Redact,
		CloseGrace:    d.opts.StopGrace,
		ServerVersion: d.opts.Version,
		Features:      []string{"register", "approval"},
	})
	if err := d.srv.Listen(); err != nil {
		release()
		d.release = nil
		if errors.Is(err, ipc.ErrAlreadyRunning) {
			return fmt.Errorf("daemon: already running for %s: %w", d.opts.DataDir, ErrAlreadyRunning)
		}
		return errcode.Wrap(errcode.CodeInternal, err.Error(), err)
	}
	errCh := make(chan error, 1)
	go func() { errCh <- d.srv.Serve(ctx) }()
	go func() {
		select {
		case err := <-errCh:
			d.shutdown(err)
		case <-ctx.Done():
			d.shutdown(ctx.Err())
		}
	}()
	return nil
}

// Addr returns the socket path.
func (d *Daemon) Addr() string { return d.opts.SocketPath }

// Clients returns the client store that authenticates IPC sessions.
func (d *Daemon) Clients() ClientStore { return d.opts.Clients }

// Info describes the running daemon for status reporting.
type Info struct {
	PID        int
	Version    string
	InstanceID string
	// StartedAt is zero until Start.
	StartedAt time.Time
	Socket    string
	DataDir   string
}

// Info returns the daemon's runtime identity. It is safe to call before
// Start; InstanceID and StartedAt are zero then.
func (d *Daemon) Info() Info {
	info := Info{PID: os.Getpid(), Version: d.opts.Version, StartedAt: d.start, Socket: d.opts.SocketPath, DataDir: d.opts.DataDir}
	if d.srv != nil {
		info.InstanceID = d.srv.InstanceID()
	}
	return info
}

// Done closes when the daemon has stopped.
func (d *Daemon) Done() <-chan struct{} { return d.done }

// Stop shuts the daemon down gracefully.
func (d *Daemon) Stop(ctx context.Context) error {
	d.shutdown(nil)
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (d *Daemon) shutdown(cause error) {
	d.mu.Lock()
	if d.closing {
		d.mu.Unlock()
		return
	}
	d.closing = true
	d.mu.Unlock()
	if d.srv != nil {
		_ = d.srv.Close()
	}
	if d.release != nil {
		d.release()
	}
	_ = os.Remove(d.opts.SocketPath)
	if cause != nil && !errors.Is(cause, context.Canceled) {
		d.opts.Logger.Info("daemon stopped", "reason", cause.Error())
	}
	close(d.done)
}

// EnsureRunning dials the daemon for dataDir and starts it through spawn
// when it is not running (Q175). Concurrent starters coordinate through the
// single-instance lock; a loser whose daemon finds the socket taken exits
// and the starter simply connects to the winner.
func EnsureRunning(ctx context.Context, dataDir string, spawn func(ctx context.Context) error, timeout time.Duration) error {
	path := SocketPath(dataDir)
	deadline := time.Now().Add(timeout)
	for {
		c, err := ipc.Dial(ctx, path, ipc.Hello{Protocol: ipc.ProtocolVersion, ClientVersion: "ensure"}, ipc.DialOptions{Timeout: time.Second})
		if err == nil {
			_ = c.Close()
			return nil
		}
		release, lerr := ipc.AcquireSingleInstance(LockDir(dataDir))
		if lerr == nil {
			// We won the lock: nobody is running or starting. Release
			// before spawning so the child can take it.
			release()
			if serr := ctx.Err(); serr != nil {
				return serr
			}
			if serr := spawn(ctx); serr != nil {
				return serr
			}
		} else if !errors.Is(lerr, ipc.ErrAlreadyRunning) {
			return lerr
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("daemon did not come up within %s at %s: %w", timeout, path, ErrNotRunning)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// ---- authentication ----

type authenticator struct{ d *Daemon }

func (a *authenticator) Authenticate(ctx context.Context, hello ipc.Hello, _ ipc.PeerIdentity) (ipc.Welcome, error) {
	d := a.d
	if hello.ClientID == "" {
		if hello.Token != "" {
			return ipc.Welcome{}, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "token without client id"}
		}
		return ipc.Welcome{Protocol: ipc.ProtocolVersion, ServerVersion: d.opts.Version, Features: []string{"control"}}, nil
	}
	if hello.Token == "" {
		return ipc.Welcome{}, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "token required"}
	}
	sum := sha256.Sum256([]byte(hello.Token))
	rec, err := d.opts.Clients.ByTokenHash(ctx, hex.EncodeToString(sum[:]))
	if err != nil || rec.ID != hello.ClientID {
		// A valid token only authenticates the client it was issued to.
		return ipc.Welcome{}, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "unknown client or invalid token"}
	}
	_ = d.opts.Clients.Touch(ctx, rec.ID, time.Now())
	return ipc.Welcome{Protocol: ipc.ProtocolVersion, ServerVersion: d.opts.Version, Features: []string{"client", "automation"}}, nil
}

// SessionInfo describes the authenticated peer of a request.
type SessionInfo struct {
	Client ClientRecord
	// Control is true for the unauthenticated registration channel.
	Control bool
}

// sessionInfo resolves the client behind an IPC session.
func (d *Daemon) sessionInfo(req *ipc.Request) SessionInfo {
	hello := req.Session.Hello()
	if hello.ClientID == "" {
		return SessionInfo{Control: true}
	}
	sum := sha256.Sum256([]byte(hello.Token))
	rec, err := d.opts.Clients.ByTokenHash(context.Background(), hex.EncodeToString(sum[:]))
	if err != nil {
		return SessionInfo{}
	}
	rec.Human = false
	return SessionInfo{Client: rec}
}

// Client resolves the authenticated client record behind an IPC session. The
// unauthenticated registration channel has no client.
func (d *Daemon) Client(req *ipc.Request) (ClientRecord, bool) {
	info := d.sessionInfo(req)
	if info.Control || info.Client.ID == "" {
		return ClientRecord{}, false
	}
	return info.Client, true
}

func forceRequest(req *ipc.Request) bool {
	if req.Method != "handover.request" {
		return false
	}
	var p struct{ Mode string }
	return json.Unmarshal(req.Params, &p) == nil && p.Mode == "force"
}

func operatorLabel(req *ipc.Request) string {
	var p struct {
		ID        string
		Approve   bool
		SessionID string `json:"session_id"`
	}
	if json.Unmarshal(req.Params, &p) != nil {
		return req.Method
	}
	switch req.Method {
	case "approval.decide":
		if p.Approve {
			return "approval.approve " + p.ID
		}
		return "approval.deny " + p.ID
	case "approval.revoke", "client.revoke", "client.pause", "client.resume":
		return req.Method + " " + p.ID
	case "handover.request":
		return "handover.force " + p.SessionID
	}
	return req.Method
}

type humanProofKey struct{}

// RequestClient binds a successful operator interaction only to the current request.
func (d *Daemon) RequestClient(ctx context.Context, req *ipc.Request) (ClientRecord, bool) {
	rec, ok := d.Client(req)
	proof, _ := ctx.Value(humanProofKey{}).(*ipc.Request)
	rec.Human = ok && proof == req
	return rec, ok
}

func (d *Daemon) handle(ctx context.Context, req *ipc.Request) (any, error) {
	r, ok := d.routes[req.Method]
	if !ok {
		return nil, &ipc.Error{Code: ipc.CodeMethodNotFound, Message: "unknown method " + req.Method}
	}
	info := d.sessionInfo(req)
	if info.Control {
		if req.Method != "client.register" && req.Method != "ping" {
			return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "registration required"}
		}
	} else {
		if info.Client.ID == "" {
			return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "client is no longer active"}
		}
		if d.track(req.Session, info.Client.ID) {
			if d.opts.OnClientConnected != nil {
				d.opts.OnClientConnected(ctx, info.Client)
			}
			go d.watchSession(req.Session, info.Client.ID)
		}
		switch info.Client.Kind {
		case "cli", "tui", "repl":
			if d.opts.VerifyHuman != nil && d.opts.VerifyHuman(ctx, operatorLabel(req), r.humanOnly || forceRequest(req)) && ctx.Err() == nil {
				if current, ok := d.Client(req); !ok || current.ID != info.Client.ID {
					return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "client revoked during verification"}
				}
				ctx = context.WithValue(ctx, humanProofKey{}, req)
				info.Client.Human = true
			}
		}
		if r.humanOnly && !info.Client.Human {
			return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "method requires a human client"}
		}
	}
	return r.fn(ctx, req, req.Params)
}

func (d *Daemon) track(s *ipc.Session, clientID string) bool {
	if clientID == "" {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closing {
		return false
	}
	for _, x := range d.sessions[clientID] {
		if x == s {
			return false
		}
	}
	d.sessions[clientID] = append(d.sessions[clientID], s)
	return true
}

// watchSession waits for one tracked IPC session to end. When it was the
// client's last live session, and the client was neither revoked nor the
// daemon stopped, it invokes OnClientDisconnected.
func (d *Daemon) watchSession(s *ipc.Session, clientID string) {
	<-s.Done()
	d.mu.Lock()
	closing := d.closing
	list := d.sessions[clientID]
	remaining := make([]*ipc.Session, 0, len(list))
	found := false
	for _, x := range list {
		if x == s {
			found = true
			continue
		}
		remaining = append(remaining, x)
	}
	if found {
		if len(remaining) == 0 {
			delete(d.sessions, clientID)
		} else {
			d.sessions[clientID] = remaining
		}
	}
	d.mu.Unlock()
	if !found || closing {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	rec, err := d.clientByID(ctx, clientID)
	if err != nil || !rec.Active() {
		return
	}
	if d.opts.OnClientDisconnected != nil {
		d.opts.OnClientDisconnected(ctx, rec)
	}
	// A new session may have started between removing the old session and
	// running the disconnect hook. Its own connect hook could have run before
	// the automatic pause landed, so re-check and clear an automatic pause
	// if the client is live again.
	if d.hasLiveSession(clientID) && d.opts.OnClientConnected != nil {
		d.opts.OnClientConnected(ctx, rec)
	}
}

// hasLiveSession reports whether any tracked IPC session remains for id.
func (d *Daemon) hasLiveSession(clientID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.sessions[clientID]) > 0
}

// clientByID resolves a client record through the store's List method.
func (d *Daemon) clientByID(ctx context.Context, id string) (ClientRecord, error) {
	list, err := d.opts.Clients.List(ctx)
	if err != nil {
		return ClientRecord{}, err
	}
	for _, rec := range list {
		if rec.ID == id {
			return rec, nil
		}
	}
	return ClientRecord{}, errcode.New(errcode.CodeNotFound, fmt.Sprintf("client %q not found", id))
}

func (d *Daemon) closeSessions(clientID string) {
	d.mu.Lock()
	list := d.sessions[clientID]
	delete(d.sessions, clientID)
	d.mu.Unlock()
	for _, s := range list {
		_ = s.Close()
	}
}

// ---- methods ----

func decodeParams(params json.RawMessage, v any) error {
	if len(params) == 0 || string(params) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(params))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return &ipc.Error{Code: ipc.CodeInvalidParams, Message: "invalid parameters: " + err.Error()}
	}
	return nil
}

func (d *Daemon) handlePing(_ context.Context, _ *ipc.Request, _ json.RawMessage) (any, error) {
	return map[string]any{"pong": true, "instance_id": d.srv.InstanceID()}, nil
}

func (d *Daemon) handleStatus(_ context.Context, _ *ipc.Request, _ json.RawMessage) (any, error) {
	clients, _ := d.opts.Clients.List(context.Background())
	active := 0
	for _, c := range clients {
		if c.Active() {
			active++
		}
	}
	return map[string]any{
		"pid":         os.Getpid(),
		"version":     d.opts.Version,
		"instance_id": d.srv.InstanceID(),
		"started_at":  d.start.UTC().Format(time.RFC3339),
		"uptime_sec":  int64(time.Since(d.start) / time.Second),
		"socket":      d.opts.SocketPath,
		"data_dir":    d.opts.DataDir,
		"clients":     active,
	}, nil
}

func (d *Daemon) handleStop(_ context.Context, req *ipc.Request, _ json.RawMessage) (any, error) {
	// Reply first, then tear down: shutdown closes every IPC session, so
	// closing before the response frame is written would race the client's
	// read of the daemon.stop reply. AfterResponse runs once the frame has
	// been handed to the transport.
	req.AfterResponse(func() { go d.shutdown(nil) })
	return map[string]any{"stopping": true}, nil
}

type registerParams struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Human bool   `json:"human"`
}

func (p registerParams) validate() error {
	switch p.Kind {
	case "mcp", "cli", "tui", "repl":
	default:
		return fmt.Errorf("kind must be one of mcp, cli, tui, repl")
	}
	if strings.TrimSpace(p.Name) == "" || len(p.Name) > 64 {
		return fmt.Errorf("name must be 1-64 characters")
	}
	return nil
}

// handleRegister issues a new client identity and its one-time token. The
// caller is the local user (peer identity verified by the transport).
func (d *Daemon) handleRegister(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	if !d.sessionInfo(req).Control {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "registration only available on the control channel"}
	}
	var p registerParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if err := p.validate(); err != nil {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
	}
	// Reject registering a duplicate active client name so same-UID callers
	// cannot spoof another active client's policy/approval/session identity (SEC-3).
	if existing, err := d.opts.Clients.List(ctx); err == nil {
		for _, rec := range existing {
			if rec.Active() && rec.Name == p.Name {
				return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "client name is already registered"}
			}
		}
	}
	token, err := newToken()
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(token))
	rec, err := d.opts.Clients.Create(ctx, ClientRecord{
		ID: newID(), Name: p.Name, Kind: p.Kind, Human: false,
		TokenHash: hex.EncodeToString(sum[:]), CreatedAt: time.Now(), LastSeenAt: time.Now(),
	})
	if err != nil {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
	}
	d.opts.Logger.Info("client registered", "client", rec.ID, "name", rec.Name, "kind", rec.Kind, "human", rec.Human)
	return map[string]any{"client_id": rec.ID, "token": token}, nil
}

func (d *Daemon) handleClientList(_ context.Context, _ *ipc.Request, _ json.RawMessage) (any, error) {
	list, err := d.opts.Clients.List(context.Background())
	if err != nil {
		return nil, err
	}
	return list, nil
}

func (d *Daemon) handleRevoke(ctx context.Context, _ *ipc.Request, raw json.RawMessage) (any, error) {
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	if p.ID == "" {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: "id required"}
	}
	var rec ClientRecord
	if list, err := d.opts.Clients.List(ctx); err == nil {
		for _, c := range list {
			if c.ID == p.ID {
				rec = c
				break
			}
		}
	}
	now := time.Now()
	if err := d.opts.Clients.Revoke(ctx, p.ID, now); err != nil {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
	}
	d.closeSessions(p.ID)
	d.opts.Logger.Info("client revoked", "client", p.ID)
	out := map[string]any{"id": p.ID, "revoked_at": now.UTC().Format(time.RFC3339)}
	if d.opts.OnClientRevoked != nil {
		if rec.Name == "" {
			rec.ID = p.ID
		}
		for k, v := range d.opts.OnClientRevoked(ctx, rec) {
			out[k] = v
		}
	}
	return out, nil
}

// ApprovalItem is the wire form of an approval item.
type ApprovalItem struct {
	ID             string `json:"id"`
	Requester      string `json:"requester"`
	Action         string `json:"action"`
	Subject        string `json:"subject"`
	Reason         string `json:"reason,omitempty"`
	Scope          string `json:"scope"`
	PlanHash       string `json:"plan_hash,omitempty"`
	Status         string `json:"status"`
	CreatedAt      string `json:"created_at"`
	DecidedAt      string `json:"decided_at,omitzero"`
	ExpiresAt      string `json:"expires_at"`
	UsedAt         string `json:"used_at,omitzero"`
	Approver       string `json:"approver,omitzero"`
	DecisionReason string `json:"decision_reason,omitzero"`
}

func fromItem(it approval.Item) ApprovalItem {
	f := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339Nano)
	}
	return ApprovalItem{
		ID: it.ID, Requester: it.Requester, Action: it.Action, Subject: it.Subject, Reason: it.Reason,
		Scope: string(it.Scope), PlanHash: it.PlanHash, Status: string(it.Status),
		CreatedAt: f(it.CreatedAt), DecidedAt: f(it.DecidedAt), ExpiresAt: f(it.ExpiresAt), UsedAt: f(it.UsedAt),
		Approver: it.Approver, DecisionReason: it.DecisionReason,
	}
}

func (d *Daemon) approvals() (*approval.Service, error) {
	if d.opts.Approvals == nil {
		return nil, &ipc.Error{Code: ipc.CodeInternal, Message: "approval queue not configured"}
	}
	return d.opts.Approvals, nil
}

type approvalRequestParams struct {
	Action     string `json:"action"`
	Subject    string `json:"subject"`
	Reason     string `json:"reason"`
	Scope      string `json:"scope"`
	PlanHash   string `json:"plan_hash"`
	TTLSeconds int    `json:"ttl_seconds"`
}

func (d *Daemon) handleApprovalRequest(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p approvalRequestParams
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	info := d.sessionInfo(req)
	it, err := svc.Request(ctx, approval.Request{
		Requester: info.Client.ID, Action: p.Action, Subject: p.Subject, Reason: p.Reason,
		Scope: approval.Scope(p.Scope), PlanHash: p.PlanHash, TTL: time.Duration(p.TTLSeconds) * time.Second,
	})
	if err != nil {
		return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
	}
	return fromItem(it), nil
}

func canAccessApproval(client ClientRecord, it approval.Item) bool {
	if client.Human {
		return true
	}
	return it.Requester == client.ID || it.Requester == client.Name
}

func (d *Daemon) handleApprovalList(ctx context.Context, req *ipc.Request, _ json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	client, _ := d.RequestClient(ctx, req)
	items, err := svc.Pending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ApprovalItem, 0, len(items))
	for _, it := range items {
		if !canAccessApproval(client, it) {
			continue
		}
		out = append(out, fromItem(it))
	}
	return out, nil
}

func (d *Daemon) handleApprovalGet(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	it, err := svc.Get(ctx, p.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	client, _ := d.RequestClient(ctx, req)
	if !canAccessApproval(client, it) {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "approval belongs to another client"}
	}
	return fromItem(it), nil
}

func notFoundOrInternal(err error) error {
	if errors.Is(err, ErrClientNotFound) || errors.Is(err, approval.ErrNotFound) {
		return &ipc.Error{Code: ipc.CodeInvalidParams, Message: "no such approval"}
	}
	return &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
}

func (d *Daemon) handleApprovalDecide(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID      string `json:"id"`
		Approve bool   `json:"approve"`
		Reason  string `json:"reason"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	client, ok := d.RequestClient(ctx, req)
	if !ok || !client.Human {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "operator verification required"}
	}
	item, err := svc.Get(ctx, p.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	if item.Requester == client.ID || item.Requester == client.Name {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "cannot decide own approval"}
	}
	it, err := svc.Decide(ctx, p.ID, approval.Approver{ID: client.ID, Human: client.Human}, p.Approve, p.Reason)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	return fromItem(it), nil
}

func (d *Daemon) handleApprovalRevoke(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	client, _ := d.RequestClient(ctx, req)
	it, err := svc.Revoke(ctx, p.ID, approval.Approver{ID: client.ID, Human: client.Human}, p.Reason)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	return fromItem(it), nil
}

func (d *Daemon) handleApprovalCancel(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	info := d.sessionInfo(req)
	it, err := svc.Cancel(ctx, p.ID, info.Client.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	return fromItem(it), nil
}

func (d *Daemon) handleApprovalWait(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID string `json:"id"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	existing, err := svc.Get(ctx, p.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	client, _ := d.RequestClient(ctx, req)
	if !canAccessApproval(client, existing) {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "approval belongs to another client"}
	}
	it, err := svc.Wait(ctx, p.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	return fromItem(it), nil
}

func (d *Daemon) handleApprovalConsume(ctx context.Context, req *ipc.Request, raw json.RawMessage) (any, error) {
	svc, err := d.approvals()
	if err != nil {
		return nil, err
	}
	var p struct {
		ID       string `json:"id"`
		PlanHash string `json:"plan_hash"`
	}
	if err := decodeParams(raw, &p); err != nil {
		return nil, err
	}
	existing, err := svc.Get(ctx, p.ID)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	client, _ := d.RequestClient(ctx, req)
	if !canAccessApproval(client, existing) {
		return nil, &ipc.Error{Code: ipc.CodeUnauthorized, Message: "approval belongs to another client"}
	}
	it, err := svc.Consume(ctx, p.ID, p.PlanHash)
	if err != nil {
		return nil, notFoundOrInternal(err)
	}
	return fromItem(it), nil
}

func newToken() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errcode.Wrap(errcode.CodeInternal, err.Error(), err)
	}
	return hex.EncodeToString(b[:]), nil
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Compile-time check that the daemon implements the IPC authenticator.
var _ ipc.Authenticator = (*authenticator)(nil)
