package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"golang.org/x/term"

	"mssh/internal/wire"
)

// attach runs an interactive raw-mode terminal loop against a session. The
// daemon owns the write lease; this side only translates local input, output
// and window size changes.
func (e *env) attach(ctx context.Context, sessionID string) error {
	f, ok := e.stdin.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return errors.New("interactive shell requires a terminal on stdin; use connect or exec instead")
	}
	oldState, err := term.MakeRaw(int(f.Fd()))
	if err != nil {
		return err
	}
	defer func() { _ = term.Restore(int(f.Fd()), oldState) }()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	input := make(chan []byte, 16)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				select {
				case input <- chunk:
				case <-ctx.Done():
					return
				}
			}
			if rerr != nil {
				close(input)
				return
			}
		}
	}()

	var since uint64
	var lease string
	rows, cols, haveSize := terminalSize(f)

	tick := time.NewTicker(60 * time.Millisecond)
	defer tick.Stop()
	lastStatus := time.Now()
	status := "ready"

	for {
		select {
		case <-ctx.Done():
			return nil
		case chunk, open := <-input:
			if !open {
				return nil
			}
			var screen *wire.TerminalScreen
			err := e.withBackend(func(b wire.Backend) error {
				var err error
				screen, err = b.TerminalInput(ctx, wire.TerminalRequest{SessionID: sessionID, Lease: lease, Since: since}, chunk)
				return err
			})
			if err != nil {
				// Ctrl-C in raw mode does not raise SIGINT, so a session that
				// ends is normal: leave the loop cleanly.
				return err
			}
			lease = screen.Lease
			if len(screen.Bytes) > 0 {
				_, _ = e.stdout.Write(screen.Bytes)
				since = screen.Cursor
			}
		case <-tick.C:
			if !haveSize {
				continue
			}
			var screen *wire.TerminalScreen
			err := e.withBackend(func(b wire.Backend) error {
				var err error
				screen, err = b.Terminal(ctx, wire.TerminalRequest{SessionID: sessionID, Lease: lease, Since: since})
				if err != nil {
					return err
				}
				if screen.Lease != "" {
					if r2, c2, ok := terminalSize(f); ok && (r2 != rows || c2 != cols) {
						rows, cols = r2, c2
						if resized, rerr := b.TerminalResize(ctx, wire.TerminalRequest{SessionID: sessionID, Lease: screen.Lease, Rows: rows, Cols: cols}); rerr == nil {
							screen = resized
						}
					} else if screen.Lease != lease {
						if resized, rerr := b.TerminalResize(ctx, wire.TerminalRequest{SessionID: sessionID, Lease: screen.Lease, Rows: rows, Cols: cols}); rerr == nil {
							screen = resized
						}
					}
				}
				return nil
			})
			if err != nil {
				if time.Since(lastStatus) > 2*time.Second {
					_, _ = fmt.Fprintln(e.stderr, "terminal:", err)
				}
				return err
			}
			lease = screen.Lease
			if len(screen.Bytes) > 0 {
				if _, werr := e.stdout.Write(screen.Bytes); werr != nil {
					return werr
				}
				since = screen.Cursor
			}
			if time.Since(lastStatus) > time.Second {
				lastStatus = time.Now()
				var info *wire.SessionInfo
				if serr := e.withBackend(func(b wire.Backend) error {
					var err error
					info, err = b.SessionGet(ctx, sessionID)
					return err
				}); serr == nil && info != nil {
					status = info.Status
					if status == "closed" {
						return nil
					}
				}
			}
		}
	}
}

func terminalSize(f *os.File) (rows, cols int, ok bool) {
	w, h, err := term.GetSize(int(f.Fd()))
	if err != nil || w <= 0 || h <= 0 {
		return 0, 0, false
	}
	return h, w, true
}

var _ io.Reader = os.Stdin
