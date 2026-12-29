package logwatch

import (
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"mssh/internal/logsource"
)

func writeGzip(t *testing.T, path string, data string, appendMode bool) {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(buf.Bytes()); err != nil {
		t.Fatal(err)
	}
}

func gzipSource(path string) logsource.Source {
	return logsource.Source{Name: filepath.Base(path), Kind: "rotated", Path: filepath.Base(path), Compressed: true, Rotated: true, Format: logsource.FormatText}
}

func TestCompressedWindowRestoresAtEventBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.1.gz")
	prefix := strings.Repeat("INFO entry\n", 16383)
	stack := "ERROR failed\n  at main\n  at worker\n"
	writeGzip(t, path, prefix+stack+"partial", false)
	start := func() *Watcher {
		w, err := New(Config{Name: "archive", Sources: []logsource.Source{gzipSource(path)}, Opener: logsource.FileOpener{Root: dir}})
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
	pos := cp.Positions["app.log.1.gz"]
	if pos.Offset != int64(len(prefix)) || pos.Lines != 16383 || pos.Events != 16383 {
		t.Fatalf("first window: %+v", pos)
	}
	if gaps := w.Gaps(); len(gaps) != 0 {
		t.Fatalf("compressed first window produced gaps: %+v", gaps)
	}
	w = start()
	w.Restore(cp)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Event sequence numbers are runtime-local; a restored watcher starts a
	// fresh buffer, while the restored position suppresses old lines.
	events, cursor, _ := w.Events(0)
	if len(events) != 1 || events[0].Event.Raw != strings.TrimSuffix(stack, "\n") || events[0].Event.StartLine != 16384 || events[0].Event.EndLine != 16386 {
		t.Fatalf("stack: %+v", events)
	}
	// A new archive with the same decompressed prefix and appended rows is a
	// continuation of the same logical stream: only the new event is emitted.
	writeGzip(t, path, prefix+stack+" line\nINFO after\n", false)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, _, _ = w.Events(cursor)
	if len(events) != 1 || events[0].Event.Raw != "INFO after" || events[0].Event.StartLine != 16388 {
		t.Fatalf("append: %+v", events)
	}
}

func TestCompressedWindowEmitsAllSegmentsOnce(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.gz")
	var b strings.Builder
	for i := 1; i <= 20000; i++ {
		b.WriteString("INFO row " + strconv.Itoa(i) + "\n")
	}
	data := b.String()
	writeGzip(t, path, data, false)
	seen := map[int]int{}
	w, err := New(Config{Name: "archive-segments", Sources: []logsource.Source{gzipSource(path)},
		Opener: logsource.FileOpener{Root: dir}, MaxEvents: 5, OnEvent: func(e logsource.Event) { seen[e.StartLine]++ }})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := w.PollOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	cp := w.Checkpoint().Positions["app.log.gz"]
	if cp.Lines != 20000 || cp.Offset != int64(len(data)) || cp.Events != 20000 {
		t.Fatalf("checkpoint: %+v", cp)
	}
	for i := 1; i <= 20000; i++ {
		if seen[i] != 1 {
			t.Fatalf("line %d emitted %d times", i, seen[i])
		}
	}
	if cp.HeadHash != hashPrefix([]byte(data), int64(len(data))) {
		t.Fatal("head hash does not match decompressed content")
	}
}

func TestCompressedWindowCorruptArchiveFailsAndRecovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.gz")
	data := strings.Repeat("ERROR synthetic row\n", 100)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes()[:buf.Len()/2], 0o600); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Name: "archive-corrupt", Sources: []logsource.Source{gzipSource(path)}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err == nil {
		t.Fatal("truncated archive poll succeeded")
	}
	events, _, _ := w.Events(0)
	if len(events) != 0 {
		t.Fatalf("partial data was emitted from corrupt archive: %+v", events)
	}
	if cp := w.Checkpoint().Positions["app.log.gz"]; cp.Offset != 0 || cp.Lines != 0 {
		t.Fatalf("checkpoint advanced on corrupt archive: %+v", cp)
	}
	gaps := w.Gaps()
	if len(gaps) == 0 || gaps[len(gaps)-1].Kind != GapDisconnected {
		t.Fatalf("missing failure gap: %+v", gaps)
	}
	// Replacing the damaged archive with a valid one recovers at offset 0.
	writeGzip(t, path, data, false)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, _, _ = w.Events(0)
	if len(events) != 100 || events[99].Event.StartLine != 100 {
		t.Fatalf("recovered events: %d", len(events))
	}
}

func TestCompressedWindowRotationAndRewrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.gz")
	writeGzip(t, path, "INFO one\nINFO two\n", false)
	w, err := New(Config{Name: "archive-rotate", Sources: []logsource.Source{gzipSource(path)}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	// In-place overwrite with a different prefix: head hash detects the
	// rewrite even though the inode is unchanged.
	writeGzip(t, path, "INFO other\n", false)
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	gaps := w.Gaps()
	if len(gaps) != 1 || gaps[0].Kind != GapTruncation {
		t.Fatalf("rewrite gaps: %+v", gaps)
	}
	events, _, _ := w.Events(0)
	if len(events) != 3 || events[2].Event.Raw != "INFO other" || events[2].Event.StartLine != 1 {
		t.Fatalf("rewrite events: %+v", events)
	}
	// Replace via rename to change dev/ino: rotation gap and new stream.
	tmp := filepath.Join(dir, "new.gz")
	writeGzip(t, tmp, "INFO rotated\n", false)
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	gaps = w.Gaps()
	if len(gaps) != 2 || gaps[1].Kind != GapRotation {
		t.Fatalf("rotation gaps: %+v", gaps)
	}
	events, _, _ = w.Events(0)
	if len(events) != 4 || events[3].Event.Raw != "INFO rotated" {
		t.Fatalf("rotation events: %+v", events)
	}
}

func TestCompressedWindowCancel(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.gz")
	writeGzip(t, path, strings.Repeat("row\n", 1000), false)
	w, err := New(Config{Name: "archive-cancel", Sources: []logsource.Source{gzipSource(path)}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err = w.PollOnce(ctx)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("cancel err = %v", err)
	}
	events, _, _ := w.Events(0)
	if len(events) != 0 {
		t.Fatalf("cancelled poll emitted %d events", len(events))
	}
}

func TestCompressedWindowBadArchiveKeepsPreviousCheckpoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log.gz")
	writeGzip(t, path, "INFO one\n", false)
	w, err := New(Config{Name: "archive-bad", Sources: []logsource.Source{gzipSource(path)}, Opener: logsource.FileOpener{Root: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := w.Checkpoint().Positions["app.log.gz"]
	if err := os.WriteFile(path, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(t.Context()); err == nil {
		t.Fatal("garbage archive poll succeeded")
	}
	after := w.Checkpoint().Positions["app.log.gz"]
	if after.Offset != before.Offset || after.Lines != before.Lines {
		t.Fatalf("checkpoint changed after failure: %+v -> %+v", before, after)
	}
}

func TestCompressedWindowSpansMultipleReadWindows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log.gz")
	const line = "INFO synthetic row\n"
	lines := (5 << 20) / len(line)
	data := strings.Repeat(line, lines)
	writeGzip(t, path, data, false)
	var emitted int
	var lastLine int
	w, err := New(Config{Name: "archive-big", Sources: []logsource.Source{gzipSource(path)},
		Opener: logsource.FileOpener{Root: dir}, MaxEvents: 5,
		OnEvent: func(e logsource.Event) {
			emitted++
			if e.StartLine != lastLine+1 {
				t.Errorf("line order: got %d after %d", e.StartLine, lastLine)
			}
			lastLine = e.StartLine
		}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		if err := w.PollOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		p := w.Checkpoint().Positions["big.log.gz"]
		if p.Lines == lines {
			if p.Offset != int64(len(data)) || p.Events != uint64(lines) || p.HeadHash != hashPrefix([]byte(data), p.Offset) {
				t.Fatalf("final checkpoint: %+v", p)
			}
			if emitted != lines || lastLine != lines {
				t.Fatalf("emitted=%d lines=%d last=%d", emitted, lines, lastLine)
			}
			return
		}
	}
	t.Fatalf("archive did not finish within 100 polls: %+v", w.Checkpoint().Positions["big.log.gz"])
}
