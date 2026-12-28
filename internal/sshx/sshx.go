// Package sshx implements the SSH client layer used by MSSH: dialling a
// target directly or through a chain of jump hosts (direct-tcpip), enforcing a
// strict host-key policy (known_hosts, optional trust-on-first-use confirmation,
// hard failure on key change before any credential is sent), pluggable
// authentication (password, private key with passphrase, ssh-agent,
// keyboard-interactive, certificate), a keepalive watchdog and an exec helper
// that reports exit status faithfully (nil when unavailable).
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
	"strings"
	"sync"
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

// Identity describes a verified hop of an established connection path.
type Identity struct {
	Host        string
	Port        int
	User        string
	HostKey     ssh.PublicKey
	Fingerprint string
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

// Errors reported by Dial. All are wrapped; use errors.Is.
var (
	ErrHostKeyUnknown  = errors.New("sshx: host key is not in known_hosts")
	ErrHostKeyChanged  = errors.New("sshx: host key has changed")
	ErrAuthFailed      = errors.New("sshx: authentication failed")
	ErrSecretNotFound  = errors.New("sshx: credential reference not found")
	ErrConnect         = errors.New("sshx: connection failed")
	ErrTimeout         = errors.New("sshx: timed out")
	ErrKeepalive       = errors.New("sshx: keepalive failed")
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
	KnownHostsFile string // written with 0600 when missing
	HostKeyConfirm func(HostKeyChallenge) error
	Timeout        time.Duration // per hop; default 15s
	Keepalive      time.Duration // 0 disables
	Logger         *slog.Logger
}

// Conn is an established SSH connection to the final target of a path.
type Conn struct {
	client *ssh.Client
	ident  Identity
	path   []Identity
	raw    []net.Conn // underlying connections of every hop, closed together

	mu            sync.Mutex
	closed        bool
	closeErr      error
	done          chan struct{}
	closeOnce     sync.Once
	keepaliveStop chan struct{}
	logger        *slog.Logger
}

// Dial establishes the connection path and authenticates to every hop.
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
	var hopAddr string
	for i, hop := range hops {
		if len(hop.Auth) == 0 {
			return nil, &HopError{Index: i, Host: hop.Host, User: hop.User, Err: ErrNoAuthMethods}
		}
		auth, authClosers, err := buildAuthMethods(ctx, hop.Auth, opt.Secrets)
		if err != nil {
			return nil, &HopError{Index: i, Host: hop.Host, User: hop.User, Err: err}
		}
		closeAuthClosers := func() {
			for _, cl := range authClosers {
				_ = cl.Close()
			}
		}
		var verified ssh.PublicKey
		hostKeyCB, err := hostKeyCallback(opt.KnownHostsFile, opt.HostKeyConfirm, &verified)
		if err != nil {
			return nil, err
		}
		addr := hop.Address()
		cfg := &ssh.ClientConfig{
			User:            hop.User,
			Auth:            auth,
			HostKeyCallback: hostKeyCB,
			Timeout:         timeout,
		}
		var (
			rawConn net.Conn
			client  *ssh.Client
		)
		if i == 0 {
			rawConn, err = net.DialTimeout("tcp", addr, timeout)
			if err != nil {
				closeAuthClosers()
				return nil, &HopError{Index: i, Host: hop.Host, User: hop.User, Err: fmt.Errorf("%w: %s: %v", ErrConnect, addr, err)}
			}
			client, err = handshake(ctx, rawConn, addr, cfg)
		} else {
			// direct-tcpip through the previous hop
			var tun net.Conn
			tun, err = c.client.Dial("tcp", addr)
			if err != nil {
				closeAuthClosers()
				return nil, &HopError{Index: i, Host: hop.Host, User: hop.User, Err: fmt.Errorf("%w: via %s: %v", ErrConnect, hopAddr, err)}
			}
			rawConn = tun
			client, err = handshake(ctx, tun, addr, cfg)
		}
		closeAuthClosers()
		if err != nil {
			_ = rawConn.Close()
			_ = c.Close()
			return nil, &HopError{Index: i, Host: hop.Host, User: hop.User, Err: classifyHandshakeError(err)}
		}
		ident := Identity{Host: hop.Host, Port: hop.Port, User: hop.User, HostKey: verified}
		if verified != nil {
			ident.Fingerprint = ssh.FingerprintSHA256(verified)
		}
		c.path = append(c.path, ident)
		c.client = client
		c.raw = append(c.raw, rawConn)
		hopAddr = addr
	}
	c.ident = c.path[len(c.path)-1]
	if opt.Keepalive > 0 {
		c.keepaliveStop = make(chan struct{})
		go c.keepaliveLoop(opt.Keepalive)
	}
	// Stop when the context is cancelled.
	go func() {
		select {
		case <-ctx.Done():
			_ = c.Close()
		case <-c.done:
		}
	}()
	return c, nil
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

func handshake(ctx context.Context, raw net.Conn, addr string, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	if deadline, ok := ctx.Deadline(); ok {
		_ = raw.SetDeadline(deadline)
	}
	cc, chans, reqs, err := ssh.NewClientConn(raw, addr, cfg)
	if err != nil {
		return nil, err
	}
	_ = raw.SetDeadline(time.Time{})
	return ssh.NewClient(cc, chans, reqs), nil
}

// buildAuthMethods resolves every credential reference of a hop up front so
// a missing reference fails before any network connection is attempted, and so
// secret values live only for the duration of the handshake.
func buildAuthMethods(ctx context.Context, methods []AuthMethod, secrets Secrets) ([]ssh.AuthMethod, []io.Closer, error) {
	var closers []io.Closer
	out := make([]ssh.AuthMethod, 0, len(methods))
	for _, m := range methods {
		switch m.Type {
		case AuthPassword:
			if m.CredentialRef == "" {
				return nil, nil, fmt.Errorf("password auth needs a credential reference")
			}
			pw, err := secrets.Resolve(ctx, m.CredentialRef)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, ssh.Password(string(pw)))
		case AuthPublicKey, AuthCertificate:
			signer, err := loadSigner(ctx, secrets, m.KeyPath, m.KeyData, m.PassphraseRef)
			if err != nil {
				return nil, nil, err
			}
			if m.Type == AuthPublicKey {
				out = append(out, ssh.PublicKeys(signer))
				continue
			}
			pub, err := ssh.ParsePublicKey(m.Certificate)
			if err != nil {
				return nil, nil, fmt.Errorf("certificate: %w", err)
			}
			cert, ok := pub.(*ssh.Certificate)
			if !ok {
				return nil, nil, errors.New("credential is not an SSH certificate")
			}
			certSigner, err := ssh.NewCertSigner(cert, signer)
			if err != nil {
				return nil, nil, err
			}
			out = append(out, ssh.PublicKeys(certSigner))
		case AuthAgent:
			if m.AgentSocket == "" {
				return nil, nil, fmt.Errorf("%w: agent socket not configured", ErrAuthFailed)
			}
			conn, err := net.Dial("unix", m.AgentSocket)
			if err != nil {
				return nil, nil, fmt.Errorf("%w: ssh-agent unavailable: %v", ErrAuthFailed, err)
			}
			agentClient := agent.NewClient(conn)
			signers, err := agentClient.Signers()
			if err != nil {
				_ = conn.Close()
				return nil, nil, fmt.Errorf("%w: ssh-agent: %v", ErrAuthFailed, err)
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
			return nil, nil, fmt.Errorf("unsupported auth type %q", m.Type)
		}
	}
	return out, closers, nil
}

func loadSigner(ctx context.Context, secrets Secrets, keyPath string, keyData []byte, passRef string) (ssh.Signer, error) {
	data := keyData
	var err error
	if len(data) == 0 && keyPath != "" {
		data, err = os.ReadFile(keyPath)
		if err != nil {
			return nil, err
		}
	}
	if len(data) == 0 {
		return nil, errors.New("no private key material")
	}
	if passRef != "" {
		pass, err := secrets.Resolve(ctx, passRef)
		if err != nil {
			return nil, err
		}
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
	Stdout     string
	Stderr     string
	ExitCode   *int // nil when the exit status could not be obtained
	Signaled   bool
	Signal     string
	DurationMS int64
}

// Exec runs a command in a new session and collects its output.
func (c *Conn) Exec(_ context.Context, cmd string, env map[string]string) (ExecResult, error) {
	start := time.Now()
	sess, err := c.NewSession()
	if err != nil {
		return ExecResult{}, err
	}
	defer func() { _ = sess.Close() }()
	for k, v := range env {
		// Servers may reject env requests; ignore (set in the command instead).
		_ = sess.Setenv(k, v)
	}
	var stdout, stderr strings.Builder
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	runErr := sess.Run(cmd)
	res := ExecResult{Stdout: stdout.String(), Stderr: stderr.String(), DurationMS: time.Since(start).Milliseconds()}
	if runErr != nil {
		var ee *ssh.ExitError
		if errors.As(runErr, &ee) {
			code := ee.ExitStatus()
			res.ExitCode = &code
			if sig := ee.Signal(); sig != "" {
				res.Signaled = true
				res.Signal = sig
			}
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
	zero := 0
	res.ExitCode = &zero
	return res, nil
}

// Identity returns the verified identity of the final hop.
func (c *Conn) Identity() Identity { return c.ident }

// Path returns every hop of the connection path, final hop last.
func (c *Conn) Path() []Identity {
	return append([]Identity(nil), c.path...)
}

// Done is closed when the connection is closed, by Close, by the keepalive
// watchdog after repeated failures, or by a context cancellation.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close closes every connection of the path. It is idempotent.
func (c *Conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return c.closeErr
	}
	c.closed = true
	c.mu.Unlock()
	if c.keepaliveStop != nil {
		select {
		case <-c.keepaliveStop:
		default:
			close(c.keepaliveStop)
		}
	}
	var first error
	if c.client != nil {
		first = c.client.Close()
	}
	for _, r := range c.raw {
		if err := r.Close(); err != nil && first == nil {
			first = err
		}
	}
	c.closeOnce.Do(func() { close(c.done) })
	return first
}

func (c *Conn) keepaliveLoop(interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	failures := 0
	for {
		select {
		case <-c.keepaliveStop:
			return
		case <-c.done:
			return
		case <-ticker.C:
		}
		c.mu.Lock()
		closed := c.closed
		c.mu.Unlock()
		if closed {
			return
		}
		// Any reply (even a failure reply to the unknown request type) proves
		// the transport is alive; only a transport error counts as a miss.
		_, _, err := c.client.SendRequest("keepalive@openssh.com", true, nil)
		if err == nil {
			failures = 0
			continue
		}
		failures++
		c.logger.Debug("sshx: keepalive failed", "attempt", failures, "err", err)
		if failures >= 3 {
			c.mu.Lock()
			c.closed = true
			c.closeErr = fmt.Errorf("%w: %v", ErrKeepalive, err)
			c.mu.Unlock()
			_ = c.client.Close()
			c.closeOnce.Do(func() { close(c.done) })
			return
		}
	}
}
