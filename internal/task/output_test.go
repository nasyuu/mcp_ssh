package task

import (
	"context"
	"errors"
	"io"
	"runtime"
	"strings"
	"testing"
	"time"
)

// streamExec is an Executor that is also a Streamer: it writes the lines
// to the engine's ring while running and finishes with a receipt.
type streamExec struct {
	fakeExec
	lines []string
	gap   time.Duration
}

func (s *streamExec) ExecStream(ctx context.Context, _ Spec, out io.Writer) (Result, error) {
	id, _ := IDFromContext(ctx)
	s.mu.Lock()
	s.calls = append(s.calls, id)
	ch, ok := s.receipts[id]
	if !ok {
		ch = make(chan Result, 1)
		s.receipts[id] = ch
	}
	s.mu.Unlock()
	for _, line := range s.lines {
		if _, err := io.WriteString(out, line+"\n"); err != nil {
			return Result{Error: err}, err
		}
		if s.gap > 0 {
			time.Sleep(s.gap)
		}
	}
	res := <-ch
	return res, res.Error
}

func TestStreamingOutputIsVisibleWhileRunning(t *testing.T) {
	fx := &streamExec{fakeExec: *newFakeExec(), lines: []string{"one", "two", "three"}}
	e, _ := newTestEngine(t, fx, nil)

	task := mustSubmit(t, e, approved(shellSpec("stream")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	if !fx.waitDone(func() bool {
		v, _ := e.Output(task.ID, ViewSpec{Mode: ViewTail})
		return string(v.Bytes) == "one\ntwo\nthree\n"
	}) {
		t.Fatalf("streamed output not visible while running")
	}
	running, _ := e.Get(task.ID)
	if running.Status != StatusRunning || running.OutputBytes != 14 {
		t.Errorf("running task = %s/%d bytes, want running/14", running.Status, running.OutputBytes)
	}

	fx.Complete(task.ID, Result{ExitCode: intPtr(0), Output: []byte("ignored: already streamed\n")})
	done := waitStatus(t, e, task.ID, StatusSucceeded)
	if done.OutputBytes != 14 {
		t.Errorf("OutputBytes = %d, want 14 (Result.Output is not appended twice)", done.OutputBytes)
	}
	view, err := e.Output(task.ID, ViewSpec{Mode: ViewFull})
	if err != nil || string(view.Bytes) != "one\ntwo\nthree\n" || view.NextCursor != 14 {
		t.Errorf("full view = %q/%d/%v", view.Bytes, view.NextCursor, err)
	}
}

func TestEngineOutputViews(t *testing.T) {
	fx := newFakeExec()
	fx.auto = &Result{ExitCode: intPtr(0), Output: []byte("l1\nl2\nl3\n")}
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("x")))
	waitStatus(t, e, task.ID, StatusSucceeded)

	tests := []struct {
		name string
		spec ViewSpec
		want string
		next uint64
		trun bool
	}{
		{"full", ViewSpec{Mode: ViewFull}, "l1\nl2\nl3\n", 9, false},
		{"head 2", ViewSpec{Mode: ViewHead, Lines: 2}, "l1\nl2\n", 9, true},
		{"tail 1", ViewSpec{Mode: ViewTail, Lines: 1}, "l3\n", 9, true},
		{"range 2-0", ViewSpec{Mode: ViewRange, FromLine: 2}, "l2\nl3\n", 9, false},
		{"filter l[23]", ViewSpec{Mode: ViewFilter, Filter: "l[23]"}, "l2\nl3\n", 9, false},
		{"since 3", ViewSpec{Mode: ViewSince, Cursor: 3}, "l2\nl3\n", 9, false},
		{"reference", ViewSpec{Mode: ViewReference}, "", 9, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			view, err := e.Output(task.ID, tt.spec)
			if err != nil {
				t.Fatalf("Output: %v", err)
			}
			if string(view.Bytes) != tt.want || view.NextCursor != tt.next || view.Truncated != tt.trun {
				t.Errorf("view = %q next=%d truncated=%v, want %q/%d/%v", view.Bytes, view.NextCursor, view.Truncated, tt.want, tt.next, tt.trun)
			}
			if view.Total != 9 {
				t.Errorf("Total = %d, want 9", view.Total)
			}
		})
	}
	if _, err := e.Output("t-000000000000", ViewSpec{Mode: ViewFull}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Output of unknown task: err = %v, want ErrNotFound", err)
	}
	if _, err := e.Output(task.ID, ViewSpec{Mode: "telepathy"}); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("Output with unknown mode: err = %v, want ErrInvalidSpec", err)
	}
}

func TestOutputRingIsBounded(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, func(o *Options) { o.MaxOutputBytes = 16 })

	line := "0123456789\n" // 11 bytes
	out := strings.Repeat(line, 3)
	fx.auto = &Result{ExitCode: intPtr(0), Output: []byte(out)}
	task := mustSubmit(t, e, approved(shellSpec("x")))
	done := waitStatus(t, e, task.ID, StatusSucceeded)

	if done.OutputBytes != int64(len(out)) || !done.OutputTruncated {
		t.Errorf("bytes/truncated = %d/%v, want %d/true", done.OutputBytes, done.OutputTruncated, len(out))
	}
	view, err := e.Output(task.ID, ViewSpec{Mode: ViewFull})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if len(view.Bytes) > 16 || !view.Dropped || view.Total != int64(len(out)) {
		t.Errorf("view = %d bytes dropped=%v total=%d, want ≤16/true/%d", len(view.Bytes), view.Dropped, len(out), view.Total)
	}
	// The since cursor is absolute: a cursor inside the dropped range is
	// flagged, one at the first retained byte is not.
	first := uint64(len(out) - 16)
	since, _ := e.Output(task.ID, ViewSpec{Mode: ViewSince, Cursor: 11})
	if !since.Dropped {
		t.Errorf("since 11 = %q dropped=%v, want dropped", since.Bytes, since.Dropped)
	}
	since, _ = e.Output(task.ID, ViewSpec{Mode: ViewSince, Cursor: first})
	if since.Dropped || len(since.Bytes) != 16 {
		t.Errorf("since %d = %q dropped=%v, want all 16 retained bytes", first, since.Bytes, since.Dropped)
	}
}

func TestRunningViewCarriesNoCompletion(t *testing.T) {
	fx := newFakeExec()
	e, _ := newTestEngine(t, fx, nil)
	task := mustSubmit(t, e, approved(shellSpec("sleep")))
	if !fx.WaitStarted(task.ID) {
		t.Fatalf("task did not start")
	}
	view, err := e.Output(task.ID, ViewSpec{Mode: ViewTail})
	if err != nil {
		t.Fatalf("Output: %v", err)
	}
	if len(view.Bytes) != 0 || view.Truncated || view.Dropped {
		t.Errorf("view of a running task = %+v, want an empty non-terminal view", view)
	}
	// Views never invent progress: the view type has no status field, so
	// callers must read Get for the status.
	got, _ := e.Get(task.ID)
	if got.Status != StatusRunning {
		t.Errorf("status = %s, want running", got.Status)
	}
}

func TestNoGoroutineLeaks(t *testing.T) {
	fx := newFakeExec()
	fx.auto = &Result{ExitCode: intPtr(0)}
	baseline := settledGoroutines()

	e, _ := newTestEngine(t, fx, nil)
	for i := 0; i < 5; i++ {
		mustSubmit(t, e, approved(shellSpec("x")))
	}
	for _, task := range e.List(Filter{}) {
		waitStatus(t, e, task.ID, StatusSucceeded)
	}
	// A running task and a queued one, both ended by Shutdown.
	mustSubmit(t, e, approved(shellSpec("hold")))
	e.Shutdown(context.Background())

	after := settledGoroutines()
	if after > baseline+2 {
		t.Errorf("goroutines after Shutdown: %d, baseline %d", after, baseline)
	}
}

// settledGoroutines waits for the goroutine count to stop falling and
// returns it (best effort: the runtime may keep a few helper goroutines).
func settledGoroutines() int {
	last := runtime.NumGoroutine()
	for i := 0; i < 50; i++ {
		time.Sleep(20 * time.Millisecond)
		n := runtime.NumGoroutine()
		if n >= last {
			return last
		}
		last = n
	}
	return last
}
