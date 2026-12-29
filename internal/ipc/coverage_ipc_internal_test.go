//go:build unix

package ipc

import (
	"context"
	"errors"
	"net"
	"sync"
	"testing"
	"time"
)

func TestCovMid1NegotiatedFrameTable(t *testing.T) {
	cases := []struct {
		a, b, want int
	}{
		{0, 0, DefaultMaxFrame},
		{0, 100, 100},
		{100, 0, 100},
		{100, 200, 100},
		{HardMaxFrame + 10, HardMaxFrame + 20, HardMaxFrame},
		{DefaultMaxFrame, 100, 100},
	}
	for _, tc := range cases {
		if got := negotiatedFrame(tc.a, tc.b); got != tc.want {
			t.Errorf("negotiatedFrame(%d, %d) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
	if got := clampFrame(0); got != 1 {
		t.Errorf("clampFrame(0) = %d, want 1", got)
	}
	if got := clampFrame(-4); got != 1 {
		t.Errorf("clampFrame(-4) = %d, want 1", got)
	}
	if got := clampFrame(HardMaxFrame + 1); got != HardMaxFrame {
		t.Errorf("clampFrame(HardMaxFrame+1) = %d, want %d", got, HardMaxFrame)
	}
	if got := clampFrame(1234); got != 1234 {
		t.Errorf("clampFrame(1234) = %d", got)
	}
}

func TestCovMid1NewServerDefaultsAndZeroAuthenticator(t *testing.T) {
	s := NewServer(ServerOptions{MaxFrame: HardMaxFrame + 100})
	if s.maxFrame != HardMaxFrame {
		t.Fatalf("maxFrame = %d, want %d", s.maxFrame, HardMaxFrame)
	}
	if s.Addr() != nil {
		t.Fatal("Addr before Listen is non-nil")
	}
	if len(s.InstanceID()) != 32 {
		t.Fatalf("InstanceID length = %d, want 32", len(s.InstanceID()))
	}

	var zero TokenAuthenticator
	token := zero.Register("cli")
	if token == "" {
		t.Fatal("zero TokenAuthenticator.Register returned an empty token")
	}
	if _, err := zero.Authenticate(context.Background(), Hello{ClientID: "cli", Token: token}, PeerIdentity{}); err != nil {
		t.Fatalf("zero TokenAuthenticator rejected its own token: %v", err)
	}
}

func TestCovMid1PeerIdentityOfNonUnixConn(t *testing.T) {
	pa, pb := net.Pipe()
	defer func() { _ = pa.Close(); _ = pb.Close() }()
	if id := peerIdentityOf(pa); id.OK {
		t.Fatalf("peerIdentityOf(net.Pipe) = %+v, want unavailable", id)
	}
}

type cm1TimeoutErr struct{}

func (cm1TimeoutErr) Error() string   { return "accept timeout" }
func (cm1TimeoutErr) Timeout() bool   { return true }
func (cm1TimeoutErr) Temporary() bool { return true }

type cm1AcceptStep struct {
	conn   net.Conn
	err    error
	gate   <-chan struct{}
	onCall func()
}

type cm1FakeListener struct {
	mu        sync.Mutex
	steps     []cm1AcceptStep
	idx       int
	entered   chan int
	closed    chan struct{}
	closeOnce sync.Once
}

func (l *cm1FakeListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	i := l.idx
	if i >= len(l.steps) {
		l.mu.Unlock()
		<-l.closed
		return nil, net.ErrClosed
	}
	step := l.steps[i]
	l.idx++
	l.mu.Unlock()
	if l.entered != nil {
		l.entered <- i
	}
	if step.gate != nil {
		<-step.gate
	}
	if step.onCall != nil {
		step.onCall()
	}
	return step.conn, step.err
}

func (l *cm1FakeListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *cm1FakeListener) Addr() net.Addr { return cm1FakeAddr{} }

type cm1FakeAddr struct{}

func (cm1FakeAddr) Network() string { return "fake" }
func (cm1FakeAddr) String() string  { return "fake" }

func TestCovMid1ServeAcceptTimeoutThenShutdown(t *testing.T) {
	s := NewServer(ServerOptions{Path: "fake"})
	l := &cm1FakeListener{closed: make(chan struct{})}
	l.steps = []cm1AcceptStep{
		{err: cm1TimeoutErr{}},
		{err: net.ErrClosed, onCall: func() { _ = s.Close() }},
	}
	s.ln = l
	err := s.Serve(context.Background())
	if !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Serve after timeout and shutdown error = %v, want ErrServerClosed", err)
	}
}

func TestCovMid1ServeAcceptError(t *testing.T) {
	s := NewServer(ServerOptions{Path: "fake"})
	l := &cm1FakeListener{closed: make(chan struct{}), steps: []cm1AcceptStep{{err: errors.New("boom")}}}
	s.ln = l
	t.Cleanup(func() { _ = s.Close() })
	err := s.Serve(context.Background())
	if err == nil || err.Error() != "ipc: accept: boom" {
		t.Fatalf("Serve with accept error = %v", err)
	}
}

func TestCovMid1ServeAcceptAfterClose(t *testing.T) {
	s := NewServer(ServerOptions{Path: "fake"})
	pa, pb := net.Pipe()
	defer func() { _ = pa.Close(); _ = pb.Close() }()
	gate := make(chan struct{})
	entered := make(chan int, 1)
	l := &cm1FakeListener{
		closed:  make(chan struct{}),
		entered: entered,
		steps:   []cm1AcceptStep{{conn: pa, gate: gate}},
	}
	s.ln = l
	done := make(chan error, 1)
	go func() { done <- s.Serve(context.Background()) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not enter Accept")
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	close(gate)
	select {
	case err := <-done:
		if !errors.Is(err, ErrServerClosed) {
			t.Fatalf("Serve after close-while-accepting error = %v, want ErrServerClosed", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return")
	}
}
