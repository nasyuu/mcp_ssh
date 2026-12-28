package task

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeExec is a controllable Executor. Every Exec call blocks until the
// test supplies a receipt with Complete, or until ctx is cancelled, in
// which case it returns onCancel (default: an unknown outcome).
type fakeExec struct {
	backend     Backend
	onCancel    *Result       // returned when ctx is cancelled (default: unknown outcome)
	auto        *Result       // when set, every Exec returns it at once
	onInterrupt *Result       // when set, Interrupt delivers it as the receipt
	hold        time.Duration // when > 0, Exec sleeps before returning

	mu         sync.Mutex
	calls      []ID
	receipts   map[ID]chan Result
	interrupts []fakeInterrupt
	confirm    map[ID]bool
	cur, peak  int
}

type fakeInterrupt struct {
	id   ID
	mode string
}

func newFakeExec() *fakeExec {
	return &fakeExec{
		backend:  BackendExec,
		receipts: make(map[ID]chan Result),
		confirm:  make(map[ID]bool),
	}
}

// Exec implements Executor.
func (f *fakeExec) Exec(ctx context.Context, _ Spec) (Result, error) {
	id, ok := IDFromContext(ctx)
	if !ok {
		return Result{Error: errNoID}, nil
	}
	f.mu.Lock()
	f.calls = append(f.calls, id)
	f.cur++
	f.peak = max(f.peak, f.cur)
	ch, ok := f.receipts[id]
	if !ok {
		ch = make(chan Result, 1)
		f.receipts[id] = ch
	}
	f.mu.Unlock()

	var res Result
	if f.auto != nil {
		res = *f.auto
	} else {
		select {
		case res = <-ch:
		case <-ctx.Done():
			if f.onCancel != nil {
				res = *f.onCancel
			} else {
				res = Result{Unknown: true, Error: ctx.Err()}
			}
		}
	}
	if f.hold > 0 {
		time.Sleep(f.hold)
	}
	f.mu.Lock()
	f.cur--
	f.mu.Unlock()
	return res, res.Error
}

var errNoID = &simpleError{"fake: ctx carries no task id"}

type simpleError struct{ msg string }

func (e *simpleError) Error() string { return e.msg }

// Interrupt implements Executor and records the request.
func (f *fakeExec) Interrupt(id ID, mode string) (bool, error) {
	f.mu.Lock()
	f.interrupts = append(f.interrupts, fakeInterrupt{id, mode})
	ch := f.receipts[id]
	confirmed := f.confirm[id] && ch != nil
	res := f.onInterrupt
	f.mu.Unlock()
	if res != nil {
		ch <- *res
	}
	return confirmed, nil
}

// Backend implements Executor.
func (f *fakeExec) Backend() Backend { return f.backend }

// Complete delivers the receipt for id and unblocks its Exec call.
func (f *fakeExec) Complete(id ID, res Result) {
	f.mu.Lock()
	ch, ok := f.receipts[id]
	if !ok {
		ch = make(chan Result, 1)
		f.receipts[id] = ch
	}
	f.mu.Unlock()
	ch <- res
}

// ConfirmInterrupt sets whether Interrupt confirms the stop of id.
func (f *fakeExec) ConfirmInterrupt(id ID, confirmed bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirm[id] = confirmed
}

// WaitStarted blocks until id's Exec call has begun (5s deadline).
func (f *fakeExec) WaitStarted(id ID) bool {
	return f.waitDone(func() bool { return f.CallsFor(id) > 0 })
}

// WaitCalls blocks until at least n Exec calls have begun (5s deadline).
func (f *fakeExec) WaitCalls(n int) bool {
	return f.waitDone(func() bool { return len(f.Calls()) >= n })
}

func (f *fakeExec) waitDone(cond func() bool) bool {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(time.Millisecond)
	}
	return false
}

// Calls returns the ids that entered Exec, in order.
func (f *fakeExec) Calls() []ID {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ID(nil), f.calls...)
}

// Peak returns the highest number of concurrent Exec calls.
func (f *fakeExec) Peak() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.peak
}

// Interrupts returns the recorded Interrupt calls.
func (f *fakeExec) Interrupts() []fakeInterrupt {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeInterrupt(nil), f.interrupts...)
}

// CallsFor returns how many Exec calls carried the given id.
func (f *fakeExec) CallsFor(id ID) int {
	n := 0
	for _, c := range f.Calls() {
		if c == id {
			n++
		}
	}
	return n
}

// eventRecorder collects the events published through Options.Events.
type eventRecorder struct {
	mu     sync.Mutex
	events []recordedEvent
}

type recordedEvent struct {
	kind   string
	taskID ID
	fields map[string]any
}

func (r *eventRecorder) Publish(kind string, taskID ID, fields map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, recordedEvent{kind, taskID, fields})
}

// Kinds returns the kinds in publication order.
func (r *eventRecorder) Kinds() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.events))
	for _, ev := range r.events {
		out = append(out, ev.kind)
	}
	return out
}

// For returns the events of one task in publication order.
func (r *eventRecorder) For(id ID) []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []recordedEvent
	for _, ev := range r.events {
		if ev.taskID == id {
			out = append(out, ev)
		}
	}
	return out
}

// All returns every recorded event.
func (r *eventRecorder) All() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedEvent(nil), r.events...)
}

// multiExec accepts every backend, like the application's router.
type multiExec struct {
	*fakeExec
}

func (m *multiExec) Backend() Backend { return BackendMulti }

func TestMultiBackendExecutorAcceptsAnySpec(t *testing.T) {
	base := newFakeExec()
	eng, err := New(Options{Executor: &multiExec{fakeExec: base}})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []Backend{BackendExec, BackendShell, BackendTransfer} {
		if _, err := eng.Submit(context.Background(), Request{Spec: Spec{Backend: b, Command: "true", Target: "h"}, Approved: true, Client: "c"}); err != nil {
			t.Fatalf("backend %s rejected by multi executor: %v", b, err)
		}
	}
}
