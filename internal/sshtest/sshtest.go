// Package sshtest provides an in-process, loopback-only SSH server fixture for
// isolated tests. It emulates a small Linux estate without root:
//
//   - password and public-key authentication per user,
//   - interactive shells backed by a real local PTY (echo, window size,
//     control characters behave like a real terminal),
//   - exec requests with exit-status / exit-signal delivery,
//   - an SFTP subsystem rooted at each user's home directory,
//   - direct-tcpip channels restricted to loopback (for jump-host paths),
//   - PATH shims (`su`, `whoami`, `hostname`, `ssh`, `crash`) that emulate
//     multi-user hops (password + verification-code prompts, identity
//     switching) and interactive second-hop SSH using the real ssh binary
//     with an isolated, fixture-owned known_hosts file.
//
// Every server binds 127.0.0.1 on an ephemeral port and writes all files under
// the test's temporary directory. The fixture never touches the user's real
// ~/.ssh, agent, or known_hosts.
package sshtest

import (
	"crypto/ed25519"
	"crypto/rand"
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
}

// Env owns the temporary root directory shared by every server of one test:
// the shared bin directory with the shims, the fixture known_hosts file and
// the per-user home directories.
type Env struct {
	root       string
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
	if err := e.writeShims(); err != nil {
		t.Fatalf("sshtest: write shims: %v", err)
	}
	t.Cleanup(e.Close)
	return e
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
}

// Start starts a server on 127.0.0.1 with an ephemeral port. The server is
// closed automatically when the test ends.
func (e *Env) Start(t testing.TB, opt Options) *Server {
	t.Helper()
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
		for target, p := range opt.Su {
			if p.Home == "" {
				p.Home = filepath.Join(e.root, "home", target)
			}
			if err := os.MkdirAll(p.Home, 0o755); err != nil {
				t.Fatalf("sshtest: su home: %v", err)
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
			go s.handleSession(sconn.User(), ch, creqs)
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
	mu     sync.Mutex
	proc   *os.Process
	master *os.File
}

func (s *Server) handleSession(user string, ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	sess := &session{server: s, user: user}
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
			_ = req.Reply(true, nil)
			go sess.runShell(ch, ptyReq, envs, "")
		case "exec":
			var p struct{ Command string }
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || s.opts.DisableExec || started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			_ = req.Reply(true, nil)
			go sess.runShell(ch, ptyReq, envs, p.Command)
		case "subsystem":
			var p struct{ Name string }
			if err := ssh.Unmarshal(req.Payload, &p); err != nil || p.Name != "sftp" || s.opts.DisableSFTP || started {
				_ = req.Reply(false, nil)
				continue
			}
			started = true
			_ = req.Reply(true, nil)
			go func() {
				rs := sftp.NewRequestServer(ch, newSFTPHandlers(s.sftpRoot(sess.home())))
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
		case "xon-xoff", "signal", "break":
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

func (sess *session) runShell(ch ssh.Channel, pi *ptyInfo, envs []string, command string) {
	u, ok := sess.server.users[sess.user]
	if !ok {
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
		"PATH=" + filepath.Join(u.Home, "bin") + ":" + filepath.Join(sess.server.env.root, "bin") + ":/usr/bin:/bin",
		"SHELL=/bin/sh",
		"TERM=" + term,
		"PS1=" + u.Prompt,
		"LANG=en_US.UTF-8",
		"MSSHTEST_USER=" + u.Name,
		"MSSHTEST_HOST=" + sess.server.hostname,
		"MSSHTEST_KNOWN_HOSTS=" + sess.server.env.KnownHostsFile(),
		"MSSHTEST_ROOT=" + sess.server.env.root,
	}
	env = append(env, envs...)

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
		cmd.Stdin = ch
		cmd.Stdout = ch
		cmd.Stderr = ch
		err := cmd.Run()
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
		writeExitStatus(ch, err)
		_ = ch.CloseWrite()
		return
	}
	sess.mu.Lock()
	sess.proc = cmd.Process
	sess.master = master
	sess.mu.Unlock()
	sess.server.mu.Lock()
	sess.server.procs = append(sess.server.procs, cmd.Process)
	sess.server.mu.Unlock()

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
			}{Signal: ws.Signal().String(), CoreDumped: ws.CoreDump(), Error: "", Lang: "en"}))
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

type sftpHandlers struct{ root string }

func newSFTPHandlers(root string) sftp.Handlers {
	h := &sftpHandlers{root: root}
	return sftp.Handlers{FileGet: h, FilePut: h, FileCmd: h, FileList: h}
}

func (h *sftpHandlers) path(p string) (string, error) {
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	clean := filepath.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "/../") {
		return "", fmt.Errorf("path escapes home")
	}
	return filepath.Join(h.root, clean), nil
}

func (h *sftpHandlers) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	p, err := h.path(r.Filepath)
	if err != nil {
		return nil, err
	}
	return os.Open(p)
}

func (h *sftpHandlers) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	p, err := h.path(r.Filepath)
	if err != nil {
		return nil, err
	}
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
	return os.OpenFile(p, flags, 0o644)
}

func (h *sftpHandlers) Filecmd(r *sftp.Request) error {
	p, err := h.path(r.Filepath)
	if err != nil {
		return err
	}
	switch r.Method {
	case "Setstat":
		a := r.Attributes()
		if a == nil {
			return nil
		}
		perm := os.FileMode(a.Mode).Perm()
		if err := os.Chmod(p, perm); err != nil {
			return err
		}
		return os.Chtimes(p, time.Unix(int64(a.Atime), 0), time.Unix(int64(a.Mtime), 0))
	case "Rename":
		t, err := h.path(r.Target)
		if err != nil {
			return err
		}
		return os.Rename(p, t)
	case "Remove":
		return os.Remove(p)
	case "Rmdir":
		return os.Remove(p)
	case "Mkdir":
		return os.Mkdir(p, 0o755)
	case "Link":
		t, err := h.path(r.Target)
		if err != nil {
			return err
		}
		return os.Link(p, t)
	case "Symlink":
		t, err := h.path(r.Target)
		if err != nil {
			return err
		}
		return os.Symlink(t, p)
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
		p, err := h.path(r.Filepath)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(p)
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
		p, err := h.path(r.Filepath)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(p)
		if err != nil {
			return nil, err
		}
		return listerAt{info}, nil
	case "Readlink":
		p, err := h.path(r.Filepath)
		if err != nil {
			return nil, err
		}
		target, err := os.Readlink(p)
		if err != nil {
			return nil, err
		}
		return listerAt{readlinkInfo{target: target}}, nil
	}
	return nil, fmt.Errorf("unsupported method %q", r.Method)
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
# mssh isolated fixture: kill the login shell so the channel closes abruptly.
kill -9 "$PPID" 2>/dev/null
sleep 5
`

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
