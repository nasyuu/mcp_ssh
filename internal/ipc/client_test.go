package ipc_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/ipc"
	"mssh/internal/peercred"
)

// dialTestClientWithOptions is dialTestClient with explicit DialOptions.
func dialTestClientWithOptions(t *testing.T, path, token string, opts ipc.DialOptions) (*ipc.Client, error) {
	t.Helper()
	hello := ipc.Hello{
		Protocol:      ipc.ProtocolVersion,
		ClientVersion: "test",
		ClientID:      "cli",
		Token:         token,
		MaxFrame:      ipc.DefaultMaxFrame,
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ipc.Dial(ctx, path, hello, opts)
}

// TestPOC05_CancelledCallKeepsClientUsable checks that a per-call context
// never tears down the multiplexed connection: a call issued with an
// already-cancelled context returns the context error and the client still
// completes a later call and notification.
func TestPOC05_CancelledCallKeepsClientUsable(t *testing.T) {
	_, path, _, token := newTestServer(t, nil)
	c := mustDial(t, path, token)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := c.Call(ctx, "echo", map[string]int{"v": 1}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call with cancelled context error = %v, want context.Canceled", err)
	}
	if err := c.Notify(ctx, "echo", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("Notify with cancelled context error = %v, want context.Canceled", err)
	}
	select {
	case <-c.Done():
		t.Fatal("client connection closed by a cancelled call")
	default:
	}
	if got, err := callPing(t, c, 7); err != nil || got != 7 {
		t.Fatalf("call after a cancelled call: echo=%d err=%v, want 7/nil", got, err)
	}
}

// gatingHandler holds every request until release is closed, so a test can
// keep one call in flight on the server while another is cancelled.
type gatingHandler struct {
	started chan struct{}
	release chan struct{}
}

func (h gatingHandler) Handle(ctx context.Context, req *ipc.Request) (any, error) {
	if req.Method == "echo" {
		return echo(ctx, req.Params)
	}
	select {
	case h.started <- struct{}{}:
	default:
	}
	select {
	case <-h.release:
		return map[string]bool{"released": true}, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// TestPOC05_CancelledCallDoesNotBreakInFlightCall checks that cancelling one
// call while another is waiting for its response leaves the other call and
// the connection intact.
func TestPOC05_CancelledCallDoesNotBreakInFlightCall(t *testing.T) {
	h := gatingHandler{started: make(chan struct{}, 1), release: make(chan struct{})}
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) { o.Handler = h })
	c := mustDial(t, path, token)

	first := make(chan error, 1)
	go func() { first <- c.Call(context.Background(), "hold", nil, nil) }()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the in-flight call never reached the handler")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "hold", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancelled call error = %v, want context.DeadlineExceeded", err)
	}
	select {
	case <-c.Done():
		t.Fatal("connection closed by the cancelled call")
	default:
	}
	close(h.release)
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("in-flight call failed after another call was cancelled: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("in-flight call did not finish")
	}
	if got, err := callPing(t, c, 3); err != nil || got != 3 {
		t.Fatalf("call after both: echo=%d err=%v, want 3/nil", got, err)
	}
}

// TestPOC05_DialRejectsForeignPeerBeforeHello checks that the client refuses
// a daemon that does not run as the current user before it sends anything,
// so the token never reaches a foreign process.
func TestPOC05_DialRejectsForeignPeerBeforeHello(t *testing.T) {
	if !peercred.Supported {
		t.Skip("peer credentials not available on this platform")
	}
	path := endpoint(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan net.Conn, 1)
	go func() {
		nc, err := ln.Accept()
		if err == nil {
			accepted <- nc
		}
	}()
	foreign := ipc.PeerIdentity{UID: 4242, GID: 4242, PID: 1, PIDOK: true, OK: true}
	_, dialErr := dialTestClientWithOptions(t, path, "secret-token", ipc.DialOptions{
		PeerIdentityFunc: func(net.Conn) ipc.PeerIdentity { return foreign },
	})
	var e *ipc.Error
	if !errors.As(dialErr, &e) || e.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial to a foreign daemon error = %v, want PEER_REJECTED", dialErr)
	}
	if strings.Contains(dialErr.Error(), "secret-token") {
		t.Fatalf("rejection error leaks the token: %v", dialErr)
	}
	select {
	case nc := <-accepted:
		defer func() { _ = nc.Close() }()
		_ = nc.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 64)
		n, err := nc.Read(buf)
		if n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("foreign listener read %d bytes (%q), err=%v; want EOF with no hello", n, buf[:n], err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the raw listener never saw the connection")
	}
}
