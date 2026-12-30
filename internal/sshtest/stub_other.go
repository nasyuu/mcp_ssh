//go:build !unix

package sshtest

import (
	"log/slog"
	"testing"

	"golang.org/x/crypto/ssh"
)

// The fixture needs a Unix host: /bin/sh, a local PTY and the PATH shims are
// what make it behave like a remote Linux machine. On other systems the
// public API still exists so callers compile, but NewEnv skips the test.

// User describes a login account emulated by a server.
type User struct {
	Name      string
	Password  string
	PublicKey ssh.PublicKey
	MFA       string
	Home      string
	Prompt    string
}

// SuProfile describes a target of the emulated `su` command.
type SuProfile struct {
	Password     string
	MFA          string
	Home         string
	Prompt       string
	HideIdentity bool
}

// Options configures one fixture server.
type Options struct {
	Hostname          string
	Users             []User
	Su                map[string]SuProfile
	DisableSFTP       bool
	DisableExec       bool
	DisableForwarding bool
	SFTPRoot          string
	Motd              string
	Logger            *slog.Logger
	HostKey           ssh.Signer
	InteractiveAuth   bool
	ExtraPath         []string
}

// Env owns the temporary root directory shared by the servers of one test.
type Env struct{}

// Server is one running fixture server.
type Server struct{}

// NewEnv reports that the fixture is unavailable on this platform.
func NewEnv(t testing.TB) *Env {
	t.Helper()
	t.Skip("sshtest: the SSH fixture requires a Unix host")
	return &Env{}
}

// Root returns the environment's temporary root directory.
func (e *Env) Root() string { return "" }

// KnownHostsFile returns the path of the shared known_hosts file.
func (e *Env) KnownHostsFile() string { return "" }

// KnownHostsLines returns the known_hosts lines for every started server.
func (e *Env) KnownHostsLines() []string { return nil }

// Close stops every server started in the environment.
func (e *Env) Close() {}

// Start starts a server on 127.0.0.1 with an ephemeral port.
func (e *Env) Start(t testing.TB, opt Options) *Server {
	t.Helper()
	t.Skip("sshtest: the SSH fixture requires a Unix host")
	return &Server{}
}

// Addr returns the server's dial address.
func (s *Server) Addr() string { return "" }

// Port returns the server's TCP port.
func (s *Server) Port() int { return 0 }

// Hostname returns the name the server reports through the hostname shim.
func (s *Server) Hostname() string { return "" }

// HostKey returns the server's host key.
func (s *Server) HostKey() ssh.PublicKey { return nil }

// User returns the fixture definition of a login user.
func (s *Server) User(name string) (User, bool) { return User{}, false }

// DropConnections closes every open client connection without notice.
func (s *Server) DropConnections() {}

// Close stops the server.
func (s *Server) Close() error { return nil }
