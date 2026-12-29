package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/creack/pty"
	"golang.org/x/crypto/ssh"

	"mssh/internal/container"
	"mssh/internal/errcode"
)

// localShellProcess is a persistent process started on this machine. With a
// TTY it owns a PTY master; otherwise stdin/stdout are ordinary pipes.
type localShellProcess struct {
	cmd    *exec.Cmd
	master *os.File
	stdin  *os.File
	out    *os.File
	once   sync.Once
}

func (p *localShellProcess) Read(b []byte) (int, error) {
	if p.master != nil {
		return p.master.Read(b)
	}
	return p.out.Read(b)
}

func (p *localShellProcess) Write(b []byte) (int, error) {
	if p.master != nil {
		return p.master.Write(b)
	}
	return p.stdin.Write(b)
}

func (p *localShellProcess) Resize(rows, cols int) error {
	if p.master == nil {
		return nil
	}
	return pty.Setsize(p.master, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
}

func (p *localShellProcess) Wait() error { return p.cmd.Wait() }

func (p *localShellProcess) Close() error {
	p.once.Do(func() {
		if p.master != nil {
			_ = p.master.Close()
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.out != nil {
			_ = p.out.Close()
		}
		if p.cmd.Process != nil {
			_ = p.cmd.Process.Kill()
		}
	})
	return nil
}

// StartShell runs argv locally as a long-lived process. The persistent
// container shell needs this instead of the buffered Run method.
func (osRunner) StartShell(ctx context.Context, argv []string, opts container.ShellStartOptions) (container.ShellProcess, error) {
	if len(argv) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "shell command is required")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	p := &localShellProcess{cmd: cmd}
	if opts.TTY {
		ws := &pty.Winsize{Rows: uint16(opts.Rows), Cols: uint16(opts.Cols)}
		master, err := pty.StartWithSize(cmd, ws)
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeUnavailable, "start local terminal", err)
		}
		p.master = master
		return p, nil
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "create shell stdin pipe", err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		return nil, errcode.Wrap(errcode.CodeUnavailable, "create shell stdout pipe", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, outW
	if err := cmd.Start(); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		return nil, errcode.Wrap(errcode.CodeUnavailable, "start local shell", err)
	}
	_ = inR.Close()
	_ = outW.Close()
	p.stdin = inW
	p.out = outR
	return p, nil
}

// sshShellProcess is a persistent command on a remote host. Stdout and
// stderr share one pipe so the screen keeps their relative ordering.
type sshShellProcess struct {
	sess *ssh.Session
	inW  *io.PipeWriter
	outR *io.PipeReader
	outW *io.PipeWriter
	done chan struct{}
	once sync.Once
}

func (p *sshShellProcess) Read(b []byte) (int, error)  { return p.outR.Read(b) }
func (p *sshShellProcess) Write(b []byte) (int, error) { return p.inW.Write(b) }
func (p *sshShellProcess) Resize(rows, cols int) error {
	return p.sess.WindowChange(rows, cols)
}
func (p *sshShellProcess) Wait() error {
	err := p.sess.Wait()
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return &shellExitError{code: ee.ExitStatus(), msg: err.Error()}
	}
	return err
}
func (p *sshShellProcess) Close() error {
	p.once.Do(func() {
		close(p.done)
		_ = p.inW.Close()
		_ = p.sess.Close()
		_ = p.outW.Close()
	})
	return nil
}

type shellExitError struct {
	code int
	msg  string
}

func (e *shellExitError) Error() string { return e.msg }
func (e *shellExitError) ExitCode() int { return e.code }

// StartShell opens a dedicated SSH session with a PTY when requested and
// starts the runtime CLI there. The returned process keeps the pooled SSH
// connection alive until its owner closes the shell facade session.
func (r sshRunner) StartShell(ctx context.Context, argv []string, opts container.ShellStartOptions) (container.ShellProcess, error) {
	if r.conn == nil || r.conn.Conn == nil || r.conn.Conn.Client() == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "ssh connection is not available")
	}
	if len(argv) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "shell command is required")
	}
	sess, err := r.conn.Conn.Client().NewSession()
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "open ssh session for container shell", err)
	}
	if opts.TTY {
		modes := ssh.TerminalModes{ssh.ECHO: 1, ssh.TTY_OP_ISPEED: 14400, ssh.TTY_OP_OSPEED: 14400}
		if err := sess.RequestPty("xterm-256color", opts.Rows, opts.Cols, modes); err != nil {
			_ = sess.Close()
			return nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "allocate remote terminal", err)
		}
	}
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	sess.Stdin, sess.Stdout, sess.Stderr = inR, outW, outW
	cmd := container.Quote(argv)
	if err := sess.Start(cmd); err != nil {
		_ = inR.Close()
		_ = inW.Close()
		_ = outR.Close()
		_ = outW.Close()
		_ = sess.Close()
		return nil, fmt.Errorf("start remote container shell: %w", err)
	}
	p := &sshShellProcess{sess: sess, inW: inW, outR: outR, outW: outW, done: make(chan struct{})}
	go func() {
		select {
		case <-ctx.Done():
			_ = p.Close()
		case <-p.done:
		}
	}()
	return p, nil
}

var _ container.ShellStarter = osRunner{}
var _ container.ShellStarter = sshRunner{}
