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
