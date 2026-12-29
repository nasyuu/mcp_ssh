package ipc

import (
	"context"
	"errors"
	"net"
	"runtime"
	"testing"
	"time"
)

// TestConnWriteFrameDefaultTimeoutKeepsConnectionOpen checks the per-write
// cap that applies when the caller's context carries no deadline: a peer
// that never reads yields ErrWriteTimeout and the connection stays usable.
func TestConnWriteFrameDefaultTimeoutKeepsConnectionOpenWhenNothingWritten(t *testing.T) {
	pa, pb := net.Pipe()
	t.Cleanup(func() { _ = pa.Close(); _ = pb.Close() })
	old := writeTimeout
	writeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { writeTimeout = old })

	a := NewConn(pa, 0)
	b := NewConn(pb, 0)
	err := a.WriteFrame(context.Background(), Frame{ID: "slow", Type: TypeRequest, Method: "ping"})
	if !errors.Is(err, ErrWriteTimeout) {
		t.Fatalf("WriteFrame to a peer that never reads error = %v, want ErrWriteTimeout", err)
	}
	if errors.Is(err, ErrClosed) {
		t.Fatalf("write timeout reported as a closed connection: %v", err)
	}
	select {
	case <-a.Done():
		t.Fatal("connection closed by a write timeout that wrote nothing")
	default:
	}
	got := make(chan Frame, 1)
	go func() {
		fr, err := b.ReadFrame(context.Background())
		if err != nil {
			t.Errorf("ReadFrame: %v", err)
		}
		got <- fr
	}()
	if err := a.WriteFrame(context.Background(), Frame{ID: "next", Type: TypeRequest, Method: "ping"}); err != nil {
		t.Fatalf("WriteFrame after a write timeout: %v", err)
	}
	select {
	case fr := <-got:
		if fr.ID != "next" {
			t.Fatalf("peer received frame %q, want the frame written after the timeout only", fr.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not receive the frame written after the timeout")
	}
}

// TestSentinelErrorsStayReadOnly guards the shared sentinel values: the
// package hands out ErrClosed itself on every close path, so a stray
// assignment anywhere would leak into every caller.
func TestSentinelErrorsStayReadOnly(t *testing.T) {
	want := *ErrClosed
	pa, pb := net.Pipe()
	a := NewConn(pa, 0)
	_ = pb.Close()
	if _, err := a.ReadFrame(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("ReadFrame on a closed peer error = %v, want ErrClosed", err)
	}
	if err := a.WriteFrame(context.Background(), Frame{Type: TypeRequest, Method: "m"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("WriteFrame on a closed connection error = %v, want ErrClosed", err)
	}
	if *ErrClosed != want {
		t.Fatalf("ErrClosed was modified: %+v, want %+v", *ErrClosed, want)
	}
}

// TestConnWatchStopWinsOverLaterCancel guards the Dial handshake race: the
// handshake context is cancelled by defer cancel after the welcome frame was
// read. The read's watcher must already be retired, or it may observe the
// now-closed context and tear down the freshly established connection.
func TestConnWatchStopWinsOverLaterCancel(t *testing.T) {
	for i := 0; i < 500; i++ {
		pa, pb := net.Pipe()
		c := NewConn(pa, 0)
		ctx, cancel := context.WithCancel(context.Background())
		stop := c.watch(ctx)
		stop()
		cancel()
		runtime.Gosched()
		select {
		case <-c.Done():
			t.Fatalf("iteration %d: connection closed after the watched read finished and its context was cancelled", i)
		default:
		}
		_ = pb.Close()
		_ = c.Close()
	}
}
