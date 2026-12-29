package scp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"mssh/internal/files"
)

// maxStderr bounds the diagnostic text kept from a session.
const maxStderr = 8 * 1024

// SSHRunner runs SCP source and sink sessions on one SSH connection.
type SSHRunner struct {
	newSession func() (*ssh.Session, error)
}

// NewSSHRunner wraps the connection's session factory.
func NewSSHRunner(newSession func() (*ssh.Session, error)) *SSHRunner {
	return &SSHRunner{newSession: newSession}
}

// shellQuote wraps one argument in single quotes for the remote shell.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

type cappedBuffer struct{ b []byte }

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if room := maxStderr - len(c.b); room > 0 {
		if len(p) > room {
			c.b = append(c.b, p[:room]...)
		} else {
			c.b = append(c.b, p...)
		}
	}
	return len(p), nil
}

func exitStatus(err error) int {
	var ee *ssh.ExitError
	if errors.As(err, &ee) {
		return ee.ExitStatus()
	}
	return -1
}

// classifyScp turns remote diagnostics into the shared filesystem errors so
// the transfer layer reports missing files, permission failures and missing
// tooling with the same codes as the other channels.
func classifyScp(stderr []byte, cause error, waitErr error) error {
	msg := strings.TrimSpace(string(stderr))
	if cause != nil {
		if msg != "" {
			msg += ": "
		}
		msg += cause.Error()
	}
	if msg == "" && waitErr == nil {
		return nil
	}
	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "no such file"):
		return fmt.Errorf("%w: %s", os.ErrNotExist, msg)
	case strings.Contains(lower, "permission denied"):
		return fmt.Errorf("%w: %s", os.ErrPermission, msg)
	case strings.Contains(lower, "is a directory") || strings.Contains(lower, "not a regular file"):
		return fmt.Errorf("%w: %s", files.ErrNotRegular, msg)
	case strings.Contains(lower, "not found") || exitStatus(waitErr) == 127:
		return fmt.Errorf("%w: %s", files.ErrUnavailable, msg)
	}
	if msg == "" {
		msg = waitErr.Error()
	}
	return fmt.Errorf("%w: %s", files.ErrUnavailable, msg)
}

// watchSession closes the session when ctx ends, so a stalled protocol read
// or write cannot outlive the caller's cancellation. The returned stop func
// terminates the watcher; Close is idempotent.
func watchSession(ctx context.Context, sess *ssh.Session) func() {
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = sess.Close()
		case <-done:
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done) }) }
}

// Receive implements a remote `scp -t <dir>` sink for exactly one file. The
// target's directory and base name are passed separately: the sink joins the
// announced (validated) name to the quoted directory itself, so the name can
// never escape the directory through a slash or a traversal element.
func (r *SSHRunner) Receive(ctx context.Context, target string, size int64, mode fs.FileMode, data io.Reader) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	dir, name := path.Split(target)
	if dir == "" {
		return 0, fmt.Errorf("%w: scp target %q has no directory", files.ErrValidation, target)
	}
	if err := ValidateName(name); err != nil {
		return 0, err
	}
	if size < 0 {
		return 0, fmt.Errorf("%w: invalid scp size %d", files.ErrValidation, size)
	}
	if mode == 0 {
		mode = 0o644
	}
	sess, err := r.newSession()
	if err != nil {
		return 0, fmt.Errorf("%w: scp session: %v", files.ErrUnavailable, err)
	}
	defer func() { _ = sess.Close() }()
	stdin, err := sess.StdinPipe()
	if err != nil {
		return 0, fmt.Errorf("%w: scp sink: %v", files.ErrUnavailable, err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return 0, fmt.Errorf("%w: scp sink: %v", files.ErrUnavailable, err)
	}
	var stderr cappedBuffer
	sess.Stderr = &stderr
	if err := sess.Start("scp -t " + shellQuote(dir)); err != nil {
		return 0, fmt.Errorf("%w: scp sink: %v", files.ErrUnavailable, err)
	}
	stop := watchSession(ctx, sess)
	defer stop()
	out := bufio.NewReader(stdout)
	var n int64
	fail := func(cause error) (int64, error) {
		_ = stdin.Close()
		waitErr := sess.Wait()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return n, ctxErr
		}
		if perr := classifyScp(stderr.b, cause, waitErr); perr != nil {
			return n, perr
		}
		return n, cause
	}
	if err := writeHeader(stdin, mode.Perm(), size, name); err != nil {
		return fail(err)
	}
	if err := readAck(out); err != nil {
		return fail(err)
	}
	n, copyErr := io.CopyN(stdin, data, size)
	if copyErr != nil {
		return fail(copyErr)
	}
	if n != size {
		return fail(fmt.Errorf("scp: sink accepted %d of %d bytes", n, size))
	}
	if err := writeAck(stdin); err != nil {
		return fail(err)
	}
	if err := readAck(out); err != nil {
		return fail(err)
	}
	// The sink returns when its input closes after the final acknowledgement;
	// an extra zero byte makes legacy scp treat it as an empty file record and
	// exit non-zero.
	_ = stdin.Close()
	waitErr := sess.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return n, ctxErr
	}
	if perr := classifyScp(stderr.b, nil, waitErr); perr != nil {
		return n, perr
	}
	if n != size {
		return n, fmt.Errorf("%w: scp sink accepted %d of %d bytes", files.ErrConflict, n, size)
	}
	return n, nil
}

// Send starts `scp -f <source>` and returns the announced file as a stream.
func (r *SSHRunner) Send(ctx context.Context, source string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sess, err := r.newSession()
	if err != nil {
		return nil, fmt.Errorf("%w: scp session: %v", files.ErrUnavailable, err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("%w: scp source: %v", files.ErrUnavailable, err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("%w: scp source: %v", files.ErrUnavailable, err)
	}
	var stderr cappedBuffer
	sess.Stderr = &stderr
	if err := sess.Start("scp -f " + shellQuote(source)); err != nil {
		_ = sess.Close()
		return nil, fmt.Errorf("%w: scp source: %v", files.ErrUnavailable, err)
	}
	stop := watchSession(ctx, sess)
	// The source waits for the receiver's first zero byte before announcing
	// the file header.
	if err := writeAck(stdin); err != nil {
		_ = stdin.Close()
		waitErr := sess.Wait()
		stop()
		_ = sess.Close()
		if perr := classifyScp(stderr.b, err, waitErr); perr != nil {
			return nil, perr
		}
		return nil, fmt.Errorf("%w: scp source: %v", files.ErrUnavailable, err)
	}
	out := bufio.NewReader(stdout)
	hdr, herr := readHeader(out)
	if herr != nil {
		_ = stdin.Close()
		waitErr := sess.Wait()
		stop()
		_ = sess.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if errors.Is(herr, io.EOF) {
			herr = errors.New("scp: remote closed the stream without a file")
		}
		if perr := classifyScp(stderr.b, herr, waitErr); perr != nil {
			return nil, perr
		}
		return nil, herr
	}
	if err := writeAck(stdin); err != nil {
		_ = stdin.Close()
		waitErr := sess.Wait()
		stop()
		_ = sess.Close()
		if perr := classifyScp(stderr.b, err, waitErr); perr != nil {
			return nil, perr
		}
		return nil, fmt.Errorf("%w: scp source: %v", files.ErrUnavailable, err)
	}
	return &sourceFile{ctx: ctx, sess: sess, stdin: stdin, out: out, remaining: hdr.Size, stderr: &stderr, stop: stop}, nil
}

// sourceFile streams one announced file and, before reporting EOF, consumes
// the source's final status and checks the session ended cleanly.
type sourceFile struct {
	ctx       context.Context
	sess      *ssh.Session
	stdin     io.WriteCloser
	out       *bufio.Reader
	remaining int64
	stderr    *cappedBuffer
	stop      func()
	mu        sync.Mutex
	closed    bool
	finalErr  error
}

func (s *sourceFile) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		if s.finalErr != nil {
			return 0, s.finalErr
		}
		return 0, io.EOF
	}
	if s.remaining > 0 {
		if int64(len(p)) > s.remaining {
			p = p[:s.remaining]
		}
		n, err := s.out.Read(p)
		s.remaining -= int64(n)
		if err != nil {
			if ctxErr := s.ctx.Err(); ctxErr != nil {
				return n, ctxErr
			}
			if errors.Is(err, io.EOF) {
				err = fmt.Errorf("%w: scp stream ended %d bytes early", files.ErrConflict, s.remaining)
			}
			return n, err
		}
		return n, nil
	}
	if err := s.finalizeLocked(); err != nil {
		return 0, err
	}
	return 0, io.EOF
}

// finalizeLocked reads the trailing status byte, acknowledges it, and waits
// for the source to finish the file list.
func (s *sourceFile) finalizeLocked() error {
	if s.closed {
		return s.finalErr
	}
	var cause error
	b, err := s.out.ReadByte()
	switch {
	case err != nil:
		cause = err
	case b == 0:
	case b == 1 || b == 2:
		msg, _ := readLine(s.out)
		cause = fmt.Errorf("scp: remote error: %s", msg)
	default:
		cause = fmt.Errorf("scp: unexpected status byte %q", string(b))
	}
	if cause == nil {
		cause = writeAck(s.stdin)
	}
	if cause == nil {
		// The source terminates the file list with a zero byte (or EOF).
		b, err := s.out.ReadByte()
		if err == nil && b != 0 {
			cause = fmt.Errorf("scp: unexpected extra data after the file")
		} else if err != nil && !errors.Is(err, io.EOF) {
			cause = err
		}
	}
	_ = s.stdin.Close()
	waitErr := s.sess.Wait()
	s.stop()
	_ = s.sess.Close()
	s.closed = true
	if ctxErr := s.ctx.Err(); ctxErr != nil {
		s.finalErr = ctxErr
		return s.finalErr
	}
	if perr := classifyScp(s.stderr.b, cause, waitErr); perr != nil {
		s.finalErr = perr
	}
	return s.finalErr
}

// Close aborts a stream that was not read to EOF. It is safe to call after a
// complete read.
func (s *sourceFile) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	_ = s.stdin.Close()
	_ = s.sess.Close()
	_ = s.sess.Wait()
	s.stop()
	return nil
}
