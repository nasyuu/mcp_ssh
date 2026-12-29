package logsource

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func gzipBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestFileOpenerReadArchiveRangeBounded(t *testing.T) {
	dir := t.TempDir()
	data := []byte(strings.Repeat("2026-03-01 INFO synthetic compressed row\n", 3000))
	path := filepath.Join(dir, "app.log.1.gz")
	if err := os.WriteFile(path, gzipBytes(t, data), 0o600); err != nil {
		t.Fatal(err)
	}
	opener := FileOpener{Root: dir}
	src := Source{Name: "app.log.1.gz", Kind: "rotated", Path: "app.log.1.gz", Compressed: true}
	for _, tc := range []struct {
		off  int64
		size int
	}{
		{0, 4096},
		{0, len(data)},
		{4095, 4097},
		{int64(len(data)) - 31, 31},
		{int64(len(data)), 16},
	} {
		got, err := opener.ReadArchiveRange(t.Context(), src, tc.off, tc.size)
		if err != nil {
			t.Fatalf("range %d+%d: %v", tc.off, tc.size, err)
		}
		want := data[min(int64(len(data)), tc.off):min(int64(len(data)), tc.off+int64(tc.size))]
		if !bytes.Equal(got, want) {
			t.Fatalf("range %d+%d: got %d bytes, want %d", tc.off, tc.size, len(got), len(want))
		}
	}
	for _, tc := range []struct {
		name string
		src  Source
		off  int64
		size int
	}{
		{"negative offset", src, -1, 10},
		{"zero size", src, 0, 0},
		{"oversize", src, 0, MaxRangeBytes + 1},
		{"uncompressed", Source{Path: "app.log"}, 0, 10},
		{"non gzip suffix", Source{Path: "app.log.1.bz2", Compressed: true}, 0, 10},
		{"escape root", Source{Path: "../outside.log.gz", Compressed: true}, 0, 10},
	} {
		if _, err := opener.ReadArchiveRange(t.Context(), tc.src, tc.off, tc.size); err == nil {
			t.Errorf("%s: expected error", tc.name)
		}
	}
}

func TestFileOpenerReadArchiveRangeRejectsCorruptArchive(t *testing.T) {
	dir := t.TempDir()
	data := []byte(strings.Repeat("synthetic line with enough bytes to reach the damaged tail\n", 2000))
	full := gzipBytes(t, data)
	opener := FileOpener{Root: dir}
	src := Source{Path: "app.log.gz", Compressed: true}

	// Truncated archive: the first bytes decompress, the tail is missing and
	// must surface as an error rather than a clean EOF.
	if err := os.WriteFile(filepath.Join(dir, "app.log.gz"), full[:len(full)/2], 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := opener.ReadArchiveRange(t.Context(), src, 0, len(data)); err == nil {
		t.Fatalf("truncated archive returned %d bytes without error", len(got))
	} else if !errors.Is(err, io.ErrUnexpectedEOF) && !strings.Contains(err.Error(), "gzip") && !strings.Contains(err.Error(), "unexpected EOF") {
		t.Fatalf("truncated archive error not explicit: %v", err)
	}

	// Corrupted checksum in the trailer.
	bad := append([]byte(nil), full...)
	bad[len(bad)-5] ^= 0xff
	if err := os.WriteFile(filepath.Join(dir, "app.log.gz"), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := opener.ReadArchiveRange(t.Context(), src, 0, len(data)); err == nil {
		t.Fatalf("corrupt checksum returned %d bytes without error", len(got))
	}

	// Not a gzip file at all.
	if err := os.WriteFile(filepath.Join(dir, "app.log.gz"), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := opener.ReadArchiveRange(t.Context(), src, 0, 16); err == nil {
		t.Fatal("non-gzip archive accepted")
	}
}

// longLineReader produces left bytes of 'x' followed by one newline without
// holding them in memory, so the test measures the parser's own allocation.
type longLineReader struct {
	left    int64
	newline bool
}

func (r *longLineReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		if !r.newline {
			return 0, io.EOF
		}
		r.newline = false
		p[0] = '\n'
		return 1, nil
	}
	if int64(len(p)) > r.left {
		p = p[:r.left]
	}
	for i := range p {
		p[i] = 'x'
	}
	r.left -= int64(len(p))
	return len(p), nil
}

func TestParseBoundedLongLineMemoryAndFlag(t *testing.T) {
	const total = 32 << 20
	reader := &longLineReader{left: total, newline: true}

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	events, err := Parse(reader, ParseOptions{Format: FormatText, NoMultiline: true})
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 {
		t.Fatalf("got %d events, want 1", len(events))
	}
	if len(events[0].Raw) != MaxLineBytes || !events[0].Truncated {
		t.Fatalf("raw=%d truncated=%v", len(events[0].Raw), events[0].Truncated)
	}
	// The old parser accumulated the entire 32MiB fragment before cutting it.
	if alloc := after.TotalAlloc - before.TotalAlloc; alloc > 16<<20 {
		t.Fatalf("parser allocated %d bytes for a %d-byte line; limit is %d", alloc, total, 16<<20)
	}
}

func TestParseMarksTruncatedLinesInEvents(t *testing.T) {
	long := strings.Repeat("a", MaxLineBytes+100)
	for _, tc := range []struct {
		name string
		opts ParseOptions
	}{
		{"text", ParseOptions{Format: FormatText, NoMultiline: true}},
		{"jsonl", ParseOptions{Format: FormatJSONL}},
		{"multiline", ParseOptions{Format: FormatText}},
		{"custom", ParseOptions{Format: FormatCustom, CustomPattern: `^(?P<level>\w+) (?P<message>.*)$`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := "ERROR " + long + "\n"
			if tc.name == "multiline" {
				data = "ERROR boom\n  " + long + "\n"
			}
			events, err := Parse(strings.NewReader(data), tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			if len(events) == 0 {
				t.Fatal("no events")
			}
			seen := false
			for _, ev := range events {
				if ev.Truncated {
					seen = true
				}
				for _, l := range ev.Lines {
					if len(l.Raw) > MaxLineBytes {
						t.Fatalf("entry raw %d exceeds %d", len(l.Raw), MaxLineBytes)
					}
				}
			}
			if !seen {
				t.Fatalf("no truncated event in %+v", events)
			}
		})
	}
}

func TestCommandOpenerReadArchiveRangeCommand(t *testing.T) {
	cmd, err := archiveRangeCommand(Source{Kind: "file", Path: "/var/log/a b.log.1.gz", Compressed: true}, 100, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"gzip -dc -- '/var/log/a b.log.1.gz'", "tail -c +101", "head -c 50", "command -v tail", "command -v head"} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("command %q missing %q", cmd, want)
		}
	}
	bz2, err := archiveRangeCommand(Source{Kind: "file", Path: "a.log.bz2", Compressed: true}, 0, 10)
	if err != nil || !strings.Contains(bz2, "bzip2 -dc") {
		t.Fatalf("bz2 command = %q, %v", bz2, err)
	}
	xz, err := archiveRangeCommand(Source{Kind: "file", Path: "a.log.xz", Compressed: true}, 0, 10)
	if err != nil || !strings.Contains(xz, "xz -dc") {
		t.Fatalf("xz command = %q, %v", xz, err)
	}
	if _, err := archiveRangeCommand(Source{Kind: "file", Path: "a.zip", Compressed: true}, 0, 10); err == nil {
		t.Fatal("zip must be rejected as unsupported")
	}
	if _, err := archiveRangeCommand(Source{Kind: "command", Command: "cat x", Compressed: true}, 0, 10); err == nil {
		t.Fatal("command sources cannot range-read archives")
	}
	if _, err := archiveRangeCommand(Source{Kind: "container", Container: "c", Compressed: true}, 0, 10); err == nil {
		t.Fatal("container sources cannot range-read archives")
	}
	if _, err := archiveRangeCommand(Source{Kind: "file", Path: "a.log.gz", Compressed: true}, 0, MaxRangeBytes+1); err == nil {
		t.Fatal("oversize range must be rejected")
	}
}

func TestFileOpenerArchiveRangeHonorsContext(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.log.gz"), gzipBytes(t, bytes.Repeat([]byte("row\n"), 100)), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := (FileOpener{Root: dir}).ReadArchiveRange(ctx, Source{Path: "a.log.gz", Compressed: true}, 0, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}
