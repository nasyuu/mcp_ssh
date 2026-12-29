//go:build unix

package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// User describes a login account emulated by a server.
type User struct {
	Name      string
	Password  string        // empty disables password auth for this user
	PublicKey ssh.PublicKey // optional; enables publickey auth when set
	MFA       string        // when InteractiveAuth is on, a second "Verification code:" prompt
	Home      string        // defaults to <root>/home/<Name>
	Prompt    string        // defaults to "[<name>@<hostname>]$ "
}

// SuProfile describes a target of the emulated `su` command. Password and MFA
// are optional challenge prompts; HideIdentity leaves the reported identity
// unchanged (used to test the "identity unknown, deny writes" path).
type SuProfile struct {
	Password     string
	MFA          string
	Home         string // defaults to <root>/home/<target>
	Prompt       string // defaults to "[<target>@<hostname> <home-base>]$ "
	HideIdentity bool
}

// Options configures one fixture server.
type Options struct {
	Hostname    string // defaults to node-a, node-b, ... per environment
	Users       []User
	Su          map[string]SuProfile // key: target user name
	DisableSFTP bool
	DisableExec bool
	// DisableForwarding rejects direct-tcpip channels, exercising a jump host
	// that offers no relay capability (Q91).
	DisableForwarding bool
	// SFTPRoot is the directory the sftp view is rooted at. Empty roots the
	// view at the session user's home (remote "/" is the home directory);
	// a non-empty path gives every user the same view (remote "/" is
	// SFTPRoot), so paths of different users can be addressed in one
	// session.
	SFTPRoot        string
	Motd            string
	Logger          *slog.Logger
	HostKey         ssh.Signer // generated (ed25519) when nil
	InteractiveAuth bool       // advertise keyboard-interactive (password + optional MFA)
	// ExtraPath is prepended to the shells' PATH (for example the directory
	// holding a tmux binary so tmux modes can be exercised end to end).
	ExtraPath []string
}

// Env owns the temporary root directory shared by every server of one test:
// the shared bin directory with the shims, the fixture known_hosts file and
// the per-user home directories.
type Env struct {
	root       string
	tmuxDir    string // short private path for tmux sockets (macOS limits sun_path to 104 bytes)
	mu         sync.Mutex
	seq        int
	servers    []*Server
	knownHosts []string
}

// NewEnv creates an environment rooted in the test's temporary directory.
func NewEnv(t testing.TB) *Env {
	t.Helper()
	root := t.TempDir()
	e := &Env{root: root}
	if dir, err := os.MkdirTemp("", "mssh-tmux-"); err == nil {
		e.tmuxDir = dir
	} else {
		t.Fatalf("sshtest: tmux socket dir: %v", err)
	}
	if err := e.writeShims(); err != nil {
		t.Fatalf("sshtest: write shims: %v", err)
	}
	// The interactive fixture shells are not login shells, so they never read
	// ~/.profile. POSIX sh reads $ENV for interactive shells instead. bash 3.2
	// (macOS /bin/sh) re-enables job control after it finishes the startup
	// files, so `set +m` alone is undone; running it from PROMPT_COMMAND
	// applies it again before the first prompt is printed. With job control
	// on, bash 3.2 occasionally prints a setpgid race into the terminal
	// under load, which corrupted bounded probe output.
	if err := os.WriteFile(filepath.Join(root, "shellrc"), []byte("set +m\nPROMPT_COMMAND='set +m'\n"), 0o644); err != nil {
		t.Fatalf("sshtest: shell rc: %v", err)
	}
	t.Cleanup(e.killTMUX)
	t.Cleanup(e.Close)
	return e
}

// killTMUX stops any tmux server the fixture shells may have started
// (best effort; the socket directory is private to the environment).
func (e *Env) killTMUX() {
	if e.tmuxDir == "" {
		return
	}
	cmd := exec.Command("tmux", "kill-server")
	cmd.Env = append(os.Environ(), "TMUX_TMPDIR="+e.tmuxDir)
	_ = cmd.Run()
	_ = os.RemoveAll(e.tmuxDir)
}

// Root returns the environment's temporary root directory.
func (e *Env) Root() string { return e.root }

// KnownHostsFile returns the path of the shared known_hosts file that already
// trusts every server started in this environment.
func (e *Env) KnownHostsFile() string { return filepath.Join(e.root, "known_hosts") }

// KnownHostsLines returns the known_hosts lines for every started server.
func (e *Env) KnownHostsLines() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.knownHosts...)
}

// Close stops every server started in the environment.
func (e *Env) Close() {
	e.mu.Lock()
	servers := append([]*Server(nil), e.servers...)
	e.mu.Unlock()
	for _, s := range servers {
		_ = s.Close()
	}
	if e.tmuxDir != "" {
		_ = os.RemoveAll(e.tmuxDir)
	}
}

// Start starts a server on 127.0.0.1 with an ephemeral port. The server is
// closed automatically when the test ends.
func (e *Env) Start(t testing.TB, opt Options) *Server {
	t.Helper()
	if len(opt.ExtraPath) > 0 {
		if err := e.writeTMUXShim(opt.ExtraPath); err != nil {
			t.Fatalf("sshtest: tmux shim: %v", err)
		}
	}
	e.mu.Lock()
	e.seq++
	host := opt.Hostname
	if host == "" {
		host = fmt.Sprintf("node-%c", 'a'+e.seq-1)
	}
	e.mu.Unlock()

	signer := opt.HostKey
	if signer == nil {
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("sshtest: host key: %v", err)
		}
		if signer, err = ssh.NewSignerFromKey(key); err != nil {
			t.Fatalf("sshtest: signer: %v", err)
		}
	}
	logger := opt.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	s := &Server{
		env:      e,
		hostname: host,
		signer:   signer,
		opts:     opt,
		users:    map[string]*User{},
		conns:    map[net.Conn]struct{}{},
		logger:   logger,
		closed:   make(chan struct{}),
	}
	for _, u := range opt.Users {
		u := u
		if u.Home == "" {
			u.Home = filepath.Join(e.root, "home", u.Name)
		}
		if u.Prompt == "" {
			u.Prompt = fmt.Sprintf("[%s@%s]$ ", u.Name, host)
		}
		if err := os.MkdirAll(filepath.Join(u.Home, ".msshtest", "su"), 0o755); err != nil {
			t.Fatalf("sshtest: home: %v", err)
		}
		// Job control is switched off for interactive login shells: bash's
		// setpgid races under load on macOS and prints "child setpgid ...
		// Operation not permitted" into the terminal, which would make the
		// fixture's output non-deterministic. Without job control the
		// interrupt key reaches the whole foreground process group, which is
		// what the client's interrupt handling relies on anyway.
		if err := os.WriteFile(filepath.Join(u.Home, ".profile"), []byte("set +m\n"), 0o644); err != nil {
			t.Fatalf("sshtest: profile: %v", err)
		}
		for target, p := range opt.Su {
			if p.Home == "" {
				p.Home = filepath.Join(e.root, "home", target)
			}
			if err := os.MkdirAll(p.Home, 0o755); err != nil {
				t.Fatalf("sshtest: su home: %v", err)
			}
			if err := os.WriteFile(filepath.Join(p.Home, ".profile"), []byte("set +m\n"), 0o644); err != nil {
				t.Fatalf("sshtest: su profile: %v", err)
			}
			if p.Prompt == "" {
				p.Prompt = fmt.Sprintf("[%s@%s %s]$ ", target, host, filepath.Base(p.Home))
			}
			line := fmt.Sprintf("user=%s\nhome=%s\npassword=%s\nmfa=%s\nprompt=%s\n", target, p.Home, p.Password, p.MFA, strings.ReplaceAll(p.Prompt, "\n", ""))
			if p.HideIdentity {
				line += "hide_identity=1\n"
			}
			if err := os.WriteFile(filepath.Join(u.Home, ".msshtest", "su", target), []byte(line), 0o600); err != nil {
				t.Fatalf("sshtest: su profile: %v", err)
			}
		}
		s.users[u.Name] = &u
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("sshtest: listen: %v", err)
	}
	s.addr = ln.Addr().String()
	s.ln = ln

	e.mu.Lock()
	e.servers = append(e.servers, s)
	// OpenSSH requires the bracketed form for non-default ports.
	e.knownHosts = append(e.knownHosts, knownhosts.Line([]string{fmt.Sprintf("[127.0.0.1]:%d", ln.Addr().(*net.TCPAddr).Port)}, signer.PublicKey()))
	e.mu.Unlock()
	lines := strings.Join(e.KnownHostsLines(), "\n") + "\n"
	if err := os.WriteFile(e.KnownHostsFile(), []byte(lines), 0o600); err != nil {
		t.Fatalf("sshtest: known_hosts: %v", err)
	}

	go s.accept()
	t.Cleanup(func() { _ = s.Close() })
	return s
}

// Server is one running fixture SSH server.
type Server struct {
	env      *Env
	hostname string
	signer   ssh.Signer
	opts     Options
	users    map[string]*User
	logger   *slog.Logger
	ln       net.Listener
	addr     string

	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	procs   []*os.Process
	closed  chan struct{}
	closeOn bool
}

// Addr returns the "127.0.0.1:port" address of the server.
func (s *Server) Addr() string { return s.addr }

// Port returns the TCP port the server listens on.
func (s *Server) Port() int {
	_, port, _ := net.SplitHostPort(s.addr)
	n, _ := strconv.Atoi(port)
	return n
}

// Hostname returns the hostname reported by the hostname shim.
func (s *Server) Hostname() string { return s.hostname }

// HostKey returns the server's public host key.
func (s *Server) HostKey() ssh.PublicKey { return s.signer.PublicKey() }

// User returns the effective user record (name, home, prompt).
func (s *Server) User(name string) (User, bool) {
	u, ok := s.users[name]
	if !ok {
		return User{}, false
	}
	return *u, true
}

func (s *Server) sftpRoot(home string) string {
	if s.opts.SFTPRoot != "" {
		return s.opts.SFTPRoot
	}
	return home
}

// DropConnections closes every live TCP connection without notice (simulates
// a network failure).
func (s *Server) DropConnections() {
	s.mu.Lock()
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.mu.Unlock()
	for _, c := range conns {
		_ = c.Close()
	}
}

// Close stops the listener and every session process.
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closeOn {
		s.mu.Unlock()
		return nil
	}
	s.closeOn = true
	close(s.closed)
	procs := s.procs
	s.procs = nil
	ln := s.ln
	s.mu.Unlock()
	var first error
	if ln != nil {
		first = ln.Close()
	}
	for _, p := range procs {
		_ = syscall.Kill(-p.Pid, syscall.SIGKILL)
	}
	return first
}

func (s *Server) accept() {
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conns[conn] = struct{}{}
		s.mu.Unlock()
		go func() {
			defer func() {
				s.mu.Lock()
				delete(s.conns, conn)
				s.mu.Unlock()
			}()
			s.handleConn(conn)
		}()
	}
}

func (s *Server) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	cfg := &ssh.ServerConfig{
		ServerVersion: "SSH-2.0-MSSHTest_1.0",
		MaxAuthTries:  4,
		PasswordCallback: func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if u, ok := s.users[meta.User()]; ok && u.Password != "" && passwordEqual(u.Password, string(password)) {
				return &ssh.Permissions{}, nil
			}
			s.logger.Info("sshtest: password rejected", "user", meta.User())
			return nil, fmt.Errorf("password rejected for %q", meta.User())
		},
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if u, ok := s.users[meta.User()]; ok && u.PublicKey != nil && bytesEqual(u.PublicKey.Marshal(), key.Marshal()) {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("public key rejected for %q", meta.User())
		},
		KeyboardInteractiveCallback: func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			if !s.opts.InteractiveAuth {
				return nil, errors.New("keyboard-interactive disabled")
			}
			u, ok := s.users[meta.User()]
			if !ok || u.Password == "" {
				return nil, fmt.Errorf("user %q not found", meta.User())
			}
			questions, echos := []string{"Password: "}, []bool{false}
			if u.MFA != "" {
				questions = append(questions, "Verification code: ")
				echos = append(echos, false)
			}
			answers, err := challenge(meta.User(), "mssh-fixture", questions, echos)
			if err != nil {
				return nil, err
			}
			if len(answers) != len(questions) || answers[0] != u.Password || (u.MFA != "" && answers[1] != u.MFA) {
				return nil, errors.New("keyboard-interactive rejected")
			}
			return &ssh.Permissions{}, nil
		},
	}
	cfg.AddHostKey(s.signer)
	sconn, chans, reqs, err := ssh.NewServerConn(conn, cfg)
	if err != nil {
		s.logger.Info("sshtest: handshake failed", "err", err)
		return
	}
	defer func() { _ = sconn.Close() }()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		switch nch.ChannelType() {
		case "session":
			ch, creqs, err := nch.Accept()
			if err != nil {
				continue
			}
			go s.handleSession(sconn, sconn.User(), ch, creqs)
		case "direct-tcpip":
			go s.handleTCPIP(nch)
		default:
			_ = nch.Reject(ssh.UnknownChannelType, "unsupported channel type")
		}
	}
}

type tcpipPayload struct {
	Addr       string
	Port       uint32
	OriginAddr string
	OriginPort uint32
}

func (s *Server) handleTCPIP(nch ssh.NewChannel) {
	payload := tcpipPayload{}
	if err := ssh.Unmarshal(nch.ExtraData(), &payload); err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, "bad payload")
		return
	}
	if s.opts.DisableForwarding {
		_ = nch.Reject(ssh.Prohibited, "port forwarding is disabled")
		return
	}
	target := net.JoinHostPort(payload.Addr, fmt.Sprint(payload.Port))
	ip := net.ParseIP(payload.Addr)
	if ip == nil || !ip.IsLoopback() {
		_ = nch.Reject(ssh.Prohibited, "only loopback forwarding is permitted")
		return
	}
	upstream, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_ = nch.Reject(ssh.ConnectionFailed, err.Error())
		return
	}
	ch, reqs, err := nch.Accept()
	if err != nil {
		_ = upstream.Close()
		return
	}
	go ssh.DiscardRequests(reqs)
	defer func() { _ = upstream.Close() }()
	defer func() { _ = ch.Close() }()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(ch, upstream); _ = ch.CloseWrite(); done <- struct{}{} }()
	go func() { _, _ = io.Copy(upstream, ch); _ = upstream.Close(); done <- struct{}{} }()
	<-done
	<-done
}

type ptyInfo struct {
	Term  string
	Cols  uint32
	Rows  uint32
	PxW   uint32
	PxH   uint32
	Modes string
}

type session struct {
	server *Server
	user   string
	conn   ssh.Conn
	// agentForward records an accepted auth-agent-req@openssh.com request.
	agentForward bool
	mu           sync.Mutex
	proc         *os.Process
	master       *os.File
	// execPid is the process group leader of a running exec command
	// (zero for shells); "signal" requests are forwarded to it.
	execPid int
}

// signalByName maps RFC 4254 signal names to local signals.
var signalByName = map[string]syscall.Signal{
	"ABRT": syscall.SIGABRT, "ALRM": syscall.SIGALRM, "FPE": syscall.SIGFPE, "HUP": syscall.SIGHUP,
	"INT": syscall.SIGINT, "KILL": syscall.SIGKILL, "PIPE": syscall.SIGPIPE, "QUIT": syscall.SIGQUIT,
	"TERM": syscall.SIGTERM, "USR1": syscall.SIGUSR1, "USR2": syscall.SIGUSR2,
}

// rfcSignalName renders a local signal with its RFC 4254 name.
func rfcSignalName(sig syscall.Signal) string {
	for name, s := range signalByName {
		if s == sig {
			return name
		}
	}
	return sig.String()
}

// forwardSignal delivers a client signal request to the session's process
// group, like a real sshd would (Q48 end-to-end evidence).
func (sess *session) forwardSignal(name string) error {
	sig, ok := signalByName[name]
	if !ok {
		return fmt.Errorf("unknown signal %q", name)
	}
	sess.mu.Lock()
	pid := sess.execPid
	proc := sess.proc
	sess.mu.Unlock()
	if pid == 0 && proc != nil {
		pid = proc.Pid
	}
	if pid == 0 {
		return errors.New("no process to signal")
	}
	return syscall.Kill(-pid, sig)
}

func (s *Server) handleSession(conn ssh.Conn, user string, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	sess := &session{server: s, user: user, conn: conn}
	var ptyReq *ptyInfo
	var envs []string
	started := false
	for req := range reqs {
		switch req.Type {
		case "pty-req":
			p := ptyInfo{}
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Cols == 0 || p.Rows == 0 {
				_ = req.Reply(false, nil)
				continue
			}
			ptyReq = &p
			_ = req.Reply(true, nil)
		case "env":
			var kv struct{ Name, Value string }
			if err := ssh.Unmarshal(req.Payload, &kv); err != nil {
				_ = req.Reply(false, nil)
				continue
			}
			envs = append(envs, kv.Name+"="+kv.Value)
			_ = req.Reply(true, nil)
		case "shell":
			if started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			go sess.runShell(req, ch, ptyReq, envs, "")
		case "exec":
			var p struct{ Command string }
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || s.opts.DisableExec || started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			go sess.runShell(req, ch, ptyReq, envs, p.Command)
		case "subsystem":
			var p struct{ Name string }
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Name != "sftp" || s.opts.DisableSFTP || started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			_ = req.Reply(true, nil)
			go func() {
				handlers, err := newSFTPHandlers(s.sftpRoot(sess.home()))
				if err != nil {
					_ = ch.Close()
					return
				}
				rs := sftp.NewRequestServer(ch, handlers)
				_ = rs.Serve()
				_ = rs.Close()
			}()
		case "window-change":
			var w struct{ Cols, Rows, PxW, PxH uint32 }
			if err := ssh.Unmarshal(req.Payload, &w); err != nil {
				_ = req.Reply(false, nil)
				continue
			}
			sess.mu.Lock()
			master := sess.master
			var err error
			if master != nil {
				err = pty.Setsize(master, &pty.Winsize{Rows: uint16(w.Rows), Cols: uint16(w.Cols)})
			}
			sess.mu.Unlock()
			_ = req.Reply(err == nil, nil)
		case "signal":
			var p struct{ Signal string }
			err := fmt.Errorf("bad signal payload")
			if ssh.Unmarshal(req.Payload, &p) == nil {
				err = sess.forwardSignal(p.Signal)
			}
			_ = req.Reply(err == nil, nil)
		case "auth-agent-req@openssh.com":
			// The client asks the server to open auth-agent@openssh.com
			// channels back to it whenever a process inside this session
			// wants to authenticate onward. Only accept before the session
			// starts, like sshd.
			if started || sess.conn == nil {
				_ = req.Reply(false, nil)
				continue
			}
			sess.agentForward = true
			_ = req.Reply(true, nil)
		case "xon-xoff", "break":
			_ = req.Reply(true, nil)
		default:
			_ = req.Reply(false, nil)
		}
	}
}

func (sess *session) home() string {
	if u, ok := sess.server.users[sess.user]; ok {
		return u.Home
	}
	return sess.server.env.root
}

// startAgentForward listens on a private unix socket for the duration of one
// session and relays each connection to an agent channel back to the client.
func (sess *session) startAgentForward() (string, func(), error) {
	dir, err := os.MkdirTemp(sess.server.env.root, "mssh-agent-")
	if err != nil {
		return "", nil, err
	}
	// sockaddr_un paths are limited to roughly 104 bytes on BSD/macOS, while
	// a test environment root can already be close to that. Bind through a
	// short symlink in the system temp directory and keep the observable
	// directory under the fixture root so cleanup stays visible to tests.
	var rb [8]byte
	_, _ = rand.Read(rb[:])
	link := filepath.Join(os.TempDir(), "mssh-a-"+hex.EncodeToString(rb[:]))
	if err := os.Symlink(dir, link); err != nil {
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	sock := filepath.Join(link, "agent.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		_ = os.Remove(link)
		_ = os.RemoveAll(dir)
		return "", nil, err
	}
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			_ = ln.Close()
			_ = os.Remove(link)
			_ = os.RemoveAll(dir)
		})
	}
	go func() {
		for {
			local, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = local.Close() }()
				remote, reqs, err := sess.conn.OpenChannel("auth-agent@openssh.com", nil)
				if err != nil {
					return
				}
				defer func() { _ = remote.Close() }()
				go ssh.DiscardRequests(reqs)
				go func() {
					_, _ = io.Copy(remote, local)
					_ = remote.CloseWrite()
				}()
				_, _ = io.Copy(local, remote)
			}()
		}
	}()
	return sock, cleanup, nil
}

func (sess *session) runShell(start *ssh.Request, ch ssh.Channel, pi *ptyInfo, envs []string, command string) {
	u, ok := sess.server.users[sess.user]
	if !ok {
		_ = start.Reply(false, nil)
		return
	}
	term := "xterm-256color"
	if pi != nil && pi.Term != "" {
		term = pi.Term
	}
	env := []string{
		"HOME=" + u.Home,
		"USER=" + u.Name,
		"LOGNAME=" + u.Name,
		"PATH=" + filepath.Join(sess.server.env.root, "bin") + ":" + strings.Join(sess.server.opts.ExtraPath, ":") + ":" + filepath.Join(u.Home, "bin") + ":/usr/bin:/bin",
		"SHELL=/bin/sh",
		// tmux, when present, must never reach the operator's own tmux
		// server: a private socket directory inside the fixture home keeps it
		// isolated (the directory is created when the home is set up).
		"TMUX_TMPDIR=" + sess.server.env.tmuxDir,
		"TERM=" + term,
		"PS1=" + u.Prompt,
		"LANG=en_US.UTF-8",
		"MSSHTEST_USER=" + u.Name,
		"MSSHTEST_HOST=" + sess.server.hostname,
		"MSSHTEST_KNOWN_HOSTS=" + sess.server.env.KnownHostsFile(),
		// The fixture server runs inside the test binary; the crash shim must
		// never kill it when a non-PTY exec optimises into the shim itself.
		"MSSHTEST_SERVER_PID=" + strconv.Itoa(os.Getpid()),
		"MSSHTEST_ROOT=" + sess.server.env.root,
		// The login and su shells are interactive non-login POSIX shells:
		// they source $ENV, not ~/.profile. Without this the fixture's
		// "set +m" never took effect and bash 3.2 on macOS occasionally
		// printed a setpgid race into the terminal under load, which
		// corrupted probe output. The su shim re-execs $SHELL and inherits
		// ENV, so the switched layer is covered as well.
		"ENV=" + filepath.Join(sess.server.env.root, "shellrc"),
	}
	env = append(env, envs...)

	// Emulated agent forwarding: when the client requested it, expose a
	// private unix socket in SSH_AUTH_SOCK and bridge every connection on it
	// to an auth-agent@openssh.com channel opened back to the SSH client.
	cleanupAgent := func() {}
	if sess.agentForward {
		sock, cleanup, err := sess.startAgentForward()
		if err != nil {
			_ = start.Reply(false, nil)
			_ = ch.Close()
			return
		}
		cleanupAgent = cleanup
		defer cleanupAgent()
		env = append(env, "SSH_AUTH_SOCK="+sock)
	}

	var cmd *exec.Cmd
	if command == "" {
		cmd = exec.Command("/bin/sh")
	} else {
		cmd = exec.Command("/bin/sh", "-c", command)
	}
	cmd.Dir = u.Home
	cmd.Env = env

	if pi == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		// Feed the child through an OS pipe rather than giving os/exec the
		// SSH channel as Stdin. os/exec waits for its stdin copy goroutine
		// before cmd.Wait returns; with an open interactive stdin channel
		// that would delay the exit status of a command that already
		// finished. A real SSH server reports exit as soon as the child
		// exits, regardless of an open client channel (Q42).
		stdinR, stdinW, perr := os.Pipe()
		if perr != nil {
			_ = start.Reply(false, nil)
			_ = ch.CloseWrite()
			_ = ch.Close()
			return
		}
		// stderr goes out as SSH extended data, not mixed into stdout, so
		// clients see the same streams as with a real sshd.
		stderrR, stderrW, serr := os.Pipe()
		if serr != nil {
			_ = stdinR.Close()
			_ = stdinW.Close()
			_ = start.Reply(false, nil)
			_ = ch.CloseWrite()
			_ = ch.Close()
			return
		}
		cmd.Stdin = stdinR
		cmd.Stdout = ch
		cmd.Stderr = stderrW
		if err := cmd.Start(); err != nil {
			_ = stdinR.Close()
			_ = stdinW.Close()
			_ = stderrR.Close()
			_ = stderrW.Close()
			_ = start.Reply(false, nil)
			_ = ch.CloseWrite()
			_ = ch.Close()
			return
		}
		_ = stdinR.Close()
		_ = stderrW.Close()
		go func() {
			_, _ = io.Copy(stdinW, ch)
			_ = stdinW.Close()
		}()
		stderrDone := make(chan struct{})
		go func() {
			_, _ = io.Copy(ch.Stderr(), stderrR)
			_ = stderrR.Close()
			close(stderrDone)
		}()
		sess.mu.Lock()
		sess.execPid = cmd.Process.Pid
		sess.mu.Unlock()
		sess.server.mu.Lock()
		sess.server.procs = append(sess.server.procs, cmd.Process)
		sess.server.mu.Unlock()
		// A client may send a signal immediately after the start reply.
		_ = start.Reply(true, nil)
		err := cmd.Wait()
		<-stderrDone
		sess.mu.Lock()
		sess.execPid = 0
		sess.mu.Unlock()
		cleanupAgent()
		writeExitStatus(ch, err)
		_ = ch.CloseWrite()
		_ = ch.Close()
		return
	}

	// pty.StartWithSize makes the shell a session leader with the slave side as
	// its controlling terminal; combining that with Setpgid is rejected by macOS.
	master, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: uint16(pi.Rows), Cols: uint16(pi.Cols)})
	if err != nil {
		sess.server.logger.Error("sshtest: start pty", "err", err)
		_ = start.Reply(false, nil)
		_ = ch.Close()
		return
	}
	sess.mu.Lock()
	sess.proc = cmd.Process
	sess.master = master
	sess.mu.Unlock()
	sess.server.mu.Lock()
	sess.server.procs = append(sess.server.procs, cmd.Process)
	sess.server.mu.Unlock()
	// A client may send a signal immediately after the start reply.
	_ = start.Reply(true, nil)

	if sess.server.opts.Motd != "" {
		_, _ = ch.Write([]byte(sess.server.opts.Motd + "\r\n"))
	}
	clientDone := make(chan struct{})
	go func() {
		// Client → terminal. When the client closes its side the session is
		// hung up so the shell and its children exit; the master is closed only
		// after the copy-out goroutine has stopped reading from it.
		_, _ = io.Copy(master, ch)
		close(clientDone)
	}()
	go func() {
		<-clientDone
		hangup(cmd.Process.Pid)
	}()
	_, _ = io.Copy(ch, master)
	sess.mu.Lock()
	sess.master = nil
	sess.mu.Unlock()
	_ = master.Close()
	waitErr := cmd.Wait()
	writeExitStatus(ch, waitErr)
	_ = ch.CloseWrite()
	_ = ch.Close()
	sess.server.logger.Info("sshtest: shell exited", "user", u.Name, "err", waitErr)
}

// hangup terminates the whole process group of a shell session and escalates
// to SIGKILL when the processes do not exit within the grace period.
func hangup(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGHUP)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(-pid, 0) != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

func writeExitStatus(ch ssh.Channel, err error) {
	if err == nil {
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
		return
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			_, _ = ch.SendRequest("exit-signal", false, ssh.Marshal(struct {
				Signal     string
				CoreDumped bool
				Error      string
				Lang       string
			}{Signal: rfcSignalName(ws.Signal()), CoreDumped: ws.CoreDump(), Error: "", Lang: "en"}))
			return
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(ee.ExitCode())}))
		return
	}
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{255}))
}

func passwordEqual(want, got string) bool {
	if len(want) != len(got) {
		return false
	}
	var v byte
	for i := 0; i < len(want); i++ {
		v |= want[i] ^ got[i]
	}
	return v == 0
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := range a {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

// ---- SFTP handlers rooted at the user's home ----
//
// Every filesystem access goes through os.Root, so a symbolic link inside
// the home directory can never lead a request outside it, matching the
// traversal guarantees the real file management code must provide.

type sftpHandlers struct {
	root *os.Root
	dir  string
}

func newSFTPHandlers(root string) (sftp.Handlers, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return sftp.Handlers{}, err
	}
	h := &sftpHandlers{root: r, dir: root}
	return sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}, nil
}

// path turns an SFTP path into a root-relative name. Remote "/" is the root.
func (h *sftpHandlers) path(p string) string {
	p = strings.TrimPrefix(filepath.Clean("/"+p), "/")
	if p == "" {
		p = "."
	}
	return p
}

func (h *sftpHandlers) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	p := h.path(r.Filepath)
	return h.root.Open(p)
}

func (h *sftpHandlers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	p := h.path(r.Filepath)
	f := r.Pflags()
	var flags int
	switch {
	case f.Read && f.Write:
		flags = os.O_RDWR
	case f.Write:
		flags = os.O_WRONLY
	case f.Read:
		flags = os.O_RDONLY
	}
	if f.Append {
		flags |= os.O_APPEND
	}
	if f.Creat {
		flags |= os.O_CREATE
	}
	if f.Trunc {
		flags |= os.O_TRUNC
	}
	if f.Excl {
		flags |= os.O_EXCL
	}
	return h.root.OpenFile(p, flags, 0o644)
}

func (h *sftpHandlers) Filecmd(r *sftp.Request) error {
	p := h.path(r.Filepath)
	switch r.Method {
	case "Setstat":
		a := r.Attributes()
		if a == nil {
			return nil
		}
		if err := h.root.Chmod(p, os.FileMode(a.Mode).Perm()); err != nil {
			return err
		}
		return h.root.Chtimes(p, time.Unix(int64(a.Atime), 0), time.Unix(int64(a.Mtime), 0))
	case "Rename":
		t := h.path(r.Target)
		return h.root.Rename(p, t)
	case "Remove":
		return h.root.Remove(p)
	case "Rmdir":
		return h.root.Remove(p)
	case "Mkdir":
		return h.root.Mkdir(p, 0o755)
	case "Link":
		t := h.path(r.Target)
		return h.root.Link(p, t)
	case "Symlink":
		// pkg/sftp maps the SFTP packet so that Filepath is the link target
		// and Target is the link name. The link name is confined to the root
		// (path() rejects escapes); the target is stored verbatim because a
		// real home directory may link to a location outside it. Later
		// accesses through the link are still confined by os.Root.
		t := h.path(r.Target)
		return os.Symlink(r.Filepath, filepath.Join(h.dir, t))
	}
	return fmt.Errorf("unsupported method %q", r.Method)
}

type listerAt []os.FileInfo

func (l listerAt) ListAt(f []os.FileInfo, offset int64) (int, error) {
	if offset >= int64(len(l)) {
		return 0, io.EOF
	}
	n := copy(f, l[offset:])
	if offset+int64(n) < int64(len(l)) {
		return n, nil
	}
	return n, io.EOF
}

func (h *sftpHandlers) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	switch r.Method {
	case "List":
		p := h.path(r.Filepath)
		f, err := h.root.Open(p)
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		entries, err := f.ReadDir(-1)
		if err != nil {
			return nil, err
		}
		out := make(listerAt, 0, len(entries))
		for _, e := range entries {
			info, err := e.Info()
			if err != nil {
				continue
			}
			out = append(out, info)
		}
		return out, nil
	case "Stat":
		p := h.path(r.Filepath)
		info, err := h.root.Stat(p)
		if err != nil {
			return nil, err
		}
		return listerAt{info}, nil
	case "Readlink":
		p := h.path(r.Filepath)
		target, err := h.root.Readlink(p)
		if err != nil {
			return nil, err
		}
		return listerAt{readlinkInfo{target: target}}, nil
	}
	return nil, fmt.Errorf("unsupported method %q", r.Method)
}

// Lstat reports the link itself without following it.
func (h *sftpHandlers) Lstat(r *sftp.Request) (sftp.ListerAt, error) {
	p := h.path(r.Filepath)
	info, err := h.root.Lstat(p)
	if err != nil {
		return nil, err
	}
	return listerAt{info}, nil
}

type readlinkInfo struct{ target string }

func (r readlinkInfo) Name() string     { return r.target }
func (readlinkInfo) Size() int64        { return 0 }
func (readlinkInfo) Mode() os.FileMode  { return os.ModeSymlink }
func (readlinkInfo) ModTime() time.Time { return time.Time{} }
func (readlinkInfo) IsDir() bool        { return false }
func (readlinkInfo) Sys() any           { return nil }

// ---- shims ----

const suShim = `#!/bin/sh
# mssh isolated fixture: emulated su (no root required).
set -u
target=""
for a in "$@"; do
  case "$a" in
    -|-l|--login) ;;
    *) target="$a" ;;
  esac
done
[ -n "$target" ] || { echo "su: usage: su [-] user" >&2; exit 2; }
profile="$HOME/.msshtest/su/$target"
[ -f "$profile" ] || { echo "su: unknown user: $target" >&2; exit 1; }
get() { sed -n "s/^$1=//p" "$profile"; }
home=$(get home); pw=$(get password); mfa=$(get mfa); prompt=$(get prompt); user=$(get user); hide=$(get hide_identity)
if [ -n "$pw" ]; then
  stty -echo; printf 'Password: '; IFS= read -r got; stty echo; printf '\n'
  [ "$got" = "$pw" ] || { echo "su: Sorry" >&2; exit 1; }
fi
if [ -n "$mfa" ]; then
  stty -echo; printf 'Verification code: '; IFS= read -r got; stty echo; printf '\n'
  [ "$got" = "$mfa" ] || { echo "su: invalid verification code" >&2; exit 1; }
fi
[ -z "$hide" ] && export MSSHTEST_USER="$user"
export HOME="$home" USER="$user" LOGNAME="$user"
cd "$home" || exit 1
export PS1="$prompt"
exec "$SHELL"
`

const whoamiShim = `#!/bin/sh
echo "${MSSHTEST_USER:-$(id -un)}"
`

const hostnameShim = `#!/bin/sh
echo "${MSSHTEST_HOST:-$(hostname)}"
`

const sshShim = `#!/bin/sh
# mssh isolated fixture: interactive second hop with the real ssh client but a
# fixture-owned known_hosts file and no access to the user's ~/.ssh config.
exec /usr/bin/ssh -F /dev/null -o "UserKnownHostsFile=$MSSHTEST_KNOWN_HOSTS" -o StrictHostKeyChecking=yes -o IdentityFile=/dev/null -o IdentitiesOnly=yes -o PubkeyAuthentication=no -o PreferredAuthentications=password,keyboard-interactive -o GSSAPIAuthentication=no "$@"
`

const crashShim = `#!/bin/sh
# mssh isolated fixture: close the session abruptly, without an exit status.
# In a login shell the shim kills the shell (its parent). When the shim
# itself was exec'ed directly (non-PTY exec of a single command), its parent
# is the fixture server, which must survive: then it only kills itself.
if [ "$PPID" = "${MSSHTEST_SERVER_PID:-}" ]; then
  kill -9 "$$" 2>/dev/null
else
  kill -9 "$PPID" 2>/dev/null
  kill -9 "$$" 2>/dev/null
fi
sleep 5
`

// writeTMUXShim installs a tmux wrapper in the shared bin directory that
// runs the real tmux found on ExtraPath with a fixture configuration: a
// predictable shell inside the session and a status line long enough to
// show the session name.
func (e *Env) writeTMUXShim(extra []string) error {
	for _, dir := range extra {
		real := filepath.Join(dir, "tmux")
		if _, err := os.Stat(real); err != nil {
			continue
		}
		conf := filepath.Join(e.root, "tmux.conf")
		if err := os.WriteFile(conf, []byte("set -g default-shell /bin/sh\nset -g status-left-length 80\nset -g escape-time 0\n"), 0o644); err != nil {
			return err
		}
		shim := "#!/bin/sh\nexec " + real + " -f " + conf + " \"$@\"\n"
		if err := os.WriteFile(filepath.Join(e.root, "bin", "tmux"), []byte(shim), 0o755); err != nil {
			return err
		}
		return nil
	}
	return nil
}

func (e *Env) writeShims() error {
	bin := filepath.Join(e.root, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		return err
	}
	for name, body := range map[string]string{
		"su": suShim, "whoami": whoamiShim, "hostname": hostnameShim, "ssh": sshShim, "crash": crashShim,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			return err
		}
	}
	return nil
}
