package logwatch

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/logsource"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func writeFile(t *testing.T, path, content string, appendMode bool) {
	t.Helper()
	flags := os.O_CREATE | os.O_WRONLY
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func fileSource(path string) logsource.Source {
	return logsource.Source{Name: filepath.Base(path), Kind: "file", Path: filepath.Base(path), Format: logsource.FormatText}
}

func TestIncrementalReadFilterAndCheckpoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 INFO started\n2026-03-01 10:00:01 ERROR boom\n", false)

	clk := &testClock{t: time.Date(2026, 3, 1, 10, 0, 2, 0, time.UTC)}
	w, err := New(Config{
		Name:    "app",
		Sources: []logsource.Source{fileSource(path)},
		Opener:  logsource.FileOpener{Root: dir},
		Filter:  logsource.Filter{Levels: []string{"error"}},
		Now:     clk.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	events, cursor, dropped := w.Events(0)
	if len(events) != 1 || dropped || cursor != 1 {
		t.Fatalf("events=%+v cursor=%d dropped=%v", events, cursor, dropped)
	}
	if events[0].Event.Level != "error" {
		t.Fatalf("unexpected event %+v", events[0].Event)
	}

	// Checkpoint and restore into a new watcher, then append.
	cpPath := filepath.Join(dir, "ckpt.json")
	if err := w.SaveCheckpoint(cpPath); err != nil {
		t.Fatal(err)
	}
	w2, err := New(Config{Name: "app", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, Filter: logsource.Filter{Levels: []string{"error"}}, Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := w2.LoadCheckpoint(cpPath); err != nil {
		t.Fatal(err)
	}
	if err := w2.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := w2.Events(0); len(ev) != 0 {
		t.Fatalf("restored watcher re-emitted %+v", ev)
	}
	writeFile(t, path, "2026-03-01 10:00:02 ERROR again\n", true)
	if err := w2.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ev, cursor, _ := w2.Events(0)
	if len(ev) != 1 || cursor != 1 || !strings.Contains(ev[0].Event.Raw, "again") {
		t.Fatalf("after append: %+v cursor=%d", ev, cursor)
	}

	// Pause prevents polling; resume continues.
	w2.Pause()
	writeFile(t, path, "2026-03-01 10:00:03 ERROR paused\n", true)
	if err := w2.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := w2.Events(0); len(ev) != 1 {
		t.Fatalf("paused watcher emitted: %+v", ev)
	}
	w2.Resume()
	if err := w2.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := w2.Events(0); len(ev) != 2 {
		t.Fatalf("resumed watcher: %+v", ev)
	}
}

func TestRotationAndTruncationGaps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 INFO one\n", false)
	clk := &testClock{t: time.Date(2026, 3, 1, 10, 0, 1, 0, time.UTC)}
	w, err := New(Config{Name: "rot", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, Now: clk.now})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Rotate: rename current to .1 and create a new file at the same path.
	writeFile(t, path, "2026-03-01 10:00:01 INFO rotated out line\n", true)
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, "2026-03-01 10:00:02 INFO fresh\n", false)
	clk.advance(time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gaps := w.Gaps(); len(gaps) != 1 || gaps[0].Kind != GapRotation {
		t.Fatalf("rotation gaps = %+v", gaps)
	}
	ev, _, _ := w.Events(0)
	if len(ev) != 2 || !strings.Contains(ev[1].Event.Raw, "fresh") {
		t.Fatalf("events after rotation = %+v", ev)
	}
	// Truncation: same inode, smaller content.
	writeFile(t, path, "2026-03-01 10:00:03 INFO small\n", false)
	clk.advance(time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	gaps := w.Gaps()
	if len(gaps) != 2 || gaps[1].Kind != GapTruncation {
		t.Fatalf("truncation gaps = %+v", gaps)
	}
	ev, _, _ = w.Events(0)
	if len(ev) != 3 {
		t.Fatalf("events after truncation = %d", len(ev))
	}
}

type flakyOpener struct {
	inner logsource.Opener
	mu    sync.Mutex
	fail  bool
	opens int
}

func (f *flakyOpener) Open(ctx context.Context, src logsource.Source) (io.ReadCloser, error) {
	f.mu.Lock()
	f.opens++
	fail := f.fail
	f.mu.Unlock()
	if fail {
		return nil, errors.New("connection refused")
	}
	return f.inner.Open(ctx, src)
}

func (f *flakyOpener) Stat(ctx context.Context, src logsource.Source) (logsource.FileStat, error) {
	if st, ok := f.inner.(logsource.Stater); ok {
		return st.Stat(ctx, src)
	}
	return logsource.FileStat{}, nil
}

func TestReconnectGap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 INFO one\n", false)
	op := &flakyOpener{inner: logsource.FileOpener{Root: dir}}
	clk := &testClock{t: time.Date(2026, 3, 1, 10, 0, 1, 0, time.UTC)}
	w, _ := New(Config{Name: "rc", Sources: []logsource.Source{fileSource(path)}, Opener: op, Now: clk.now})
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatalf("first poll: %v", err)
	}
	op.fail = true
	if err := w.PollOnce(context.Background()); err == nil {
		t.Fatal("expected poll error while disconnected")
	}
	// A second failure does not duplicate the gap.
	if err := w.PollOnce(context.Background()); err == nil {
		t.Fatal("expected poll error while disconnected")
	}
	op.fail = false
	writeFile(t, path, "2026-03-01 10:00:01 INFO two\n", true)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatalf("reconnected poll: %v", err)
	}
	gaps := w.Gaps()
	if len(gaps) != 2 || gaps[0].Kind != GapDisconnected || gaps[1].Kind != GapReconnected {
		t.Fatalf("gaps = %+v", gaps)
	}
	ev, _, _ := w.Events(0)
	if len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
}

type fakeRunner struct {
	mu  sync.Mutex
	out string
}

func (r *fakeRunner) Exec(_ context.Context, command string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if command == "fail" {
		return nil, errors.New("command failed")
	}
	return []byte(r.out), nil
}

func TestCommandSourceDedupeAndRestartGap(t *testing.T) {
	run := &fakeRunner{out: "line one\nline two\n"}
	src := logsource.Source{Name: "cmd", Kind: "command", Command: "echo"}
	clk := &testClock{t: time.Date(2026, 3, 1, 10, 0, 1, 0, time.UTC)}
	w, _ := New(Config{Name: "cmd", Sources: []logsource.Source{src}, Opener: logsource.CommandOpener{Runner: run}, Now: clk.now})
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ev, _, _ := w.Events(0)
	if len(ev) != 2 {
		t.Fatalf("first command poll = %+v", ev)
	}
	// Same output again: deduped.
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev2, _, _ := w.Events(0); len(ev2) != 2 {
		t.Fatalf("dedupe failed: %+v", ev2)
	}
	if w.Stats().Duplicates != 2 {
		t.Fatalf("duplicates = %d", w.Stats().Duplicates)
	}
	// Output replaced by unrelated content → restarted gap and new events.
	run.mu.Lock()
	run.out = "completely different output\n"
	run.mu.Unlock()
	clk.advance(time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if gaps := w.Gaps(); len(gaps) != 1 || gaps[0].Kind != GapRestarted {
		t.Fatalf("gaps = %+v", gaps)
	}
	if ev3, _, _ := w.Events(0); len(ev3) != 3 {
		t.Fatalf("restart events = %+v", ev3)
	}
}

func TestUpdateSourcesPodReplaced(t *testing.T) {
	run := &fakeRunner{out: "old pod line\n"}
	src := logsource.Source{Name: "web", Kind: "pod", Pod: "web-1", Namespace: "prod"}
	w, _ := New(Config{Name: "pod", Sources: []logsource.Source{src}, Opener: logsource.CommandOpener{Runner: run}})
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	run.mu.Lock()
	run.out = "new pod line\n"
	run.mu.Unlock()
	newSrc := logsource.Source{Name: "web", Kind: "pod", Pod: "web-2", Namespace: "prod"}
	w.UpdateSources([]logsource.Source{newSrc})
	if gaps := w.Gaps(); len(gaps) != 1 || gaps[0].Kind != GapPodReplaced {
		t.Fatalf("gaps = %+v", gaps)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if ev, _, _ := w.Events(0); len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
}

func TestTriggersMatchThresholdSilence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 ERROR disk full\n", false)
	clk := &testClock{t: time.Date(2026, 3, 1, 10, 0, 1, 0, time.UTC)}
	w, err := New(Config{
		Name:    "trig",
		Sources: []logsource.Source{fileSource(path)},
		Opener:  logsource.FileOpener{Root: dir},
		Now:     clk.now,
		Triggers: []TriggerSpec{
			{ID: "kw", Keywords: []string{"disk full"}},
			{ID: "thr", Keywords: []string{"ERROR"}, Count: 2, Window: 5 * time.Second},
			{ID: "sil", Silence: 2 * time.Second},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	states := map[string]TriggerState{}
	for _, s := range w.Triggers() {
		states[s.ID] = s
	}
	if !states["kw"].Fired || states["thr"].Fired || states["sil"].Fired {
		t.Fatalf("after first poll: %+v", states)
	}
	if err := w.WaitTrigger(context.Background(), "kw"); err != nil {
		t.Fatalf("wait kw: %v", err)
	}
	// Second matching event within window fires threshold.
	writeFile(t, path, "2026-03-01 10:00:02 ERROR second\n", true)
	clk.advance(time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	states = map[string]TriggerState{}
	for _, s := range w.Triggers() {
		states[s.ID] = s
	}
	if !states["thr"].Fired || states["sil"].Fired {
		t.Fatalf("after second poll: %+v", states)
	}
	// Advance the clock without new events: silence fires, and the trigger
	// reset re-arms it.
	clk.advance(3 * time.Second)
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, s := range w.Triggers() {
		states[s.ID] = s
	}
	if !states["sil"].Fired {
		t.Fatalf("silence not fired: %+v", states)
	}
	if err := w.ResetTrigger("sil"); err != nil {
		t.Fatal(err)
	}
	// Trigger firing does not change any authorization; it's only state.
	if w.Stats().TriggersFired != 3 {
		t.Fatalf("stats = %+v", w.Stats())
	}
}

func TestBufferBoundsAndCheckpointStore(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	var sb strings.Builder
	for i := 0; i < 20; i++ {
		sb.WriteString("2026-03-01 10:00:00 INFO line payload payload payload ")
		sb.WriteString(strings.Repeat("x", 1))
		sb.WriteString(time.Duration(i).String())
		sb.WriteString("\n")
	}
	writeFile(t, path, sb.String(), false)
	w, _ := New(Config{Name: "bound", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, MaxEvents: 5})
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	ev, cursor, dropped := w.Events(0)
	if len(ev) != 5 || cursor != 20 || !dropped || w.Stats().Dropped != 15 {
		t.Fatalf("bounds: len=%d cursor=%d dropped=%v stats=%+v", len(ev), cursor, dropped, w.Stats())
	}
	if _, _, d := w.Events(15); len(ev) == 0 || d != false {
		t.Fatalf("since newest no drop expected")
	}

	store := CheckpointStore{Dir: filepath.Join(dir, "checkpoints")}
	cp := w.Checkpoint()
	name := TempCheckpointName()
	if !strings.HasPrefix(name, "tmp-") {
		t.Fatalf("temp name = %q", name)
	}
	if err := store.Save(name, cp); err != nil {
		t.Fatal(err)
	}
	names, err := store.List()
	if err != nil || len(names) != 1 || names[0] != name {
		t.Fatalf("list = %v %v", names, err)
	}
	got, err := store.Load(name)
	if err != nil || got.Watch != "bound" || len(got.Positions) != 1 {
		t.Fatalf("load = %+v %v", got, err)
	}
	if err := store.Save("../escape", cp); !errors.Is(err, ErrInvalidCheckpointName) {
		t.Fatalf("unsafe name accepted: %v", err)
	}
	if err := store.Delete(name); err != nil {
		t.Fatal(err)
	}
	names, _ = store.List()
	if len(names) != 0 {
		t.Fatalf("delete failed: %v", names)
	}
}

func TestIdenticalLinesAreDistinctAndBackgroundStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, "2026-03-01 10:00:00 INFO heartbeat\n2026-03-01 10:00:00 INFO heartbeat\n2026-03-01 10:00:00 INFO heartbeat\n", false)
	w, _ := New(Config{Name: "bg", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, PollInterval: 5 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ev, _, _ := w.Events(0); len(ev) == 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if ev, _, _ := w.Events(0); len(ev) != 3 {
		t.Fatalf("identical lines = %d", len(ev))
	}
	st := w.Stats()
	if !st.Running || st.Polls == 0 {
		t.Fatalf("stats = %+v", st)
	}
	w.Stop()
	if w.Stats().Running {
		t.Fatal("still running after Stop")
	}
}

func TestOversizedEventReportsGapWithinByteLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeFile(t, path, strings.Repeat("x", 80)+"\n", false)
	w, err := New(Config{Name: "limited", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, MaxBytes: 16})
	if err != nil {
		t.Fatal(err)
	}
	if err = w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, cursor, dropped := w.Events(0)
	if len(events) != 0 || cursor != 1 || !dropped || w.Stats().BufferedBytes != 0 || w.Stats().Dropped != 1 {
		t.Fatalf("oversize: %+v", w.Stats())
	}
	writeFile(t, path, "ok\n", true)
	if err = w.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	events, cursor, dropped = w.Events(cursor)
	if len(events) != 1 || cursor != 2 || dropped || events[0].Event.Raw != "ok" {
		t.Fatalf("recovery: %+v", w.Stats())
	}
}

func TestMillionRotatedRecords(t *testing.T) {
	if os.Getenv("MSSH_SCALE") != "1" {
		t.Skip("set MSSH_SCALE=1 for one million records")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	w, err := New(Config{Name: "scale", Sources: []logsource.Source{fileSource(path)}, Opener: logsource.FileOpener{Root: dir}, MaxEvents: 64, MaxBytes: 4096})
	if err != nil {
		t.Fatal(err)
	}
	var cursor uint64
	for i := 1; i <= 100; i++ {
		batch := strings.Repeat("2026-01-01 10:00:00 INFO event\n", 9999) + "2026-01-01 10:00:00 INFO end-" + strconv.Itoa(i) + "\n"
		writeFile(t, path+".next", batch, false)
		if err := os.Rename(path+".next", path); err != nil {
			t.Fatal(err)
		}
		if err := w.PollOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		events, next, dropped := w.Events(cursor)
		if !dropped || next != cursor+10000 || len(events) != 64 || events[0].Seq != next-63 || events[63].Seq != next || !strings.HasSuffix(events[63].Event.Raw, "end-"+strconv.Itoa(i)) || w.Stats().BufferedBytes > 4096 {
			t.Fatalf("batch %d: %+v", i, w.Stats())
		}
		cursor = next
	}
	if stats := w.Stats(); stats.Dropped != 999936 || stats.Emitted != 1000000 || stats.Gaps != 99 {
		t.Fatalf("stats: %+v", stats)
	}
}

func TestBoundedCommandWatchAndRestart(t *testing.T) {
	run := &fakeRunner{out: "first\nsecond\nthird\n"}
	cfg := Config{Name: "cmd", Sources: []logsource.Source{{Name: "cmd", Kind: "command", Command: "echo"}}, Opener: logsource.CommandOpener{Runner: run}, SeenLimit: 2}
	w, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := w.PollOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(w.seen) > 2 {
			t.Errorf("deduplication retained %d fingerprints", len(w.seen))
		}
	}
	if events, _, _ := w.Events(0); len(events) != 3 {
		t.Fatalf("static snapshot emitted %d events", len(events))
	}
	cp := w.Checkpoint()
	resumed, _ := New(cfg)
	resumed.Restore(cp)
	run.out += "fourth\n"
	if err := resumed.PollOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if events, _, _ := resumed.Events(0); len(events) != 1 {
		t.Errorf("restart emitted %d events", len(events))
	}
	run.out = strings.Repeat("x", logsource.MaxRangeBytes+1)
	if err := resumed.PollOnce(t.Context()); err == nil || !strings.Contains(err.Error(), "snapshot exceeds") {
		t.Errorf("unbounded snapshot: %v", err)
	}
	if len(resumed.Gaps()) == 0 {
		t.Error("expected gap on oversized input")
	}
}
