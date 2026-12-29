//go:build unix

package ipc_test

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/ipc"
)

func cm1Handler() ipc.Handler {
	return ipc.HandlerFunc(func(ctx context.Context, req *ipc.Request) (any, error) {
		switch req.Method {
		case "burst":
			var noCtx context.Context
			for i := 0; i < 200; i++ {
				if err := req.Session.SendEvent(noCtx, "tick", map[string]int{"i": i}); err != nil {
					return nil, err
				}
			}
			return map[string]int{"sent": 200}, nil
		case "badsend":
			return nil, req.Session.SendEvent(ctx, "tick", func() {})
		case "badresult":
			return func() {}, nil
		case "canceled":
			return nil, context.Canceled
		case "timeout":
			return nil, context.DeadlineExceeded
		case "plainerr":
			return nil, errors.New("secret detail boom")
		case "session":
			s := req.Session
			doneOpen := true
			select {
			case <-s.Done():
				doneOpen = false
			default:
			}
			return map[string]any{
				"welcome":   s.Welcome().InstanceID,
				"peer_uid":  s.Peer().UID,
				"ctx_ok":    s.Context().Err() == nil,
				"done_open": doneOpen,
			}, nil
		}
		return echoHandler{}.Handle(ctx, req)
	})
}

func cm1HelloJSON(token string) json.RawMessage {
	raw, _ := json.Marshal(ipc.Hello{
		Protocol: ipc.ProtocolVersion, ClientVersion: "mid1", ClientID: "cli", Token: token, MaxFrame: ipc.DefaultMaxFrame,
	})
	return raw
}

func cm1WelcomeJSON() json.RawMessage {
	raw, _ := json.Marshal(ipc.Welcome{
		Protocol: ipc.ProtocolVersion, ServerVersion: "raw", InstanceID: "raw", MaxFrame: ipc.DefaultMaxFrame,
	})
	return raw
}

func cm1RawServer(t *testing.T, handle func(net.Conn)) string {
	t.Helper()
	path := endpoint(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("creating raw socket directory: %v", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("raw listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go handle(nc)
		}
	}()
	return path
}

// cm1ReadHello consumes the client's hello from a raw accepted connection.
func cm1ReadHello(nc net.Conn) (*ipc.Conn, bool) {
	c := ipc.NewConn(nc, ipc.DefaultMaxFrame)
	f, err := c.ReadFrame(context.Background())
	if err != nil || f.Type != ipc.TypeHello {
		_ = c.Close()
		return nil, false
	}
	return c, true
}

func cm1RawCloseHello(nc net.Conn) {
	if c, ok := cm1ReadHello(nc); ok {
		_ = c.Close()
		return
	}
	_ = nc.Close()
}

func TestCovMid1DialValidationAndClamps(t *testing.T) {
	ctx := context.Background()
	if _, err := ipc.DialTransport(ctx, "", time.Second); err == nil {
		t.Fatal("DialTransport with empty path succeeded")
	}
	if _, err := ipc.DialTransport(ctx, filepath.Join(t.TempDir(), "missing.sock"), time.Second); err == nil {
		t.Fatal("DialTransport to a missing endpoint succeeded")
	}

	_, path, _, token := newTestServer(t, nil)
	hello := ipc.Hello{ClientID: "cli", Token: token, MaxFrame: ipc.HardMaxFrame + 1}
	c, err := ipc.Dial(ctx, path, hello, ipc.DialOptions{Timeout: time.Second, MaxFrame: ipc.HardMaxFrame + 10})
	if err != nil {
		t.Fatalf("Dial with clampable values: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if c.Welcome().Protocol != ipc.ProtocolVersion {
		t.Fatalf("welcome protocol = %d", c.Welcome().Protocol)
	}

	if _, err := ipc.Dial(ctx, filepath.Join(t.TempDir(), "missing.sock"), ipc.Hello{ClientID: "cli", Token: token, MaxFrame: 1},
		ipc.DialOptions{Timeout: time.Nanosecond}); err == nil {
		t.Fatal("Dial to a missing endpoint succeeded")
	}
}

func TestCovMid1DialPeerRejections(t *testing.T) {
	_, path, _, token := newTestServer(t, nil)
	hello := ipc.Hello{Protocol: ipc.ProtocolVersion, ClientID: "cli", Token: token, MaxFrame: ipc.DefaultMaxFrame}
	opts := ipc.DialOptions{
		Timeout: time.Second,
		PeerIdentityFunc: func(net.Conn) ipc.PeerIdentity {
			return ipc.PeerIdentity{}
		},
	}
	_, err := ipc.Dial(context.Background(), path, hello, opts)
	var protoErr *ipc.Error
	if !errors.As(err, &protoErr) || protoErr.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial without peer credentials error = %v, want PEER_REJECTED", err)
	}

	otherUID := os.Getuid() + 1
	opts.PeerIdentityFunc = func(net.Conn) ipc.PeerIdentity {
		return ipc.PeerIdentity{OK: true, UID: uint32(otherUID)}
	}
	_, err = ipc.Dial(context.Background(), path, hello, opts)
	if !errors.As(err, &protoErr) || protoErr.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial with a different uid error = %v, want PEER_REJECTED", err)
	}

	// Replace the live socket path with a symlink to a file owned by another
	// user (root); the client must reject it before sending the token.
	_, path2, _, token2 := newTestServer(t, nil)
	hello.Token = token2
	opts.PeerIdentityFunc = func(net.Conn) ipc.PeerIdentity {
		_ = os.Remove(path2)
		_ = os.Symlink("/etc/passwd", path2)
		return ipc.PeerIdentity{OK: true, UID: uint32(os.Getuid())}
	}
	_, err = ipc.Dial(context.Background(), path2, hello, opts)
	if !errors.As(err, &protoErr) || protoErr.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial with foreign-owned endpoint error = %v, want PEER_REJECTED", err)
	}
}

func TestCovMid1DialHandshakeFailures(t *testing.T) {
	cases := []struct {
		name    string
		handle  func(net.Conn)
		wantMsg string
		check   func(*testing.T, error)
	}{
		{
			name: "welcome read fails",
			handle: func(nc net.Conn) {
				cm1RawCloseHello(nc)
			},
			wantMsg: "reading welcome",
		},
		{
			name: "non-welcome frame",
			handle: func(nc net.Conn) {
				c, ok := cm1ReadHello(nc)
				if !ok {
					return
				}
				_ = c.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeResponse, ID: "x"})
				_ = c.Close()
			},
			check: func(t *testing.T, err error) {
				var pe *ipc.Error
				if !errors.As(err, &pe) || pe.Code != ipc.CodeProtocol {
					t.Fatalf("Dial error = %v, want PROTOCOL_ERROR", err)
				}
			},
		},
		{
			name: "malformed welcome",
			handle: func(nc net.Conn) {
				c, ok := cm1ReadHello(nc)
				if !ok {
					return
				}
				_ = c.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeWelcome, Result: json.RawMessage(`"not-an-object"`)})
				_ = c.Close()
			},
			check: func(t *testing.T, err error) {
				var pe *ipc.Error
				if !errors.As(err, &pe) || pe.Code != ipc.CodeInvalidFrame {
					t.Fatalf("Dial error = %v, want INVALID_FRAME", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := cm1RawServer(t, tc.handle)
			_, err := dialTestClient(t, path, "token", nil)
			if err == nil {
				t.Fatal("Dial succeeded against a raw server")
			}
			if tc.wantMsg != "" && !strings.Contains(err.Error(), tc.wantMsg) {
				t.Fatalf("Dial error = %v, want text %q", err, tc.wantMsg)
			}
			if tc.check != nil {
				tc.check(t, err)
			}
		})
	}
}

func cm1WaitDone(t *testing.T, c *ipc.Client) {
	t.Helper()
	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("client connection did not end")
	}
}

func TestCovMid1ClientReadLoopFailures(t *testing.T) {
	cases := []struct {
		name      string
		after     func(*ipc.Conn)
		check     func(*testing.T, error)
		forbidden string
	}{
		{
			name: "unexpected frame from daemon",
			after: func(c *ipc.Conn) {
				_ = c.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, ID: "daemon-side"})
			},
			check: func(t *testing.T, err error) {
				var pe *ipc.Error
				if !errors.As(err, &pe) || pe.Code != ipc.CodeProtocol {
					t.Fatalf("Call after unexpected frame error = %v, want PROTOCOL_ERROR", err)
				}
			},
		},
		{
			name: "invalid frame bytes",
			after: func(c *ipc.Conn) {
				body := []byte("not-json")
				hdr := make([]byte, 4)
				binary.BigEndian.PutUint32(hdr, uint32(len(body)))
				_, _ = c.NetConn().Write(append(hdr, body...))
			},
			check: func(t *testing.T, err error) {
				if !errors.Is(err, ipc.ErrClosed) || !strings.Contains(err.Error(), "invalid frame") {
					t.Fatalf("Call after invalid frame error = %v, want wrapped ErrClosed invalid frame", err)
				}
			},
		},
		{
			name: "clean EOF",
			after: func(c *ipc.Conn) {
				_ = c.Close()
			},
			check: func(t *testing.T, err error) {
				if !errors.Is(err, ipc.ErrClosed) {
					t.Fatalf("Call after EOF error = %v, want ErrClosed", err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := cm1RawServer(t, func(nc net.Conn) {
				c, ok := cm1ReadHello(nc)
				if !ok {
					return
				}
				if err := c.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeWelcome, Result: cm1WelcomeJSON()}); err != nil {
					_ = c.Close()
					return
				}
				tc.after(c)
			})
			client, err := dialTestClient(t, path, "token", nil)
			if err != nil {
				t.Fatalf("Dial raw server: %v", err)
			}
			t.Cleanup(func() { _ = client.Close() })
			cm1WaitDone(t, client)
			err = client.Call(context.Background(), "ping", nil, nil)
			if err == nil {
				t.Fatal("Call after connection end succeeded")
			}
			tc.check(t, err)
		})
	}
}

func TestCovMid1ClientCallNotifyAndEvents(t *testing.T) {
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) { o.Handler = cm1Handler() })
	c := mustDial(t, path, token)
	ctx := context.Background()

	if err := c.Call(ctx, "echo", func() {}, nil); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("Call with unencodable params error = %v, want INVALID_FRAME", err)
	}
	if err := c.Notify(ctx, "echo", func() {}); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("Notify with unencodable params error = %v, want INVALID_FRAME", err)
	}
	var n int
	if err := c.Call(ctx, "echo", map[string]int{"v": 1}, &n); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("Call with mismatched result error = %v, want INVALID_FRAME", err)
	}
	var pe *ipc.Error
	if err := c.Call(ctx, "badsend", nil, nil); !errors.As(err, &pe) || pe.Code != ipc.CodeInternal {
		t.Fatalf("Call to handler with unencodable event error = %v, want INTERNAL_ERROR", err)
	}

	var burst struct {
		Sent int `json:"sent"`
	}
	if err := c.Call(ctx, "burst", nil, &burst); err != nil || burst.Sent != 200 {
		t.Fatalf("Call(burst) = %+v, %v", burst, err)
	}
	if c.DroppedEvents() == 0 {
		t.Fatal("DroppedEvents = 0 after overflowing the event queue")
	}

	var info struct {
		Welcome  string `json:"welcome"`
		PeerUID  uint32 `json:"peer_uid"`
		CtxOK    bool   `json:"ctx_ok"`
		DoneOpen bool   `json:"done_open"`
	}
	if err := c.Call(ctx, "session", nil, &info); err != nil {
		t.Fatalf("Call(session): %v", err)
	}
	if info.Welcome == "" || info.PeerUID != uint32(os.Getuid()) || !info.CtxOK || !info.DoneOpen {
		t.Fatalf("session info = %+v", info)
	}
}

func TestCovMid1ServerHandlerErrorBranches(t *testing.T) {
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) { o.Handler = cm1Handler() })
	c := mustDial(t, path, token)
	ctx := context.Background()

	for _, tc := range []struct{ method, code string }{
		{"canceled", ipc.CodeCanceled},
		{"timeout", ipc.CodeTimeout},
		{"plainerr", ipc.CodeInternal},
		{"badresult", ipc.CodeInternal},
	} {
		var pe *ipc.Error
		if err := c.Call(ctx, tc.method, nil, nil); !errors.As(err, &pe) || pe.Code != tc.code {
			t.Fatalf("Call(%s) error = %v, want %s", tc.method, err, tc.code)
		}
	}

	// Notifications that fail never produce a response and keep the session.
	if err := c.Notify(ctx, "plainerr", nil); err != nil {
		t.Fatalf("Notify(plainerr): %v", err)
	}
	if err := c.Notify(ctx, "nope", nil); err != nil {
		t.Fatalf("Notify(nope): %v", err)
	}
	if got, err := callPing(t, c, 5); err != nil || got != 5 {
		t.Fatalf("Call after failing notifications = %d, %v", got, err)
	}

	// A nil Handler answers METHOD_NOT_FOUND for requests and notifications.
	_, nilPath, _, nilToken := newTestServer(t, func(o *ipc.ServerOptions) { o.Handler = nil })
	nc := mustDial(t, nilPath, nilToken)
	var pe *ipc.Error
	if err := nc.Call(ctx, "ping", nil, nil); !errors.As(err, &pe) || pe.Code != ipc.CodeMethodNotFound {
		t.Fatalf("Call with nil handler error = %v, want METHOD_NOT_FOUND", err)
	}
	if err := nc.Notify(ctx, "ping", nil); err != nil {
		t.Fatalf("Notify with nil handler: %v", err)
	}
	if err := nc.Call(ctx, "ping", nil, nil); !errors.As(err, &pe) || pe.Code != ipc.CodeMethodNotFound {
		t.Fatalf("Call after notification error = %v, want METHOD_NOT_FOUND", err)
	}
}

func TestCovMid1ServerRawAndAuthenticatorBranches(t *testing.T) {
	_, path, _, token := newTestServer(t, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Malformed hello params.
	conn := dialTransport(t, path)
	if err := conn.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeHello, Params: json.RawMessage(`"not-an-object"`)}); err != nil {
		t.Fatalf("writing malformed hello: %v", err)
	}
	frame, err := conn.ReadFrame(ctx)
	if err != nil || frame.Error == nil || frame.Error.Code != ipc.CodeInvalidFrame {
		t.Fatalf("malformed hello response = %+v, %v; want INVALID_FRAME", frame, err)
	}
	_ = conn.Close()

	// A non-request frame after the handshake gets a protocol error.
	conn = dialTransport(t, path)
	if err := conn.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeHello, Params: cm1HelloJSON(token)}); err != nil {
		t.Fatalf("writing hello: %v", err)
	}
	if frame, err := conn.ReadFrame(ctx); err != nil || frame.Type != ipc.TypeWelcome || frame.Error != nil {
		t.Fatalf("welcome = %+v, %v", frame, err)
	}
	if err := conn.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeResponse, ID: "x"}); err != nil {
		t.Fatalf("writing unexpected frame: %v", err)
	}
	frame, err = conn.ReadFrame(ctx)
	if err != nil || frame.Error == nil || frame.Error.Code != ipc.CodeProtocol {
		t.Fatalf("unexpected frame response = %+v, %v; want PROTOCOL_ERROR", frame, err)
	}
	_ = conn.Close()

	// An authenticator returning a plain error is surfaced as UNAUTHORIZED.
	_, authPath, _, _ := newTestServer(t, func(o *ipc.ServerOptions) { o.Authenticator = cm1PlainAuth{} })
	_, err = dialTestClient(t, authPath, "token", nil)
	var pe *ipc.Error
	if !errors.As(err, &pe) || pe.Code != ipc.CodeUnauthorized {
		t.Fatalf("Dial with plain authenticator error = %v, want UNAUTHORIZED", err)
	}
}

type cm1PlainAuth struct{}

func (cm1PlainAuth) Authenticate(context.Context, ipc.Hello, ipc.PeerIdentity) (ipc.Welcome, error) {
	return ipc.Welcome{}, errors.New("secret token mismatch")
}

func TestCovMid1ServerHandlerLimit(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.MaxConcurrentHandlers = 1
		o.Handler = ipc.HandlerFunc(func(ctx context.Context, req *ipc.Request) (any, error) {
			if req.Method == "block" {
				close(entered)
				<-release
				return map[string]bool{"ok": true}, nil
			}
			return echoHandler{}.Handle(ctx, req)
		})
	})
	c := mustDial(t, path, token)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	first := make(chan error, 1)
	go func() { first <- c.Call(ctx, "block", nil, nil) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking handler did not start")
	}
	// The notification is dropped at the limit; the next request is BUSY.
	if err := c.Notify(ctx, "block", nil); err != nil {
		t.Fatalf("Notify at handler limit: %v", err)
	}
	var pe *ipc.Error
	if err := c.Call(ctx, "echo", map[string]int{"v": 1}, nil); !errors.As(err, &pe) || pe.Code != ipc.CodeBusy {
		t.Fatalf("Call at handler limit error = %v, want SERVER_BUSY", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("first Call: %v", err)
	}
}

func TestCovMid1ServerLifecycle(t *testing.T) {
	idle := ipc.NewServer(ipc.ServerOptions{})
	if idle.InstanceID() == "" || idle.Addr() != nil {
		t.Fatal("idle server must have an instance id and no address")
	}
	if err := idle.Serve(context.Background()); !errors.Is(err, ipc.ErrNotListening) {
		t.Fatalf("Serve before Listen error = %v, want ErrNotListening", err)
	}
	if err := idle.Listen(); err == nil {
		t.Fatal("Listen without a Path succeeded")
	}

	srv := ipc.NewServer(ipc.ServerOptions{Path: endpoint(t)})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	if srv.Addr() == nil {
		t.Fatal("Addr is nil after Listen")
	}
	if err := srv.Listen(); err == nil {
		t.Fatal("second Listen succeeded")
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, ipc.ErrServerClosed) {
			t.Fatalf("Serve after cancel error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after context cancellation")
	}
	t.Cleanup(func() { _ = srv.Close() })
	if err := srv.Listen(); !errors.Is(err, ipc.ErrServerClosed) {
		t.Fatalf("Listen after Close error = %v, want ErrServerClosed", err)
	}
}

func cm1WriteRaw(t *testing.T, w io.Writer, body []byte) {
	t.Helper()
	hdr := make([]byte, 4)
	binary.BigEndian.PutUint32(hdr, uint32(len(body)))
	go func() { _, _ = w.Write(append(hdr, body...)) }()
}

func TestCovMid1ConnReadErrors(t *testing.T) {
	cases := []struct {
		name  string
		write func(net.Conn)
		want  string
	}{
		{"empty body", func(pb net.Conn) { cm1WriteRaw(t, pb, nil) }, "empty frame body"},
		{"invalid utf8", func(pb net.Conn) { cm1WriteRaw(t, pb, []byte{0xff}) }, "not valid UTF-8"},
		{"unknown type", func(pb net.Conn) { cm1WriteRaw(t, pb, []byte(`{"type":"bogus"}`)) }, "unknown frame type"},
		{"truncated body", func(pb net.Conn) {
			hdr := make([]byte, 4)
			binary.BigEndian.PutUint32(hdr, 10)
			go func() { _, _ = pb.Write(append(hdr, 'a', 'b')) }()
			time.Sleep(10 * time.Millisecond)
			_ = pb.Close()
		}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pa, pb := net.Pipe()
			defer func() { _ = pa.Close() }()
			c := ipc.NewConn(pa, ipc.DefaultMaxFrame)
			tc.write(pb)
			frame, err := c.ReadFrame(context.Background())
			if err == nil {
				t.Fatalf("ReadFrame succeeded with %+v", frame)
			}
			if tc.want != "" && (!errors.Is(err, ipc.ErrInvalidFrame) || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("ReadFrame error = %v, want invalid frame %q", err, tc.want)
			}
			if tc.want == "" && !errors.Is(err, ipc.ErrClosed) {
				t.Fatalf("ReadFrame truncated error = %v, want ErrClosed", err)
			}
		})
	}
}

func TestCovMid1ConnLimitsAndWriteErrors(t *testing.T) {
	pa, pb := net.Pipe()
	defer func() { _ = pa.Close(); _ = pb.Close() }()
	c := ipc.NewConn(pa, ipc.HardMaxFrame+1024)
	read, write := c.MaxFrame()
	if read != ipc.HardMaxFrame || write != ipc.HardMaxFrame {
		t.Fatalf("MaxFrame = %d,%d; want HardMaxFrame", read, write)
	}
	if c.NetConn() != pa {
		t.Fatal("NetConn did not return the wrapped connection")
	}
	if err := c.SetMaxFrame(1, 0); err == nil {
		t.Fatal("SetMaxFrame with zero write limit succeeded")
	}
	if err := c.SetMaxFrame(1, ipc.HardMaxFrame+1); err == nil {
		t.Fatal("SetMaxFrame with oversize write limit succeeded")
	}
	if err := c.WriteFrame(context.Background(), ipc.Frame{Type: "bogus"}); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("WriteFrame unknown type error = %v", err)
	}
	if err := c.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, Params: json.RawMessage("{")}); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("WriteFrame invalid params error = %v", err)
	}

	// Partial write closes the connection with ErrClosed.
	partial := &cm1WriteConn{write: func([]byte) (int, error) { return 1, errors.New("disk full") }}
	pc := ipc.NewConn(partial, 0)
	err := pc.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest})
	if !errors.Is(err, ipc.ErrClosed) || !strings.Contains(err.Error(), "partial write") {
		t.Fatalf("partial write error = %v, want wrapped ErrClosed", err)
	}

	// A generic zero-byte write error closes the connection.
	broken := &cm1WriteConn{write: func([]byte) (int, error) { return 0, errors.New("broken pipe") }}
	bc := ipc.NewConn(broken, 0)
	if err := bc.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest}); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("broken write error = %v, want ErrClosed", err)
	}

	// A cancellation observed after the failed write returns ctx.Err().
	ctx, cancel := context.WithCancel(context.Background())
	aborted := &cm1WriteConn{write: func([]byte) (int, error) { cancel(); return 0, errors.New("aborted") }}
	ac := ipc.NewConn(aborted, 0)
	if err := ac.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeRequest}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write error = %v, want context.Canceled", err)
	}
}

type cm1WriteConn struct {
	write func([]byte) (int, error)
}

func (c *cm1WriteConn) Read([]byte) (int, error)         { return 0, io.EOF }
func (c *cm1WriteConn) Write(b []byte) (int, error)      { return c.write(b) }
func (c *cm1WriteConn) Close() error                     { return nil }
func (c *cm1WriteConn) LocalAddr() net.Addr              { return cm1Addr{} }
func (c *cm1WriteConn) RemoteAddr() net.Addr             { return cm1Addr{} }
func (c *cm1WriteConn) SetDeadline(time.Time) error      { return nil }
func (c *cm1WriteConn) SetReadDeadline(time.Time) error  { return nil }
func (c *cm1WriteConn) SetWriteDeadline(time.Time) error { return nil }

type cm1Addr struct{}

func (cm1Addr) Network() string { return "fake" }
func (cm1Addr) String() string  { return "fake" }

func TestCovMid1SingleInstanceFailures(t *testing.T) {
	if _, err := ipc.AcquireSingleInstance(""); err == nil {
		t.Fatal("AcquireSingleInstance with empty dir succeeded")
	}
	file := filepath.Join(t.TempDir(), "regular")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ipc.AcquireSingleInstance(file); err == nil {
		t.Fatal("AcquireSingleInstance with a file as directory succeeded")
	}

	dir := t.TempDir()
	release, err := ipc.AcquireSingleInstance(dir)
	if err != nil {
		t.Fatalf("AcquireSingleInstance: %v", err)
	}
	release()
	release()

	// The pid path is a directory: the atomic rename fails and the lock is released.
	pidDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(pidDir, ipc.PidFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ipc.AcquireSingleInstance(pidDir); err == nil {
		t.Fatal("AcquireSingleInstance with a directory pid path succeeded")
	}

	// The lock path is a directory: opening it fails.
	lockDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(lockDir, ipc.LockFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := ipc.AcquireSingleInstance(lockDir); err == nil {
		t.Fatal("AcquireSingleInstance with a directory lock path succeeded")
	}
}

func TestCovMid1TransportListenErrors(t *testing.T) {
	base := shortTempDir(t)
	file := filepath.Join(base, "regular")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	srv := ipc.NewServer(ipc.ServerOptions{Path: filepath.Join(file, "daemon.sock")})
	if err := srv.Listen(); err == nil {
		t.Fatal("Listen under a regular file succeeded")
	}

	longPath := filepath.Join(base, strings.Repeat("a", 120), "daemon.sock")
	srvLong := ipc.NewServer(ipc.ServerOptions{Path: longPath})
	if err := srvLong.Listen(); err == nil {
		t.Fatal("Listen with an over-long path succeeded")
	}

	// A live listener on the path yields ErrAlreadyRunning.
	livePath := filepath.Join(base, "live", "daemon.sock")
	if err := os.MkdirAll(filepath.Dir(livePath), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", livePath)
	if err != nil {
		t.Fatalf("live listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	srvLive := ipc.NewServer(ipc.ServerOptions{Path: livePath})
	if err := srvLive.Listen(); !errors.Is(err, ipc.ErrAlreadyRunning) {
		t.Fatalf("Listen on live socket error = %v, want ErrAlreadyRunning", err)
	}
	_ = ln.Close()

	// A stale socket in a read-only directory cannot be removed.
	staleDir := filepath.Join(base, "stale")
	if err := os.MkdirAll(staleDir, 0o700); err != nil {
		t.Fatal(err)
	}
	stalePath := filepath.Join(staleDir, "daemon.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: stalePath, Net: "unix"})
	if err != nil {
		t.Fatalf("stale listen: %v", err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	if err := os.Chmod(staleDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(staleDir, 0o700) })
	srvStale := ipc.NewServer(ipc.ServerOptions{Path: stalePath})
	err = srvStale.Listen()
	if err == nil || !strings.Contains(err.Error(), "removing stale socket") {
		t.Fatalf("Listen with stale socket error = %v", err)
	}
}
