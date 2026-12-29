package logwatch

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/logsource"
)

func TestFileWindowRestoresAtEventBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	prefix := strings.Repeat("INFO entry\n", 16383)
	stack := "ERROR failed\n  at main\n  at worker\n"
	writeFile(t, path, prefix+stack+"partial", false)
	start := func() *Watcher {
		w, err := New(Config{Name: "window", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	w := start()
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	cp := w.Checkpoint()
	if got := cp.Positions["app.log"]; got.Offset != int64(len(prefix)) || got.Lines != 16383 || got.Events != 16383 {
		t.Fatalf("first window: %+v", got)
	}
	w = start()
	w.Restore(cp)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, cursor, _ := w.Events(0)
	if len(events) != 1 || events[0].Event.Raw != strings.TrimSuffix(stack, "\n") || events[0].Event.StartLine != 16384 || events[0].Event.EndLine != 16386 {
		t.Fatalf("stack: %+v", events)
	}
	writeFile(t, path, " line\n", true)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, _, _ = w.Events(cursor)
	if len(events) != 1 || events[0].Event.Raw != "partial line" || events[0].Event.StartLine != 16387 {
		t.Fatalf("append: %+v", events)
	}
}

func TestBackgroundDrainsBacklogBeforeNextTick(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, strings.Repeat("row\n", 20000), false)
	done := make(chan struct{}, 1)
	w, err := New(Config{Name: "drain", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, PollInterval: time.Hour, MaxEvents: 5, OnEvent: func(e logsource.Event) {
		if e.StartLine == 20000 {
			done <- struct{}{}
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	select {
	case <-done:
		if w.Cursor() != 20000 {
			t.Fatalf("cursor %d", w.Cursor())
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("stalled at %d", w.Cursor())
	}
}

func TestAppendDoesNotEmitContinuationAsNewEvent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "ERROR failed\r\n", false)
	cfg := Config{Name: "append", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}}
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	cp := w.Checkpoint()
	w, err = New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w.Restore(cp)
	writeFile(t, path, "  at main\r\nINFO next\r\n", true)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, _, _ := w.Events(0)
	if len(events) != 1 || events[0].Event.StartLine != 3 {
		t.Fatalf("got %d events, want only line 3", len(events))
	}
}

type faultReader struct {
	logsource.FileOpener
	short bool
}

func (f *faultReader) ReadRange(ctx context.Context, src logsource.Source, off int64, size int) ([]byte, error) {
	data, err := f.FileOpener.ReadRange(ctx, src, off, size)
	if err == nil && f.short && off > 0 {
		return data[:len(data)-1], nil
	}
	return data, err
}

func TestRangeFailurePreservesCheckpointAndRetries(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "first\n", false)
	r := &faultReader{FileOpener: logsource.FileOpener{Root: dir}}
	src := fileSource(path)
	src.Format = logsource.FormatSyslog
	w, err := New(Config{Name: "reconnect", Sources: []logsource.Source{src}, Opener: r})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	pos := w.Checkpoint().Positions[src.Name]
	r.short = true
	writeFile(t, path, "second\n", true)
	if err := w.PollOnce(t.Context()); err == nil || w.Cursor() != 1 || pos != w.Checkpoint().Positions[src.Name] {
		t.Fatalf("short read mutated checkpoint or returned success: %v", err)
	}
	r.short = false
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	gaps := w.Gaps()
	if w.Cursor() != 2 || len(gaps) != 2 || gaps[0].Kind != GapDisconnected || gaps[1].Kind != GapReconnected {
		t.Fatalf("cursor=%d gaps=%v", w.Cursor(), gaps)
	}
	writeFile(t, path, "", false)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p := w.Checkpoint().Positions[src.Name]; p.Offset != 0 || p.Lines != 0 || len(w.Gaps()) != 3 {
		t.Fatalf("empty truncation: %+v", p)
	}
}

func TestFileRangeRejectsEscapesAndOversizedLine(t *testing.T) {
	dir := t.TempDir()
	outside := filepath.Join(t.TempDir(), "outside.log")
	writeFile(t, outside, "outside\n", false)
	if _, err := (logsource.FileOpener{Root: dir}).ReadRange(t.Context(), logsource.Source{Path: outside}, 0, 1); err == nil {
		t.Fatal("absolute path accepted")
	}
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, strings.Repeat("x", 4<<20)+"\n", false)
	w, err := New(Config{Name: "oversize", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err == nil || w.Cursor() != 0 || len(w.Checkpoint().Positions) != 0 {
		t.Fatalf("oversized line advanced: %v", err)
	}
}
