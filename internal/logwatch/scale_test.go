package logwatch

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/logsource"
)

func TestSingleFile20GB(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 to write and parse 20 GB")
	}
	const rows = 1000000
	const width = 20000
	dir := t.TempDir()
	path := filepath.Join(dir, "large.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	out := bufio.NewWriterSize(f, 1<<20)
	const pattern = "{\"level\":\"info\",\"seq\":%d,\"msg\":\"%s\"}\n"
	for i := 1; i <= rows; i++ {
		prefix := fmt.Sprintf(pattern, i, "")
		if _, err := fmt.Fprintf(out, pattern, i, strings.Repeat("x", width-len(prefix))); err != nil {
			t.Fatal(err)
		}
	}
	if err := out.Flush(); err != nil {
		t.Fatal(err)
	}
	src := fileSource(path)
	src.Format = logsource.FormatJSONL
	seen := 0
	cfg := Config{Name: "scale", Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: dir}, MaxBytes: 1 << 20, OnEvent: func(e logsource.Event) {
		seen++
		if e.StartLine != seen || e.Fields["seq"] != float64(seen) {
			t.Fatalf("out of order at %d: line %d", seen, e.StartLine)
		}
	}}
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	var peak uint64
	var last int64
	restored := false
	polls := 0
	for seen < rows {
		if err := w.PollOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		polls++
		cp := w.Checkpoint()
		p := cp.Positions[src.Name]
		if p.Offset <= last || p.Offset != int64(seen)*width || p.Events != uint64(seen) || w.Stats().BufferedBytes > cfg.MaxBytes {
			t.Fatalf("checkpoint %+v seen %d", p, seen)
		}
		last = p.Offset
		if !restored && seen >= rows/2 {
			w, err = New(cfg)
			if err != nil {
				t.Fatal(err)
			}
			w.Restore(cp)
			restored = true
			t.Logf("restored at %d", last)
		}
		if polls%50 == 0 {
			var ms runtime.MemStats
			runtime.ReadMemStats(&ms)
			peak = max(peak, ms.HeapAlloc)
		}
	}
	if last != int64(rows)*width {
		t.Fatalf("offset %d", last)
	}
	t.Logf("%d rows, %d polls, %v, sampled peak heap %d bytes", seen, polls, time.Since(start), peak)
}

func TestWatchInput10MBps(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 for 10 MB/s replay")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "feed.jsonl")
	writeFile(t, path, "", false)
	src := fileSource(path)
	src.Format = logsource.FormatJSONL
	w, err := New(Config{Name: "feed", Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: dir}, MaxEvents: 32, MaxBytes: 640000, PollInterval: 100 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer w.Stop()
	const template = "{\"level\":\"info\",\"msg\":\"%s\"}\n"
	line := fmt.Sprintf(template, strings.Repeat("x", 20000-len(fmt.Sprintf(template, ""))))
	block := strings.Repeat(line, 50)
	start := time.Now()
	var lag uint64
	for i := 1; i <= 100; i++ {
		writeFile(t, path, block, true)
		time.Sleep(time.Until(start.Add(time.Duration(i) * 100 * time.Millisecond)))
		lag = max(lag, uint64(i*50)-w.Cursor())
	}
	elapsed := time.Since(start)
	deadline := time.Now().Add(2 * time.Second)
	for w.Cursor() < 5000 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	events, cursor, dropped := w.Events(0)
	stats := w.Stats()
	if cursor != 5000 || !dropped || stats.Dropped != 4968 || stats.BufferedBytes > 640000 || len(events) != 32 || events[31].Event.EndLine != 5000 || stats.Gaps != 0 || stats.LastError != "" {
		t.Fatalf("stats: %+v", stats)
	}
	t.Logf("100 MB in %v, caught up in %v, max sampled lag %d events, retained %d bytes", elapsed, time.Since(start), lag, stats.BufferedBytes)
}

func TestTwentyConcurrentWatches(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 for 20 concurrent file watches")
	}
	const streams = 20
	const batches = 100
	const perBatch = 50
	dir := t.TempDir()
	var watchers [streams]*Watcher
	var paths, blocks [streams]string
	for i := range streams {
		paths[i] = filepath.Join(dir, fmt.Sprintf("stream-%d.log", i))
		writeFile(t, paths[i], "", false)
		src := fileSource(paths[i])
		src.Format = logsource.FormatJSONL
		prefix := fmt.Sprintf("{\"level\":\"info\",\"stream\":%d,\"msg\":\"", i)
		line := prefix + strings.Repeat("a", 1000-len(prefix)-3) + "\"}\n"
		blocks[i] = strings.Repeat(line, perBatch)
		w, err := New(Config{Name: src.Name, Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: dir}, MaxEvents: 100, PollInterval: 100 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if err := w.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(w.Stop)
		watchers[i] = w
	}
	start := time.Now()
	var maxLag uint64
	for batch := 1; batch <= batches; batch++ {
		for i := range streams {
			writeFile(t, paths[i], blocks[i], true)
		}
		time.Sleep(time.Until(start.Add(time.Duration(batch) * 100 * time.Millisecond)))
		for _, w := range watchers {
			at := w.Cursor()
			if at > uint64(batch*perBatch) {
				t.Fatalf("duplicate events on %s at %d", w.Name(), at)
			}
			maxLag = max(maxLag, uint64(batch*perBatch)-at)
		}
	}
	input := time.Since(start)
	deadline := time.Now().Add(3 * time.Second)
	for i, w := range watchers {
		for w.Cursor() < batches*perBatch && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		w.Stop()
		events, cursor, dropped := w.Events(0)
		stats := w.Stats()
		if !dropped || len(events) != 100 || cursor != 5000 || stats.Dropped != 4900 || stats.Running || stats.Gaps != 0 || stats.LastError != "" {
			t.Fatalf("watch %d: %+v", i, stats)
		}
		for j, e := range events {
			if e.Event.Fields["stream"] != float64(i) || e.Event.StartLine != 4901+j || e.Seq != uint64(4901+j) {
				t.Fatalf("watch %d: wrong stream or order at %d", i, j)
			}
		}
	}
	t.Logf("20 watches, 100 MB in %v, stopped in %v from start, max sampled lag %d events", input, time.Since(start), maxLag)
}
