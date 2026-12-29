package container

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"mssh/internal/errcode"
)

// ShellStartOptions configures the terminal allocated for a persistent
// container shell.
type ShellStartOptions struct {
	TTY  bool
	Rows int
	Cols int
}

// ShellProcess is one running interactive container process. Resize is a
// no-op for non-TTY processes.
type ShellProcess interface {
	io.ReadWriteCloser
	Resize(rows, cols int) error
	Wait() error
}

// ShellStarter is implemented by runners that can start a long-lived
// interactive process. The buffered Runner interface cannot do that.
type ShellStarter interface {
	StartShell(ctx context.Context, argv []string, opts ShellStartOptions) (ShellProcess, error)
}

// ShellOptions configures a persistent shell inside a container (Q103).
type ShellOptions struct {
	Container string
	User      string
	WorkDir   string
	Env       map[string]string
	Shell     string
	Rows      int
	Cols      int
	NoTTY     bool
	Owner     string
	ScreenMax int
}

// ShellCommand builds the runtime exec argv for a persistent shell. Values
// are passed as separate arguments; the runtime CLI performs no shell
// expansion on them.
func ShellCommand(runtime string, opt ShellOptions) []string {
	argv := []string{runtime, "exec", "-i"}
	if !opt.NoTTY {
		argv = append(argv, "-t")
	}
	if opt.User != "" {
		argv = append(argv, "-u", opt.User)
	}
	if opt.WorkDir != "" {
		argv = append(argv, "-w", opt.WorkDir)
	}
	keys := make([]string, 0, len(opt.Env))
	for k := range opt.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		argv = append(argv, "-e", k+"="+opt.Env[k])
	}
	argv = append(argv, opt.Container)
	shell := opt.Shell
	if shell == "" {
		shell = "/bin/sh"
	}
	argv = append(argv, shell)
	return argv
}

// Shell is a persistent interactive process inside a container. Multiple
// viewers may read its screen; only the socket owner may write, and
// ownership can be handed over without restarting the container process.
type Shell struct {
	ID        string    `json:"id"`
	Container string    `json:"container"`
	Runtime   string    `json:"runtime"`
	User      string    `json:"user,omitempty"`
	WorkDir   string    `json:"workdir,omitempty"`
	Env       []string  `json:"env,omitempty"`
	Shell     string    `json:"shell"`
	CreatedAt time.Time `json:"created_at"`

	proc ShellProcess
	rows int
	cols int

	mu        sync.Mutex
	owner     string
	screen    []byte
	screenMax int
	exited    bool
	exitCode  *int
	exitErr   string
	done      chan struct{}
	closeOnce sync.Once
}

// OpenShell starts a persistent shell in container opt.Container on runtime.
// The runner must implement ShellStarter; otherwise the missing capability is
// reported explicitly. The process keeps running until it exits or Close is
// called.
func OpenShell(ctx context.Context, runtime string, runner Runner, opt ShellOptions) (*Shell, error) {
	if runner == nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, "container runner is required")
	}
	if runtime == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "container runtime is required")
	}
	if strings.TrimSpace(opt.Container) == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "container id or name is required")
	}
	starter, ok := runner.(ShellStarter)
	if !ok {
		return nil, errcode.New(errcode.CodeCapabilityUnavailable, "container runtime does not support persistent shells")
	}
	if opt.Rows <= 0 {
		opt.Rows = 24
	}
	if opt.Cols <= 0 {
		opt.Cols = 80
	}
	if opt.ScreenMax <= 0 {
		opt.ScreenMax = 64 * 1024
	}
	if opt.Shell == "" {
		opt.Shell = "/bin/sh"
	}
	argv := ShellCommand(runtime, opt)
	proc, err := starter.StartShell(ctx, argv, ShellStartOptions{TTY: !opt.NoTTY, Rows: opt.Rows, Cols: opt.Cols})
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "start container shell", err)
	}
	keys := make([]string, 0, len(opt.Env))
	for k := range opt.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	env := make([]string, 0, len(keys))
	for _, k := range keys {
		env = append(env, k+"="+opt.Env[k])
	}
	var idb [8]byte
	_, _ = rand.Read(idb[:])
	s := &Shell{
		ID:        "csh-" + hex.EncodeToString(idb[:]),
		Container: opt.Container,
		Runtime:   runtime,
		User:      opt.User,
		WorkDir:   opt.WorkDir,
		Env:       env,
		Shell:     opt.Shell,
		CreatedAt: time.Now().UTC(),
		proc:      proc,
		rows:      opt.Rows,
		cols:      opt.Cols,
		owner:     opt.Owner,
		screenMax: opt.ScreenMax,
		done:      make(chan struct{}),
	}
	go s.readLoop()
	go s.waitLoop()
	return s, nil
}

func (s *Shell) readLoop() {
	buf := make([]byte, 4096)
	for {
		n, err := s.proc.Read(buf)
		if n > 0 {
			s.mu.Lock()
			s.screen = append(s.screen, buf[:n]...)
			if len(s.screen) > s.screenMax {
				s.screen = append([]byte(nil), s.screen[len(s.screen)-s.screenMax:]...)
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func (s *Shell) waitLoop() {
	err := s.proc.Wait()
	code := 0
	if err != nil {
		var coded interface{ ExitCode() int }
		var status interface{ ExitStatus() int }
		switch {
		case errors.As(err, &coded):
			code = coded.ExitCode()
		case errors.As(err, &status):
			code = status.ExitStatus()
		default:
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
			} else {
				code = -1
			}
		}
	}
	s.mu.Lock()
	if !s.exited {
		s.exited = true
		s.exitCode = &code
		if err != nil {
			s.exitErr = err.Error()
		}
		close(s.done)
	}
	s.mu.Unlock()
}

// Screen returns up to max trailing bytes of captured terminal output. max <= 0
// returns the whole bounded screen.
func (s *Shell) Screen(max int) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.screen
	if max > 0 && len(out) > max {
		out = out[len(out)-max:]
	}
	return string(append([]byte(nil), out...))
}

// Owner returns the current writer owner.
func (s *Shell) Owner() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.owner
}

// Write sends input to the shell. Only the current owner may write; an empty
// owner is rejected so a detached shell cannot be driven accidentally.
func (s *Shell) Write(owner string, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	s.mu.Lock()
	if s.exited {
		s.mu.Unlock()
		return errcode.New(errcode.CodeNotFound, fmt.Sprintf("container shell %s has exited", s.ID))
	}
	if owner == "" || owner != s.owner {
		s.mu.Unlock()
		return errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("container shell %s is owned by another client", s.ID))
	}
	s.mu.Unlock()
	if _, err := s.proc.Write(data); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "write to container shell", err)
	}
	return nil
}

// Handover transfers write ownership. force lets a human operator take over
// from the current owner; otherwise the caller must be the current owner.
func (s *Shell) Handover(from, to string, force bool) error {
	if to == "" {
		return errcode.New(errcode.CodeInvalidArgument, "new shell owner is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exited {
		return errcode.New(errcode.CodeNotFound, fmt.Sprintf("container shell %s has exited", s.ID))
	}
	if !force && (from == "" || from != s.owner) {
		return errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("container shell %s is owned by another client", s.ID))
	}
	s.owner = to
	return nil
}

// Release gives up ownership, leaving the shell readable but not writable
// until a new owner takes over.
func (s *Shell) Release(owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if owner == "" || owner != s.owner {
		return errcode.New(errcode.CodePermissionDenied, fmt.Sprintf("container shell %s is owned by another client", s.ID))
	}
	s.owner = ""
	return nil
}

// Resize changes the terminal size of the shell process.
func (s *Shell) Resize(rows, cols int) error {
	if rows <= 0 || cols <= 0 {
		return errcode.New(errcode.CodeInvalidArgument, "rows and cols must be positive")
	}
	if err := s.proc.Resize(rows, cols); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "resize container shell", err)
	}
	s.mu.Lock()
	s.rows, s.cols = rows, cols
	s.mu.Unlock()
	return nil
}

// Close terminates the shell process if it is still running.
func (s *Shell) Close() error {
	var err error
	s.closeOnce.Do(func() {
		err = s.proc.Close()
	})
	return err
}

// Done is closed when the shell process exits.
func (s *Shell) Done() <-chan struct{} { return s.done }

// Exited reports whether the process has ended.
func (s *Shell) Exited() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exited
}

// ExitCode returns the process exit code once exited, nil before.
func (s *Shell) ExitCode() *int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.exitCode == nil {
		return nil
	}
	code := *s.exitCode
	return &code
}

// ExitError returns the wait error text for a shell that ended abnormally.
func (s *Shell) ExitError() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitErr
}

// ShellInfo is the JSON-friendly view of a persistent container shell.
type ShellInfo struct {
	ID        string    `json:"id"`
	Container string    `json:"container"`
	Runtime   string    `json:"runtime"`
	User      string    `json:"user,omitempty"`
	WorkDir   string    `json:"workdir,omitempty"`
	Env       []string  `json:"env,omitempty"`
	Shell     string    `json:"shell"`
	Owner     string    `json:"owner,omitempty"`
	Rows      int       `json:"rows"`
	Cols      int       `json:"cols"`
	CreatedAt time.Time `json:"created_at"`
	Exited    bool      `json:"exited"`
	ExitCode  *int      `json:"exit_code,omitempty"`
	ExitError string    `json:"exit_error,omitempty"`
	Screen    string    `json:"screen,omitempty"`
}

// Info returns a snapshot of the shell state, including its bounded screen
// when screenMax > 0.
func (s *Shell) Info(screenMax int) ShellInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := ShellInfo{
		ID: s.ID, Container: s.Container, Runtime: s.Runtime, User: s.User, WorkDir: s.WorkDir,
		Env: append([]string(nil), s.Env...), Shell: s.Shell, Owner: s.owner, Rows: s.rows, Cols: s.cols,
		CreatedAt: s.CreatedAt, Exited: s.exited, ExitError: s.exitErr,
	}
	if s.exitCode != nil {
		c := *s.exitCode
		out.ExitCode = &c
	}
	buf := s.screen
	if screenMax > 0 && len(buf) > screenMax {
		buf = buf[len(buf)-screenMax:]
	}
	out.Screen = string(append([]byte(nil), buf...))
	return out
}

var _ fmt.Stringer = (*Shell)(nil)

// String identifies the shell in logs without exposing output.
func (s *Shell) String() string {
	return fmt.Sprintf("container-shell(%s %s)", s.Runtime, s.Container)
}
