package logx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const testPoll = 10 * time.Millisecond

// writeLines appends lines (each terminated by '\n') to path, creating it if needed.
func writeLines(t *testing.T, path string, lines ...string) {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if _, err := f.WriteString(b.String()); err != nil {
		_ = f.Close()
		t.Fatalf("write %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

func writeRaw(t *testing.T, path, content string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}
	if _, err := f.WriteString(content); err != nil {
		_ = f.Close()
		t.Fatalf("write %s: %v", path, err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close %s: %v", path, err)
	}
}

// readEvents reads up to n events or until the deadline, failing on timeout.
func readEvents(t *testing.T, f *Follower, n int) []Event {
	t.Helper()
	var got []Event
	deadline := time.After(5 * time.Second)
	for len(got) < n {
		select {
		case ev, ok := <-f.Events():
			if !ok {
				t.Fatalf("Events closed after %d events, want %d", len(got), n)
			}
			got = append(got, ev)
		case <-deadline:
			shown := got
			if len(shown) > 5 {
				shown = shown[:5]
			}
			t.Fatalf("timeout: got %d of %d events, first few: %+v", len(got), n, shown)
		}
	}
	return got
}

// expectNoEvent asserts that nothing is delivered within d.
func expectNoEvent(t *testing.T, f *Follower, d time.Duration) {
	t.Helper()
	select {
	case ev, ok := <-f.Events():
		if !ok {
			t.Fatalf("Events closed unexpectedly")
		}
		t.Fatalf("unexpected event within %v: %+v", d, ev)
	case <-time.After(d):
	}
}

// linesOf returns only KindLine events.
func linesOf(evs []Event) []Event {
	var out []Event
	for _, e := range evs {
		if e.Kind == KindLine {
			out = append(out, e)
		}
	}
	return out
}

func texts(evs []Event) []string {
	out := make([]string, len(evs))
	for i, e := range evs {
		out[i] = e.Text
	}
	return out
}

// assertMonotonic checks that Seq values are strictly increasing by one and
// never reused across the given events.
func assertMonotonic(t *testing.T, evs []Event) {
	t.Helper()
	for i := 1; i < len(evs); i++ {
		if evs[i].Seq != evs[i-1].Seq+1 {
			t.Fatalf("seq not consecutive at %d: %d then %d", i, evs[i-1].Seq, evs[i].Seq)
		}
	}
}

// TestPOC09_HeadReadsExistingLinesInOrder: preexisting file with lines 1..N is
// delivered once each, in order, with increasing offsets and Seq numbers; a
// partial trailing line is held back until its newline arrives.
func TestPOC09_HeadReadsExistingLinesInOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	const N = 50
	lines := make([]string, N)
	for i := range lines {
		lines[i] = fmt.Sprintf("line-%03d", i+1)
	}
	writeLines(t, path, lines...)

	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()

	evs := readEvents(t, f, N+1)
	if evs[0].Kind != KindOpened {
		t.Fatalf("first event = %+v, want KindOpened", evs[0])
	}
	linesGot := linesOf(evs)
	if len(linesGot) != N {
		t.Fatalf("got %d line events, want %d", len(linesGot), N)
	}
	for i, e := range linesGot {
		if e.Text != lines[i] {
			t.Fatalf("line %d = %q, want %q", i, e.Text, lines[i])
		}
		if e.Detail != "" {
			t.Fatalf("line %d Detail = %q, want empty", i, e.Detail)
		}
	}
	// Offsets: line i starts at i*len("line-NNN\n").
	for i, e := range linesGot {
		want := int64(i * 9)
		if e.Offset != want {
			t.Fatalf("line %d Offset = %d, want %d", i, e.Offset, want)
		}
	}
	assertMonotonic(t, evs)
	if evs[0].Seq != 1 {
		t.Fatalf("first Seq = %d, want 1", evs[0].Seq)
	}
	if evs[len(evs)-1].Seq != N+1 {
		t.Fatalf("last Seq = %d, want %d", evs[len(evs)-1].Seq, N+1)
	}

	// Partial trailing line: held back until the newline arrives.
	writeRaw(t, path, "partial")
	expectNoEvent(t, f, 5*testPoll)
	writeRaw(t, path, "-done\n")
	ev := readEvents(t, f, 1)[0]
	if ev.Kind != KindLine || ev.Text != "partial-done" {
		t.Fatalf("event = %+v, want KindLine %q", ev, "partial-done")
	}
	if ev.Offset != int64(N*9) {
		t.Fatalf("Offset = %d, want %d", ev.Offset, N*9)
	}
}

// TestPOC09_AppendDetectionAndLargeBurst: lines appended after the initial
// read are delivered within a few poll intervals; a 10k-line append is
// delivered complete and in order. The buffer is sized for the burst so the
// single-threaded test consumer does not exercise the drop policy, which has
// its own test.
func TestPOC09_AppendDetectionAndLargeBurst(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	writeLines(t, path, "seed")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll, Buffer: 1 << 16})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 2) // opened + seed

	// Single append is noticed without a reopen.
	started := time.Now()
	writeLines(t, path, "after-append")
	ev := readEvents(t, f, 1)[0]
	if ev.Kind != KindLine || ev.Text != "after-append" {
		t.Fatalf("event = %+v, want KindLine after-append", ev)
	}
	if took := time.Since(started); took > 20*testPoll {
		t.Fatalf("append detected after %v, want within %v", took, 20*testPoll)
	}

	// Large append.
	const N = 10000
	lines := make([]string, N)
	for i := range lines {
		lines[i] = fmt.Sprintf("burst-%05d", i)
	}
	writeLines(t, path, lines...)
	got := linesOf(readEvents(t, f, N))
	if len(got) != N {
		t.Fatalf("got %d lines, want %d", len(got), N)
	}
	for i, e := range got {
		if e.Text != lines[i] {
			t.Fatalf("burst line %d = %q, want %q", i, e.Text, lines[i])
		}
		if i > 0 && e.Offset <= got[i-1].Offset {
			t.Fatalf("offsets not increasing at %d: %d then %d", i, got[i-1].Offset, e.Offset)
		}
	}
	assertMonotonic(t, got)
}

// TestPOC09_Rotation: when the path is renamed away and recreated, the
// follower drains the old file, emits KindRotated (Detail "old→new") and reads
// the new file from the start: no duplicates, no gap.
func TestPOC09_Rotation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "old-1", "old-2", "old-3")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 4) // opened + 3 lines
	oldID := f.Checkpoint().Identity
	if oldID == "" {
		t.Fatal("checkpoint has empty identity")
	}

	// Rotate: the writer may still append to the renamed file briefly.
	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path+".1", "old-4-late")
	writeLines(t, path, "new-1", "new-2", "new-3")

	got := readEvents(t, f, 5) // drained old line, rotated, 3 lines of the new file
	if got[0].Kind != KindLine || got[0].Text != "old-4-late" {
		t.Fatalf("first event after rotation = %+v, want drained KindLine old-4-late", got[0])
	}
	rot := got[1]
	if rot.Kind != KindRotated {
		t.Fatalf("second event = %+v, want KindRotated", rot)
	}
	newID := f.Checkpoint().Identity
	if rot.Detail != oldID+"→"+newID || newID == oldID {
		t.Fatalf("Rotated Detail = %q, want %q", rot.Detail, oldID+"→"+newID)
	}
	want := []string{"new-1", "new-2", "new-3"}
	if got := texts(linesOf(got[2:])); len(got) != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("new file lines = %v, want %v", got, want)
	}
	for i, e := range linesOf(got[2:]) {
		if e.Offset != int64(i*6) {
			t.Fatalf("new file line %d Offset = %d, want %d", i, e.Offset, i*6)
		}
	}
	assertMonotonic(t, got)
	expectNoEvent(t, f, 5*testPoll)
}

// TestPOC09_Truncation: when the file shrinks below the read offset the
// follower emits KindTruncated (Offset = the offset it was at) and re-reads
// the new content from byte 0.
func TestPOC09_Truncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "t-1", "t-2", "t-3", "t-4", "t-5")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	first := readEvents(t, f, 6) // opened + 5 lines
	if got := texts(linesOf(first)); len(got) != 5 || strings.Join(got, ",") != "t-1,t-2,t-3,t-4,t-5" {
		t.Fatalf("initial lines = %v", got)
	}

	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, "u-1", "u-2", "u-3")

	got := readEvents(t, f, 4)
	if got[0].Kind != KindTruncated {
		t.Fatalf("first event after truncation = %+v, want KindTruncated", got[0])
	}
	if got[0].Offset != 20 {
		t.Fatalf("Truncated Offset = %d, want 20 (offset before truncation)", got[0].Offset)
	}
	want := []string{"u-1", "u-2", "u-3"}
	if got := texts(linesOf(got[1:])); len(got) != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("lines after truncation = %v, want %v", got, want)
	}
	for i, e := range linesOf(got[1:]) {
		if e.Offset != int64(i*4) {
			t.Fatalf("line %d after truncation Offset = %d, want %d", i, e.Offset, i*4)
		}
	}
	assertMonotonic(t, got)
	expectNoEvent(t, f, 5*testPoll)
}

// TestPOC09_ResumeContinuesFromCheckpoint: a follower resumed with a
// checkpoint of the unchanged file seeks to the checkpoint offset and emits
// only the remaining lines, after KindResumed, with Seq continuing from the
// checkpoint.
func TestPOC09_ResumeContinuesFromCheckpoint(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "r-1", "r-2", "r-3", "r-4", "r-5", "r-6")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	readEvents(t, f, 7) // opened + 6 lines
	cp := f.Checkpoint()
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if cp.Offset != 24 {
		t.Fatalf("checkpoint Offset = %d, want 24", cp.Offset)
	}

	writeLines(t, path, "r-7", "r-8")
	g, err := Resume(context.Background(), cp, Options{PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = g.Close() }()
	got := readEvents(t, g, 3)
	if got[0].Kind != KindResumed || got[0].Offset != 24 {
		t.Fatalf("first event = %+v, want KindResumed at offset 24", got[0])
	}
	if got[0].Seq != cp.Seq+1 {
		t.Fatalf("Resumed Seq = %d, want %d (continuing the checkpoint)", got[0].Seq, cp.Seq+1)
	}
	want := []string{"r-7", "r-8"}
	if got := texts(linesOf(got[1:])); len(got) != 2 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("resumed lines = %v, want %v", got, want)
	}
	for i, e := range linesOf(got[1:]) {
		if e.Offset != int64(24+i*4) {
			t.Fatalf("resumed line %d Offset = %d, want %d", i, e.Offset, 24+i*4)
		}
	}
	assertMonotonic(t, got)
	expectNoEvent(t, g, 5*testPoll)
}

// TestPOC09_ResumeAfterRotationRestartsFromHead: when the checkpoint's file
// is no longer at the path, Resume reads the current file from the start and
// says so with KindReopened.
func TestPOC09_ResumeAfterRotationRestartsFromHead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "s-1", "s-2")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	readEvents(t, f, 3)
	cp := f.Checkpoint()
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, "s-1", "s-2", "s-3")
	g, err := Resume(context.Background(), cp, Options{PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = g.Close() }()
	got := readEvents(t, g, 4)
	if got[0].Kind != KindReopened {
		t.Fatalf("first event = %+v, want KindReopened", got[0])
	}
	want := []string{"s-1", "s-2", "s-3"}
	if got := texts(linesOf(got)); len(got) != 3 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("lines after reopen = %v, want %v", got, want)
	}
	for i, e := range linesOf(got) {
		if e.Offset != int64(i*4) {
			t.Fatalf("reopened line %d Offset = %d, want %d", i, e.Offset, i*4)
		}
	}
	assertMonotonic(t, got)
}

// TestPOC09_ResumeOnMissingFileReopensFromHead: the checkpoint's path does
// not exist yet; when the file appears it is read from the start after
// KindReopened.
func TestPOC09_ResumeOnMissingFileReopensFromHead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	cp := Checkpoint{Path: path, Identity: "stale:identity", Offset: 12, Seq: 7}
	g, err := Resume(context.Background(), cp, Options{PollInterval: testPoll, RetryOpen: 2 * time.Second})
	if err != nil {
		t.Fatalf("Resume: %v", err)
	}
	defer func() { _ = g.Close() }()
	expectNoEvent(t, g, 3*testPoll)
	writeLines(t, path, "m-1", "m-2")
	got := readEvents(t, g, 3)
	if got[0].Kind != KindReopened {
		t.Fatalf("first event = %+v, want KindReopened", got[0])
	}
	want := []string{"m-1", "m-2"}
	if got := texts(linesOf(got)); len(got) != 2 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("lines after reopen = %v, want %v", got, want)
	}
	for i, e := range linesOf(got) {
		if e.Offset != int64(i*4) {
			t.Fatalf("reopened line %d Offset = %d, want %d", i, e.Offset, i*4)
		}
	}
}

// TestPOC09_MissingFileGivesUp: Follow returns immediately for a missing
// file; once the RetryOpen budget is spent a KindLost event with Detail
// "open_failed" is emitted and the Events channel is closed.
func TestPOC09_MissingFileGivesUp(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing.log")
	start := time.Now()
	f, err := Follow(context.Background(), path, Options{PollInterval: 10 * time.Millisecond, RetryOpen: 300 * time.Millisecond})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("Follow blocked for %v on a missing file", elapsed)
	}
	evt, ok := <-f.Events()
	if !ok {
		t.Fatal("Events closed without KindLost")
	}
	if evt.Kind != KindLost || evt.Detail != "open_failed" {
		t.Fatalf("event = %+v, want KindLost open_failed", evt)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("KindLost after %v, want within ~1s", elapsed)
	}
	if _, ok := <-f.Events(); ok {
		t.Fatal("Events still open after KindLost")
	}
	if err := f.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

// TestPOC09_LineLongerThanMaxLineBytesIsCut: a line longer than MaxLineBytes
// is cut to exactly MaxLineBytes bytes and reported with Detail
// "line_truncated"; the following line is unaffected. An over-long line
// without a newline is held back like any partial line.
func TestPOC09_LineLongerThanMaxLineBytesIsCut(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	const max = 16
	long := strings.Repeat("x", 40)
	writeRaw(t, path, long+"\nnext\n")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, MaxLineBytes: max, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	got := readEvents(t, f, 3)
	first, second := got[1], got[2]
	if first.Kind != KindLine || len(first.Text) != max || first.Text != long[:max] || first.Detail != "line_truncated" || first.Offset != 0 {
		t.Fatalf("cut line = %+v (len %d), want %d bytes with line_truncated", first, len(first.Text), max)
	}
	if second.Kind != KindLine || second.Text != "next" || second.Detail != "" || second.Offset != int64(len(long)+1) {
		t.Fatalf("line after the cut one = %+v", second)
	}

	writeRaw(t, path, long)
	expectNoEvent(t, f, 5*testPoll)
	writeRaw(t, path, "\n")
	third := readEvents(t, f, 1)[0]
	if third.Kind != KindLine || len(third.Text) != max || third.Detail != "line_truncated" || third.Offset != int64(len(long)+1+5) {
		t.Fatalf("held-back cut line = %+v", third)
	}
	assertMonotonic(t, got)
}

// parseDropped extracts N from a KindGap Detail of the form "dropped=N".
func parseDropped(t *testing.T, e Event) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimPrefix(e.Detail, "dropped="))
	if err != nil || n <= 0 {
		t.Fatalf("KindGap Detail = %q, want dropped=N with N > 0", e.Detail)
	}
	return n
}

// TestPOC09_SlowConsumerDropsOldestAndReportsGaps: with a consumer that
// sleeps while 100k lines are written, the follower never blocks the
// producer and never buffers unboundedly: it drops the oldest pending
// events, reports them in KindGap events and Dropped() so that delivered +
// dropped == lines written, and every Seq is used exactly once.
func TestPOC09_SlowConsumerDropsOldestAndReportsGaps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	writeRaw(t, path, "")
	const total = 100000
	const buffer = 16
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: time.Millisecond, Buffer: buffer})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	if cap(f.Events()) != buffer {
		t.Fatalf("Events capacity = %d, want %d", cap(f.Events()), buffer)
	}

	written := make(chan struct{})
	go func() {
		defer close(written)
		w, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = w.Close() }()
		for i := 0; i < total; i++ {
			if _, err := fmt.Fprintf(w, "line-%06d\n", i); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	time.Sleep(time.Second) // the consumer is busy while the producer races ahead
	<-written

	delivered, gaps, opened := 0, 0, 0 // opened counts a KindOpened that reached the consumer
	var gapSum int
	var lastSeq uint64
	lastOffset := int64(-1)
	deadline := time.After(10 * time.Second)
	for delivered+gapSum < total {
		select {
		case e, ok := <-f.Events():
			if !ok {
				t.Fatalf("Events closed after %d delivered, %d reported dropped", delivered, gapSum)
			}
			switch e.Kind {
			case KindLine:
				delivered++
				if e.Offset <= lastOffset {
					t.Fatalf("line offset %d not after %d", e.Offset, lastOffset)
				}
				lastOffset = e.Offset
			case KindOpened:
				opened++
			case KindGap:
				n := parseDropped(t, e)
				gaps++
				gapSum += n
			}
			if e.Seq <= lastSeq {
				t.Fatalf("Seq %d not increasing after %d", e.Seq, lastSeq)
			}
			lastSeq = e.Seq
		case <-deadline:
			t.Fatalf("timed out: delivered %d, reported dropped %d of %d", delivered, gapSum, total)
		}
	}
	// Let the follower report any gap still waiting for room, then drain
	// whatever else is pending so the totals are compared at quiescence.
	time.Sleep(20 * time.Millisecond)
	for {
		select {
		case e := <-f.Events():
			if e.Kind == KindGap {
				gaps++
				gapSum += parseDropped(t, e)
			}
		default:
			goto settled
		}
	}
settled:
	if f.Dropped() == 0 {
		t.Fatal("no events dropped with a 16-slot buffer and a sleeping consumer")
	}
	// The single KindOpened event may itself have been dropped; every line
	// event is either delivered or dropped, never both.
	if got := delivered + int(f.Dropped()); got != total+1-opened {
		t.Fatalf("delivered %d + dropped %d = %d, want %d (100000 lines + KindOpened)", delivered, f.Dropped(), got, total+1-opened)
	}
	if gapSum != int(f.Dropped()) {
		t.Fatalf("KindGap events report %d dropped, Dropped() = %d", gapSum, f.Dropped())
	}
	if gaps == 0 {
		t.Fatal("no KindGap event delivered although events were dropped")
	}
	// Every delivered event and every dropped event consumed one Seq; a
	// KindGap report that was itself displaced consumed one more.
	if events := delivered + gaps + int(f.Dropped()); lastSeq < uint64(events) {
		t.Fatalf("last Seq = %d, below %d delivered+dropped events (Seqs reused?)", lastSeq, events)
	}
}

// drainPending consumes everything currently queued without blocking and
// returns the lines and the number of KindGap events.
func drainPending(f *Follower) (lines []Event, gaps int) {
	for {
		select {
		case e := <-f.Events():
			switch e.Kind {
			case KindLine:
				lines = append(lines, e)
			case KindGap:
				gaps++
			}
		default:
			return lines, gaps
		}
	}
}

// TestPOC09_PauseHoldsEventsUntilResume: while paused the follower reads
// nothing and Checkpoint stays where it was; after Resume the lines written
// in the meantime arrive in order. When more lines than the buffer holds were
// written, the overflow surfaces as KindGap instead of unbounded memory.
func TestPOC09_PauseHoldsEventsUntilResume(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "p-1")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 2)

	f.Pause()
	for i := 2; i <= 51; i++ {
		writeLines(t, path, fmt.Sprintf("p-%d", i))
	}
	expectNoEvent(t, f, 5*testPoll)
	if cp := f.Checkpoint(); cp.Offset != 4 {
		t.Fatalf("Checkpoint moved while paused: %+v", cp)
	}
	f.Resume()
	got := readEvents(t, f, 50)
	if len(got) != 50 || got[0].Text != "p-2" || got[49].Text != "p-51" {
		t.Fatalf("lines after Resume = %d (%q..%q), want 50 p-2..p-51", len(got), got[0].Text, got[49].Text)
	}
	want := int64(4) // p-1 occupied the first 4 bytes
	for i, e := range got {
		if e.Offset != want {
			t.Fatalf("line %d (%q) Offset = %d, want %d", i, e.Text, e.Offset, want)
		}
		want += int64(len(e.Text) + 1)
	}
	assertMonotonic(t, got)
	if f.Dropped() != 0 {
		t.Fatalf("Dropped = %d, want 0", f.Dropped())
	}
	_ = f.Close()

	// Overflow while paused: the 16-slot buffer cannot hold 1000 lines.
	path2 := filepath.Join(dir, "overflow.log")
	writeLines(t, path2, "q-1")
	g, err := Follow(context.Background(), path2, Options{StartAt: StartHead, PollInterval: time.Millisecond, Buffer: 16})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = g.Close() }()
	first := readEvents(t, g, 2)
	if first[0].Kind != KindOpened || first[1].Text != "q-1" {
		t.Fatalf("initial events = %+v, want opened + q-1", first)
	}
	g.Pause()
	const written = 999 // q-2..q-1000
	for i := 2; i <= written+1; i++ {
		writeLines(t, path2, fmt.Sprintf("q-%d", i))
	}
	g.Resume()
	time.Sleep(50 * time.Millisecond)
	lines, gaps := drainPending(g)
	if g.Dropped() == 0 || gaps == 0 {
		t.Fatalf("overflow not reported: Dropped=%d gaps=%d", g.Dropped(), gaps)
	}
	if got := len(lines) + int(g.Dropped()); got != written {
		t.Fatalf("delivered %d + dropped %d = %d, want %d lines", len(lines), g.Dropped(), got, written)
	}
}

// goroutineSettles waits for the goroutine count to return to baseline.
func goroutineSettles(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > baseline {
		if time.Now().After(deadline) {
			t.Fatalf("goroutines: %d running, baseline %d (leaked follower goroutines?)", runtime.NumGoroutine(), baseline)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestPOC09_CloseIsIdempotentAndLeaksNoGoroutines: Close can be called any
// number of times, cancelling the context stops the follower too, and the
// follower goroutine always exits.
func TestPOC09_CloseIsIdempotentAndLeaksNoGoroutines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "x-1")
	goroutineSettles(t, runtime.NumGoroutine())
	baseline := runtime.NumGoroutine()

	for i := 0; i < 20; i++ {
		f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: time.Millisecond})
		if err != nil {
			t.Fatalf("Follow: %v", err)
		}
		readEvents(t, f, 2)
		for j := 0; j < 2; j++ {
			if err := f.Close(); err != nil {
				t.Fatalf("Close #%d: %v", j, err)
			}
		}
	}
	goroutineSettles(t, baseline)

	// A follower that gave up on a missing file has nothing left to close.
	lost, err := Follow(context.Background(), filepath.Join(dir, "none.log"), Options{PollInterval: 5 * time.Millisecond, RetryOpen: 20 * time.Millisecond})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	if e, ok := <-lost.Events(); !ok || e.Kind != KindLost {
		t.Fatalf("event = %+v, want KindLost", e)
	}
	if err := lost.Close(); err != nil {
		t.Fatalf("Close after KindLost: %v", err)
	}

	// Cancelling the context stops the follower and closes Events.
	ctx, cancel := context.WithCancel(context.Background())
	f, err := Follow(ctx, path, Options{PollInterval: time.Millisecond})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	readEvents(t, f, 1)
	cancel()
	select {
	case _, ok := <-f.Events():
		if ok {
			t.Fatal("event after context cancel")
		}
	case <-time.After(time.Second):
		t.Fatal("Events not closed after context cancel")
	}
	goroutineSettles(t, baseline)
}

// flakySource wraps a Source and fails a configurable number of Stat and
// Read calls with a transient I/O error.
type flakySource struct {
	Source
	statFailures atomic.Int32
	readFailures atomic.Int32
}

func (s *flakySource) Stat() (FileInfo, error) {
	if s.statFailures.Add(-1) >= 0 {
		return FileInfo{}, errors.New("simulated stat failure")
	}
	return s.Source.Stat()
}

func (s *flakySource) Open() (io.ReadCloser, error) {
	r, err := s.Source.Open()
	if err != nil {
		return nil, err
	}
	return flakyReader{ReadCloser: r, failures: &s.readFailures}, nil
}

type flakyReader struct {
	io.ReadCloser
	failures *atomic.Int32
}

func (r flakyReader) Read(p []byte) (int, error) {
	if r.failures.Add(-1) >= 0 {
		return 0, errors.New("simulated read failure")
	}
	return r.ReadCloser.Read(p)
}

// TestPOC09_ReconnectsAfterTransientErrors: a read or stat failure closes
// the handle and is retried with backoff; when the file is readable again a
// KindReopened naming the failure code is emitted and reading continues at
// the last complete line, so lines written meanwhile are not lost.
func TestPOC09_ReconnectsAfterTransientErrors(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	writeLines(t, path, "c-1", "c-2")
	src := &flakySource{Source: LocalSource(path)}
	f, err := start(context.Background(), Checkpoint{Path: path}, Options{StartAt: StartHead, PollInterval: testPoll}, src, false)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 3)

	src.readFailures.Store(1)
	writeLines(t, path, "c-3", "c-4")
	got := readEvents(t, f, 3)
	if got[0].Kind != KindReopened || got[0].Detail != "read_failed" || got[0].Offset != 8 {
		t.Fatalf("first event after read failure = %+v, want KindReopened read_failed at 8", got[0])
	}
	if lines := texts(linesOf(got)); strings.Join(lines, ",") != "c-3,c-4" {
		t.Fatalf("lines after reconnect = %v, want c-3,c-4", lines)
	}

	src.statFailures.Store(1)
	writeLines(t, path, "c-5")
	got = readEvents(t, f, 2)
	if got[0].Kind != KindReopened || got[0].Detail != "stat_failed" || got[0].Offset != 16 {
		t.Fatalf("first event after stat failure = %+v, want KindReopened stat_failed at 16", got[0])
	}
	if got[1].Kind != KindLine || got[1].Text != "c-5" {
		t.Fatalf("line after reconnect = %+v, want c-5", got[1])
	}
	if f.Dropped() != 0 {
		t.Fatalf("Dropped = %d, want 0", f.Dropped())
	}
	assertMonotonic(t, got)
}

// TestPOC09_RotationObservedWhilePathMissing: when the follower polls between
// the rename and the recreation, the path does not exist for a while. The old
// file is still drained, nothing is lost, and the recreated file is read from
// the start after KindRotated.
func TestPOC09_RotationObservedWhilePathMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "g-1", "g-2")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 3)
	oldID := f.Checkpoint().Identity

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, f, 5*testPoll) // polls see a missing path; no event, no exit
	if cp := f.Checkpoint(); cp.Identity != oldID {
		t.Fatalf("identity changed while path missing: %+v", cp)
	}
	writeLines(t, path+".1", "g-3-late")
	writeLines(t, path, "h-1", "h-2")

	got := readEvents(t, f, 4)
	if got[0].Kind != KindLine || got[0].Text != "g-3-late" {
		t.Fatalf("first event = %+v, want drained g-3-late", got[0])
	}
	if got[1].Kind != KindRotated || got[1].Detail != oldID+"→"+f.Checkpoint().Identity {
		t.Fatalf("second event = %+v, want KindRotated %q", got[1], oldID+"→"+f.Checkpoint().Identity)
	}
	if lines := texts(linesOf(got[2:])); strings.Join(lines, ",") != "h-1,h-2" {
		t.Fatalf("new file lines = %v, want h-1,h-2", lines)
	}
	assertMonotonic(t, got)
}

// TestPOC09_PartialLineFlushedOnRotationAndTruncation: a trailing fragment
// without a newline is held back while the file only grows, and is emitted
// as KindLine with Detail "partial_no_newline" when the file is rotated or
// truncated.
func TestPOC09_PartialLineFlushedOnRotationAndTruncation(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeRaw(t, path, "complete\nhalf")
	f, err := Follow(context.Background(), path, Options{StartAt: StartHead, PollInterval: testPoll})
	if err != nil {
		t.Fatalf("Follow: %v", err)
	}
	defer func() { _ = f.Close() }()
	readEvents(t, f, 2) // opened + complete
	expectNoEvent(t, f, 5*testPoll)
	if cp := f.Checkpoint(); cp.Offset != 9 {
		t.Fatalf("Checkpoint Offset = %d, want 9 (partial line not consumed)", cp.Offset)
	}

	if err := os.Rename(path, path+".1"); err != nil {
		t.Fatal(err)
	}
	writeLines(t, path, "fresh")
	got := readEvents(t, f, 3)
	if got[0].Kind != KindLine || got[0].Text != "half" || got[0].Detail != "partial_no_newline" || got[0].Offset != 9 {
		t.Fatalf("flushed partial = %+v, want KindLine half partial_no_newline at 9", got[0])
	}
	if got[1].Kind != KindRotated {
		t.Fatalf("second event = %+v, want KindRotated", got[1])
	}
	if got[2].Kind != KindLine || got[2].Text != "fresh" || got[2].Offset != 0 {
		t.Fatalf("third event = %+v, want fresh at 0", got[2])
	}

	writeRaw(t, path, "tail") // no newline, then the file is truncated
	expectNoEvent(t, f, 3*testPoll)
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	got = readEvents(t, f, 2)
	if got[0].Kind != KindLine || got[0].Text != "tail" || got[0].Detail != "partial_no_newline" {
		t.Fatalf("flushed partial = %+v, want KindLine tail partial_no_newline", got[0])
	}
	if got[1].Kind != KindTruncated {
		t.Fatalf("second event = %+v, want KindTruncated", got[1])
	}
}

// midFailSource wraps LocalSource; its first Open returns a reader that fails
// after delivering the data available at that moment, simulating a read
// error in the middle of a line (the rest of the line has not been written
// yet).
type midFailSource struct {
	Source
	failOnce bool
}

type failingReader struct {
	io.Reader
	fail bool
}

func (r *failingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err == io.EOF && r.fail {
		r.fail = false
		return n, errors.New("simulated read failure")
	}
	return n, err
}

func (r *failingReader) Close() error { return nil }

func (s *midFailSource) Open() (io.ReadCloser, error) {
	rc, err := s.Source.Open()
	if err != nil {
		return nil, err
	}
	if s.failOnce {
		s.failOnce = false
		return &failingReader{Reader: rc, fail: true}, nil
	}
	return rc, nil
}

// A read failure in the middle of a line must not lose the fragment: the
// checkpoint stays at the start of the unfinished line, so the reopen reads
// the line again and emits it exactly once.
func TestPartialLineSurvivesReadFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.log")
	writeLines(t, path, "complete")
	if err := os.WriteFile(path, []byte("complete\nfrag"), 0600); err != nil {
		t.Fatal(err)
	}
	src := &midFailSource{Source: LocalSource(path), failOnce: true}
	f, err := start(context.Background(), Checkpoint{Path: path}, Options{StartAt: StartHead, PollInterval: testPoll, RetryOpen: 20 * time.Millisecond}, src, false)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = f.Close() }()

	got := readEvents(t, f, 2) // opened + "complete"
	if got[0].Kind != KindOpened || got[1].Text != "complete" {
		t.Fatalf("initial events = %+v", got)
	}
	if cp := f.Checkpoint(); cp.Offset != 9 {
		t.Fatalf("checkpoint offset = %d, want 9 (start of the unfinished line)", cp.Offset)
	}

	// The writer finishes the line while the reader recovers.
	if err := os.WriteFile(path, []byte("complete\nfragment\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rest := readEvents(t, f, 2)
	var lines []string
	for _, e := range rest {
		if e.Kind == KindLine {
			lines = append(lines, e.Text)
		}
	}
	if strings.Join(lines, ",") != "fragment" {
		t.Fatalf("lines after recovery = %v, want exactly [fragment]", lines)
	}
	assertMonotonic(t, append(got, rest...))
	expectNoEvent(t, f, 5*testPoll)
}
