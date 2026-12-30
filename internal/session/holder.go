// Package session owns persistent interactive sessions on behalf of
// clients: the daemon holds the connection, clients attach and detach
// without affecting the session (Q3, Q21-Q24), and every write goes
// through the single-writer lease.
package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"mssh/internal/termx"
)

// Holder owns one persistent shell. Clients attach as viewers; detaching
// a viewer never closes the shell.
type Holder struct {
	sh     *termx.Shell
	mu     sync.Mutex
	last   *termx.RunResult
	closed bool
	hidden atomic.Uint64 // generation counter: bumped when an authentication answer is sent
}

// NewHolder takes ownership of sh.
func NewHolder(sh *termx.Shell) *Holder { return &Holder{sh: sh} }

// Viewer is a client-side attachment. Output arrives as raw chunks; slow
// consumers lose chunks and must fall back to Recent.
type Viewer struct {
	ch      <-chan []byte
	recent  func() []byte
	send    func([]byte) error
	release func()
}

// Output receives live output. The channel is closed when the viewer is
// detached or the session ends.
func (v *Viewer) Output() <-chan []byte { return v.ch }

// Recent returns the session's recent output ring.
func (v *Viewer) Recent() []byte { return v.recent() }

// Send writes to the session's stdin. It must be guarded by the writer
// lease by the caller.
func (v *Viewer) Send(b []byte) error { return v.send(b) }

// Detach releases the viewer; the session keeps running.
func (v *Viewer) Detach() { v.release() }

// HideInput hides the output produced until the end of the current line
// from every viewer, so an authentication answer is never shown (Q28).
// Each viewer tracks the hide generation on its own: a viewer that is slow
// must not reveal the line because a faster viewer already saw the newline.
func (h *Holder) HideInput() { h.hidden.Add(1) }

// Attach returns a new viewer for the session.
func (h *Holder) Attach() *Viewer {
	src, cancel := h.sh.Subscribe()
	ch := make(chan []byte, 64)
	stop := make(chan struct{})
	var once sync.Once
	release := func() {
		once.Do(func() {
			close(stop)
			cancel()
		})
	}
	go func() {
		defer close(ch)
		var (
			seen   = h.hidden.Load()
			hidden bool
		)
		for {
			select {
			case <-stop:
				return
			case b, ok := <-src:
				if !ok {
					return
				}
				if gen := h.hidden.Load(); gen != seen {
					seen, hidden = gen, true
				}
				if hidden {
					i := bytes.IndexByte(b, '\n')
					if i < 0 {
						continue
					}
					hidden = false
					select {
					case ch <- []byte(HiddenInput):
					default:
					}
					if rest := b[i+1:]; len(rest) > 0 {
						select {
						case ch <- rest:
						default:
						}
					}
					continue
				}
				select {
				case ch <- b:
				default:
				}
			}
		}
	}()
	v := &Viewer{ch: ch, recent: h.sh.Recent, send: h.sh.Send, release: release}
	h.mu.Lock()
	defer h.mu.Unlock()
	return v
}

// Run executes a command in the session and records the latest result.
func (h *Holder) Run(ctx context.Context, cmd string, opt termx.RunOptions) (termx.RunResult, error) {
	res, err := h.sh.Run(ctx, cmd, opt)
	h.mu.Lock()
	h.last = &res
	h.mu.Unlock()
	return res, err
}

// LastResult reports the outcome of the most recent Run.
func (h *Holder) LastResult() (termx.RunResult, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.last == nil {
		return termx.RunResult{}, false
	}
	return *h.last, true
}

// Shell returns the underlying terminal.
func (h *Holder) Shell() *termx.Shell { return h.sh }

// Done is closed when the underlying shell has ended.
func (h *Holder) Done() <-chan struct{} { return h.sh.Done() }

// Close ends the session.
func (h *Holder) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	return h.sh.Close()
}

// ErrTMUXRequired reports that the tmux mode is "required" but tmux is not installed.
// Without tmux the session must fail explicitly instead of silently
// degrading (Q25).
var ErrTMUXRequired = errors.New("session: tmux is required for this host but is not installed")

func tmuxAvailableIn(path string) bool {
	if path == "" {
		path = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(path) {
		if _, err := os.Stat(filepath.Join(dir, "tmux")); err == nil {
			return true
		}
	}
	return false
}

// CheckTMUX validates the tmux mode against the local tmux capability.
func CheckTMUX(mode, path string) error {
	switch mode {
	case "", "off":
		return nil
	case "auto":
		return nil
	case "required":
		if !tmuxAvailableIn(path) {
			return fmt.Errorf("%w", ErrTMUXRequired)
		}
		return nil
	default:
		return fmt.Errorf("session: unknown tmux mode %q", mode)
	}
}
