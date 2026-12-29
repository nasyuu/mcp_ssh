//go:build !windows

package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"

	"mssh/internal/wire"
)

type attachBackend struct {
	wire.Backend
	mu             sync.Mutex
	mode           string
	inputLease     string
	inputSince     uint64
	terminalLease  string
	terminalSince  uint64
	ready          chan struct{}
	resizeCalled   bool
	resizeRows     int
	resizeCols     int
	sessionGetSeen bool
}

func (b *attachBackend) TerminalInput(_ context.Context, req wire.TerminalRequest, data []byte) (*wire.TerminalScreen, error) {
	b.mu.Lock()
	b.inputLease, b.inputSince = req.Lease, req.Since
	b.mu.Unlock()
	if string(data) != "x" {
		return nil, errors.New("unexpected input")
	}
	return &wire.TerminalScreen{Lease: "L2", Bytes: []byte("hello"), Cursor: 14}, nil
}

func (b *attachBackend) Terminal(_ context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	b.mu.Lock()
	if req.Lease == "L2" {
		b.terminalLease, b.terminalSince = req.Lease, req.Since
	}
	mode := b.mode
	b.mu.Unlock()
	if mode == "error" {
		return nil, errors.New("terminal gone")
	}
	if req.Since == 0 {
		return &wire.TerminalScreen{Lease: "L3", Bytes: []byte("tick"), Cursor: 9}, nil
	}
	return &wire.TerminalScreen{Lease: req.Lease, Cursor: req.Since}, nil
}

func (b *attachBackend) TerminalResize(_ context.Context, req wire.TerminalRequest) (*wire.TerminalScreen, error) {
	b.mu.Lock()
	if !b.resizeCalled && b.ready != nil {
		close(b.ready)
	}
	b.resizeCalled = true
	b.resizeRows, b.resizeCols = req.Rows, req.Cols
	b.mu.Unlock()
	return &wire.TerminalScreen{Lease: req.Lease, Cursor: 9}, nil
}

func (b *attachBackend) SessionGet(_ context.Context, id string) (*wire.SessionInfo, error) {
	b.mu.Lock()
	b.sessionGetSeen = true
	b.mu.Unlock()
	if id != "s-1" {
		return nil, errors.New("unexpected session")
	}
	return &wire.SessionInfo{ID: id, Status: "closed"}, nil
}

func TestAttachRequiresTerminal(t *testing.T) {
	e := newEnv(&globalFlags{output: "table"}, strings.NewReader("x"), &bytes.Buffer{}, &bytes.Buffer{}, &attachBackend{})
	err := e.attach(context.Background(), "s-1")
	if err == nil || !strings.Contains(err.Error(), "interactive shell requires a terminal") {
		t.Fatalf("attach on pipe = %v", err)
	}
}

func TestAttachPTYClosedLoop(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer func() { _ = master.Close(); _ = slave.Close() }()
	if err := pty.Setsize(master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	backend := &attachBackend{ready: make(chan struct{})}
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: "table"}, slave, &out, &errOut, backend)
	done := make(chan error, 1)
	go func() { done <- e.attach(context.Background(), "s-1") }()
	select {
	case <-backend.ready:
	case <-time.After(2 * time.Second):
		t.Fatal("initial resize missing")
	}
	if _, err := master.Write([]byte("x")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("attach = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("attach did not return after session closed")
	}
	if !strings.Contains(out.String(), "hello") || !strings.Contains(out.String(), "tick") {
		t.Fatalf("output = %q", out.String())
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.inputLease != "L3" || backend.inputSince != 9 {
		t.Fatalf("first input lease=%q since=%d", backend.inputLease, backend.inputSince)
	}
	if backend.terminalLease != "L2" || backend.terminalSince != 14 {
		t.Fatalf("terminal request lease=%q since=%d", backend.terminalLease, backend.terminalSince)
	}
	if !backend.resizeCalled || backend.resizeRows != 24 || backend.resizeCols != 80 {
		t.Fatalf("resize called=%v rows=%d cols=%d", backend.resizeCalled, backend.resizeRows, backend.resizeCols)
	}
	if !backend.sessionGetSeen {
		t.Fatal("SessionGet was not polled")
	}
}

func TestAttachPTYTerminalError(t *testing.T) {
	master, slave, err := pty.Open()
	if err != nil {
		t.Skipf("pty unavailable: %v", err)
	}
	defer func() { _ = master.Close(); _ = slave.Close() }()
	var out, errOut bytes.Buffer
	if err := pty.Setsize(master, &pty.Winsize{}); err != nil {
		t.Fatal(err)
	}
	backend := &attachBackend{mode: "error"}
	e := newEnv(&globalFlags{output: "table"}, slave, &out, &errOut, backend)
	done := make(chan error, 1)
	go func() { done <- e.attach(context.Background(), "s-1") }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "terminal gone") {
			t.Fatalf("attach = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("attach did not surface terminal error")
	}
}
