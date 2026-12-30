// Package sshx implements the SSH client layer used by MSSH: dialling a
// target directly or through a chain of jump hosts (direct-tcpip), enforcing a
// strict host-key policy (known_hosts, optional trust-on-first-use confirmation,
// hard failure on key change before any credential is sent), pluggable
// authentication (password, private key with passphrase, ssh-agent,
// keyboard-interactive, certificate), a keepalive watchdog that gives up on a
// server that stops answering, a lost-connection signal, and an exec helper
// bounded by its context and output caps that reports exit status faithfully
// (nil when unavailable). Formatting the configuration types (Options, Target,
// AuthMethod, MapSecrets) never reveals secrets.
package sshx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// AuthType selects the SSH authentication mechanism.
type AuthType string

// AuthType identifies the SSH authentication mechanism a target uses.
const (
	AuthPassword            AuthType = "password"
	AuthPublicKey           AuthType = "public_key"
	AuthAgent               AuthType = "agent"
	AuthKeyboardInteractive AuthType = "keyboard_interactive"
	AuthCertificate         AuthType = "certificate"
)

// AuthMethod describes one authentication attempt. Secrets are never stored
// here, only references resolved through Secrets at the moment they are used.
// Inline key material and certificates are the exception: they are redacted by
// String, GoString and LogValue, which show sizes instead.
type AuthMethod struct {
	Type          AuthType
	CredentialRef string // password, key material or token reference
	KeyPath       string // private key file (OpenSSH or PEM)
	KeyData       []byte // inline private key material
	PassphraseRef string // passphrase reference for encrypted keys
	Certificate   []byte // SSH certificate for AuthCertificate
	AgentSocket   string // explicit agent socket; never falls back to the environment
	Interactive   InteractiveAnswerer
}

// String implements fmt.Stringer. Credentials, key material, certificates and
// passphrases never appear: references and byte counts only.
func (m AuthMethod) String() string {
	var b strings.Builder
	b.WriteString("auth[")
	b.WriteString(string(m.Type))
	for _, part := range [][2]string{
		{" ref=", m.CredentialRef}, {" key_path=", m.KeyPath}, {" passphrase_ref=", m.PassphraseRef}, {" agent_socket=", m.AgentSocket},
	} {
		if part[1] != "" {
			b.WriteString(part[0])
			b.WriteString(part[1])
		}
	}
	if len(m.KeyData) > 0 {
		fmt.Fprintf(&b, " key_data=%dB", len(m.KeyData))
	}
	if len(m.Certificate) > 0 {
		fmt.Fprintf(&b, " certificate=%dB", len(m.Certificate))
	}
	if m.Interactive != nil {
		b.WriteString(" interactive")
	}
	b.WriteByte(']')
	return b.String()
}

// GoString implements fmt.GoStringer with the same redaction as String.
func (m AuthMethod) GoString() string { return "sshx.AuthMethod(" + m.String() + ")" }

// LogValue implements slog.LogValuer with the same redaction as String.
func (m AuthMethod) LogValue() slog.Value { return slog.StringValue(m.String()) }

// InteractiveAnswerer answers keyboard-interactive prompts. Implementations
// must only answer prompts that belong to the expected authentication stage.
type InteractiveAnswerer interface {
	Answer(ctx context.Context, instruction string, questions []string, echos []bool) ([]string, error)
}

// InteractiveFunc adapts a function to InteractiveAnswerer.
type InteractiveFunc func(ctx context.Context, instruction string, questions []string, echos []bool) ([]string, error)

// Answer implements InteractiveAnswerer.
func (f InteractiveFunc) Answer(ctx context.Context, instruction string, questions []string, echos []bool) ([]string, error) {
	return f(ctx, instruction, questions, echos)
}

// Secrets resolves credential references to their secret bytes. Implementations
// must not log or cache values.
type Secrets interface {
	Resolve(ctx context.Context, ref string) ([]byte, error)
}

// MapSecrets is an in-memory Secrets implementation for tests and tools.
type MapSecrets map[string]string

// String implements fmt.Stringer: it lists the references, never the values.
func (m MapSecrets) String() string {
	refs := make([]string, 0, len(m))
	for ref := range m {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	return "MapSecrets{refs=[" + strings.Join(refs, " ") + "]}"
}

// GoString implements fmt.GoStringer with the same redaction as String.
func (m MapSecrets) GoString() string { return "sshx." + m.String() }

// LogValue implements slog.LogValuer with the same redaction as String.
func (m MapSecrets) LogValue() slog.Value { return slog.StringValue(m.String()) }

// Resolve implements Secrets.
func (m MapSecrets) Resolve(_ context.Context, ref string) ([]byte, error) {
	v, ok := m[ref]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrSecretNotFound, ref)
	}
	return []byte(v), nil
}

// Target is one SSH hop.
type Target struct {
	Host string
	Port int // 0 means 22
	User string
	Auth []AuthMethod
}

// Address returns host:port for the target.
func (t Target) Address() string {
	port := t.Port
	if port == 0 {
		port = 22
	}
	return net.JoinHostPort(t.Host, fmt.Sprint(port))
}

// String implements fmt.Stringer: user@host:port and the redacted auth methods.
func (t Target) String() string {
	if len(t.Auth) == 0 {
		return t.User + "@" + t.Address()
	}
	auths := make([]string, len(t.Auth))
	for i := range t.Auth {
		auths[i] = t.Auth[i].String()
	}
	return t.User + "@" + t.Address() + " auth=[" + strings.Join(auths, ", ") + "]"
}

// GoString implements fmt.GoStringer with the same redaction as String.
func (t Target) GoString() string { return "sshx.Target(" + t.String() + ")" }

// LogValue implements slog.LogValuer with the same redaction as String.
func (t Target) LogValue() slog.Value { return slog.StringValue(t.String()) }

// Identity describes a verified hop of an established connection path.
type Identity struct {
	Host        string
	Port        int // effective port: 22 when Target.Port was 0
	User        string
	HostKey     ssh.PublicKey
	Fingerprint string
}

// effectivePort resolves the default port of a hop.
func effectivePort(port int) int {
	if port == 0 {
		return 22
	}
	return port
}

// HostKeyChallenge is presented to Options.HostKeyConfirm for unknown hosts.
type HostKeyChallenge struct {
	Host        string
	Port        int
	KeyType     string
	Fingerprint string
}

// HostKeyError reports a host key that is unknown or has changed.
type HostKeyError struct {
	Host        string
	Port        int
	KeyType     string
	Fingerprint string
	Known       []string
	Reason      error // ErrHostKeyUnknown or ErrHostKeyChanged
}

// Error implements error.
func (e *HostKeyError) Error() string {
	if errors.Is(e.Reason, ErrHostKeyChanged) {
		return fmt.Sprintf("host key for %s changed: got %s %s, known %s", net.JoinHostPort(e.Host, fmt.Sprint(e.Port)), e.KeyType, e.Fingerprint, strings.Join(e.Known, ", "))
	}
	return fmt.Sprintf("host key for %s is unknown (%s %s)", net.JoinHostPort(e.Host, fmt.Sprint(e.Port)), e.KeyType, e.Fingerprint)
}

// Unwrap implements errors.Unwrap.
func (e *HostKeyError) Unwrap() error { return e.Reason }

// HopError attributes a failure to one hop of the path.
type HopError struct {
	Index int // 0 = first jump host, len(Jumps) = final target
	Host  string
	User  string
	Err   error
}

// Error implements error.
func (e *HopError) Error() string {
	return fmt.Sprintf("hop %d (%s@%s): %v", e.Index, e.User, e.Host, e.Err)
}

// Unwrap implements errors.Unwrap.
func (e *HopError) Unwrap() error { return e.Err }

// Errors reported by Dial, and by Close once the connection ended
// unexpectedly. All are wrapped; use errors.Is.
var (
	ErrHostKeyUnknown  = errors.New("sshx: host key is not in known_hosts")
	ErrHostKeyChanged  = errors.New("sshx: host key has changed")
	ErrAuthFailed      = errors.New("sshx: authentication failed")
	ErrSecretNotFound  = errors.New("sshx: credential reference not found")
	ErrConnect         = errors.New("sshx: connection failed")
	ErrTimeout         = errors.New("sshx: timed out")
	ErrKeepalive       = errors.New("sshx: keepalive failed")
	ErrConnectionLost  = errors.New("sshx: connection lost")
	ErrClosed          = errors.New("sshx: connection closed")
	ErrNoAuthMethods   = errors.New("sshx: no authentication methods configured")
	ErrHostKeyRejected = errors.New("sshx: host key rejected by user")
	ErrExitUnknown     = errors.New("sshx: exit status unknown")
)

// Options configures Dial.
type Options struct {
	Target         Target
	Jumps          []Target // ordered jump hosts in front of Target
	Secrets        Secrets
	KnownHostsFile string // created with 0600 when missing; an existing file's permissions are left alone
	HostKeyConfirm func(HostKeyChallenge) error
	Timeout        time.Duration // per hop; default 15s
	Keepalive      time.Duration // 0 disables
	// KeepaliveFailures is the number of consecutive unanswered probes
	// before the connection is shut down; 0 means DefaultKeepaliveFailures.
	KeepaliveFailures int
	Logger            *slog.Logger
}

// DefaultKeepaliveFailures is the number of consecutive unanswered keepalive
// probes after which a connection is considered lost.
const DefaultKeepaliveFailures = 3

// String implements fmt.Stringer. Secrets are never included: the secret
// store appears as its type, credentials as their references.
func (o Options) String() string {
	jumps := make([]string, len(o.Jumps))
	for i := range o.Jumps {
		jumps[i] = o.Jumps[i].String()
	}
	return fmt.Sprintf("Options{target=%s jumps=[%s] secrets=%T known_hosts=%s timeout=%s keepalive=%s host_key_confirm=%t}",
		o.Target.String(), strings.Join(jumps, ", "), o.Secrets, o.KnownHostsFile, o.Timeout, o.Keepalive, o.HostKeyConfirm != nil)
}

// GoString implements fmt.GoStringer with the same redaction as String.
func (o Options) GoString() string { return "sshx." + o.String() }

// LogValue implements slog.LogValuer with the same redaction as String.
func (o Options) LogValue() slog.Value { return slog.StringValue(o.String()) }

// Conn is an established SSH connection to the final target of a path.
type Conn struct {
	client  *ssh.Client
	clients []*ssh.Client // all hop clients, closed in reverse order (CON-2)
	ident   Identity
	path    []Identity
	raw     []net.Conn // underlying connections of every hop, closed together

	mu            sync.Mutex
	closed        bool
	closeErr      error
	done          chan struct{}
	closeOnce     sync.Once
	keepaliveStop chan struct{}
	logger        *slog.Logger
}

// Dial establishes the connection path and authenticates to every hop. Each
// hop gets at most Timeout for its TCP connect, its handshake and, for
// tunnelled hops, the direct-tcpip dial through the previous hop; a context
// deadline or cancellation ends a dial in progress. Once Dial succeeds the
// connection's lifetime is independent of ctx: it ends only through Close,
// keepalive failure or loss of the transport, so a pooled connection is not
// closed when the first request that dialled it finishes. On failure every
// connection established so far is closed and the error is a *HopError.
func Dial(ctx context.Context, opt Options) (*Conn, error) {
	logger := opt.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if opt.Secrets == nil {
		opt.Secrets = MapSecrets{}
	}
	hops := append(append([]Target{}, opt.Jumps...), opt.Target)

	c := &Conn{done: make(chan struct{}), logger: logger}
	if err := dialHops(ctx, c, hops, opt, timeout); err != nil {
		// Release the hops already established; the caller never sees c.
		_ = c.shutdown(nil)
		return nil, err
	}
	c.ident = c.path[len(c.path)-1]
	if opt.Keepalive > 0 {
		c.keepaliveStop = make(chan struct{})
		go c.keepaliveLoop(opt.Keepalive, keepaliveFailures(opt.KeepaliveFailures))
	}
	// Surface a lost transport: Wait returns once the connection's read loop
	// ends (remote close, reset, or a keepalive shutdown closing the client).
	go func() {
		err := c.client.Wait()
		if err == nil {
			err = errors.New("connection closed")
		}
		_ = c.shutdown(fmt.Errorf("%w: %v", ErrConnectionLost, err))
	}()
	return c, nil
}

// dialHops connects and authenticates every hop in order, appending the
// verified identity of each one to c. Any failure is a *HopError naming the
// hop that failed; connections of earlier hops are left to the caller.
func dialHops(ctx context.Context, c *Conn, hops []Target, opt Options, timeout time.Duration) error {
	var hopAddr string
	for i, hop := range hops {
		hopErr := func(err error) error {
			return &HopError{Index: i, Host: hop.Host, User: hop.User, Err: err}
		}
		if err := ctx.Err(); err != nil {
			return hopErr(err)
		}
		if len(hop.Auth) == 0 {
			return hopErr(ErrNoAuthMethods)
		}
		auth, authClosers, err := buildAuthMethods(ctx, hop.Auth, opt.Secrets)
		if err != nil {
			return hopErr(err)
		}
		closeAuthClosers := func() {
			for _, cl := range authClosers {
				_ = cl.Close()
			}
		}
		var verified ssh.PublicKey
		hostKeyCB, err := hostKeyCallback(opt.KnownHostsFile, opt.HostKeyConfirm, &verified)
		if err != nil {
			closeAuthClosers()
			return hopErr(err)
		}
		addr := hop.Address()
		cfg := &ssh.ClientConfig{
			User:            hop.User,
			Auth:            auth,
			HostKeyCallback: hostKeyCB,
			Timeout:         timeout,
		}
		rawConn, client, err := dialHop(ctx, c.client, i == 0, addr, hopAddr, timeout, cfg)
		closeAuthClosers()
		if err != nil {
			return hopErr(err)
		}
		ident := Identity{Host: hop.Host, Port: effectivePort(hop.Port), User: hop.User, HostKey: verified}
		if verified != nil {
			ident.Fingerprint = ssh.FingerprintSHA256(verified)
		}
		c.path = append(c.path, ident)
		c.client = client
		c.clients = append(c.clients, client)
		c.raw = append(c.raw, rawConn)
		hopAddr = addr
	}
	return nil
}

// dialHop connects to one hop, directly for the first and through the previous
// hop's direct-tcpip channel otherwise, then completes the SSH handshake. On
// failure the new raw connection is closed; earlier hops are left to the caller.
func dialHop(ctx context.Context, prev *ssh.Client, direct bool, addr, via string, timeout time.Duration, cfg *ssh.ClientConfig) (net.Conn, *ssh.Client, error) {
	var (
		rawConn net.Conn
		err     error
	)
	if direct {
		dialer := net.Dialer{Timeout: timeout}
		rawConn, err = dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, nil, cerr
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				return nil, nil, fmt.Errorf("%w: %s: %v", ErrTimeout, addr, err)
			}
			return nil, nil, fmt.Errorf("%w: %s: %v", ErrConnect, addr, err)
		}
		// Kernel keepalive probes notice a silently dropped peer even without
		// a keepalive watchdog.
		setTCPKeepAlive(rawConn)
	} else {
		// direct-tcpip through the previous hop, bounded like every other phase.
		dialCtx, cancel := context.WithTimeout(ctx, timeout)
		tun, derr := prev.DialContext(dialCtx, "tcp", addr)
		cancel()
		if derr != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, nil, cerr
			}
			if errors.Is(derr, context.DeadlineExceeded) {
				return nil, nil, fmt.Errorf("%w: %s via %s: no reply within %s", ErrTimeout, addr, via, timeout)
			}
			return nil, nil, fmt.Errorf("%w: via %s: %v", ErrConnect, via, derr)
		}
		rawConn = tun
	}
	client, err := handshake(ctx, rawConn, addr, cfg, timeout)
	if err != nil {
		_ = rawConn.Close()
		return nil, nil, err
	}
	return rawConn, client, nil
}

func classifyHandshakeError(err error) error {
	var hkErr *HostKeyError
	if errors.As(err, &hkErr) {
		return hkErr
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "unable to authenticate"), strings.Contains(msg, "no supported methods remain"):
		return fmt.Errorf("%w: %v", ErrAuthFailed, msg)
	case strings.Contains(msg, "i/o timeout"), errors.Is(err, os.ErrDeadlineExceeded):
		return fmt.Errorf("%w: %v", ErrTimeout, msg)
	default:
		return fmt.Errorf("%w: %v", ErrConnect, msg)
	}
}

// handshake runs the SSH handshake on raw, finishing within timeout or at the
// context deadline, whichever comes first. ssh.ClientConfig.Timeout is only
// honoured by ssh.Dial, so the bound is enforced here: with a deadline on the
// TCP connection and, because tunnelled connections do not support deadlines,
// with a watchdog that closes the connection when time is up.
func handshake(ctx context.Context, raw net.Conn, addr string, cfg *ssh.ClientConfig, timeout time.Duration) (*ssh.Client, error) {
	started := time.Now()
	// Timeout bounds the handshake; the context watcher below ends it earlier
	// when ctx is done, so the two never race for the same instant.
	deadline := time.Now().Add(timeout)
	_ = raw.SetDeadline(deadline) // fails only on tunnelled connections, which the watchdog covers
	expired := make(chan struct{})
	var timedOut atomic.Bool
	watchdog := time.AfterFunc(time.Until(deadline), func() {
		// Record the timeout before closing the connection: NewClientConn may
		// return (with a "use of closed network connection" error) before this
		// goroutine reaches the close(expired) below.
		timedOut.Store(true)
		_ = raw.Close()
		close(expired)
	})
	stopWatch := make(chan struct{})
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		// Closing the connection is the only way to interrupt NewClientConn.
		select {
		case <-ctx.Done():
			_ = raw.Close()
		case <-stopWatch:
		}
	}()
	cc, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	close(stopWatch)
	<-watcherDone
	watchdog.Stop()
	took := time.Since(started).Round(time.Millisecond)
	if err != nil {
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if timedOut.Load() {
			return nil, fmt.Errorf("%w: %s: handshake did not complete within %s", ErrTimeout, addr, took)
		}
		select {
		case <-expired:
			return nil, fmt.Errorf("%w: %s: handshake did not complete within %s", ErrTimeout, addr, took)
		default:
			return nil, classifyHandshakeError(err)
		}
	}
	// The watchdog may have fired just as the handshake succeeded: the
	// connection is already closed, so it must not be handed out as usable.
	if timedOut.Load() {
		_ = cc.Close()
		_ = raw.Close()
		return nil, fmt.Errorf("%w: %s: handshake did not complete within %s", ErrTimeout, addr, took)
	}
	select {
	case <-expired:
		_ = cc.Close()
		_ = raw.Close()
		return nil, fmt.Errorf("%w: %s: handshake did not complete within %s", ErrTimeout, addr, took)
	default:
	}
	if cerr := ctx.Err(); cerr != nil {
		_ = cc.Close()
		_ = raw.Close()
		return nil, cerr
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), nil
}

// buildAuthMethods resolves every credential reference of a hop up front so
// a missing reference fails before any network connection is attempted, and so
// secret values live only for the duration of the handshake.
func buildAuthMethods(ctx context.Context, methods []AuthMethod, secrets Secrets) ([]ssh.AuthMethod, []io.Closer, error) {
	var closers []io.Closer
	// Agent connections opened for earlier methods of this hop must not
	// outlive a failure caused by a later one.
	fail := func(err error) ([]ssh.AuthMethod, []io.Closer, error) {
		for _, cl := range closers {
			_ = cl.Close()
		}
		return nil, nil, err
	}
	out := make([]ssh.AuthMethod, 0, len(methods))
	for _, m := range methods {
		switch m.Type {
		case AuthPassword:
			if m.CredentialRef == "" {
				return fail(errors.New("password auth needs a credential reference"))
			}
			pw, err := secrets.Resolve(ctx, m.CredentialRef)
			if err != nil {
				return fail(err)
			}
			out = append(out, ssh.Password(string(pw)))
		case AuthPublicKey, AuthCertificate:
			signer, err := loadSigner(ctx, secrets, m)
			if err != nil {
				return fail(err)
			}
			if m.Type == AuthPublicKey {
				out = append(out, ssh.PublicKeys(signer))
				continue
			}
			pub, err := ssh.ParsePublicKey(m.Certificate)
			if err != nil {
				return fail(fmt.Errorf("certificate: %w", err))
			}
			cert, ok := pub.(*ssh.Certificate)
			if !ok {
				return fail(errors.New("credential is not an SSH certificate"))
			}
			certSigner, err := ssh.NewCertSigner(cert, signer)
			if err != nil {
				return fail(err)
			}
			out = append(out, ssh.PublicKeys(certSigner))
		case AuthAgent:
			if m.AgentSocket == "" {
				return fail(fmt.Errorf("%w: agent socket not configured", ErrAuthFailed))
			}
			conn, err := net.Dial("unix", m.AgentSocket)
			if err != nil {
				return fail(fmt.Errorf("%w: ssh-agent unavailable: %v", ErrAuthFailed, err))
			}
			agentClient := agent.NewClient(conn)
			signers, err := agentClient.Signers()
			if err != nil {
				_ = conn.Close()
				return fail(fmt.Errorf("%w: ssh-agent: %v", ErrAuthFailed, err))
			}
			// The agent connection must outlive the handshake (signers sign
			// through it); it is closed once the hop is authenticated.
			closers = append(closers, conn)
			out = append(out, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) { return signers, nil }))
		case AuthKeyboardInteractive:
			answerer := m.Interactive
			out = append(out, ssh.KeyboardInteractive(func(_, instruction string, questions []string, echos []bool) ([]string, error) {
				if answerer == nil {
					return nil, errors.New("no interactive answerer configured")
				}
				return answerer.Answer(ctx, instruction, questions, echos)
			}))
		default:
			return fail(fmt.Errorf("unsupported auth type %q", m.Type))
		}
	}
	return out, closers, nil
}

func loadSigner(ctx context.Context, secrets Secrets, m AuthMethod) (ssh.Signer, error) {
	data := m.KeyData
	var err error
	if len(data) == 0 && m.KeyPath != "" {
		data, err = os.ReadFile(m.KeyPath)
		if err != nil {
			return nil, err
		}
	}
	if len(data) == 0 && m.CredentialRef != "" {
		// Key material held by the credential service, resolved lazily so
		// it only leaves the store for a hop that is actually dialled.
		data, err = secrets.Resolve(ctx, m.CredentialRef)
		if err != nil {
			return nil, err
		}
		defer wipe(data)
	}
	if len(data) == 0 {
		return nil, errors.New("no private key material")
	}
	defer wipe(data)
	if m.PassphraseRef != "" {
		pass, err := secrets.Resolve(ctx, m.PassphraseRef)
		if err != nil {
			return nil, err
		}
		defer wipe(pass)
		return ssh.ParsePrivateKeyWithPassphrase(data, pass)
	}
	signer, err := ssh.ParsePrivateKey(data)
	if err == nil {
		return signer, nil
	}
	if _, ok := err.(*ssh.PassphraseMissingError); ok {
		return nil, fmt.Errorf("private key is encrypted and no passphrase reference was given")
	}
	return nil, err
}

// wipe zeroes secret bytes (best effort; Go may have copied them).
func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// hostKeyCallback builds the policy: known_hosts match → ok; unknown → optional
// confirmation then record; changed → hard failure.
func hostKeyCallback(file string, confirm func(HostKeyChallenge) error, captured *ssh.PublicKey) (ssh.HostKeyCallback, error) {
	if file == "" {
		return nil, errors.New("known_hosts file is required")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(file, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	kh, err := knownhosts.New(file)
	if err != nil {
		return nil, err
	}
	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := kh(hostname, remote, key)
		if err == nil {
			*captured = key
			return nil
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return err
		}
		host, port := splitAddress(hostname)
		challenge := HostKeyChallenge{Host: host, Port: port, KeyType: key.Type(), Fingerprint: ssh.FingerprintSHA256(key)}
		if len(keyErr.Want) == 0 {
			if confirm == nil {
				return &HostKeyError{Host: host, Port: port, KeyType: challenge.KeyType, Fingerprint: challenge.Fingerprint, Reason: ErrHostKeyUnknown}
			}
			if err := confirm(challenge); err != nil {
				return fmt.Errorf("%w: %v", ErrHostKeyRejected, err)
			}
			if err := appendKnownHost(file, hostname, key); err != nil {
				return err
			}
			*captured = key
			return nil
		}
		known := make([]string, 0, len(keyErr.Want))
		for _, k := range keyErr.Want {
			known = append(known, k.Key.Type()+" "+ssh.FingerprintSHA256(k.Key))
		}
		return &HostKeyError{Host: host, Port: port, KeyType: challenge.KeyType, Fingerprint: challenge.Fingerprint, Known: known, Reason: ErrHostKeyChanged}
	}, nil
}

func splitAddress(addr string) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, 22
	}
	port := 22
	_, _ = fmt.Sscan(portStr, &port)
	return host, port
}

func appendKnownHost(file, hostname string, key ssh.PublicKey) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.WriteString(f, knownhosts.Line([]string{hostname}, key)+"\n")
	return err
}

// NewSession opens a new session channel on the final hop.
func (c *Conn) NewSession() (*ssh.Session, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	return c.client.NewSession()
}

// Client exposes the underlying client for advanced use (tunnels, sftp).
func (c *Conn) Client() *ssh.Client { return c.client }

// DialTCP opens a direct-tcpip channel from the final hop.
func (c *Conn) DialTCP(addr string) (net.Conn, error) {
	return c.client.Dial("tcp", addr)
}

// ExecResult reports a command execution on the final hop.
type ExecResult struct {
	Stdout          string
	Stderr          string
	ExitCode        *int // nil when the exit status could not be obtained or the process was killed by a signal
	Signaled        bool // the process was killed by a signal; Signal names it
	Signal          string
	StdoutTruncated bool  // more than the stdout cap was produced; Stdout holds the first bytes
	StderrTruncated bool  // more than the stderr cap was produced; Stderr holds the first bytes
	StdoutBytes     int64 // total bytes the command wrote to stdout, including those not kept
	StderrBytes     int64 // total bytes the command wrote to stderr, including those not kept
	DurationMS      int64
}

// DefaultMaxOutputBytes caps the stdout and the stderr that Exec keeps when
// no ExecOption overrides it (the same default as termx.RunOptions).
const DefaultMaxOutputBytes = 8 << 20

// defaultCancelGrace is how long a command gets to exit after Exec sent it
// TERM on context cancellation before its session is closed underneath it.
const defaultCancelGrace = 2 * time.Second

// ExecOptions bounds the resources one Exec may consume. The zero value
// selects the defaults.
type ExecOptions struct {
	// Stream, when set, receives the command's standard output as it
	// arrives (in addition to the buffered copy). The stream must not
	// block for long: the exec channel applies backpressure to the remote
	// command while a write is slow.
	Stream io.Writer

	MaxStdoutBytes int           // bytes of stdout kept in ExecResult.Stdout; default DefaultMaxOutputBytes
	MaxStderrBytes int           // bytes of stderr kept in ExecResult.Stderr; default DefaultMaxOutputBytes
	CancelGrace    time.Duration // grace period after TERM on cancellation; default 2s
	// Input is written to the command's standard input, which is then
	// closed so the remote command observes EOF.
	Input []byte
	// PTY requests a pseudo-terminal (xterm-256color, 24x80) for the
	// command. Terminal output is merged by the server into stdout.
	PTY bool
	// KeepStdin keeps the stdin pipe open after Input is written so the
	// caller can supply more input while the command runs (Q42). Without
	// it stdin is closed after the initial Input and the command observes
	// EOF.
	KeepStdin bool
}

// ExecOption customises Exec.
type ExecOption func(*ExecOptions)

// WithMaxOutputBytes caps the stdout and the stderr that Exec keeps at n
// bytes each.
func WithMaxOutputBytes(n int) ExecOption {
	return func(o *ExecOptions) { o.MaxStdoutBytes, o.MaxStderrBytes = n, n }
}

// WithMaxStdoutBytes caps the stdout that Exec keeps at n bytes.
func WithMaxStdoutBytes(n int) ExecOption {
	return func(o *ExecOptions) { o.MaxStdoutBytes = n }
}

// WithMaxStderrBytes caps the stderr that Exec keeps at n bytes.
func WithMaxStderrBytes(n int) ExecOption {
	return func(o *ExecOptions) { o.MaxStderrBytes = n }
}

// WithStream directs live standard output to w in addition to the buffered
// copy returned by Wait.
func WithStream(w io.Writer) ExecOption {
	return func(o *ExecOptions) { o.Stream = w }
}

// WithCancelGrace sets how long a command gets to exit after Exec sent it
// TERM on context cancellation before its session is closed.
func WithCancelGrace(d time.Duration) ExecOption {
	return func(o *ExecOptions) { o.CancelGrace = d }
}

// WithInput supplies the command's standard input. The channel's stdin is
// closed right after the bytes are written.
func WithInput(in []byte) ExecOption {
	return func(o *ExecOptions) { o.Input = in }
}

// WithPTY requests a pseudo-terminal for the command.
func WithPTY() ExecOption {
	return func(o *ExecOptions) { o.PTY = true }
}

// WithKeepStdin keeps stdin open after the initial input is written so
// ExecProcess.WriteInput can supply interactive answers later.
func WithKeepStdin() ExecOption {
	return func(o *ExecOptions) { o.KeepStdin = true }
}

// ExecProcess is a command started with Conn.StartExec. Call Wait for the
// receipt, Signal to deliver a signal, or Stop to terminate it.
//
// Values in env are requested as environment variables; servers may reject
// them (set them in the command when they matter).
//
// The command is bounded by ctx: when ctx ends, Exec sends the remote process
// TERM, waits up to CancelGrace for it to exit and then closes the session,
// returning an error that wraps ctx.Err() together with the output collected
// so far. Output is capped at MaxStdoutBytes/MaxStderrBytes: the rest is
// drained and counted, never kept, so a remote firehose cannot exhaust memory.
// A process killed by a signal reports Signaled and Signal with a nil ExitCode.
// ExecProcess is a running exec channel.
//
// Wait blocks until the remote
// command has ended (or the channel closed) and returns its receipt;
// Signal and Close let the caller stop it. Every method is safe to call
// from any goroutine; Signal after Wait has returned is a no-op.
type ExecProcess struct {
	start      time.Time
	cfg        ExecOptions
	stdout     *limitedBuffer
	stderr     *limitedBuffer
	sessionCh  chan *ssh.Session
	started    chan struct{} // closed once the server accepted the exec request
	stdinReady chan struct{}
	stdinMu    sync.Mutex
	stdin      io.WriteCloser
	stdinDone  bool
	result     ExecResult
	resultErr  error
	finished   chan struct{} // closed after publishing the immutable receipt
	closeOnce  sync.Once
}

// StartExec starts cmd on a new channel without waiting for it.
func (c *Conn) StartExec(ctx context.Context, cmd string, env map[string]string, opts ...ExecOption) (*ExecProcess, error) {
	cfg := ExecOptions{MaxStdoutBytes: DefaultMaxOutputBytes, MaxStderrBytes: DefaultMaxOutputBytes, CancelGrace: defaultCancelGrace}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("sshx: exec not started: %w", err)
	}
	p := &ExecProcess{
		start:      time.Now(),
		cfg:        cfg,
		stdout:     &limitedBuffer{max: cfg.MaxStdoutBytes},
		stderr:     &limitedBuffer{max: cfg.MaxStderrBytes},
		sessionCh:  make(chan *ssh.Session, 1),
		started:    make(chan struct{}),
		stdinReady: make(chan struct{}),
		finished:   make(chan struct{}),
	}
	// The session runs in its own goroutine so the caller can end a
	// command that ignores signals; the session is published as soon as it
	// exists so that Stop can signal it even while it is being set up.
	go func() {
		finish := func(err error) {
			p.result, p.resultErr = finishExec(p.stdout, p.stderr, p.start, err, nil)
			close(p.finished)
		}
		sess, err := c.NewSession()
		if err != nil {
			finish(err)
			return
		}
		p.sessionCh <- sess
		defer func() { _ = sess.Close() }()
		for k, v := range env {
			// Servers may reject env requests; ignore (set them in the
			// command instead).
			_ = sess.Setenv(k, v)
		}
		var stdout io.Writer = p.stdout
		if cfg.Stream != nil {
			// Tee live output to the caller's stream (bounded by the
			// caller) while the limited buffer keeps the receipt copy.
			stdout = io.MultiWriter(cfg.Stream, p.stdout)
		}
		sess.Stdout = stdout
		sess.Stderr = p.stderr
		if cfg.PTY {
			if err := sess.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{ssh.ECHO: 0}); err != nil {
				finish(err)
				return
			}
		}
		stdin, err := sess.StdinPipe()
		if err != nil {
			finish(err)
			return
		}
		p.stdinMu.Lock()
		p.stdin = stdin
		p.stdinMu.Unlock()
		close(p.stdinReady)
		// Without a PTY, close stdin after writing input so commands that
		// read input observe EOF. With a PTY, closing the channel hangs up
		// the terminal; leave stdin open and let the command end on its own
		// or via input such as ^D. KeepStdin extends this to non-PTY
		// channels that expect further answers (Q42).
		go func() {
			p.stdinMu.Lock()
			if len(cfg.Input) > 0 {
				_, _ = stdin.Write(cfg.Input)
			}
			closeStdin := !cfg.PTY && !cfg.KeepStdin
			if closeStdin {
				p.stdinDone = true
				_ = stdin.Close()
			}
			p.stdinMu.Unlock()
		}()
		// Publish readiness only after the exec request was accepted: the
		// server has no process to signal before that point, so a signal sent
		// earlier would be rejected and lost.
		if err := sess.Start(cmd); err != nil {
			finish(err)
			return
		}
		close(p.started)
		finish(sess.Wait())
	}()
	return p, nil
}

// Exec runs cmd and waits for it or for ctx to end. On cancellation the
// remote process is asked to terminate and the channel is closed after
// the configured grace period; the result then describes a ctx-aborted
// run.
func (c *Conn) Exec(ctx context.Context, cmd string, env map[string]string, opts ...ExecOption) (ExecResult, error) {
	p, err := c.StartExec(ctx, cmd, env, opts...)
	if err != nil {
		return ExecResult{}, err
	}
	if ctx.Done() != nil {
		stop := context.AfterFunc(ctx, func() { p.Stop(p.cfg.CancelGrace) })
		defer stop()
	}
	res, err := p.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		// The context ended the command: whatever status the server
		// reported afterwards describes the interruption, not the command.
		return res, fmt.Errorf("sshx: exec aborted: %w", ctxErr)
	}
	return res, err
}

// Wait blocks until the command has ended and returns its receipt. Wait
// may be called more than once; every call returns the same result.
func (p *ExecProcess) Wait() (ExecResult, error) {
	<-p.finished
	result := p.result
	if result.ExitCode != nil {
		code := *result.ExitCode
		result.ExitCode = &code
	}
	return result, p.resultErr
}

// Signal sends an RFC 4254 signal request to the remote process
// ("INT", "TERM", "KILL", ...). It reports whether the server accepted
// the request; acceptance does not prove the process stopped.
func (p *ExecProcess) Signal(sig string) error {
	select {
	case <-p.finished:
		return ErrClosed
	default:
	}
	var sess *ssh.Session
	timer := time.NewTimer(p.cfg.CancelGrace)
	defer timer.Stop()
	for sess == nil {
		select {
		case sess = <-p.sessionCh:
			p.sessionCh <- sess // keep it for later callers
		case <-p.finished:
			return ErrClosed
		case <-timer.C:
			return ErrClosed
		}
	}
	// Wait until the server accepted the exec request; before that there is
	// no remote process and the signal request would be rejected and lost.
	select {
	case <-p.started:
	case <-p.finished:
		return ErrClosed
	case <-timer.C:
		return ErrClosed
	}
	// Writes on a stalled transport can block: signal from a helper so the
	// caller is not held hostage by the network.
	done := make(chan error, 1)
	go func() { done <- sess.Signal(ssh.Signal(sig)) }()
	select {
	case err := <-done:
		return err
	case <-time.After(p.cfg.CancelGrace):
		return ErrTimeout
	}
}

// Stop asks the remote process to terminate and, when it has not ended
// within grace, closes the channel. It is idempotent.
func (p *ExecProcess) Stop(grace time.Duration) {
	p.closeOnce.Do(func() {
		go func() {
			_ = p.Signal("TERM")
			timer := time.NewTimer(grace)
			defer timer.Stop()
			select {
			case <-p.finished:
				return
			case <-timer.C:
			}
			select {
			case sess := <-p.sessionCh:
				p.sessionCh <- sess
				_ = sess.Close()
			case <-time.After(grace):
			}
		}()
	})
}

// WriteInput writes bytes to the command's standard input while it runs.
// It is only useful when the process was started with WithPTY or
// WithKeepStdin; otherwise stdin is already closed and ErrClosed is
// returned. Input is sent raw: callers redact secrets from their own logs.
func (p *ExecProcess) WriteInput(b []byte) error {
	select {
	case <-p.finished:
		return ErrClosed
	case <-p.stdinReady:
	}
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.stdin == nil || p.stdinDone {
		return ErrClosed
	}
	select {
	case <-p.finished:
		return ErrClosed
	default:
	}
	if _, err := p.stdin.Write(b); err != nil {
		return err
	}
	return nil
}

// CloseInput closes the command's stdin. It is idempotent.
func (p *ExecProcess) CloseInput() error {
	select {
	case <-p.stdinReady:
	case <-p.finished:
		return nil
	}
	p.stdinMu.Lock()
	defer p.stdinMu.Unlock()
	if p.stdin == nil || p.stdinDone {
		return nil
	}
	p.stdinDone = true
	return p.stdin.Close()
}

// finishExec assembles the result from the output collected so far and
// classifies how the command ended. ctxErr is set when the context ended the
// command, in which case the exit status carries no information.
func finishExec(stdout, stderr *limitedBuffer, start time.Time, runErr, ctxErr error) (ExecResult, error) {
	res := ExecResult{DurationMS: time.Since(start).Milliseconds()}
	res.Stdout, res.StdoutTruncated, res.StdoutBytes = stdout.snapshot()
	res.Stderr, res.StderrTruncated, res.StderrBytes = stderr.snapshot()
	if ctxErr != nil {
		return res, fmt.Errorf("sshx: exec aborted: %w", ctxErr)
	}
	if runErr == nil {
		zero := 0
		res.ExitCode = &zero
		return res, nil
	}
	var ee *ssh.ExitError
	if errors.As(runErr, &ee) {
		if sig := ee.Signal(); sig != "" {
			// exit-signal: the server reported a signal, not an exit status.
			res.Signaled, res.Signal = true, sig
			return res, nil
		}
		code := ee.ExitStatus()
		res.ExitCode = &code
		return res, nil
	}
	var missing *ssh.ExitMissingError
	if errors.As(runErr, &missing) {
		// Channel closed without exit-status or exit-signal: the outcome is
		// genuinely unknown and must not be reported as success.
		return res, fmt.Errorf("%w: %v", ErrExitUnknown, runErr)
	}
	return res, classifyHandshakeError(runErr)
}

// limitedBuffer keeps the first max bytes written to it, drains and counts
// the rest, and never fails a writer: the command still runs to completion
// and reports its exit status while memory stays bounded by the cap.
type limitedBuffer struct {
	mu        sync.Mutex
	max       int
	buf       []byte
	total     int64
	truncated bool
}

// Write implements io.Writer.
func (b *limitedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.total += int64(len(p))
	if room := b.max - len(b.buf); room < len(p) {
		b.truncated = true
		if room > 0 {
			b.buf = append(b.buf, p[:room]...)
		}
		return len(p), nil
	}
	b.buf = append(b.buf, p...)
	return len(p), nil
}

// WriteString implements io.StringWriter.
func (b *limitedBuffer) WriteString(s string) (int, error) { return b.Write([]byte(s)) }

// snapshot returns the kept bytes, whether anything was dropped, and the
// total number of bytes written so far.
func (b *limitedBuffer) snapshot() (string, bool, int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf), b.truncated, b.total
}

// Identity returns the verified identity of the final hop.
func (c *Conn) Identity() Identity { return c.ident }

// Path returns every hop of the connection path, final hop last.
func (c *Conn) Path() []Identity {
	return append([]Identity(nil), c.path...)
}

// Ping sends a keepalive-style global request and waits for the reply or
// the context. It is the cheap liveness check used before a pooled
// connection is handed out again.
func (c *Conn) Ping(ctx context.Context) error {
	done := make(chan error, 1)
	go func() {
		_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
		done <- err
	}()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("%w: %v", ErrConnectionLost, err)
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrConnectionLost
	}
}

// Done returns a channel that is closed once the connection is no longer
// usable: by Close, by the keepalive watchdog after repeated failures, when
// the remote side drops the connection, or when the context of Dial is
// cancelled.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close closes every connection of the path. It is idempotent. The first
// close returns the teardown error; later calls return the reason the
// connection was shut down (nil for a local Close, ErrKeepalive or
// ErrConnectionLost otherwise).
func (c *Conn) Close() error { return c.shutdown(nil) }

// shutdown tears the connection down once. The first caller wins: it records
// reason (nil for a local Close) before closing anything, so a keepalive
// failure or a lost transport is never overwritten by a concurrent Close.
// It returns reason, or the teardown error when reason is nil.
func (c *Conn) shutdown(reason error) error {
	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		c.mu.Unlock()
		return err
	}
	c.closed = true
	c.closeErr = reason
	client, clients, raw, stop := c.client, c.clients, c.raw, c.keepaliveStop
	c.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	var first error
	// Close every hop's SSH client in reverse order so intermediate jump
	// clients, read-loop goroutines, and TCP sockets do not leak (CON-2).
	if len(clients) > 0 {
		for i := len(clients) - 1; i >= 0; i-- {
			if err := clients[i].Close(); err != nil && first == nil {
				first = err
			}
		}
	} else if client != nil {
		first = client.Close()
	}
	if len(clients) == 0 && client == nil {
		for _, r := range raw {
			if err := r.Close(); err != nil && first == nil {
				first = err
			}
		}
	}
	c.closeOnce.Do(func() { close(c.done) })
	if reason != nil {
		return reason
	}
	return first
}

// Keepalive policy: a probe that is still unanswered one reply window later
// counts as a miss, and so does a transport error; the connection is shut
// down after the configured number of consecutive misses. Any reply, including a
// failure reply to the unknown request type, proves the transport is alive.
const (
	minKeepaliveReplyWindow = time.Second
	tcpKeepAlivePeriod      = 30 * time.Second
)

// keepaliveLoop sends a keepalive probe every interval until the connection
// is shut down. SendRequest with wantReply blocks until the reply or the end
// of the connection, so each probe runs in its own goroutine and is judged by
// the clock instead of blocking the loop.
func keepaliveFailures(n int) int {
	if n <= 0 {
		return DefaultKeepaliveFailures
	}
	return n
}

func (c *Conn) keepaliveLoop(interval time.Duration, maxFailures int) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	window := max(interval, minKeepaliveReplyWindow)
	type probe struct {
		result chan error
		sent   time.Time
	}
	var pending probe
	pending.result = make(chan error, 1)
	failures := 0
	miss := func(err error) bool {
		failures++
		c.logger.Debug("sshx: keepalive failed", "attempt", failures, "err", err)
		if failures < maxFailures {
			return false
		}
		_ = c.shutdown(fmt.Errorf("%w: %d consecutive probes failed: %v", ErrKeepalive, failures, err))
		return true
	}
	for {
		var now time.Time
		select {
		case <-c.keepaliveStop:
			return
		case <-c.done:
			return
		case now = <-ticker.C:
		}
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return
		}
		if !pending.sent.IsZero() {
			select {
			case err := <-pending.result:
				pending = probe{result: make(chan error, 1)}
				if err != nil {
					if miss(err) {
						return
					}
				} else {
					failures = 0
				}
			default:
				if now.Sub(pending.sent) < window {
					continue // still within the reply window
				}
				pending = probe{result: make(chan error, 1)}
				if miss(errors.New("no reply within " + window.String())) {
					return
				}
			}
		}
		// Only one probe is in flight at a time.
		pending.sent = time.Now()
		result := pending.result
		go func() {
			_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
			result <- err
		}()
	}
}

// setTCPKeepAlive enables kernel keepalive probes on a TCP connection so a
// silently dropped peer is noticed even without an sshx keepalive interval.
func setTCPKeepAlive(conn net.Conn) {
	if tcp, ok := conn.(*net.TCPConn); ok {
		_ = tcp.SetKeepAlive(true)
		_ = tcp.SetKeepAlivePeriod(tcpKeepAlivePeriod)
	}
}
