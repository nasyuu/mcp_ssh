package ipc

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// DefaultWriteTimeout bounds every frame write when the caller's context
// carries no earlier deadline. It keeps a stalled peer from blocking the
// write turn forever. Tests shorten it through writeTimeout.
const DefaultWriteTimeout = 30 * time.Second

// writeTimeout is the per-write cap applied when ctx carries no earlier
// deadline.
var writeTimeout = DefaultWriteTimeout

// Conn frames a stream connection with length-prefixed JSON frames. See the
// package documentation for the wire format and concurrency rules.
type Conn struct {
	conn      net.Conn
	maxRead   atomic.Int64
	maxWrite  atomic.Int64
	writeSem  chan struct{} // holds the single write turn
	closeOnce sync.Once
	closeErr  error
	done      chan struct{}
}

// NewConn wraps nc with a limit of maxFrame bytes per frame. maxFrame <= 0
// selects DefaultMaxFrame; values above HardMaxFrame are clamped.
func NewConn(nc net.Conn, maxFrame int) *Conn {
	if maxFrame <= 0 {
		maxFrame = DefaultMaxFrame
	}
	if maxFrame > HardMaxFrame {
		maxFrame = HardMaxFrame
	}
	c := &Conn{conn: nc, writeSem: make(chan struct{}, 1), done: make(chan struct{})}
	c.maxRead.Store(int64(maxFrame))
	c.maxWrite.Store(int64(maxFrame))
	return c
}

// ReadFrame reads one frame. It must not be called concurrently with another
// ReadFrame on the same Conn. Cancelling ctx closes the connection.
func (c *Conn) ReadFrame(ctx context.Context) (Frame, error) {
	stop := c.watch(ctx)
	defer stop()

	var hdr [4]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return Frame{}, c.readError(ctx, err)
	}
	size := binary.BigEndian.Uint32(hdr[:])
	if limit := c.maxRead.Load(); int64(size) > limit {
		_ = c.Close()
		return Frame{}, fmt.Errorf("%w: %d bytes exceeds limit %d", ErrFrameTooLarge, size, limit)
	}
	if size == 0 {
		return Frame{}, fmt.Errorf("%w: empty frame body", ErrInvalidFrame)
	}
	body := make([]byte, size)
	if _, err := io.ReadFull(c.conn, body); err != nil {
		return Frame{}, c.readError(ctx, err)
	}
	if !utf8.Valid(body) {
		return Frame{}, fmt.Errorf("%w: body is not valid UTF-8", ErrInvalidFrame)
	}
	var f Frame
	if err := json.Unmarshal(body, &f); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if !validType(f.Type) {
		return Frame{}, fmt.Errorf("%w: unknown frame type %q", ErrInvalidFrame, f.Type)
	}
	return f, nil
}

// WriteFrame encodes and writes f. It may be called from several goroutines;
// frames are written whole. A frame larger than the write limit fails with
// ErrFrameTooLarge and the connection stays open.
//
// ctx never closes the connection. It bounds the wait for the write turn and
// the write itself: a context that ends before the turn is acquired returns
// ctx.Err() with nothing written, and once writing has started the deadline
// is the earlier of ctx's deadline and DefaultWriteTimeout. A write that
// times out before any byte is on the wire returns ErrWriteTimeout and the
// connection stays usable. A write that stops part-way corrupts the stream
// and closes the connection with ErrClosed.
func (c *Conn) WriteFrame(ctx context.Context, f Frame) error {
	if !validType(f.Type) {
		return fmt.Errorf("%w: unknown frame type %q", ErrInvalidFrame, f.Type)
	}
	body, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if limit := c.maxWrite.Load(); int64(len(body)) > limit {
		return fmt.Errorf("%w: %d bytes exceeds limit %d", ErrFrameTooLarge, len(body), limit)
	}
	buf := make([]byte, 4+len(body))
	binary.BigEndian.PutUint32(buf[:4], uint32(len(body)))
	copy(buf[4:], body)

	// Acquire the write turn; a caller whose context ends while waiting
	// gives up without touching the socket.
	select {
	case c.writeSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return ErrClosed
	}
	defer func() { <-c.writeSem }()
	// The connection may have closed while this write waited for the turn.
	select {
	case <-c.done:
		return ErrClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// The write is bounded by the caller's deadline when it is earlier
	// than the package cap, and which one is binding decides the error.
	deadline, boundedByContext := time.Now().Add(writeTimeout), false
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline, boundedByContext = d, true
	}
	_ = c.conn.SetWriteDeadline(deadline)
	n, err := c.conn.Write(buf)
	_ = c.conn.SetWriteDeadline(time.Time{})
	if err != nil {
		return c.writeError(ctx, n, len(buf), boundedByContext, err)
	}
	return nil
}

// SetMaxFrame adjusts the read and write limits after negotiation. Values
// must be in (0, HardMaxFrame].
func (c *Conn) SetMaxFrame(read, write int) error {
	if read <= 0 || read > HardMaxFrame {
		return fmt.Errorf("ipc: read limit %d out of range", read)
	}
	if write <= 0 || write > HardMaxFrame {
		return fmt.Errorf("ipc: write limit %d out of range", write)
	}
	c.maxRead.Store(int64(read))
	c.maxWrite.Store(int64(write))
	return nil
}

// MaxFrame reports the current read and write limits.
func (c *Conn) MaxFrame() (read, write int) {
	return int(c.maxRead.Load()), int(c.maxWrite.Load())
}

// Done is closed when the connection is closed.
func (c *Conn) Done() <-chan struct{} {
	return c.done
}

// NetConn returns the underlying stream connection.
func (c *Conn) NetConn() net.Conn {
	return c.conn
}

// Close closes the connection and unblocks pending reads and writes. It is
// idempotent.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.done)
		c.closeErr = c.conn.Close()
	})
	return c.closeErr
}

// watch closes the connection when ctx is done, so a cancelled read ends the
// connection for every user instead of leaving it half-read. The returned
// function must be called before the operation reports its result so that a
// cancelled operation is never mistaken for success.
func (c *Conn) watch(ctx context.Context) (stop func()) {
	if ctx.Done() == nil {
		return func() {}
	}
	finished := make(chan struct{})
	var mu sync.Mutex
	stopped := false
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
			// stop racing with a cancellation that happens only after the
			// read has already returned must not close a healthy connection.
			// Last-minute cancellation of the Dial handshake (defer cancel)
			// is exactly that case.
			mu.Lock()
			defer mu.Unlock()
			if !stopped {
				_ = c.Close()
			}
		}
	}()
	return func() {
		mu.Lock()
		stopped = true
		mu.Unlock()
		close(finished)
	}
}

func (c *Conn) readError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return ErrClosed
	}
	return fmt.Errorf("%w: %v", ErrClosed, err)
}

// writeError classifies a failed write of total bytes, n of which the
// connection reported as written. boundedByContext records that the caller's
// deadline, not the package cap, was the one in force.
func (c *Conn) writeError(ctx context.Context, n, total int, boundedByContext bool, err error) error {
	if n > 0 && n < total {
		// A partial frame corrupts the stream for every writer.
		_ = c.Close()
		return fmt.Errorf("%w: partial write after %d of %d bytes: %v", ErrClosed, n, total, err)
	}
	if errors.Is(err, os.ErrDeadlineExceeded) {
		if boundedByContext {
			// The caller's own deadline ended the write; nothing was lost.
			if ctxErr := ctx.Err(); ctxErr != nil {
				return ctxErr
			}
			return context.DeadlineExceeded
		}
		return fmt.Errorf("%w: %v", ErrWriteTimeout, err)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	_ = c.Close()
	return fmt.Errorf("%w: %v", ErrClosed, err)
}

func validType(t string) bool {
	switch t {
	case TypeHello, TypeWelcome, TypeRequest, TypeResponse, TypeEvent:
		return true
	}
	return false
}
