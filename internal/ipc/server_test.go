package ipc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mssh/internal/ipc"
	"mssh/internal/peercred"
)

// newTestServer starts a server on a fresh endpoint with an echo handler and
// a token authenticator whose first registered client is "cli".
func newTestServer(t *testing.T, mutate func(*ipc.ServerOptions)) (*ipc.Server, string, *ipc.TokenAuthenticator, string) {
	t.Helper()
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	path := endpoint(t)
	opts := ipc.ServerOptions{
		Path:          path,
		Authenticator: auth,
		Handler:       echoHandler{},
		AuthTimeout:   2 * time.Second,
	}
	if mutate != nil {
		mutate(&opts)
	}
	srv := ipc.NewServer(opts)
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(context.Background()) }()
	return srv, path, auth, token
}

func dialTestClient(t *testing.T, path, token string, features []string) (*ipc.Client, error) {
	t.Helper()
	hello := ipc.Hello{
		Protocol:      ipc.ProtocolVersion,
		ClientVersion: "test",
		ClientID:      "cli",
		Token:         token,
		Features:      features,
		MaxFrame:      ipc.DefaultMaxFrame,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return ipc.Dial(ctx, path, hello, ipc.DialOptions{Timeout: 2 * time.Second})
}

func mustDial(t *testing.T, path, token string) *ipc.Client {
	t.Helper()
	c, err := dialTestClient(t, path, token, nil)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func callPing(t *testing.T, c *ipc.Client, v int) (int, error) {
	t.Helper()
	var out struct {
		Echo int `json:"echo"`
	}
	err := c.Call(context.Background(), "echo", map[string]int{"v": v}, &out)
	return out.Echo, err
}

func dialTransport(t *testing.T, path string) *ipc.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := ipc.DialTransport(ctx, path, 2*time.Second)
	if err != nil {
		t.Fatalf("DialTransport(%q): %v", path, err)
	}
	return c
}

func echo(_ context.Context, params json.RawMessage) (any, error) {
	var in struct {
		V int `json:"v"`
	}
	if len(params) > 0 {
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, &ipc.Error{Code: ipc.CodeInvalidParams, Message: err.Error()}
		}
	}
	return map[string]any{"echo": in.V, "params": string(params)}, nil
}

type echoHandler struct{}

func (echoHandler) Handle(ctx context.Context, req *ipc.Request) (any, error) {
	switch req.Method {
	case "ping":
		return map[string]string{"pong": req.Session.Hello().ClientID}, nil
	case "echo":
		return echo(ctx, req.Params)
	case "event":
		if err := req.Session.SendEvent(ctx, "tick", map[string]int64{"t": time.Now().UnixMilli()}); err != nil {
			return nil, err
		}
		return map[string]bool{"sent": true}, nil
	}
	return nil, &ipc.Error{Code: ipc.CodeMethodNotFound, Message: "unknown method " + req.Method}
}

type slowEchoHandler struct{ delay time.Duration }

func (h slowEchoHandler) Handle(ctx context.Context, req *ipc.Request) (any, error) {
	select {
	case <-time.After(h.delay):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return echo(ctx, req.Params)
}

func TestPOC05_HandshakeAndConcurrentClients(t *testing.T) {
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.Features = []string{"events", "v1"}
	})
	features := []string{"events", "not-supported"}

	// Handshake: InstanceID non-empty, features echoed (filtered by server set).
	c, err := dialTestClient(t, path, token, features)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = c.Close() })
	w := c.Welcome()
	if w.InstanceID == "" || w.Protocol != ipc.ProtocolVersion || w.ServerVersion == "" {
		t.Fatalf("Welcome = %+v, want instance id, protocol %d and version", w, ipc.ProtocolVersion)
	}
	if len(w.Features) != 1 || w.Features[0] != "events" {
		t.Fatalf("Features = %v, want [events]", w.Features)
	}
	if w.MaxFrame != ipc.DefaultMaxFrame {
		t.Fatalf("MaxFrame = %d, want %d", w.MaxFrame, ipc.DefaultMaxFrame)
	}

	// Second client concurrently: both round-trip a call.
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for i, client := range []*ipc.Client{c, mustDial(t, path, token)} {
		wg.Add(1)
		go func(i int, cl *ipc.Client) {
			defer wg.Done()
			for k := 0; k < 20; k++ {
				got, err := callPing(t, cl, i*100+k)
				if err != nil {
					errs <- fmt.Errorf("client %d: %w", i, err)
					return
				}
				if got != i*100+k {
					errs <- fmt.Errorf("client %d: echo = %d, want %d", i, got, i*100+k)
					return
				}
			}
		}(i, client)
	}
	wg.Wait()
	select {
	case err := <-errs:
		t.Fatal(err)
	default:
	}
}

func TestPOC05_PeerIdentity(t *testing.T) {
	if !peercred.Supported {
		t.Skip("peer credentials not available on this platform")
	}
	_, path, _, token := newTestServer(t, nil)
	c := mustDial(t, path, token)
	if p := c.Peer(); !p.OK || int(p.UID) != os.Getuid() || p.PID != int32(os.Getpid()) {
		t.Fatalf("Peer() = %+v, want uid %d pid %d", p, os.Getuid(), os.Getpid())
	}

	// A server that only accepts a different uid rejects this client.
	other := 99999
	_, path2, _, token2 := newTestServer(t, func(o *ipc.ServerOptions) { o.AllowedUID = &other })
	_, err := dialTestClient(t, path2, token2, nil)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodePeerRejected {
		t.Fatalf("Dial with AllowedUID=99999 error = %v, want PEER_REJECTED", err)
	}
}

func TestPOC05_VersionMismatch(t *testing.T) {
	_, path, _, token := newTestServer(t, nil)
	hello := ipc.Hello{Protocol: 99, ClientVersion: "test", ClientID: "cli", Token: token}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := ipc.Dial(ctx, path, hello, ipc.DialOptions{Timeout: 2 * time.Second})
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeVersionMismatch || e.Retryable {
		t.Fatalf("Dial error = %v, want non-retryable VERSION_MISMATCH", err)
	}
}

func TestPOC05_TokenRegisterRevoke(t *testing.T) {
	_, path, auth, token := newTestServer(t, nil)

	// Bad token.
	_, err := dialTestClient(t, path, "not-a-token", nil)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeUnauthorized || e.Retryable {
		t.Fatalf("Dial with bad token error = %v, want non-retryable UNAUTHORIZED", err)
	}
	// A bad token does not authenticate anything even after a good client exists.
	if _, err := dialTestClient(t, path, "", nil); !errors.As(err, &e) || e.Code != ipc.CodeUnauthorized {
		t.Fatalf("Dial with empty token error = %v, want UNAUTHORIZED", err)
	}

	// Registered token works, then revocation takes effect on the next dial.
	if _, err := callPing(t, mustDial(t, path, token), 1); err != nil {
		t.Fatalf("registered client Call: %v", err)
	}
	auth.Revoke("cli")
	_, err = dialTestClient(t, path, token, nil)
	if !errors.As(err, &e) || e.Code != ipc.CodeUnauthorized {
		t.Fatalf("Dial after Revoke error = %v, want UNAUTHORIZED", err)
	}
	// Re-registering issues a new token and works again.
	token2 := auth.Register("cli")
	if token2 == token {
		t.Fatal("Register after Revoke returned the previous token")
	}
	if _, err := callPing(t, mustDial(t, path, token2), 2); err != nil {
		t.Fatalf("re-registered client Call: %v", err)
	}
	// A token issued for another client id does not authenticate.
	if _, err := dialTestClient(t, path, auth.Register("other"), nil); !errors.As(err, &e) || e.Code != ipc.CodeUnauthorized {
		t.Fatalf("Dial with a token for another client id error = %v, want UNAUTHORIZED", err)
	}
}

func TestPOC05_NilAuthenticatorRejects(t *testing.T) {
	_, path, _, _ := newTestServer(t, func(o *ipc.ServerOptions) { o.Authenticator = nil })
	_, err := dialTestClient(t, path, "anything", nil)
	var e *ipc.Error
	if !errors.As(err, &e) || e.Code != ipc.CodeUnauthorized {
		t.Fatalf("Dial without authenticator error = %v, want UNAUTHORIZED", err)
	}
}

func TestPOC05_TokenRandomness(t *testing.T) {
	auth := ipc.NewTokenAuthenticator()
	a := auth.Register("a")
	b := auth.Register("b")
	if a == b {
		t.Fatal("two Register calls produced the same token")
	}
	for _, tok := range []string{a, b} {
		if len(tok) != 64 {
			t.Fatalf("token %q has %d chars, want 64", tok, len(tok))
		}
		for _, r := range tok {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
				t.Fatalf("token %q is not lowercase hex", tok)
			}
		}
	}
}

func TestPOC05_Multiplexing(t *testing.T) {
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.Handler = slowEchoHandler{delay: 10 * time.Millisecond}
	})
	c := mustDial(t, path, token)
	const n = 20
	results := make([]int, n)
	var wg sync.WaitGroup
	errs := make(chan error, n)
	start := time.Now()
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			got, err := callPing(t, c, i)
			results[i] = got
			if err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	for i, got := range results {
		if got != i {
			t.Fatalf("results[%d] = %d", i, got)
		}
	}
	// 20 slow calls multiplexed on one connection must not take 20 sequential
	// round trips of handler time plus dial overhead.
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("20 multiplexed calls took %s", elapsed)
	}
}

func TestPOC05_MethodNotFoundAndEvents(t *testing.T) {
	_, path, _, token := newTestServer(t, nil)
	c := mustDial(t, path, token)
	var e *ipc.Error
	if err := c.Call(context.Background(), "nope", nil, nil); !errors.As(err, &e) || e.Code != ipc.CodeMethodNotFound {
		t.Fatalf("Call(nope) error = %v, want METHOD_NOT_FOUND", err)
	}
	if err := c.Call(context.Background(), "event", nil, nil); err != nil {
		t.Fatalf("Call(event): %v", err)
	}
	select {
	case ev := <-c.Events():
		if ev.Type != ipc.TypeEvent || ev.Method != "tick" || len(ev.Params) == 0 {
			t.Fatalf("event = %+v, want tick with params", ev)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no event received")
	}
	// Notifications carry no ID and get no response; the connection stays usable.
	if err := c.Notify(context.Background(), "echo", map[string]int{"v": 9}); err != nil {
		t.Fatalf("Notify: %v", err)
	}
	if got, err := callPing(t, c, 10); err != nil || got != 10 {
		t.Fatalf("Call after Notify = %d, %v", got, err)
	}
	var pong struct {
		Pong string `json:"pong"`
	}
	if err := c.Call(context.Background(), "ping", nil, &pong); err != nil || pong.Pong != "cli" {
		t.Fatalf("ping = %+q, %v", pong.Pong, err)
	}
}

func TestPOC05_CallDeadlineAndCancel(t *testing.T) {
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
		o.Handler = slowEchoHandler{delay: 300 * time.Millisecond}
	})
	c := mustDial(t, path, token)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "echo", map[string]int{"v": 1}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call with deadline error = %v, want DeadlineExceeded", err)
	}
	// The late response for the cancelled call is discarded, not misrouted.
	if got, err := callPing(t, c, 7); err != nil || got != 7 {
		t.Fatalf("Call after deadline = %d, %v", got, err)
	}
}

func TestPOC05_FrameLimit(t *testing.T) {
	const limit = 1 << 20
	_, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) { o.MaxFrame = limit })
	c := mustDial(t, path, token)
	if w := c.Welcome(); w.MaxFrame != limit {
		t.Fatalf("negotiated MaxFrame = %d, want %d", w.MaxFrame, limit)
	}
	// 5 MiB of params exceed the negotiated limit; the client refuses locally
	// and keeps the connection open.
	big := map[string]string{"blob": string(make([]byte, 5<<20))}
	err := c.Call(context.Background(), "echo", big, nil)
	if !errors.Is(err, ipc.ErrFrameTooLarge) {
		t.Fatalf("Call(5 MiB) error = %v, want ErrFrameTooLarge", err)
	}
	if got, err := callPing(t, c, 1); err != nil || got != 1 {
		t.Fatalf("connection unusable after local oversize refusal: %d, %v", got, err)
	}
	// A peer that bypasses the client library and sends the oversize frame
	// anyway is disconnected by the server.
	rawOversizeIsClosed(t, path, token, limit)
}

func TestPOC05_ReconnectAfterServerClose(t *testing.T) {
	auth := ipc.NewTokenAuthenticator()
	token := auth.Register("cli")
	path := endpoint(t)
	opts := ipc.ServerOptions{Path: path, Authenticator: auth, Handler: slowEchoHandler{delay: time.Hour}, AuthTimeout: 2 * time.Second}
	srv := ipc.NewServer(opts)
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen: %v", err)
	}
	go func() { _ = srv.Serve(context.Background()) }()
	c := mustDial(t, path, token)
	first := c.Welcome().InstanceID

	pending := make(chan error, 1)
	go func() { pending <- c.Call(context.Background(), "echo", map[string]int{"v": 1}, nil) }()
	time.Sleep(50 * time.Millisecond)
	if err := srv.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-pending:
		var e *ipc.Error
		if !errors.As(err, &e) || e.Code != ipc.CodeClosed || !e.Retryable {
			t.Fatalf("pending Call error = %v, want retryable CONNECTION_CLOSED", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("pending Call did not return after server Close")
	}
	if err := c.Call(context.Background(), "echo", nil, nil); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("Call on closed client error = %v, want ErrClosed", err)
	}
	_ = c.Close()

	// A new server on the same path takes over; the instance id differs.
	opts.Handler = echoHandler{}
	srv2 := ipc.NewServer(opts)
	if err := srv2.Listen(); err != nil {
		t.Fatalf("second Listen: %v", err)
	}
	t.Cleanup(func() { _ = srv2.Close() })
	go func() { _ = srv2.Serve(context.Background()) }()
	c2 := mustDial(t, path, token)
	if c2.Welcome().InstanceID == "" || c2.Welcome().InstanceID == first {
		t.Fatalf("InstanceID after restart = %q, first = %q; want a new non-empty id", c2.Welcome().InstanceID, first)
	}
	if err := c2.Call(context.Background(), "echo", map[string]int{"v": 2}, nil); err != nil {
		t.Fatalf("Call on restarted server: %v", err)
	}
}

func TestPOC05_SecondListenWhileLive(t *testing.T) {
	srv, path, _, token := newTestServer(t, nil)
	second := ipc.NewServer(ipc.ServerOptions{Path: path})
	err := second.Listen()
	if !errors.Is(err, ipc.ErrAlreadyRunning) {
		t.Fatalf("second Listen error = %v, want ErrAlreadyRunning", err)
	}
	_ = second.Close()
	if _, err := callPing(t, mustDial(t, path, token), 1); err != nil {
		t.Fatalf("first server no longer answers: %v", err)
	}
	_ = srv
	// Serve after Close reports the closure rather than blocking.
	if err := second.Serve(context.Background()); !errors.Is(err, ipc.ErrServerClosed) && !errors.Is(err, ipc.ErrNotListening) {
		t.Fatalf("Serve on non-listening server error = %v", err)
	}
}

func TestPOC05_StaleSocketFileIsReplaced(t *testing.T) {
	path := endpoint(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	auth := ipc.NewTokenAuthenticator()
	srv := ipc.NewServer(ipc.ServerOptions{Path: path, Authenticator: auth})
	if err := srv.Listen(); err != nil {
		t.Fatalf("Listen over stale socket file: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	go func() { _ = srv.Serve(context.Background()) }()
	if _, err := dialTestClient(t, path, auth.Register("cli"), nil); err != nil {
		t.Fatalf("Dial after stale replacement: %v", err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode()&0o077 != 0 {
		t.Fatalf("socket mode = %v, %v; want no group/other access", fi, err)
	}
}

func TestPOC05_RequestBeforeHandshakeIsRejected(t *testing.T) {
	_, path, _, _ := newTestServer(t, nil)
	conn := dialTransport(t, path)
	defer func() { _ = conn.Close() }()
	if err := conn.WriteFrame(context.Background(), ipc.Frame{ID: "1", Type: ipc.TypeRequest, Method: "ping"}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reply, err := conn.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if reply.Type != ipc.TypeWelcome || reply.Error == nil || reply.Error.Code != ipc.CodeProtocol {
		t.Fatalf("reply = %+v, want welcome with PROTOCOL_ERROR", reply)
	}
	if _, err := conn.ReadFrame(ctx); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("connection not closed after protocol error: %v", err)
	}
}

func TestPOC05_AuthTimeoutClosesSilentClient(t *testing.T) {
	_, path, _, _ := newTestServer(t, func(o *ipc.ServerOptions) { o.AuthTimeout = 100 * time.Millisecond })
	conn := dialTransport(t, path)
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := conn.ReadFrame(ctx); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("silent client ReadFrame error = %v, want ErrClosed", err)
	}
}

func TestPOC05_SingleInstanceLock(t *testing.T) {
	dir := t.TempDir()
	release, err := ipc.AcquireSingleInstance(dir)
	if err != nil {
		t.Fatalf("first AcquireSingleInstance: %v", err)
	}
	if _, err := ipc.AcquireSingleInstance(dir); !errors.Is(err, ipc.ErrAlreadyRunning) {
		t.Fatalf("second AcquireSingleInstance error = %v, want ErrAlreadyRunning", err)
	}
	if got := readPIDFile(t, dir); got != fmt.Sprint(os.Getpid()) {
		t.Fatalf("pid file = %q, want %d", got, os.Getpid())
	}
	release()
	if _, err := os.Stat(filepath.Join(dir, "daemon.pid")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pid file still present after release: %v", err)
	}
	release2, err := ipc.AcquireSingleInstance(dir)
	if err != nil {
		t.Fatalf("AcquireSingleInstance after release: %v", err)
	}
	release2()

	// A pid file left behind by a crashed daemon names a process that no
	// longer exists: the lock can be taken over and the file is rewritten.
	// The pid is one of a real child process that has been reaped, so the
	// test does not depend on a guessed "impossible" pid.
	deadPID := reapedChildPID(t)
	if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(fmt.Sprint(deadPID)), 0o600); err != nil {
		t.Fatal(err)
	}
	removeLockFile(t, dir)
	release3, err := ipc.AcquireSingleInstance(dir)
	if err != nil {
		t.Fatalf("AcquireSingleInstance over the pid of a dead process: %v", err)
	}
	if got := readPIDFile(t, dir); got != fmt.Sprint(os.Getpid()) {
		t.Fatalf("pid file not refreshed: %q", got)
	}
	release3()
	if _, err := os.Stat(filepath.Join(dir, ipc.PidFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pid file still present after release: %v", err)
	}

	// A live pid that is not ours must not block start when the lock is
	// free: pids are reused, and a daemon crash leaves its pid file behind
	// for an unrelated process to inherit. The lock is authoritative and
	// the pid file is rewritten.
	removeLockFile(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "daemon.pid"), []byte(fmt.Sprint(os.Getppid())), 0o600); err != nil {
		t.Fatal(err)
	}
	release4, err := ipc.AcquireSingleInstance(dir)
	if err != nil {
		t.Fatalf("AcquireSingleInstance with a live foreign pid in the pid file: %v, want the lock to be authoritative", err)
	}
	if got := readPIDFile(t, dir); got != fmt.Sprint(os.Getpid()) {
		t.Fatalf("pid file not rewritten over the foreign pid: %q", got)
	}
	release4()
}

// reapedChildPID returns the pid of a child process that has exited and been
// waited for, so the pid is guaranteed not to be running (barring immediate
// reuse by the OS).
func reapedChildPID(t *testing.T) int {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatalf("starting helper child process: %v", err)
	}
	return cmd.Process.Pid
}

func TestAfterResponseRunsAfterReplyFrame(t *testing.T) {
	for i := 0; i < 30; i++ {
		var srv *ipc.Server
		replied := make(chan struct{})
		srv, path, _, token := newTestServer(t, func(o *ipc.ServerOptions) {
			o.Handler = ipc.HandlerFunc(func(_ context.Context, req *ipc.Request) (any, error) {
				req.AfterResponse(func() {
					close(replied)
					go func() { _ = srv.Close() }()
				})
				return map[string]bool{"stopping": true}, nil
			})
		})
		c := mustDial(t, path, token)
		var out map[string]bool
		if err := c.Call(context.Background(), "stop", nil, &out); err != nil {
			t.Fatalf("iteration %d: stop reply after server close hook: %v", i, err)
		}
		if !out["stopping"] {
			t.Fatalf("iteration %d: stop reply = %v", i, out)
		}
		select {
		case <-replied:
		case <-time.After(2 * time.Second):
			t.Fatalf("iteration %d: AfterResponse callback did not run", i)
		}
		_ = c.Close()
	}
}
