// Package session owns persistent interactive sessions on behalf of
// clients: the daemon holds the connection, clients attach and detach
// without affecting the session (Q3, Q21–Q24), every write goes through the
// single-writer lease, layer changes are verified against the live
// identity (Q19, Q234) and reconnects verify what they restore (Q26).
package session

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/lease"
	"mssh/internal/policy"
	"mssh/internal/sshx"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

// Status is the lifecycle state of a session.
type Status string

// Session states.
const (
	StatusConnecting   Status = "connecting"
	StatusReady        Status = "ready"
	StatusReconnecting Status = "reconnecting"
	StatusInterrupted  Status = "interrupted" // daemon restarted; connection not restored
	StatusClosed       Status = "closed"
)

// Layer is one verified login layer of a session (Q19, Q234).
type Layer struct {
	Index         int       `json:"index"`
	Kind          string    `json:"kind"` // ssh | su | sudo
	User          string    `json:"user"`
	Host          string    `json:"host"`
	Cwd           string    `json:"cwd"`
	IdentityKnown bool      `json:"identity_known"`
	VerifiedAt    time.Time `json:"verified_at"`
}

// Record is the persisted view of a session. It never contains secrets or
// terminal output.
type Record struct {
	ID          ID                `json:"id"`
	Name        string            `json:"name,omitempty"`
	Purpose     string            `json:"purpose,omitempty"`
	Tags        map[string]string `json:"tags,omitempty"`
	Spec        string            `json:"spec"`
	Host        string            `json:"host,omitempty"`
	Address     string            `json:"address,omitempty"`
	Client      string            `json:"client"`
	Call        host.Call         `json:"call"`
	Layers      []Layer           `json:"layers,omitempty"`
	Status      Status            `json:"status"`
	CreatedAt   time.Time         `json:"created_at"`
	LastActive  time.Time         `json:"last_active"`
	Pinned      bool              `json:"pinned,omitempty"`
	ExpiresAt   time.Time         `json:"expires_at,omitempty"`
	TmuxMode    string            `json:"tmux_mode,omitempty"`
	TmuxSession string            `json:"tmux_session,omitempty"`
	Encoding    string            `json:"encoding,omitempty"`
	CloseReason string            `json:"close_reason,omitempty"`
}

// ID identifies a session.
type ID string

// PrepareFunc runs login steps on a freshly opened shell and returns the
// layers beyond the base layer. The login package provides the production
// implementation.
type PrepareFunc func(ctx context.Context, sh *termx.Shell, target host.Target) ([]Layer, error)

// SecretResolver resolves a credential for a login step.
type SecretResolver interface {
	Resolve(ctx context.Context, target host.Target, req cred.Request) ([]byte, error)
}

// PrivilegeApprover decides whether a privilege change inside a session may
// proceed (Q133). nil means the policy engine already allowed it.
type PrivilegeApprover func(ctx context.Context, s *Session, req EnterRequest) error

// Options configures a Manager.
type Options struct {
	Connect          *connect.Service
	Creds            SecretResolver
	Store            RecordStore
	Limits           config.Limits
	Settings         config.SessionSettings
	Timeout          time.Duration // dial/open timeout
	Now              func() time.Time
	Logger           *slog.Logger
	Poll             time.Duration // health/reclaim poll interval; 0 = manual only
	ApprovePrivilege PrivilegeApprover
	TmuxPath         string // PATH searched for a local tmux binary (tests); empty = daemon PATH

	// Control lease and handover timings (0 = defaults).
	LeaseTTL         time.Duration
	TakeoverQueueTTL time.Duration
	TransferTTL      time.Duration
	// Redact masks secrets in summaries handed to other clients; nil keeps
	// text as-is (the daemon installs the central redactor).
	Redact func(string) string
}

// Defaults for control timing.
const (
	DefaultLeaseTTL         = 30 * time.Second
	DefaultTakeoverQueueTTL = 2 * time.Minute
	DefaultTransferTTL      = 2 * time.Minute
)

// OpenRequest describes a session to open.
type OpenRequest struct {
	Spec       string // target spec (host name, alias, user@ip, ...)
	Call       host.Call
	Client     string // client id that owns the session
	ClientInfo policy.ClientInfo
	Name       string
	Purpose    string
	Tags       map[string]string
	Pinned     bool
	TTL        time.Duration // authorisation deadline; 0 = none
	Prepare    PrepareFunc
	Encoding   string
	Tmux       string // off | auto | required; empty = Settings.Tmux
	TmuxPath   string // PATH searched for tmux; empty = Manager option / daemon PATH
}

// AttachOptions configures an attachment.
type AttachOptions struct {
	Viewer string
	Write  bool
	// Info identifies the attaching client for the isolation check (Q33,
	// Q34). A zero Info is treated as a non-human client named Viewer.
	Info policy.ClientInfo
}

// Attachment is a client's view of a session.
type Attachment struct {
	Session *Session
	Viewer  *Viewer
	Lease   *lease.Lease
}

// Detach releases the attachment; the session keeps running.
func (a *Attachment) Detach() {
	if a == nil {
		return
	}
	a.Viewer.Detach()
	a.Session.mu.Lock()
	a.Session.viewers--
	a.Session.mu.Unlock()
}

// Write sends input to the session on behalf of the lease holder. A
// lease that expired or was taken over is reported as SESSION_TAKEN_OVER;
// a lease held by someone else as PERMISSION_DENIED.
func (a *Attachment) Write(b []byte) error {
	return a.write(b, false)
}

// ReconnectReport separates the levels a reconnect restored (Q235).
type ReconnectReport struct {
	Reconnected     bool      `json:"reconnected"`
	ContextRestored bool      `json:"context_restored"`
	Reattached      bool      `json:"reattached"`
	At              time.Time `json:"at"`
	Detail          string    `json:"detail,omitempty"`
}

// EnterRequest describes a layer change performed inside the session.
type EnterRequest struct {
	Kind          string // su | sudo
	User          string
	CredentialRef string // credential reference bound to the target user and stage
}

// Filter selects sessions in List.
type Filter struct {
	Client string
	Host   string
	Status Status
}

// Errors.
var (
	ErrNotFound        = errors.New("session: not found")
	ErrDuplicateName   = errors.New("session: a session with this name already exists on the host")
	ErrLimit           = errors.New("session: session limit reached")
	ErrClosed          = errors.New("session: closed")
	ErrNotReady        = errors.New("session: session is not ready for this operation")
	ErrVerification    = errors.New("session: identity verification failed")
	ErrCredential      = errors.New("session: credential could not be resolved")
	ErrPrivilegeDenied = errors.New("session: privilege change was not approved")
	ErrWritePaused     = errors.New("session: writes are paused until the identity is verified")
)

// Session is one persistent interactive session.
type Session struct {
	ID ID

	// Fields below are a snapshot for display; use Snapshot for a copy.
	Name        string
	Purpose     string
	Tags        map[string]string
	status      Status
	layers      []Layer
	lostLayers  []Layer
	tmuxSession string
	closeReason string

	mu       sync.Mutex
	rec      Record
	call     host.Call
	info     policy.ClientInfo
	holder   *Holder
	conn     *connect.Connection
	closed   chan struct{} // closed by closeWith
	leases   *lease.Manager
	viewers  int
	active   int  // commands in flight
	paused   bool // identity unknown after a layer change
	encoding string
	tmuxMode string
	m        *Manager

	// File jobs cannot outlive their original connection or login layer.
	loginRevision uint64
	changingLayer int

	// Control handover bookkeeping (see handover.go).
	requests []*ControlRequest
	reports  []*HandoverReport
	transfer *HandoverReport // pending or accepted transfer under review
}

// Manager owns every session of one daemon.
type Manager struct {
	opts      Options
	mu        sync.Mutex
	sess      map[ID]*Session
	stop      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	transferAuth TransferAuthorizer
}

// NewManager creates a manager. Call Close to end every session.
func NewManager(opts Options) *Manager {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	m := &Manager{opts: opts, sess: map[ID]*Session{}, stop: make(chan struct{})}
	if opts.Poll > 0 {
		m.wg.Add(1)
		go m.loop()
	}
	return m
}

func newID() ID {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ID(fmt.Sprintf("s-%d", time.Now().UnixNano()))
	}
	return ID("s-" + hex.EncodeToString(b[:]))
}

func copyTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// Open dials the target, opens a shell, runs the optional login steps and
// registers the session.
func (m *Manager) Open(ctx context.Context, req OpenRequest) (*Session, error) {
	if m.opts.Connect == nil {
		return nil, errors.New("session: Connect service is required")
	}
	if req.TTL < 0 {
		return nil, errcode.Wrap(errcode.CodeInvalidArgument, "ttl must not be negative", nil)
	}
	m.mu.Lock()
	if err := m.checkClientLimit(req.Client); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.mu.Unlock()

	conn, err := m.opts.Connect.Dial(ctx, req.Spec, req.Call, req.ClientInfo)
	if err != nil {
		return nil, err
	}
	target := conn.Target
	now := m.opts.Now()
	tmuxMode := firstNonEmpty(req.Tmux, m.opts.Settings.Tmux, config.TmuxOff)
	s := &Session{
		ID: newID(), m: m, conn: conn, call: req.Call,
		leases:   lease.NewManager(30 * time.Second),
		encoding: req.Encoding, tmuxMode: tmuxMode,
		Name: strings.TrimSpace(req.Name), Purpose: req.Purpose, Tags: copyTags(req.Tags),
	}
	s.rec = Record{
		ID: s.ID, Name: s.Name, Purpose: req.Purpose, Tags: s.Tags, Spec: req.Spec,
		Host: target.Name, Address: target.Address, Client: req.Client,
		Call:   req.Call,
		Status: StatusConnecting, CreatedAt: now, LastActive: now, Pinned: req.Pinned,
		TmuxMode: tmuxMode, Encoding: req.Encoding,
	}
	if req.TTL > 0 {
		s.rec.ExpiresAt = now.Add(req.TTL)
	}
	s.status = StatusConnecting

	s.info = req.ClientInfo
	m.mu.Lock()
	// Re-check under the lock now that the host is known.
	if err := m.checkHostLimits(s, req.Client); err != nil {
		m.mu.Unlock()
		_ = conn.Close()
		return nil, err
	}
	m.sess[s.ID] = s
	m.mu.Unlock()

	if err := s.setup(ctx, req); err != nil {
		s.closeWith("open failed: " + err.Error())
		m.remove(s)
		return nil, err
	}
	s.mu.Lock()
	s.status = StatusReady
	s.rec.Status = StatusReady
	s.rec.Layers = s.layers
	s.rec.LastActive = m.opts.Now()
	s.mu.Unlock()
	m.persist(s)
	return s, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func (m *Manager) checkClientLimit(client string) error {
	if m.opts.Limits.MaxSessionsPerClient <= 0 {
		return nil
	}
	n := 0
	for _, other := range m.sess {
		if other.rec.Client == client && other.rec.Status != StatusClosed {
			n++
		}
	}
	if n >= m.opts.Limits.MaxSessionsPerClient {
		return errcode.Wrap(errcode.CodeSessionBusy, fmt.Sprintf("at most %d sessions per client", m.opts.Limits.MaxSessionsPerClient), ErrLimit)
	}
	return nil
}

func (m *Manager) checkHostLimits(s *Session, _ string) error {
	perHost := 0
	for _, other := range m.sess {
		if other.rec.Status == StatusClosed {
			continue
		}
		if !sameHost(other.rec.Host, other.rec.Address, s.rec.Host, s.rec.Address) {
			continue
		}
		perHost++
		if s.Name != "" && other.rec.Name == s.Name {
			return errcode.Wrap(errcode.CodeSessionBusy, "", ErrDuplicateName)
		}
	}
	if m.opts.Limits.MaxSessionsPerHost > 0 && perHost >= m.opts.Limits.MaxSessionsPerHost {
		return errcode.Wrap(errcode.CodeSessionBusy, fmt.Sprintf("at most %d sessions per host", m.opts.Limits.MaxSessionsPerHost), ErrLimit)
	}
	return nil
}

func sameHost(h1, a1, h2, a2 string) bool {
	if h1 != "" && h1 == h2 {
		return true
	}
	return a1 != "" && a1 == a2
}

func (m *Manager) remove(s *Session) {
	m.mu.Lock()
	delete(m.sess, s.ID)
	m.mu.Unlock()
}

// setup opens the shell, applies tmux and runs the login steps.
func (s *Session) setup(ctx context.Context, req OpenRequest) error {
	if tmuxPath := firstNonEmpty(req.TmuxPath, s.m.opts.TmuxPath); tmuxPath != "" {
		if err := CheckTMUX(s.tmuxMode, tmuxPath); err != nil {
			return err
		}
	}
	holder, tmuxSession, err := s.openShell(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.holder = holder
	s.tmuxSession = tmuxSession
	s.rec.TmuxSession = tmuxSession
	s.mu.Unlock()
	s.m.watch(s, holder)

	base, err := s.verify(ctx, holder.Shell(), "")
	if err != nil {
		return err
	}
	layers := []Layer{base}
	if req.Prepare != nil {
		extra, err := req.Prepare(ctx, holder.Shell(), *s.conn.Target)
		if err != nil {
			return err
		}
		for i := range extra {
			extra[i].Index = len(layers)
			extra[i].VerifiedAt = s.m.opts.Now()
			if extra[i].Host == "" {
				extra[i].Host = s.rec.Host
			}
		}
		layers = append(layers, extra...)
	}
	s.mu.Lock()
	s.layers = layers
	s.paused = false
	s.mu.Unlock()
	return nil
}

// openShell opens an interactive shell, wrapping it in tmux when configured.
func (s *Session) openShell(ctx context.Context) (*Holder, string, error) {
	mode := s.tmuxMode
	var tmuxSession string
	if mode == config.TmuxAuto || mode == config.TmuxRequired {
		has, err := tmuxOnTarget(ctx, s.conn.Conn)
		if err != nil {
			return nil, "", err
		}
		switch {
		case has:
			tmuxSession = "mssh-" + string(s.ID)
		case mode == config.TmuxRequired:
			return nil, "", errcode.Wrap(errcode.CodeCapabilityUnavailable, "tmux is not installed on the target", ErrTMUXRequired)
		}
	}
	sh, err := termx.Open(ctx, termx.Options{Conn: s.conn.Conn, ReadyTimeout: 10 * time.Second, Logger: s.m.opts.Logger})
	if err != nil {
		return nil, "", err
	}
	if tmuxSession != "" {
		if err := startTMUX(ctx, sh, tmuxSession); err != nil {
			_ = sh.Close()
			return nil, "", err
		}
	}
	return NewHolder(sh), tmuxSession, nil
}

// tmuxOnTarget reports whether tmux is installed on the target.
func tmuxOnTarget(ctx context.Context, conn *sshx.Conn) (bool, error) {
	res, err := conn.Exec(ctx, "command -v tmux >/dev/null 2>&1", nil)
	if err != nil {
		return false, err
	}
	return res.ExitCode != nil && *res.ExitCode == 0, nil
}

// startTMUX replaces the login shell with a tmux session. new-session -A
// attaches when the session already exists, so the same call restores a
// terminal after a reconnect (Q25, Q235 L4).
func startTMUX(ctx context.Context, sh *termx.Shell, name string) error {
	if err := sh.Send([]byte("exec tmux new-session -A -s " + shellQuote(name) + "\n")); err != nil {
		return err
	}
	// Wait for tmux to take over the terminal (it switches to the
	// alternate screen) before sending anything else: input that arrives
	// while tmux is still starting its first window is lost.
	if err := sh.WaitFor(ctx, []byte("\x1b[?1049h"), 10*time.Second); err != nil {
		return errcode.Wrap(errcode.CodeCapabilityUnavailable, "tmux did not start", err)
	}
	// tmux drops control characters such as the record separator when it
	// renders a pane, so completion markers switch to a printable framing.
	sh.SetMarkerMode(termx.MarkersPrintable)
	return confirmTMUX(ctx, sh)
}

// confirmTMUX checks that the shell now runs inside tmux.
func confirmTMUX(ctx context.Context, sh *termx.Shell) error {
	return probeUntil(ctx, sh, 10*time.Second, `test -n "$TMUX" && printf 'TMUX_OK\\n'`, "TMUX_OK")
}

// probeUntil runs a harmless probe until the shell answers with the expected
// text. Right after a program takes over the terminal (tmux) the first input
// may be lost before its shell is ready, so a completion that cannot be
// established is retried rather than reported as a failure.
func probeUntil(ctx context.Context, sh *termx.Shell, timeout time.Duration, cmd, expect string) error {
	deadline := time.Now().Add(timeout)
	var last error
	for {
		res, err := sh.Run(ctx, cmd, termx.RunOptions{Timeout: 5 * time.Second})
		if err == nil && strings.Contains(res.Output, expect) {
			return nil
		}
		if err == nil {
			err = errcode.New(errcode.CodeCapabilityUnavailable, "shell did not confirm "+expect)
		}
		last = err
		if time.Now().After(deadline) || ctx.Err() != nil {
			return errcode.Wrap(errcode.CodeCapabilityUnavailable, "tmux did not start", last)
		}
		time.Sleep(300 * time.Millisecond)
	}
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// verify probes the live identity and compares it with expectedUser (any
// user when empty).
func (s *Session) verify(ctx context.Context, sh *termx.Shell, expectedUser string) (Layer, error) {
	if sh == nil {
		return Layer{}, ErrNotReady
	}
	res, err := sh.Run(ctx, "whoami; hostname; pwd", termx.RunOptions{Timeout: 10 * time.Second, StripProbeNoise: true})
	if err == nil && res.NeverStarted && ctx.Err() == nil {
		// A nested shell that just started may flush the wrapper line before
		// it runs; the recovery probe answered without a start marker. Retry
		// the idempotent identity probe once on the idle shell.
		res, err = sh.Run(ctx, "whoami; hostname; pwd", termx.RunOptions{Timeout: 10 * time.Second, StripProbeNoise: true})
	}
	if err != nil {
		return Layer{}, errcode.Wrap(errcode.CodeConnectionFailed, "identity probe failed", err)
	}
	lines := strings.Split(strings.TrimRight(res.Output, "\n"), "\n")
	if len(lines) < 3 {
		return Layer{}, errcode.Wrap(errcode.CodeResultUnknown, "identity probe returned incomplete output", ErrVerification)
	}
	l := Layer{Kind: "ssh", User: strings.TrimSpace(lines[0]), Host: strings.TrimSpace(lines[1]), Cwd: strings.TrimSpace(lines[2]), IdentityKnown: true}
	if l.User == "" {
		l.IdentityKnown = false
	}
	if expectedUser != "" && l.User != expectedUser {
		return l, errcode.Wrap(errcode.CodeResultUnknown, fmt.Sprintf("identity is %q, expected %q", l.User, expectedUser), ErrVerification)
	}
	return l, nil
}

// Shell returns the session's terminal, or nil when it has none.
func (s *Session) Shell() *termx.Shell {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.holder == nil {
		return nil
	}
	return s.holder.Shell()
}

// Status reports the current lifecycle state of the session.
func (s *Session) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

// Layers returns a copy of the verified login layers (outermost first).
func (s *Session) Layers() []Layer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Layer(nil), s.layers...)
}

// LostLayers returns the layers that could not be restored after a reconnect.
func (s *Session) LostLayers() []Layer {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Layer(nil), s.lostLayers...)
}

// TmuxSession returns the tmux session name, or "" when the session does not
// run inside tmux.
func (s *Session) TmuxSession() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tmuxSession
}

// CloseReason explains why a session is no longer ready.
func (s *Session) CloseReason() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeReason
}

// Client returns the identity of the client that owns the session.
func (s *Session) Client() policy.ClientInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info
}

// Snapshot returns a copy of the session record (never secrets).
func (s *Session) Snapshot() Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Session) snapshotLocked() Record {
	r := s.rec
	r.Name, r.Purpose, r.Tags, r.Status = s.Name, s.Purpose, s.Tags, s.status
	r.Layers = append([]Layer(nil), s.layers...)
	r.CloseReason = s.closeReason
	r.TmuxSession = s.tmuxSession
	return r
}

// CanWrite reports whether commands may be sent: the session is ready,
// connected and every live layer has a verified identity.
func (s *Session) CanWrite() bool {
	s.mu.Lock()
	h, paused, status := s.holder, s.paused, s.status
	s.mu.Unlock()
	if h == nil || paused || status != StatusReady {
		return false
	}
	select {
	case <-h.Done():
		return false
	default:
	}
	return true
}

// Run executes a command in the session and records activity.
func (s *Session) Run(ctx context.Context, cmd string, opt termx.RunOptions) (termx.RunResult, error) {
	s.mu.Lock()
	h := s.holder
	if h == nil || s.status != StatusReady {
		s.mu.Unlock()
		return termx.RunResult{}, errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	s.active++
	s.rec.LastActive = s.m.opts.Now()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.active--
		s.rec.LastActive = s.m.opts.Now()
		s.mu.Unlock()
	}()
	if !s.CanWrite() {
		return termx.RunResult{}, errcode.Wrap(errcode.CodePermissionDenied, "", ErrWritePaused)
	}
	return h.Run(ctx, cmd, opt)
}

// EnterLayer performs a su/sudo step inside the session and verifies the
// resulting identity before writes continue (Q19, Q234).
func (s *Session) EnterLayer(ctx context.Context, req EnterRequest) error {
	s.mu.Lock()
	h, status, creds := s.holder, s.status, s.m.opts.Creds
	target := *s.conn.Target
	s.mu.Unlock()
	if h == nil || status != StatusReady {
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if req.Kind != "su" && req.Kind != "sudo" {
		return errcode.Wrap(errcode.CodeInvalidArgument, "kind must be su or sudo", nil)
	}
	if req.User == "" {
		return errcode.Wrap(errcode.CodeInvalidArgument, "user is required", nil)
	}
	if s.m.opts.ApprovePrivilege != nil {
		if err := s.m.opts.ApprovePrivilege(ctx, s, req); err != nil {
			return err
		}
	}
	if creds == nil {
		return errcode.Wrap(errcode.CodeCredentialLocked, "no credential resolver", ErrCredential)
	}
	stage := req.Kind
	var secret []byte
	var err error
	if named, ok := creds.(interface {
		ResolveNamed(ctx context.Context, target, ref string, kind vault.Kind, user, stage string) ([]byte, error)
	}); ok {
		secret, err = named.ResolveNamed(ctx, target.Name, req.CredentialRef, vault.KindPassword, req.User, stage)
	} else {
		secret, err = creds.Resolve(ctx, target, cred.Request{Kind: vault.KindPassword, Stage: stage})
	}
	if err != nil {
		return errcode.Wrap(errcode.CodeCredentialLocked, "credential could not be resolved", err)
	}
	defer wipe(secret)
	defer s.beginLayerChange()()
	if err := s.loginStep(ctx, h, req, secret); err != nil {
		return err
	}
	layer, err := s.verify(ctx, h.Shell(), req.User)
	if err != nil {
		s.mu.Lock()
		s.paused = true
		s.mu.Unlock()
		m := s.m
		m.persist(s)
		return err
	}
	s.mu.Lock()
	layer.Index = len(s.layers)
	layer.Kind = req.Kind
	if layer.Host == "" {
		layer.Host = s.rec.Host
	}
	layer.VerifiedAt = s.m.opts.Now()
	s.layers = append(s.layers, layer)
	s.rec.Layers = s.layers
	s.rec.LastActive = s.m.opts.Now()
	s.mu.Unlock()
	s.m.persist(s)
	return nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// loginStep sends the credential exchange for su/sudo and waits for the
// shell to be usable again.
func (s *Session) loginStep(ctx context.Context, h *Holder, req EnterRequest, secret []byte) error {
	sh := h.Shell()
	switch req.Kind {
	case "su":
		if err := sh.Send([]byte("su " + shellQuote(req.User) + "\n")); err != nil {
			return err
		}
		if err := sh.WaitFor(ctx, []byte("assword:"), 10*time.Second); err != nil {
			return errcode.Wrap(errcode.CodeAuthFailed, "no password prompt", err)
		}
		if err := sh.Send(append(append([]byte(nil), secret...), '\n')); err != nil {
			return err
		}
	case "sudo":
		cmd := "sudo -S -p 'Password: ' -i -- " + shellQuote(req.User)
		if err := sh.Send([]byte(cmd + "\n")); err != nil {
			return err
		}
		if err := sh.WaitFor(ctx, []byte("Password: "), 10*time.Second); err != nil {
			return errcode.Wrap(errcode.CodeAuthFailed, "no sudo password prompt", err)
		}
		if err := sh.Send(append(append([]byte(nil), secret...), '\n')); err != nil {
			return err
		}
	}
	// Let the new shell print its prompt; verification follows.
	return sh.WaitFor(ctx, []byte("$ "), 10*time.Second)
}

// ExitLayer leaves the current (non-base) layer and verifies the identity
// of the layer it returns to.
func (s *Session) ExitLayer(ctx context.Context) error {
	s.mu.Lock()
	n := len(s.layers)
	s.mu.Unlock()
	if n <= 1 {
		return errcode.Wrap(errcode.CodeInvalidArgument, "already at the base layer", nil)
	}
	return s.ReturnTo(ctx, n-2)
}

// ReturnTo exits layers until index is the top layer, verifying each step.
func (s *Session) ReturnTo(ctx context.Context, index int) error {
	s.mu.Lock()
	h, status := s.holder, s.status
	layers := append([]Layer(nil), s.layers...)
	s.mu.Unlock()
	if h == nil || status != StatusReady {
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if index < 0 || index >= len(layers) {
		return errcode.Wrap(errcode.CodeInvalidArgument, "no such layer", nil)
	}
	if index < len(layers)-1 {
		defer s.beginLayerChange()()
	}
	for i := len(layers) - 1; i > index; i-- {
		if err := h.Shell().Send([]byte("exit\n")); err != nil {
			return err
		}
		expected := layers[i-1].User
		layer, err := s.verify(ctx, h.Shell(), expected)
		if err != nil {
			s.mu.Lock()
			s.paused = true
			s.mu.Unlock()
			return err
		}
		layers[i-1].Cwd = layer.Cwd
		layers[i-1].VerifiedAt = s.m.opts.Now()
		layers[i-1].IdentityKnown = layer.IdentityKnown
	}
	s.mu.Lock()
	s.layers = layers[:index+1]
	s.lostLayers = nil
	s.paused = false
	s.rec.Layers = s.layers
	s.rec.LastActive = s.m.opts.Now()
	s.mu.Unlock()
	s.m.persist(s)
	return nil
}

// SetConnect replaces the connection service used for new dials and
// reconnects after a configuration reload.
func (m *Manager) SetConnect(c *connect.Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.opts.Connect = c
}

// Get returns a live session.
func (m *Manager) Get(id ID) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sess[id]
	if s == nil {
		return nil, errcode.Wrap(errcode.CodeNotFound, "", ErrNotFound)
	}
	return s, nil
}

// List returns records of the live sessions matching f.
func (m *Manager) List(f Filter) []Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Record, 0, len(m.sess))
	for _, s := range m.sess {
		r := s.snapshotLocked()
		if f.Client != "" && r.Client != f.Client {
			continue
		}
		if f.Host != "" && r.Host != f.Host && r.Address != f.Host {
			continue
		}
		if f.Status != "" && r.Status != f.Status {
			continue
		}
		out = append(out, r)
	}
	return out
}

// Attach gives a client a view of the session; with Write the attachment
// also receives the single-writer lease (Q30).
func (m *Manager) Attach(id ID, opt AttachOptions) (*Attachment, error) {
	s, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	who := opt.Info
	if who.Name == "" {
		who.Name = opt.Viewer
	}
	if err := m.canAccess(s, who); err != nil {
		return nil, err
	}
	s.mu.Lock()
	h := s.holder
	st := s.status
	s.mu.Unlock()
	if h == nil || st != StatusReady {
		return nil, errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	v := h.Attach()
	a := &Attachment{Session: s, Viewer: v}
	if opt.Write {
		l, err := s.leases.Acquire(string(id), opt.Viewer, m.leaseTTL())
		if err != nil {
			v.Detach()
			return nil, err
		}
		a.Lease = l
	}
	s.mu.Lock()
	s.viewers++
	s.rec.LastActive = m.opts.Now()
	s.mu.Unlock()
	return a, nil
}

// Reclaim closes sessions that are idle or expired and marks sessions whose
// shell has ended as reconnecting. It returns the ids that were closed.
func (m *Manager) Reclaim(now time.Time) []ID {
	m.mu.Lock()
	var closed []ID
	for _, s := range m.sess {
		s.mu.Lock()
		if s.status == StatusClosed {
			s.mu.Unlock()
			continue
		}
		if s.holder != nil {
			select {
			case <-s.holder.Done():
				s.status = StatusReconnecting
				s.rec.Status = StatusReconnecting
				s.mu.Unlock()
				m.persistLocked(s)
				continue
			default:
			}
		}
		if !s.rec.ExpiresAt.IsZero() && !now.Before(s.rec.ExpiresAt) {
			s.mu.Unlock()
			s.closeWith("authorisation expired")
			closed = append(closed, s.ID)
			m.persistLocked(s)
			continue
		}
		idle := m.opts.Settings.IdleShell.Duration
		if s.viewers == 0 && m.opts.Settings.IdleConnection.Duration > 0 {
			idle = m.opts.Settings.IdleConnection.Duration
		}
		busy := s.rec.Pinned || s.active > 0
		if !busy && idle > 0 && now.Sub(s.rec.LastActive) > idle {
			s.mu.Unlock()
			s.closeWith("idle")
			closed = append(closed, s.ID)
			m.persistLocked(s)
			continue
		}
		s.mu.Unlock()
	}
	m.mu.Unlock()
	return closed
}

// watch marks a session reconnecting as soon as its shell ends (network
// loss, keepalive give-up, remote exit) instead of waiting for the next
// command or the idle sweep (Q25/Q27).
func (m *Manager) watch(s *Session, h *Holder) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		select {
		case <-h.Done():
		case <-m.stop:
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		s.mu.Lock()
		if s.status != StatusReady || s.holder != h {
			s.mu.Unlock()
			return
		}
		s.status = StatusReconnecting
		s.closeReason = "connection lost"
		s.rec.Status = StatusReconnecting
		s.rec.CloseReason = s.closeReason
		s.mu.Unlock()
		// persistLocked takes s.mu itself, so it runs outside that lock.
		m.persistLocked(s)
	}()
}

// closeWith ends the session and records the reason.
func (s *Session) closeWith(reason string) {
	s.mu.Lock()
	if s.status == StatusClosed {
		s.mu.Unlock()
		return
	}
	s.status = StatusClosed
	s.closeReason = reason
	s.rec.Status = StatusClosed
	s.rec.CloseReason = reason
	h, c := s.holder, s.conn
	s.holder = nil
	if s.closed != nil {
		close(s.closed)
	}
	s.mu.Unlock()
	if h != nil {
		_ = h.Close()
	}
	if c != nil {
		_ = c.Close()
	}
}

// Done returns a channel that is closed when the session ends, whichever
// way it ended.
func (s *Session) Done() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed == nil {
		s.closed = make(chan struct{})
		if s.status == StatusClosed {
			close(s.closed)
		}
	}
	return s.closed
}

// Send writes raw bytes to the session's shell. It is only allowed while
// the session is writable (holder present, identity verified); a paused
// session refuses the write (Q234).
func (s *Session) Send(b []byte) error {
	s.mu.Lock()
	h := s.holder
	if h == nil || s.status != StatusReady {
		s.mu.Unlock()
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if s.paused {
		s.mu.Unlock()
		return errcode.Wrap(errcode.CodePermissionDenied, "", ErrWritePaused)
	}
	s.mu.Unlock()
	return h.Shell().Send(b)
}

// SendSecret writes sensitive input (for example a password answer to a
// running command, Q42). Viewers of the session do not see the echoed input:
// every attached viewer switches to hidden input until the end of the line.
// Callers that capture task output must redact the value from their own
// copies as well.
func (s *Session) SendSecret(b []byte) error {
	s.mu.Lock()
	h := s.holder
	if h == nil || s.status != StatusReady {
		s.mu.Unlock()
		return errcode.Wrap(errcode.CodeSessionExpired, "", ErrNotReady)
	}
	if s.paused {
		s.mu.Unlock()
		return errcode.Wrap(errcode.CodePermissionDenied, "", ErrWritePaused)
	}
	s.mu.Unlock()
	h.HideInput()
	return h.Shell().Send(b)
}

// Close ends the session.
func (s *Session) Close() error {
	s.closeWith("closed by client")
	s.m.persist(s)
	return nil
}

// Reconnect restores a session whose shell has ended: a new connection is
// dialled, the base identity is verified against the record, and deeper
// layers are reported as lost rather than replayed (Q26, Q235).
func (m *Manager) Reconnect(ctx context.Context, id ID, prepare PrepareFunc) (ReconnectReport, error) {
	s, err := m.Get(id)
	if err != nil {
		return ReconnectReport{}, err
	}
	s.mu.Lock()
	status, spec, call, oldHolder, oldConn := s.status, s.rec.Spec, s.call, s.holder, s.conn
	s.mu.Unlock()
	if status == StatusClosed {
		return ReconnectReport{}, errcode.Wrap(errcode.CodeSessionExpired, "", ErrClosed)
	}
	if status == StatusReady {
		return ReconnectReport{Reconnected: true, ContextRestored: true, At: m.opts.Now()}, nil
	}
	conn, err := m.opts.Connect.Dial(ctx, spec, call, s.info)
	if err != nil {
		return ReconnectReport{}, err
	}
	s.mu.Lock()
	prevConn, prevRev := s.conn, s.loginRevision
	s.loginRevision++
	s.conn = conn
	s.mu.Unlock()
	committed := false
	defer func() {
		if !committed {
			s.mu.Lock()
			s.conn = prevConn
			s.loginRevision = prevRev
			s.mu.Unlock()
		}
	}()
	holder, tmuxSession, err := s.openShell(ctx)
	if err != nil {
		_ = conn.Close()
		return ReconnectReport{}, err
	}
	rep := ReconnectReport{At: m.opts.Now(), Detail: "connection re-established"}
	base, err := s.verify(ctx, holder.Shell(), "")
	if err != nil {
		_ = holder.Close()
		_ = conn.Close()
		return rep, err
	}
	s.mu.Lock()
	previous := append([]Layer(nil), s.layers...)
	s.mu.Unlock()
	if len(previous) > 0 && (previous[0].User != base.User || previous[0].Host != base.Host) {
		_ = holder.Close()
		_ = conn.Close()
		return rep, errcode.Wrap(errcode.CodeResultUnknown, fmt.Sprintf("identity is %s@%s, recorded %s@%s", base.User, base.Host, previous[0].User, previous[0].Host), ErrVerification)
	}
	rep.Reconnected = true
	base.Index = 0
	base.VerifiedAt = m.opts.Now()
	var lost []Layer
	if len(previous) > 1 {
		lost = append(lost, previous[1:]...)
		rep.Detail = fmt.Sprintf("%d deeper layer(s) not restored; re-enter them explicitly", len(lost))
	}
	if len(previous) > 0 && previous[0].Cwd != "" && previous[0].Cwd == base.Cwd {
		rep.ContextRestored = len(lost) == 0
	}
	if tmuxSession != "" {
		rep.Reattached = true
		rep.Detail = "connection re-established, tmux terminal reattached"
	}
	if oldHolder != nil {
		_ = oldHolder.Close()
	}
	if oldConn != nil && oldConn != conn {
		_ = oldConn.Close()
	}
	committed = true
	s.mu.Lock()
	s.holder = holder
	s.layers = []Layer{base}
	s.lostLayers = lost
	// Preserve any explicit/emergency write pause across reconnect (SEC-20).
	s.status = StatusReady
	s.rec.Status = StatusReady
	s.rec.Layers = s.layers
	s.rec.LastActive = m.opts.Now()
	s.mu.Unlock()
	m.persist(s)
	m.watch(s, holder)
	if prepare != nil && len(lost) > 0 {
		// Replay is only attempted when the caller explicitly asked for it.
		_ = prepare
	}
	return rep, nil
}

// Recover loads persisted records after a daemon restart: sessions that
// were live are reported as interrupted until a client reconnects them.
func (m *Manager) Recover() []Record {
	if m.opts.Store == nil {
		return nil
	}
	recs, err := m.opts.Store.List()
	if err != nil {
		m.opts.Logger.Warn("session: recover: list records", "err", err)
		return nil
	}
	var out []Record
	for _, r := range recs {
		if r.Status == StatusClosed {
			continue
		}
		r.Status = StatusInterrupted
		if err := m.opts.Store.Save(r); err != nil {
			m.opts.Logger.Warn("session: recover: save record", "err", err)
		}
		s := &Session{ID: r.ID, m: m, Name: r.Name, Purpose: r.Purpose, Tags: r.Tags, status: StatusInterrupted, rec: r, closeReason: r.CloseReason, call: r.Call, leases: lease.NewManager(30 * time.Second), tmuxMode: r.TmuxMode, encoding: r.Encoding, info: policy.ClientInfo{Name: r.Client}}
		m.mu.Lock()
		m.sess[r.ID] = s
		m.mu.Unlock()
		out = append(out, r)
	}
	return out
}

// Forget removes a closed or interrupted session record.
func (m *Manager) Forget(id ID) error {
	m.mu.Lock()
	delete(m.sess, id)
	m.mu.Unlock()
	if m.opts.Store == nil {
		return nil
	}
	return m.opts.Store.Delete(id)
}

func (m *Manager) persist(s *Session) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.persistLocked(s)
}

func (m *Manager) persistLocked(s *Session) {
	s.mu.Lock()
	r := s.snapshotLocked()
	s.mu.Unlock()
	m.saveRecord(r)
}

// saveRecord writes a record; the caller already holds s.mu when the record
// was produced by snapshotLocked.
func (m *Manager) saveRecord(r Record) {
	if m.opts.Store == nil {
		return
	}
	if err := m.opts.Store.Save(r); err != nil {
		m.opts.Logger.Warn("session: save record", "id", r.ID, "err", err)
	}
}

// Close ends every session and stops the background loop.
func (m *Manager) Close() error {
	m.mu.Lock()
	for _, s := range m.sess {
		s.mu.Lock()
		if s.status != StatusClosed {
			// Sessions survive the daemon: after a restart they are
			// reported as interrupted until a client reconnects (Q177).
			s.status = StatusInterrupted
			s.closeReason = "daemon stopping"
			s.rec.Status = StatusInterrupted
			s.rec.CloseReason = s.closeReason
		}
		h, c := s.holder, s.conn
		s.holder = nil
		s.mu.Unlock()
		if h != nil {
			_ = h.Close()
		}
		if c != nil {
			_ = c.Close()
		}
		m.persistLocked(s)
	}
	m.mu.Unlock()
	m.closeOnce.Do(func() { close(m.stop) })
	m.wg.Wait()
	return nil
}

func (m *Manager) loop() {
	defer m.wg.Done()
	t := time.NewTicker(m.opts.Poll)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			now := m.opts.Now()
			m.Reclaim(now)
			m.ExpireHandovers(now)
		}
	}
}

// ---- record store ----

// RecordStore persists session records without secrets.
type RecordStore interface {
	Save(Record) error
	List() ([]Record, error)
	Delete(ID) error
}

// FileStore keeps one JSON file per session under <dir>/sessions.
type FileStore struct{ dir string }

// NewFileStore creates a store rooted at dir.
func NewFileStore(dir string) *FileStore { return &FileStore{dir: dir} }

// Save writes the record atomically using a unique temporary file (CON-13).
func (f *FileStore) Save(r Record) error {
	d := filepath.Join(f.dir, "sessions")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tf, err := os.CreateTemp(d, string(r.ID)+".json.tmp-*")
	if err != nil {
		return err
	}
	tmp := tf.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	if err := tf.Chmod(0o600); err != nil {
		_ = tf.Close()
		return err
	}
	if _, err := tf.Write(data); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Sync(); err != nil {
		_ = tf.Close()
		return err
	}
	if err := tf.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(d, string(r.ID)+".json")); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// List returns every stored record.
func (f *FileStore) List() ([]Record, error) {
	d := filepath.Join(f.dir, "sessions")
	entries, err := os.ReadDir(d)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Record
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(d, e.Name()))
		if err != nil {
			return nil, err
		}
		var r Record
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, fmt.Errorf("session: decode %s: %w", e.Name(), err)
		}
		out = append(out, r)
	}
	return out, nil
}

// Delete removes a record.
func (f *FileStore) Delete(id ID) error {
	err := os.Remove(filepath.Join(f.dir, "sessions", string(id)+".json"))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// RevokeClient releases every active write lease held by holder (Q133),
// for example after that client is revoked. It returns the number of leases
// revoked. Sessions stay alive and can be attached again by a new holder.
func (m *Manager) RevokeClient(holder, reason string) int {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sess))
	for _, s := range m.sess {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	n := 0
	for _, s := range sessions {
		n += len(s.leases.RevokeHolder(holder, reason))
	}
	return n
}

// RevokeAllLeases releases every active write lease in every session
// (Q133 emergency stop) and returns how many were revoked.
func (m *Manager) RevokeAllLeases(reason string) int {
	m.mu.Lock()
	sessions := make([]*Session, 0, len(m.sess))
	for _, s := range m.sess {
		sessions = append(sessions, s)
	}
	m.mu.Unlock()
	n := 0
	for _, s := range sessions {
		n += len(s.leases.RevokeAll(reason))
	}
	return n
}
