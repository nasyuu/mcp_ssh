// Package connect is the shared "connect to a target" use case (Q21, Q135,
// Q137). CLI, TUI, REPL and MCP all reach a host through it, so the
// authorisation decision, target resolution, per-hop credential binding and
// host key verification happen exactly once.
//
// Order of work for a dial:
//
//  1. resolve the target (registered host, alias, address or temporary IP);
//  2. ask the policy engine for session.open on the resolved host and
//     identity — a denial happens before any credential is read;
//  3. build the jump chain and resolve credentials per hop, each bound to
//     that hop's target, user and the "ssh" stage. Only credential kinds
//     the host lists are offered, so a failed key never falls back to a
//     password the host did not name;
//  4. dial with per-hop host key verification. An unknown host key needs a
//     human confirmation (or a pre-trusted known_hosts / host CA entry); a
//     changed key is never accepted.
package connect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"mssh/internal/config"
	"mssh/internal/connpool"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/sshx"
	"mssh/internal/vault"
)

// CredentialResolver resolves a credential for a target. *cred.Service
// implements it.
type CredentialResolver interface {
	Resolve(ctx context.Context, t host.Target, req cred.Request) ([]byte, error)
}

// Options configures New.
type Options struct {
	Hosts *host.Registry
	Creds CredentialResolver
	// Policy decides session.open. Nil allows everything (tests only).
	Policy *policy.Engine
	// KnownHostsFile is verified on every hop.
	KnownHostsFile string
	// ConfirmHostKey is asked when a hop's host key is unknown. Nil means
	// unknown hosts cannot be connected (HUMAN_REQUIRED).
	ConfirmHostKey func(ctx context.Context, ch sshx.HostKeyChallenge) error
	// Approve is asked when the policy returns Ask. Nil means the dial
	// fails with APPROVAL_REQUIRED.
	Approve func(ctx context.Context, d policy.Decision, req policy.Request) error
	// Pool reuses connections with identical keys. Nil disables reuse.
	Pool *connpool.Pool
	// Timeout per hop; 0 selects sshx's default.
	Timeout time.Duration
	// Keepalive interval; 0 disables.
	Keepalive time.Duration
	// KeepaliveFailures: consecutive unanswered probes before the transport
	// is considered lost; 0 = sshx.DefaultKeepaliveFailures.
	KeepaliveFailures int
	Logger            *slog.Logger
}

// Service dials targets through the shared use case.
type Service struct {
	mu     sync.Mutex
	opts   Options
	logger *slog.Logger
}

// SetKeepalive updates the keepalive policy applied to connections opened
// afterwards. It is called when the configuration is reloaded.
func (s *Service) SetKeepalive(interval time.Duration, failures int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.Keepalive = interval
	s.opts.KeepaliveFailures = failures
}

// New creates a service.
func New(opts Options) *Service {
	logger := opts.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Service{opts: opts, logger: logger}
}

// Connection is an established, authorised connection to a target. Several
// Connection values may share one transport when their keys are identical.
// poolHealth verifies a pooled transport before reuse: a connection that
// was dropped by the server while it sat in the pool must never be handed
// out again (Q20 reuse only identical *live* paths).
func poolHealth(c *sshx.Conn) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.Ping(ctx)
}

// Connection wraps a dialled target with its verified path and the policy
// decision that allowed it.
type Connection struct {
	Target   *host.Target
	Conn     *sshx.Conn
	Identity sshx.Identity
	Path     []sshx.Identity
	Decision policy.Decision

	pool  *connpool.Pool
	key   connpool.Key
	mu    sync.Mutex
	state connState
}

type connState int

const (
	stateHeld connState = iota
	stateReleased
	stateClosed
)

// Key returns the pool key of the connection.
func (c *Connection) Key() connpool.Key { return c.key }

// Release gives up this hold. The transport stays pooled for an identical
// request until it expires or is discarded; without a pool it is closed.
func (c *Connection) Release() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch c.state {
	case stateClosed, stateReleased:
		return nil
	}
	c.state = stateReleased
	if c.pool == nil {
		return c.Conn.Close()
	}
	c.pool.Release(c.key, c.Conn)
	return nil
}

// Close discards the transport for every holder.
func (c *Connection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == stateClosed {
		return nil
	}
	c.state = stateClosed
	if c.pool != nil {
		c.pool.Discard(c.key, c.Conn)
		return nil
	}
	return c.Conn.Close()
}

// StartExec starts cmd in a new session on the final hop without waiting
// for it to finish. The connection must be held by the caller for as long as
// the process runs.
func (c *Connection) StartExec(ctx context.Context, cmd string, env map[string]string, opts ...sshx.ExecOption) (*sshx.ExecProcess, error) {
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	if state != stateHeld {
		return nil, errcode.New(errcode.CodeSessionExpired, "connection is no longer held by this request")
	}
	return c.Conn.StartExec(ctx, cmd, env, opts...)
}

// Exec runs cmd to completion on the final hop while the connection is held.
func (c *Connection) Exec(ctx context.Context, cmd string, env map[string]string, opts ...sshx.ExecOption) (sshx.ExecResult, error) {
	c.mu.Lock()
	state := c.state
	c.mu.Unlock()
	if state != stateHeld {
		return sshx.ExecResult{}, errcode.New(errcode.CodeSessionExpired, "connection is no longer held by this request")
	}
	return c.Conn.Exec(ctx, cmd, env, opts...)
}

// Dial authorises and connects to spec (name, alias, address, "user@ip").
func (s *Service) Dial(ctx context.Context, spec string, call host.Call, client policy.ClientInfo) (*Connection, error) {
	return s.dial(ctx, spec, call, client, true)
}

// DialFresh opens a new, unpooled transport for a transfer channel that needs
// exclusive use of the SSH connection (agent forwarding registers a channel
// handler on one client and must not leak into shared sessions). The same
// policy and approval checks as Dial apply, and Release closes the transport.
func (s *Service) DialFresh(ctx context.Context, spec string, call host.Call, client policy.ClientInfo) (*Connection, error) {
	return s.dial(ctx, spec, call, client, false)
}

func (s *Service) dial(ctx context.Context, spec string, call host.Call, client policy.ClientInfo, pooled bool) (*Connection, error) {
	target, err := s.opts.Hosts.Resolve(spec, call)
	if err != nil {
		return nil, classifyResolution(err)
	}

	refs := credentialList(target.CredentialRefs)
	decision := s.decide(client, target, refs)
	switch decision.Effect {
	case policy.Deny:
		s.logger.Warn("connect denied", "target", target.Name, "user", target.Params.User, "reason", decision.Reason)
		return nil, errcode.Wrap(errcode.CodePermissionDenied, "", fmt.Errorf("session.open on %s denied: %s", target.Name, decision.Reason))
	case policy.Ask:
		if s.opts.Approve == nil {
			return nil, errcode.Wrap(errcode.CodeApprovalRequired, "", fmt.Errorf("session.open on %s requires approval: %s", target.Name, decision.Reason))
		}
		if err := s.opts.Approve(ctx, decision, s.requestFor(target, client, refs)); err != nil {
			return nil, err
		}
	case policy.Allow:
	}

	key := poolKey(target, client)
	pool := s.opts.Pool
	if !pooled {
		pool = nil
	}
	if pool != nil {
		pool.SetHealth(poolHealth)
		if conn, ok := pool.Acquire(key); ok {
			return s.wrap(target, conn, key, decision, pool), nil
		}
	}

	opts, err := s.sshxOptions(ctx, target)
	if err != nil {
		return nil, err
	}
	conn, err := sshx.Dial(ctx, opts)
	if err != nil {
		return nil, classifyDial(err)
	}
	if pool != nil && !pool.Track(key, conn) {
		// If another concurrent dial won the same pool key, reuse it instead
		// of returning a spurious host limit error (CON-3).
		if existing, ok := pool.Acquire(key); ok {
			return s.wrap(target, existing, key, decision, pool), nil
		}
		return nil, errcode.New(errcode.CodeUnavailable, "connection limit reached for host")
	}
	return s.wrap(target, conn, key, decision, pool), nil
}

func (s *Service) wrap(target *host.Target, conn *sshx.Conn, key connpool.Key, d policy.Decision, pool *connpool.Pool) *Connection {
	c := &Connection{Target: target, Conn: conn, Identity: conn.Identity(), Path: conn.Path(), Decision: d, pool: pool, key: key}
	s.logger.Info("connected", "target", target.Name, "user", target.Params.User, "hops", len(c.Path), "fingerprint", c.Identity.Fingerprint)
	return c
}

func (s *Service) decide(client policy.ClientInfo, target *host.Target, refs []string) policy.Decision {
	if s.opts.Policy == nil {
		return policy.Decision{Effect: policy.Allow, Reason: "no policy engine configured"}
	}
	return s.opts.Policy.Decide(s.requestFor(target, client, refs))
}

func (s *Service) requestFor(target *host.Target, client policy.ClientInfo, refs []string) policy.Request {
	name := target.Name
	if name == "" {
		name = target.Address
	}
	return policy.Request{
		Action:     policy.ActionSessionOpen,
		Client:     client,
		Host:       policy.HostInfo{Name: name, Groups: target.Groups, Address: target.Address},
		Identity:   target.Params.User,
		Credential: strings.Join(refs, ","),
	}
}

// ClassifyTargetError maps registry errors to stable error codes for
// callers that resolve targets themselves.
func ClassifyTargetError(err error) error { return classifyResolution(err) }

// classifyResolution maps registry errors to stable error codes.
func classifyResolution(err error) error {
	switch {
	case errors.Is(err, host.ErrNotFound):
		return errcode.Wrap(errcode.CodeHostNotFound, "", err)
	case errors.Is(err, host.ErrNotAllowed):
		return errcode.Wrap(errcode.CodePermissionDenied, "", err)
	case errors.Is(err, host.ErrApprovalRequired):
		return errcode.Wrap(errcode.CodeApprovalRequired, "", err)
	case errors.Is(err, host.ErrAmbiguous), errors.Is(err, host.ErrCredentialRequired), errors.Is(err, host.ErrUserRequired), errors.Is(err, host.ErrInvalid):
		return errcode.Wrap(errcode.CodeInvalidArgument, "", err)
	}
	return errcode.Wrap(errcode.CodeInvalidArgument, "", err)
}

// classifyDial maps transport errors to stable error codes.
func classifyDial(err error) error {
	var hop *sshx.HopError
	if errors.As(err, &hop) {
		err = hop
	}
	switch {
	case errors.Is(err, sshx.ErrHostKeyChanged):
		return errcode.Wrap(errcode.CodeHostKeyChanged, "", err)
	case errors.Is(err, sshx.ErrHostKeyUnknown), errors.Is(err, sshx.ErrHostKeyRejected):
		return errcode.Wrap(errcode.CodeHumanRequired, "", err)
	case errors.Is(err, sshx.ErrAuthFailed):
		return errcode.Wrap(errcode.CodeAuthFailed, "", err)
	case errors.Is(err, sshx.ErrSecretNotFound):
		return errcode.Wrap(errcode.CodePermissionDenied, "", fmt.Errorf("credential reference could not be resolved: %w", err))
	case errors.Is(err, vault.ErrUnbound):
		return errcode.Wrap(errcode.CodePermissionDenied, "", fmt.Errorf("credential is not bound to this target, user and stage: %w", err))
	case errors.Is(err, cred.ErrLockedIdle), errors.Is(err, vault.ErrLocked):
		return errcode.Wrap(errcode.CodeCredentialLocked, "", err)
	case errors.Is(err, sshx.ErrTimeout):
		return errcode.Wrap(errcode.CodeConnectionFailed, "", err)
	case errors.Is(err, sshx.ErrConnect):
		return errcode.Wrap(errcode.CodeConnectionFailed, "", err)
	}
	return errcode.Wrap(errcode.CodeConnectionFailed, "", err)
}

// poolKey derives the reuse key from the resolved target, its path, and the
// caller's identity so connections with different effective permissions are
// never shared.
func poolKey(target *host.Target, client policy.ClientInfo) connpool.Key {
	path := make([]string, 0, 4)
	for _, hop := range target.Hops {
		path = append(path, hop.Name+"/"+hop.Params.User)
	}
	perms := ""
	if p := target.Params.Permissions; p != (config.Permissions{}) {
		if b, err := json.Marshal(p); err == nil {
			perms = string(b)
		}
	}
	if principal := client.Principal(); principal != "" {
		perms += "|client=" + principal
		if client.Human {
			perms += "|human=1"
		}
	}
	return connpool.Key{Address: target.Address, Port: target.Params.Port, User: target.Params.User, Path: strings.Join(path, " -> "), Permissions: perms}
}

func credentialList(refs config.CredentialRefs) []string {
	var out []string
	add := func(kind, name string) {
		if name != "" {
			out = append(out, kind+":"+name)
		}
	}
	add("private_key", refs.PrivateKey)
	add("certificate", refs.Certificate)
	add("agent", refs.Agent)
	add("password", refs.Password)
	add("interactive", refs.Interactive)
	add("mfa", refs.MFA)
	return out
}

// ---- sshx option assembly -------------------------------------------------

// Secrets given to sshx are resolved lazily by reference. The reference
// encodes the hop, the kind and the configured name, so the credential
// service always binds the secret to the hop's own target and user.
type refSecrets struct {
	svc   *Service
	hops  []*host.Target
	stage string
}

const refSep = "\x1f"

func refName(hop int, kind vault.Kind, name string) string {
	return strconv.Itoa(hop) + refSep + string(kind) + refSep + name
}

func parseRef(ref string) (int, vault.Kind, string, error) {
	parts := strings.Split(ref, refSep)
	if len(parts) != 3 {
		return 0, "", "", fmt.Errorf("invalid credential reference %q", ref)
	}
	i, err := strconv.Atoi(parts[0])
	if err != nil {
		return 0, "", "", fmt.Errorf("invalid credential reference %q", ref)
	}
	return i, vault.Kind(parts[1]), parts[2], nil
}

// Resolve implements sshx.Secrets.
func (r *refSecrets) Resolve(ctx context.Context, ref string) ([]byte, error) {
	i, kind, _, err := parseRef(ref)
	if err != nil {
		return nil, err
	}
	if i < 0 || i >= len(r.hops) {
		return nil, fmt.Errorf("credential reference %q names an unknown hop", ref)
	}
	secret, err := r.svc.opts.Creds.Resolve(ctx, *r.hops[i], cred.Request{Kind: kind, Stage: r.stage})
	if err != nil {
		return nil, fmt.Errorf("hop %d (%s): %w", i, r.hops[i].Name, err)
	}
	return secret, nil
}

// sshxOptions builds the dial options for target: every hop gets only the
// credential kinds the host lists, in the order private key, certificate,
// agent, password, interactive.
type keepalivePolicy struct {
	interval time.Duration
	failures int
}

func (s *Service) keepalive() (interval time.Duration, failures int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opts.Keepalive, s.opts.KeepaliveFailures
}

func (s *Service) sshxOptions(ctx context.Context, target *host.Target) (sshx.Options, error) {
	hops := append(append([]*host.Target(nil), target.Hops...), target)
	ka := keepalivePolicy{}
	ka.interval, ka.failures = s.keepalive()
	opts := sshx.Options{
		Secrets:           &refSecrets{svc: s, hops: hops, stage: "ssh"},
		KnownHostsFile:    s.opts.KnownHostsFile,
		Timeout:           s.opts.Timeout,
		Keepalive:         ka.interval,
		KeepaliveFailures: ka.failures,
		Logger:            s.logger,
	}
	if s.opts.ConfirmHostKey != nil {
		confirm := s.opts.ConfirmHostKey
		opts.HostKeyConfirm = func(ch sshx.HostKeyChallenge) error { return confirm(ctx, ch) }
	}
	for i, hop := range hops {
		xt := sshx.Target{Host: hop.Address, Port: hop.Params.Port, User: hop.Params.User}
		refs := hop.CredentialRefs
		if refs.PrivateKey != "" {
			m := sshx.AuthMethod{Type: sshx.AuthPublicKey, CredentialRef: refName(i, vault.KindPrivateKey, refs.PrivateKey)}
			if refs.KeyPassphrase != "" {
				m.PassphraseRef = refName(i, vault.KindKeyPassphrase, refs.KeyPassphrase)
			}
			xt.Auth = append(xt.Auth, m)
		}
		if refs.Certificate != "" {
			xt.Auth = append(xt.Auth, sshx.AuthMethod{Type: sshx.AuthCertificate, CredentialRef: refName(i, vault.KindPrivateKey, refs.PrivateKey)})
			// Certificate bytes are resolved now (sshx presents them as-is)
			// from the token-typed reference bound to this hop.
			data, err := s.opts.Creds.Resolve(ctx, *hop, cred.Request{Kind: vault.KindToken, Stage: "ssh"})
			if err != nil {
				return sshx.Options{}, errcode.Wrap(errcode.CodeCredentialLocked, err.Error(), err)
			}
			xt.Auth[len(xt.Auth)-1].Certificate = data
		}
		if refs.Agent != "" {
			sock, err := s.agentSocket(refs.Agent)
			if err != nil {
				return sshx.Options{}, errcode.Wrap(errcode.CodeCredentialLocked, "", err)
			}
			xt.Auth = append(xt.Auth, sshx.AuthMethod{Type: sshx.AuthAgent, AgentSocket: sock})
		}
		if refs.Password != "" {
			xt.Auth = append(xt.Auth, sshx.AuthMethod{Type: sshx.AuthPassword, CredentialRef: refName(i, vault.KindPassword, refs.Password)})
		}
		if refs.Interactive != "" {
			xt.Auth = append(xt.Auth, sshx.AuthMethod{Type: sshx.AuthKeyboardInteractive, CredentialRef: refName(i, vault.KindKeyboardInteractive, refs.Interactive), Interactive: s.answerer(i, hops)})
		}
		if i == len(hops)-1 {
			opts.Target = xt
		} else {
			opts.Jumps = append(opts.Jumps, xt)
		}
	}
	return opts, nil
}

// agentSocket maps an agent reference to a socket path: an absolute path is
// used as-is, "default" (or "SSH_AUTH_SOCK") uses the environment.
func (s *Service) agentSocket(ref string) (string, error) {
	switch {
	case strings.HasPrefix(ref, "/"):
		return ref, nil
	case ref == "default" || ref == "SSH_AUTH_SOCK":
		sock := os.Getenv("SSH_AUTH_SOCK")
		if sock == "" {
			return "", errors.New("ssh-agent is not available (SSH_AUTH_SOCK is empty)")
		}
		return sock, nil
	}
	return "", fmt.Errorf("unsupported agent reference %q", ref)
}

// answerer answers keyboard-interactive prompts of hop i: the first
// non-echoing question gets the hop's interactive credential (password),
// any further non-echoing question (verification code) gets the MFA token
// when the host lists one.
func (s *Service) answerer(i int, hops []*host.Target) sshx.InteractiveAnswerer {
	return sshx.InteractiveFunc(func(ctx context.Context, _ string, questions []string, echos []bool) ([]string, error) {
		hop := hops[i]
		out := make([]string, len(questions))
		passwordUsed := false
		for q, echo := range echos {
			if echo {
				out[q] = ""
				continue
			}
			var kind vault.Kind
			var ref string
			if !passwordUsed {
				passwordUsed = true
				kind, ref = vault.KindKeyboardInteractive, hop.CredentialRefs.Interactive
			} else if hop.CredentialRefs.MFA != "" {
				kind, ref = vault.KindToken, hop.CredentialRefs.MFA
			} else {
				return nil, fmt.Errorf("hop %s: no credential for question %q", hop.Name, questions[q])
			}
			secret, err := s.opts.Creds.Resolve(ctx, *hop, cred.Request{Kind: kind, Stage: "mfa"})
			_ = ref
			if err != nil {
				return nil, err
			}
			out[q] = string(secret)
			cred.Wipe(secret)
		}
		return out, nil
	})
}
