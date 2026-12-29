package scp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"mssh/internal/files"
	"mssh/internal/sshtest"
	"mssh/internal/sshx"
)

// coverageSCPHelpers exercises the protocol and error-classification helpers
// directly, including branches the in-process SCP binary cannot produce.
func TestCoverageSCPHelpers(t *testing.T) {
	if got := shellQuote("plain"); got != "'plain'" {
		t.Fatalf("shellQuote(plain) = %q", got)
	}
	if got := shellQuote("it's"); got != `'it'\''s'` {
		t.Fatalf("shellQuote(quote) = %q", got)
	}

	var buf cappedBuffer
	big := bytes.Repeat([]byte("x"), maxStderr+100)
	if n, err := buf.Write(big); err != nil || n != len(big) {
		t.Fatalf("cappedBuffer.Write = %d, %v", n, err)
	}
	if len(buf.b) != maxStderr {
		t.Fatalf("cappedBuffer kept %d bytes, want %d", len(buf.b), maxStderr)
	}
	if n, err := buf.Write([]byte("tail")); err != nil || n != 4 || len(buf.b) != maxStderr {
		t.Fatalf("full cappedBuffer.Write = %d, %v, len=%d", n, err, len(buf.b))
	}

	if got := exitStatus(errors.New("plain")); got != -1 {
		t.Fatalf("exitStatus(plain error) = %d, want -1", got)
	}

	boom := errors.New("boom")
	cases := []struct {
		name    string
		stderr  string
		cause   error
		waitErr error
		want    error
	}{
		{"silent success", "", nil, nil, nil},
		{"missing", "scp: /x: No such file or directory", nil, boom, os.ErrNotExist},
		{"permission", "scp: /x: Permission denied", nil, boom, os.ErrPermission},
		{"directory", "scp: /x: not a regular file", nil, boom, files.ErrNotRegular},
		{"is directory", "scp: /x: Is a directory", nil, boom, files.ErrNotRegular},
		{"missing tool", "scp: command not found", nil, boom, files.ErrUnavailable},
		{"cause joined", "no such file", boom, nil, os.ErrNotExist},
		{"fallback", "remote said no", nil, nil, files.ErrUnavailable},
		{"empty message with wait error", "", nil, boom, files.ErrUnavailable},
	}
	for _, tc := range cases {
		err := classifyScp([]byte(tc.stderr), tc.cause, tc.waitErr)
		if tc.want == nil {
			if err != nil {
				t.Fatalf("%s: classifyScp = %v, want nil", tc.name, err)
			}
			continue
		}
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: classifyScp = %v, want %v", tc.name, err, tc.want)
		}
	}

	if err := writeAck(failWriter{}); err == nil {
		t.Fatal("writeAck to failing writer returned nil")
	}
	if err := readAck(bufio.NewReader(bytes.NewReader([]byte{0}))); err != nil {
		t.Fatalf("readAck(0) = %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader(append([]byte{1}, []byte("denied\n")...)))); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("readAck(error message) = %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader([]byte{1}))); err == nil || !strings.Contains(err.Error(), "without a message") {
		t.Fatalf("readAck(error without message) = %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader([]byte{'X'}))); err == nil || !strings.Contains(err.Error(), "unexpected acknowledgement") {
		t.Fatalf("readAck(unexpected) = %v", err)
	}
	if err := readAck(bufio.NewReader(bytes.NewReader(nil))); err == nil {
		t.Fatal("readAck(EOF) returned nil")
	}

	var written bytes.Buffer
	if err := writeAck(&written); err != nil || written.String() != "\x00" {
		t.Fatalf("writeAck = %q, %v", written.String(), err)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

// coverageSCPDial starts an isolated SCP fixture and returns a runner bound to
// its loopback SSH server plus an existing remote directory under the user's
// home.
func coverageSCPDial(t *testing.T, disableExec bool, extraDirs ...string) (*SSHRunner, string, *sshtest.Env) {
	t.Helper()
	env := sshtest.NewEnv(t)
	started := env.Start(t, sshtest.Options{
		Users:       []sshtest.User{{Name: "ops", Password: "pw"}},
		DisableExec: disableExec,
	})
	conn, err := sshx.Dial(t.Context(), sshx.Options{
		Target: sshx.Target{
			Host: "127.0.0.1", Port: started.Port(), User: "ops",
			Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}},
		},
		Secrets:        sshx.MapSecrets{"pw": "pw"},
		KnownHostsFile: env.KnownHostsFile(),
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial fixture: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	dir := filepath.Join(env.Root(), "home", "ops", "scp-dest")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range extraDirs {
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return NewSSHRunner(conn.NewSession), dir, env
}

func TestCoverageSCPReceiveAndSendRoundTrip(t *testing.T) {
	runner, dir, _ := coverageSCPDial(t, false)
	ctx := context.Background()
	payload := []byte("scp-coverage-payload-" + strings.Repeat("y", 70*1024))
	name := "name with space - üni.txt"
	target := filepath.Join(dir, name)
	n, err := runner.Receive(ctx, target, int64(len(payload)), 0o640, bytes.NewReader(payload))
	if err != nil || n != int64(len(payload)) {
		t.Fatalf("Receive = %d, %v", n, err)
	}
	got, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("sink wrote %d bytes (err %v), want %d", len(got), err, len(payload))
	}
	if st, err := os.Stat(target); err != nil || st.Mode().Perm() != 0o640 {
		t.Fatalf("sink mode = %v (%v), want 0640", st.Mode().Perm(), err)
	}

	// Read the file fully through a source session: Read consumes the payload,
	// finalizeLocked consumes the trailing status and reads the closing zero.
	for _, round := range []int{1, 2} {
		rc, err := runner.Send(ctx, target)
		if err != nil {
			t.Fatalf("Send round %d: %v", round, err)
		}
		got, err = io.ReadAll(rc)
		if err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("Send round %d read %d bytes, %v", round, len(got), err)
		}
		if err := rc.Close(); err != nil {
			t.Fatalf("Close after EOF: %v", err)
		}
		// Reading again after a complete read reports EOF without reopening.
		if extra, err := rc.Read(make([]byte, 4)); err != io.EOF || extra != 0 {
			t.Fatalf("Read after close = %d, %v", extra, err)
		}
	}

	// A partially read stream is aborted by Close; later reads stay closed.
	rc, err := runner.Send(ctx, target)
	if err != nil {
		t.Fatalf("Send for abort: %v", err)
	}
	if _, err := rc.Read(make([]byte, 16)); err != nil {
		t.Fatalf("partial Read: %v", err)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("abort Close: %v", err)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if n, err := rc.Read(make([]byte, 4)); n != 0 || err != io.EOF {
		t.Fatalf("Read after abort = %d, %v", n, err)
	}

	// A short payload with the default mode exercises the zero-mode fallback.
	small := filepath.Join(dir, "default-mode.txt")
	if n, err := runner.Receive(ctx, small, 3, 0, strings.NewReader("abc")); err != nil || n != 3 {
		t.Fatalf("Receive default mode = %d, %v", n, err)
	}
	if st, err := os.Stat(small); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("default sink mode = %v (%v), want 0644", st.Mode().Perm(), err)
	}
}

func TestCoverageSCPReceiveValidationAndSessionErrors(t *testing.T) {
	runner, dir, _ := coverageSCPDial(t, false)
	ctx := context.Background()

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := runner.Receive(canceled, filepath.Join(dir, "x"), 1, 0o644, strings.NewReader("x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Receive canceled = %v", err)
	}
	if _, err := runner.Send(canceled, filepath.Join(dir, "x")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Send canceled = %v", err)
	}
	if _, err := runner.Receive(ctx, "no-dir-file", 1, 0o644, strings.NewReader("x")); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("Receive target without directory = %v", err)
	}
	if _, err := runner.Receive(ctx, filepath.Join(dir, "bad\nname"), 1, 0o644, strings.NewReader("x")); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("Receive newline name = %v", err)
	}
	if _, err := runner.Receive(ctx, filepath.Join(dir, "neg"), -1, 0o644, strings.NewReader("x")); !errors.Is(err, files.ErrValidation) {
		t.Fatalf("Receive negative size = %v", err)
	}

	// Session factory failures surface as ErrUnavailable for both directions.
	noSession := NewSSHRunner(func() (*ssh.Session, error) { return nil, errors.New("factory failed") })
	if _, err := noSession.Receive(ctx, filepath.Join(dir, "x"), 1, 0o644, strings.NewReader("x")); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Receive factory error = %v", err)
	}
	if _, err := noSession.Send(ctx, filepath.Join(dir, "x")); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Send factory error = %v", err)
	}

	// A server that refuses exec makes Start fail after the session exists.
	noExec, noExecDir, _ := coverageSCPDial(t, true)
	if _, err := noExec.Receive(ctx, filepath.Join(noExecDir, "x"), 1, 0o644, strings.NewReader("x")); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Receive exec-disabled = %v", err)
	}
	if _, err := noExec.Send(ctx, filepath.Join(noExecDir, "x")); !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Send exec-disabled = %v", err)
	}
}

type coverageErrorReader struct {
	cancel context.CancelFunc
	err    error
}

func (r coverageErrorReader) Read([]byte) (int, error) {
	if r.cancel != nil {
		r.cancel()
	}
	return 0, r.err
}

func TestCoverageSCPReceiveRemoteAndReaderErrors(t *testing.T) {
	runner, dir, _ := coverageSCPDial(t, false)
	ctx := context.Background()

	missing := filepath.Join(dir, "missing-dir", "file.txt")
	if _, err := runner.Receive(ctx, missing, 3, 0o644, strings.NewReader("abc")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Receive into missing dir = %v, want ErrNotExist", err)
	}

	if os.Geteuid() != 0 {
		locked := filepath.Join(dir, "locked")
		if err := os.Mkdir(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := runner.Receive(ctx, filepath.Join(locked, "file.txt"), 3, 0o644, strings.NewReader("abc")); err == nil {
			t.Fatal("Receive into read-only dir unexpectedly succeeded")
		}
	}

	// A data reader that fails after the header is acknowledged takes the
	// copyErr branch; the remote's stderr cannot be mapped so it stays
	// ErrUnavailable with the cause preserved.
	boom := errors.New("reader failed")
	_, err := runner.Receive(ctx, filepath.Join(dir, "reader.bin"), 10, 0o644, coverageErrorReader{err: boom})
	if err == nil || !errors.Is(err, files.ErrUnavailable) || !strings.Contains(err.Error(), "reader failed") {
		t.Fatalf("Receive reader error = %v", err)
	}

	// A data reader that cancels the context in flight makes Receive report
	// the cancellation instead of the reader error.
	cancelCtx, cancel := context.WithCancel(ctx)
	if _, err := runner.Receive(cancelCtx, filepath.Join(dir, "cancel.bin"), 10, 0o644, coverageErrorReader{cancel: cancel, err: boom}); !errors.Is(err, context.Canceled) {
		t.Fatalf("Receive in-flight cancel = %v, want context.Canceled", err)
	}

	// Send classification: missing file and a directory source are rejected
	// before any payload is returned.
	if _, err := runner.Send(ctx, filepath.Join(dir, "does-not-exist.bin")); !errors.Is(err, os.ErrNotExist) && !errors.Is(err, files.ErrUnavailable) {
		t.Fatalf("Send missing file = %v", err)
	}
	if _, err := runner.Send(ctx, dir); err == nil {
		t.Fatal("Send of a directory unexpectedly succeeded")
	}

	// A source session whose context is canceled while reading stops with the
	// cancellation instead of a truncation error.
	payload := bytes.Repeat([]byte("z"), 64*1024)
	target := filepath.Join(dir, "cancel-read.bin")
	if _, err := runner.Receive(ctx, target, int64(len(payload)), 0o644, bytes.NewReader(payload)); err != nil {
		t.Fatalf("Receive for cancel-read: %v", err)
	}
	readCtx, readCancel := context.WithCancel(ctx)
	rc, err := runner.Send(readCtx, target)
	if err != nil {
		t.Fatalf("Send for cancel-read: %v", err)
	}
	readCancel()
	var readErr error
	for i := 0; i < 1024; i++ {
		if _, err := rc.Read(make([]byte, 32*1024)); err != nil {
			readErr = err
			break
		}
	}
	if !errors.Is(readErr, context.Canceled) {
		t.Fatalf("canceled source Read error = %v, want context.Canceled", readErr)
	}
	_ = rc.Close()
}

type coverageShortSendRunner struct{ received map[string][]byte }

func (r *coverageShortSendRunner) Receive(_ context.Context, target string, size int64, _ fs.FileMode, src io.Reader) (int64, error) {
	data, err := io.ReadAll(io.LimitReader(src, size))
	if err != nil {
		return int64(len(data)), err
	}
	r.received[target] = data
	return int64(len(data)), nil
}

func (r *coverageShortSendRunner) Send(_ context.Context, _ string) (io.ReadCloser, error) {
	return nil, errors.New("send failed")
}

func TestCoverageSCPFSRemoveAndWriteEdges(t *testing.T) {
	dir := t.TempDir()
	base, err := files.NewLocal([]string{dir}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	ctx := context.Background()

	path := filepath.Join(dir, "removed.txt")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fsys := NewFS(base, newFakeRunner())
	if err := fsys.Remove(ctx, path, false); err != nil {
		t.Fatalf("Remove live = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("Remove left the file: %v", err)
	}
	// Remove with a canceled context must still clean the stage through its
	// own short-lived context.
	if err := os.WriteFile(path, []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := fsys.Remove(canceled, path, false); err != nil {
		t.Fatalf("Remove with canceled context = %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("cancelled Remove left the file: %v", err)
	}
	if err := fsys.Remove(canceled, path, true); err == nil {
		t.Fatal("recursive Remove of missing path unexpectedly succeeded")
	}

	// A sender that fails after a successful receive surfaces the send error.
	failing := NewFS(base, &coverageShortSendRunner{received: map[string][]byte{}})
	if _, err := failing.Write(ctx, filepath.Join(dir, "stage.part"), strings.NewReader("abc"), files.WriteOptions{Size: 3, HasSize: true}); err == nil || !strings.Contains(err.Error(), "send failed") {
		t.Fatalf("Write send failure = %v", err)
	}

	// Requesting a mode applies Chmod on the base filesystem; because the fake
	// receiver does not materialise the file, the chmod error is reported.
	if _, err := NewFS(base, newFakeRunner()).Write(ctx, filepath.Join(dir, "stage-mode.part"), strings.NewReader("abc"), files.WriteOptions{Size: 3, HasSize: true, Mode: 0o640}); err == nil {
		t.Fatal("Write with mode against a missing staged file unexpectedly succeeded")
	}
}

// coverageScriptedServer starts a loopback-only SSH server that accepts the
// fixture password and hands every exec session to handler. It lets the tests
// script arbitrary SCP protocol exchanges (error bytes, truncation, extra
// data) that a real scp binary never produces.
func coverageScriptedServer(t *testing.T, handler func(ch ssh.Channel, command string)) (string, int) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == "ops" && string(pass) == "pw" {
				return nil, nil
			}
			return nil, errors.New("denied")
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				sconn, chans, reqs, err := ssh.NewServerConn(nc, cfg)
				if err != nil {
					_ = nc.Close()
					return
				}
				go ssh.DiscardRequests(reqs)
				for newCh := range chans {
					if newCh.ChannelType() != "session" {
						_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
						continue
					}
					ch, requests, err := newCh.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer func() { _ = ch.Close() }()
						for req := range requests {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							var payload struct{ Command string }
							if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
								_ = req.Reply(false, nil)
								return
							}
							_ = req.Reply(true, nil)
							handler(ch, payload.Command)
							// Let the mux flush the scripted response before the
							// channel teardown is queued behind it.
							time.Sleep(30 * time.Millisecond)
							return
						}
					}()
				}
				_ = sconn.Wait()
			}()
		}
	}()
	addr := ln.Addr().(*net.TCPAddr)
	return addr.IP.String(), addr.Port
}

func coverageScriptedRunner(t *testing.T, handler func(ch ssh.Channel, command string)) *SSHRunner {
	t.Helper()
	host, port := coverageScriptedServer(t, handler)
	conn, err := sshx.Dial(t.Context(), sshx.Options{
		Target: sshx.Target{
			Host: host, Port: port, User: "ops",
			Auth: []sshx.AuthMethod{{Type: sshx.AuthPassword, CredentialRef: "pw"}},
		},
		Secrets:        sshx.MapSecrets{"pw": "pw"},
		KnownHostsFile: filepath.Join(t.TempDir(), "known_hosts"),
		HostKeyConfirm: func(sshx.HostKeyChallenge) error { return nil },
		Timeout:        5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial scripted server: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return NewSSHRunner(conn.NewSession)
}

// coverageSendHeader writes a valid source header and consumes the client's
// acknowledgement for it, exactly as a real `scp -f` source does.
func coverageSendHeader(t *testing.T, ch ssh.Channel, r *bufio.Reader, header string) {
	t.Helper()
	if _, err := r.ReadByte(); err != nil {
		t.Errorf("read initial ack: %v", err)
	}
	if _, err := ch.Write([]byte(header)); err != nil {
		t.Errorf("write header: %v", err)
	}
	if _, err := r.ReadByte(); err != nil {
		t.Errorf("read header ack: %v", err)
	}
}

func TestCoverageSCPSendProtocolErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("source closes without a header", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			_, _ = bufio.NewReader(ch).ReadByte()
		})
		if _, err := runner.Send(ctx, "/remote/file"); err == nil || !strings.Contains(err.Error(), "without a file") {
			t.Fatalf("Send(empty source) = %v", err)
		}
	})
	t.Run("remote error status before header", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			_, _ = bufio.NewReader(ch).ReadByte()
			_, _ = ch.Write([]byte("\x01remote denied\n"))
		})
		if _, err := runner.Send(ctx, "/remote/file"); err == nil || !strings.Contains(err.Error(), "remote denied") {
			t.Fatalf("Send(header error) = %v", err)
		}
	})
	t.Run("header followed by truncated payload", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 10 file.txt\n")
			_, _ = ch.Write([]byte("abc"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); !errors.Is(err, files.ErrConflict) {
			t.Fatalf("ReadAll(truncated) = %v, want conflict", err)
		}
		if err := rc.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
	t.Run("remote error byte after payload", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abc\x01remote denied\n"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); err == nil || !strings.Contains(err.Error(), "remote denied") {
			t.Fatalf("ReadAll(status error) = %v", err)
		}
	})
	t.Run("unexpected status byte after payload", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abcQ"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); err == nil || !strings.Contains(err.Error(), "unexpected status byte") {
			t.Fatalf("ReadAll(status byte) = %v", err)
		}
	})
	t.Run("extra data after closing zero", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abc\x00"))
			if _, err := r.ReadByte(); err != nil {
				t.Errorf("read status ack: %v", err)
			}
			_, _ = ch.Write([]byte("extra"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); err == nil || !strings.Contains(err.Error(), "unexpected extra data") {
			t.Fatalf("ReadAll(extra data) = %v", err)
		}
	})
	t.Run("EOF instead of status byte", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abc"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); err == nil {
			t.Fatal("ReadAll(missing status) unexpectedly succeeded")
		}
	})
	t.Run("job error stays sticky on later reads", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abcQ"))
		})
		rc, err := runner.Send(ctx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if _, err := io.ReadAll(rc); err == nil {
			t.Fatal("first read should fail")
		}
		if _, err := rc.Read(make([]byte, 4)); err == nil {
			t.Fatal("second read should repeat the failure")
		}
	})
	t.Run("context canceled while waiting for header", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			_, _ = bufio.NewReader(ch).ReadByte()
			<-release
		})
		cancelCtx, cancel := context.WithCancel(ctx)
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		if _, err := runner.Send(cancelCtx, "/remote/file"); !errors.Is(err, context.Canceled) {
			t.Fatalf("Send(canceled) = %v, want context.Canceled", err)
		}
	})
	t.Run("context canceled while finalizing", func(t *testing.T) {
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			r := bufio.NewReader(ch)
			coverageSendHeader(t, ch, r, "C0644 3 file.txt\n")
			_, _ = ch.Write([]byte("abc\x00"))
			if _, err := r.ReadByte(); err != nil {
				t.Errorf("read status ack: %v", err)
			}
			_, _ = ch.Write([]byte("\x00"))
			<-release
		})
		cancelCtx, cancel := context.WithCancel(ctx)
		rc, err := runner.Send(cancelCtx, "/remote/file")
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		go func() {
			time.Sleep(30 * time.Millisecond)
			cancel()
		}()
		if _, err := io.ReadAll(rc); !errors.Is(err, context.Canceled) {
			t.Fatalf("ReadAll during finalize = %v, want context.Canceled", err)
		}
	})
}

func TestCoverageSCPReceiveProtocolErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("error acknowledgement for header", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			_, _ = ch.Write([]byte("\x01Permission denied\n"))
		})
		if _, err := runner.Receive(ctx, "/tmp/file", 1, 0o644, strings.NewReader("x")); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Receive(header ack error) = %v, want ErrPermission", err)
		}
	})
	t.Run("error acknowledgement after payload", func(t *testing.T) {
		runner := coverageScriptedRunner(t, func(ch ssh.Channel, _ string) {
			reader := bufio.NewReader(ch)
			if _, err := readHeader(reader); err != nil {
				return
			}
			_, _ = ch.Write([]byte{0})
			buf := make([]byte, 3)
			_, _ = io.ReadFull(reader, buf)
			_, _ = reader.ReadByte()
			_, _ = ch.Write([]byte("\x01remote rejected\n"))
		})
		if _, err := runner.Receive(ctx, "/tmp/file", 3, 0o644, strings.NewReader("abc")); err == nil || !strings.Contains(err.Error(), "remote rejected") {
			t.Fatalf("Receive(final ack error) = %v", err)
		}
	})
}
