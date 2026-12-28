package ipc_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"mssh/internal/ipc"
)

// pipeConnPair returns a Conn on both ends of an in-memory byte stream.
func pipeConnPair(t *testing.T, maxFrame int) (a, b *ipc.Conn) {
	t.Helper()
	pa, pb := net.Pipe()
	t.Cleanup(func() { _ = pa.Close(); _ = pb.Close() })
	return ipc.NewConn(pa, maxFrame), ipc.NewConn(pb, maxFrame)
}

// gatedConn delays every Write until release is closed, so a test can hold
// the write turn of a Conn for as long as it needs.
type gatedConn struct {
	net.Conn
	release <-chan struct{}
	entered chan<- struct{} // receives one value when a Write starts blocking
}

func (g gatedConn) Write(p []byte) (int, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-g.release
	return g.Conn.Write(p)
}

// TestConnWriteFrameCancelledContextKeepsConnectionOpen checks that the
// per-call context of a write never tears down the shared connection: a
// cancelled write leaves nothing on the wire and the next write succeeds.
func TestConnWriteFrameCancelledContextKeepsConnectionOpen(t *testing.T) {
	a, b := pipeConnPair(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := ipc.Frame{Type: ipc.TypeRequest, Method: "ping"}
	if err := a.WriteFrame(ctx, f); !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteFrame with cancelled context error = %v, want context.Canceled", err)
	}
	select {
	case <-a.Done():
		t.Fatal("connection closed after a cancelled write, want it open")
	default:
	}
	got := make(chan ipc.Frame, 1)
	go func() {
		fr, err := b.ReadFrame(context.Background())
		if err != nil {
			t.Errorf("ReadFrame: %v", err)
		}
		got <- fr
	}()
	f.ID = "after-cancel"
	if err := a.WriteFrame(context.Background(), f); err != nil {
		t.Fatalf("WriteFrame after a cancelled write: %v", err)
	}
	select {
	case fr := <-got:
		if fr.ID != f.ID {
			t.Fatalf("received frame id %q, want %q", fr.ID, f.ID)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer did not receive the frame written after the cancelled one")
	}
}

// TestConnWriteFrameContextCancelsWaitForWriteTurn checks that a writer
// waiting for the write turn gives up when its context ends, writes nothing,
// and does not disturb the writer holding the turn.
func TestConnWriteFrameContextCancelsWaitForWriteTurn(t *testing.T) {
	pa, pb := net.Pipe()
	t.Cleanup(func() { _ = pa.Close(); _ = pb.Close() })
	release := make(chan struct{})
	entered := make(chan struct{}, 1)
	a := ipc.NewConn(gatedConn{Conn: pa, release: release, entered: entered}, 0)
	b := ipc.NewConn(pb, 0)
	go func() {
		for {
			if _, err := b.ReadFrame(context.Background()); err != nil {
				return
			}
		}
	}() // drain everything a writes

	holder := make(chan error, 1)
	go func() {
		holder <- a.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, Method: "holder"})
	}()

	// The holder owns the turn once it is blocked inside Write.
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("holder never reached Write")
	}
	ctx, cancel := context.WithCancel(context.Background())
	waiter := make(chan error, 1)
	go func() { waiter <- a.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeRequest, Method: "waiter"}) }()
	time.Sleep(50 * time.Millisecond)
	cancel()
	select {
	case err := <-waiter:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting WriteFrame error = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("WriteFrame did not give up waiting for the write turn after its context ended")
	}
	close(release)
	select {
	case err := <-holder:
		if err != nil {
			t.Fatalf("holder WriteFrame: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("holder WriteFrame did not finish")
	}
	if err := a.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, Method: "again"}); err != nil {
		t.Fatalf("WriteFrame after the cancelled waiter: %v", err)
	}
}

// TestConnWriteFrameContextDeadlineKeepsConnectionOpenWhenNothingWritten
// checks that a write bounded by its context's deadline reports the context
// error without closing the connection, and that the per-write deadline is
// cleared afterwards.
func TestConnWriteFrameContextDeadlineKeepsConnectionOpenWhenNothingWritten(t *testing.T) {
	a, b := pipeConnPair(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	err := a.WriteFrame(ctx, ipc.Frame{ID: "slow", Type: ipc.TypeRequest, Method: "ping"})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("WriteFrame to a peer that never reads error = %v, want context.DeadlineExceeded", err)
	}
	if errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("write timeout reported as a closed connection: %v", err)
	}
	select {
	case <-a.Done():
		t.Fatal("connection closed by a write timeout that wrote nothing")
	default:
	}
	got := make(chan ipc.Frame, 1)
	go func() {
		fr, err := b.ReadFrame(context.Background())
		if err != nil {
			t.Errorf("ReadFrame: %v", err)
		}
		got <- fr
	}()
	// Longer than the first deadline: proves the stale deadline was cleared.
	if err := a.WriteFrame(context.Background(), ipc.Frame{ID: "next", Type: ipc.TypeRequest, Method: "ping"}); err != nil {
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

// TestConnReadFrameContextCancelSignalsDone checks that a read cancelled by
// its context closes the connection for good: Done is closed and a later
// write reports ErrClosed.
func TestConnReadFrameContextCancelSignalsDone(t *testing.T) {
	a, _ := pipeConnPair(t, 0)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if _, err := a.ReadFrame(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadFrame error = %v, want context.Canceled", err)
	}
	select {
	case <-a.Done():
	default:
		t.Fatal("Done not closed after a cancelled read closed the connection")
	}
	if err := a.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, Method: "ping"}); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("WriteFrame after a cancelled read error = %v, want ErrClosed", err)
	}
}

func TestFrameJSONShape(t *testing.T) {
	f := ipc.Frame{
		ID:     "7",
		Type:   ipc.TypeRequest,
		Method: "ping",
		Params: json.RawMessage(`{"n":1}`),
	}
	b, err := json.Marshal(f)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	want := `{"id":"7","type":"request","method":"ping","params":{"n":1}}`
	if string(b) != want {
		t.Fatalf("marshalled frame = %s, want %s", b, want)
	}
	// Optional fields are omitted.
	b, err = json.Marshal(ipc.Frame{Type: ipc.TypeResponse})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if string(b) != `{"type":"response"}` {
		t.Fatalf("marshalled empty response = %s, want {\"type\":\"response\"}", b)
	}
	var back ipc.Frame
	if err := json.Unmarshal([]byte(`{"id":"x","type":"event","method":"m","error":{"code":"E","message":"m","retryable":true,"data":{"k":1}}}`), &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if back.Error == nil || back.Error.Code != "E" || !back.Error.Retryable || back.Error.Data == nil {
		t.Fatalf("error frame did not round trip: %+v", back.Error)
	}
}

func TestErrorIsAnError(t *testing.T) {
	e := &ipc.Error{Code: ipc.CodeUnauthorized, Message: "bad token"}
	if e.Error() != "UNAUTHORIZED: bad token" {
		t.Fatalf("Error() = %q", e.Error())
	}
	var target *ipc.Error
	if !errors.As(error(e), &target) || target.Code != ipc.CodeUnauthorized {
		t.Fatalf("errors.As did not find *Error")
	}
	if !ipc.ErrClosed.Retryable {
		t.Fatalf("ErrClosed must be retryable")
	}
}

// writeAsync writes f on c in the background and reports the result on the
// returned channel. net.Pipe is synchronous, so a write only completes once
// the peer has read it.
func writeAsync(c *ipc.Conn, f ipc.Frame) <-chan error {
	done := make(chan error, 1)
	go func() { done <- c.WriteFrame(context.Background(), f) }()
	return done
}

func TestConnFrameRoundTrip(t *testing.T) {
	a, b := pipeConnPair(t, 0)
	ctx := context.Background()
	want := ipc.Frame{ID: "1", Type: ipc.TypeRequest, Method: "echo", Params: json.RawMessage(`{"s":"héllo"}`)}
	written := writeAsync(a, want)
	got, err := b.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
	if got.ID != want.ID || got.Type != want.Type || got.Method != want.Method || string(got.Params) != string(want.Params) {
		t.Fatalf("frame = %+v, want %+v", got, want)
	}
	if read, write := a.MaxFrame(); read != ipc.DefaultMaxFrame || write != ipc.DefaultMaxFrame {
		t.Fatalf("MaxFrame() = %d/%d, want defaults", read, write)
	}
}

func TestConnWireFormatIsLengthPrefixedJSON(t *testing.T) {
	raw, peer := net.Pipe()
	defer func() { _ = raw.Close() }()
	defer func() { _ = peer.Close() }()
	c := ipc.NewConn(raw, 0)
	written := writeAsync(c, ipc.Frame{Type: ipc.TypeHello})
	var hdr [4]byte
	if _, err := io.ReadFull(peer, hdr[:]); err != nil {
		t.Fatalf("reading header: %v", err)
	}
	n := binary.BigEndian.Uint32(hdr[:])
	body := make([]byte, n)
	if _, err := io.ReadFull(peer, body); err != nil {
		t.Fatalf("reading body: %v", err)
	}
	if string(body) != `{"type":"hello"}` {
		t.Fatalf("body = %q (len %d), want {\"type\":\"hello\"} (len 15)", body, n)
	}
	if err := <-written; err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}
}

func TestConnRejectsOversizeFrameAndCloses(t *testing.T) {
	raw, peer := net.Pipe()
	defer func() { _ = raw.Close() }()
	defer func() { _ = peer.Close() }()
	reader := ipc.NewConn(raw, 1<<20)

	// Announce a 5 MiB body; the reader must not attempt to read it.
	writeErr := make(chan error, 1)
	go func() {
		hdr := make([]byte, 4)
		binary.BigEndian.PutUint32(hdr, 5<<20)
		_, err := peer.Write(hdr)
		writeErr <- err
	}()

	frame, err := reader.ReadFrame(context.Background())
	if !errors.Is(err, ipc.ErrFrameTooLarge) {
		t.Fatalf("ReadFrame error = %v, want ErrFrameTooLarge", err)
	}
	if frame.Type != "" {
		t.Fatalf("frame = %+v, want zero frame", frame)
	}
	// The connection is closed: further reads and writes fail.
	if _, err := reader.ReadFrame(context.Background()); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("second ReadFrame error = %v, want ErrClosed", err)
	}
	select {
	case err := <-writeErr:
		_ = err // the write result is irrelevant; the point is that it returned
	case <-time.After(5 * time.Second):
		t.Fatal("peer write did not return")
	}
	// The peer observes the close on its next write.
	peerWrite := make(chan error, 1)
	go func() { _, err := peer.Write([]byte{0}); peerWrite <- err }()
	select {
	case err := <-peerWrite:
		if err == nil {
			t.Fatal("peer write after close succeeded, want error")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer write after close did not return")
	}
	if err := reader.WriteFrame(context.Background(), ipc.Frame{Type: ipc.TypeRequest, Method: "m"}); !errors.Is(err, ipc.ErrClosed) {
		t.Fatalf("WriteFrame after close error = %v, want ErrClosed", err)
	}
}

func TestConnWriteFrameOversizeKeepsConnectionOpen(t *testing.T) {
	a, b := pipeConnPair(t, 1024)
	ctx := context.Background()
	big := make(map[string]string, 1)
	big["blob"] = string(bytes.Repeat([]byte("x"), 2048))
	err := a.WriteFrame(ctx, ipc.Frame{Type: ipc.TypeRequest, Method: "m", Params: mustJSON(t, big)})
	if !errors.Is(err, ipc.ErrFrameTooLarge) {
		t.Fatalf("WriteFrame error = %v, want ErrFrameTooLarge", err)
	}
	written := writeAsync(a, ipc.Frame{Type: ipc.TypeRequest, Method: "ping"})
	got, err := b.ReadFrame(ctx)
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if err := <-written; err != nil {
		t.Fatalf("small WriteFrame after oversize: %v", err)
	}
	if got.Type != ipc.TypeRequest || got.Method != "ping" {
		t.Fatalf("ReadFrame = %+v; want ping frame", got)
	}
}

func TestConnDefaultMaxFrameAndHardCap(t *testing.T) {
	if ipc.DefaultMaxFrame != 4<<20 || ipc.HardMaxFrame != 64<<20 {
		t.Fatalf("defaults changed: DefaultMaxFrame=%d HardMaxFrame=%d", ipc.DefaultMaxFrame, ipc.HardMaxFrame)
	}
	raw, _ := net.Pipe()
	defer func() { _ = raw.Close() }()
	c := ipc.NewConn(raw, 0)
	read, write := c.MaxFrame()
	if read != ipc.DefaultMaxFrame || write != ipc.DefaultMaxFrame {
		t.Fatalf("MaxFrame() = %d/%d, want defaults", read, write)
	}
	if err := c.SetMaxFrame(0, ipc.HardMaxFrame+1); err == nil {
		t.Fatal("SetMaxFrame above the hard cap must fail")
	}
}

func TestConnReadFrameContextCancel(t *testing.T) {
	raw, peer := net.Pipe()
	defer func() { _ = raw.Close() }()
	defer func() { _ = peer.Close() }()
	c := ipc.NewConn(raw, 0)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(20 * time.Millisecond)
		cancel()
	}()
	if _, err := c.ReadFrame(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReadFrame error = %v, want context.Canceled", err)
	}
}

func TestConnCloseUnblocksRead(t *testing.T) {
	raw, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	c := ipc.NewConn(raw, 0)
	done := make(chan error, 1)
	go func() {
		_, err := c.ReadFrame(context.Background())
		done <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, ipc.ErrClosed) {
			t.Fatalf("ReadFrame error = %v, want ErrClosed", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ReadFrame did not return after Close")
	}
	if err := c.Close(); err != nil {
		t.Fatalf("second Close: %v (must be idempotent)", err)
	}
}

func TestConnRejectsInvalidBody(t *testing.T) {
	raw, peer := net.Pipe()
	defer func() { _ = raw.Close() }()
	defer func() { _ = peer.Close() }()
	c := ipc.NewConn(raw, 0)
	go func() {
		var body []byte
		body = append(body, '{', 'n', 'o', 't')
		hdr := make([]byte, 4)
		binary.BigEndian.PutUint32(hdr, uint32(len(body)))
		_, _ = peer.Write(append(hdr, body...))
	}()
	if _, err := c.ReadFrame(context.Background()); !errors.Is(err, ipc.ErrInvalidFrame) {
		t.Fatalf("ReadFrame error = %v, want ErrInvalidFrame", err)
	}
}

func TestConnConcurrentWritersAreSerialized(t *testing.T) {
	a, b := pipeConnPair(t, 0)
	ctx := context.Background()
	const writers, per = 8, 25
	var wg sync.WaitGroup
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < per; j++ {
				f := ipc.Frame{ID: "w", Type: ipc.TypeRequest, Method: "m", Params: mustJSON(t, map[string]int{"i": i, "j": j})}
				if err := a.WriteFrame(ctx, f); err != nil {
					t.Errorf("WriteFrame: %v", err)
					return
				}
			}
		}(i)
	}
	var mu sync.Mutex
	seen := map[[2]int]bool{}
	for k := 0; k < writers*per; k++ {
		got, err := b.ReadFrame(ctx)
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		var v struct {
			I int `json:"i"`
			J int `json:"j"`
		}
		if err := json.Unmarshal(got.Params, &v); err != nil {
			t.Fatalf("frame body corrupted: %v (%q)", err, got.Params)
		}
		mu.Lock()
		seen[[2]int{v.I, v.J}] = true
		mu.Unlock()
	}
	wg.Wait()
	if len(seen) != writers*per {
		t.Fatalf("received %d distinct frames, want %d", len(seen), writers*per)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}
