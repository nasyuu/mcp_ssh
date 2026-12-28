package vault

import (
	"context"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// formattingHandler is a log handler that renders the store from inside
// Handle, as a handler formatting attributes might.
type formattingHandler struct {
	store     *FileStore
	formatted chan string
}

func (h *formattingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *formattingHandler) Handle(_ context.Context, _ slog.Record) error {
	h.formatted <- fmt.Sprint(h.store)
	return nil
}

func (h *formattingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *formattingHandler) WithGroup(string) slog.Handler      { return h }

// The store logs while holding its lock (Unlock does), so String must not
// wait for that lock: a handler that renders the store would otherwise
// deadlock the operation that produced the log entry.
func TestPOC10_FileStore_StringDoesNotBlockWhileLocked(t *testing.T) {
	h := &formattingHandler{formatted: make(chan string, 4)}
	s := mustOpenFileStore(t, filepath.Join(t.TempDir(), "vault.enc"), WithFileLogger(slog.New(h)))
	h.store = s

	unlocked := make(chan error, 1)
	go func() { unlocked <- s.Unlock(context.Background(), []byte(storePass)) }()
	select {
	case err := <-unlocked:
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
	case <-time.After(5 * time.Second):
		// Closing is not attempted here: a store whose lock is held by
		// the deadlocked Unlock would block Close as well.
		t.Fatal("Unlock did not finish: String blocked on the store lock while the log handler rendered it")
	}
	select {
	case text := <-h.formatted:
		if !strings.HasPrefix(text, "FileStore{path:") || strings.Contains(text, sentinel) {
			t.Errorf("handler rendered %q", text)
		}
	default:
		t.Error("the log handler did not render the store")
	}
}
