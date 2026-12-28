package ipc_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/ipc"
	"mssh/internal/peercred"
)

// syncBuffer is a log sink that test goroutines read while the server
// goroutines write.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitForLog polls the sink until it contains substr or the deadline passes.
func waitForLog(t *testing.T, sink *syncBuffer, substr string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		logs := sink.String()
		if strings.Contains(logs, substr) {
			return logs
		}
		if time.Now().After(deadline) {
			t.Fatalf("log never mentioned %q; got:\n%s", substr, logs)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// blockingHandler holds the first request until release is closed. With
// ignoreContext set it behaves like a handler stuck in a blocking syscall;
// otherwise it gives up when its context is cancelled.
type blockingHandler struct {
	once          sync.Once
	started       chan struct{}
	release       <-chan struct{}
	ignoreContext bool
}

func (h *blockingHandler) Handle(ctx context.Context, req *ipc.Request) (any, error) {
	h.once.Do(func() { close(h.started) })
	if h.ignoreContext {
		<-h.release
	} else {
		select {
		case <-h.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return map[string]string{"method": req.Method}, nil
}

// TestPOC05_ServerRejectsPeerWithoutCredentials proves the uid check is
// fail-closed: when the transport could not read peer credentials on a
// platform that supports them the client is rejected, not waved through.
func TestPOC05_ServerRejectsPeerWithoutCredentials(t *testing.T) {
	if !peercred.Supported {
		t.Skip("peer credentials are not supported on this platform")
	}
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.PeerIdentityFunc = func(net.Conn) ipc.PeerIdentity { return ipc.PeerIdentity{} }
	})
	_, err := dialTestClient(t, path, token, nil)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial with unreadable peer credentials: err = %v, want PEER_REJECTED", err)
	}
}

// TestPOC05_HandlerErrorTextIsNotSentToClient proves that plain handler
// errors reach the daemon log (through the optional redaction hook) and the
// client only receives a generic INTERNAL_ERROR.
func TestPOC05_HandlerErrorTextIsNotSentToClient(t *testing.T) {
	newErrServer := func(redact func(string) string) (*ipc.Client, *syncBuffer) {
		t.Helper()
		var sink syncBuffer
		_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
			o.Logger = slog.New(slog.NewTextHandler(&sink, nil))
			o.Redact = redact
			o.Handler = ipc.HandlerFunc(func(context.Context, *ipc.Request) (any, error) {
				return nil, errors.New("password=hunter2 failed")
			})
		})
		var c *ipc.Client
		c, err := dialTestClient(t, path, token, nil)
		if err != nil {
			t.Fatalf("Dial: %v", err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c, &sink
	}
	assertClientSeesGeneric := func(t *testing.T, err error) {
		t.Helper()
		var e *ipc.Error
		if !errors.As(err, &e) || e.Code != ipc.CodeInternal {
			t.Fatalf("Call: err = %v, want INTERNAL_ERROR", err)
		}
		if strings.Contains(err.Error(), "hunter2") || strings.Contains(e.Message, "hunter2") {
			t.Fatalf("client error leaks handler text: %v (message %q)", err, e.Message)
		}
	}
	t.Run("default log keeps details", func(t *testing.T) {
		c, sink := newErrServer(nil)
		var out any
		err := c.Call(context.Background(), "login", nil, &out)
		assertClientSeesGeneric(t, err)
		if logs := waitForLog(t, sink, "handler error"); !strings.Contains(logs, "hunter2") {
			t.Fatalf("daemon log lost the handler text; got:\n%s", logs)
		}
	})
	t.Run("redact hook scrubs the log", func(t *testing.T) {
		c, sink := newErrServer(func(s string) string {
			return strings.ReplaceAll(s, "hunter2", "[REDACTED]")
		})
		var out any
		assertClientSeesGeneric(t, c.Call(context.Background(), "login", nil, &out))
		logs := waitForLog(t, sink, "handler error")
		if strings.Contains(logs, "hunter2") {
			t.Fatalf("redact hook was not applied; got:\n%s", logs)
		}
		if !strings.Contains(logs, "[REDACTED]") {
			t.Fatalf("redacted text missing from the log; got:\n%s", logs)
		}
	})
}

// TestPOC05_CloseWaitsForHandlers proves Close does not return while a
// handler is still running: the handler finishes first, then Close returns.
func TestPOC05_CloseWaitsForHandlers(t *testing.T) {
	release := make(chan struct{})
	h := &blockingHandler{started: make(chan struct{}), release: release, ignoreContext: true}
	srv, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.CloseGrace = 5 * time.Second
		o.Handler = h
	})
	c := mustDial(t, path, token)
	go func() {
		var out any
		_ = c.Call(context.Background(), "block", nil, &out)
	}()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler was never invoked")
	}

	closed := make(chan struct{})
	go func() {
		_ = srv.Close()
		close(closed)
	}()
	select {
	case <-closed:
		t.Fatal("Close returned while a handler was still running")
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close did not return after the handler finished")
	}
}

// TestPOC05_CloseGivesUpAfterGrace proves a handler that ignores its context
// cannot pin Close forever: it returns after the configured grace.
func TestPOC05_CloseGivesUpAfterGrace(t *testing.T) {
	release := make(chan struct{})
	h := &blockingHandler{started: make(chan struct{}), release: release, ignoreContext: true}
	srv, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.CloseGrace = 200 * time.Millisecond
		o.Handler = h
	})
	c := mustDial(t, path, token)
	go func() {
		var out any
		_ = c.Call(context.Background(), "block", nil, &out)
	}()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler was never invoked")
	}
	started := time.Now()
	_ = srv.Close()
	elapsed := time.Since(started)
	close(release)
	if elapsed < 200*time.Millisecond {
		t.Fatalf("Close returned after %v, before the 200ms grace", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("Close took %v, the grace was not honoured", elapsed)
	}
}

// TestPOC05_HandlerConcurrencyLimit proves the number of concurrently
// running handlers is bounded: once the limit is reached further requests
// are answered with a retryable SERVER_BUSY instead of piling up.
func TestPOC05_HandlerConcurrencyLimit(t *testing.T) {
	release := make(chan struct{})
	h := &blockingHandler{started: make(chan struct{}), release: release, ignoreContext: true}
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.MaxConcurrentHandlers = 1
		o.Handler = h
	})
	c := mustDial(t, path, token)
	firstDone := make(chan error, 1)
	go func() {
		var out any
		firstDone <- c.Call(context.Background(), "block", nil, &out)
	}()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("first handler was never invoked")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var out any
	err := c.Call(ctx, "echo", nil, &out)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeBusy || !e.Retryable {
		t.Fatalf("second concurrent call: err = %v, want retryable SERVER_BUSY", err)
	}
	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first call after release: %v", err)
	}
	if err := c.Call(ctx, "echo", nil, &out); err != nil {
		t.Fatalf("call after the handler finished: %v", err)
	}
}

// TestPOC05_ClientIDIsSanitizedInLogs proves an unauthenticated client id is
// logged truncated and without control characters.
func TestPOC05_ClientIDIsSanitizedInLogs(t *testing.T) {
	var sink syncBuffer
	_, path, auth, _ := newTestServer(t, func(o *ipc.ServerOptions) {
		o.Logger = slog.New(slog.NewTextHandler(&sink, nil))
	})
	raw := "cli\x1b[31m\x00" + strings.Repeat("x", 200)
	token := auth.Register(raw)
	hello := ipc.Hello{
		Protocol:      ipc.ProtocolVersion,
		ClientVersion: "test",
		ClientID:      raw,
		Token:         token,
		MaxFrame:      ipc.DefaultMaxFrame,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := ipc.Dial(ctx, path, hello, ipc.DialOptions{Timeout: 2 * time.Second})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	logs := waitForLog(t, &sink, "client connected")
	if strings.ContainsAny(logs, "\x1b\x00") {
		t.Fatalf("control characters from ClientID reached the log; got:\n%s", logs)
	}
	if strings.Contains(logs, strings.Repeat("x", 100)) {
		t.Fatalf("ClientID was not truncated in the log; got:\n%s", logs)
	}
}
