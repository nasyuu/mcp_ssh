package event

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testTimeout = 5 * time.Second

// newClock returns a Now function whose values increase by one second per call.
func newClock() func() time.Time {
	var n atomic.Int64
	base := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time { return base.Add(time.Duration(n.Add(1)) * time.Second) }
}

// newBus returns a bus with the deterministic clock that is closed when the
// test ends. Unless the options name a logger, diagnostics are discarded so
// that the per-publish debug records do not flood the test output.
func newBus(t *testing.T, opt Options) *Bus {
	t.Helper()
	opt.Now = newClock()
	if opt.Logger == nil {
		opt.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	b := New(opt)
	t.Cleanup(func() { _ = b.Close() })
	return b
}

func testOrigin() Origin {
	return Origin{RequestID: "req-1", TargetID: "host-1", CorrelationID: "corr-1"}
}

// mustPublish publishes one event and fails the test if Publish does.
func mustPublish(t *testing.T, b *Bus, stream string, kind Kind, payload map[string]any) Event {
	t.Helper()
	e, err := b.Publish(context.Background(), stream, kind, testOrigin(), payload)
	if err != nil {
		t.Fatalf("Publish %s %s: %v", stream, kind, err)
	}
	return e
}

// receive reads exactly n events, failing on a closed channel or timeout.
func receive(t *testing.T, ch <-chan Event, n int) []Event {
	t.Helper()
	got := make([]Event, 0, n)
	deadline := time.After(testTimeout)
	for len(got) < n {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("Events closed after %d events, want %d", len(got), n)
			}
			got = append(got, e)
		case <-deadline:
			t.Fatalf("timeout waiting for %d events, got %d", n, len(got))
		}
	}
	return got
}

// receiveClosed reads until the channel closes and returns what was still
// delivered before that.
func receiveClosed(t *testing.T, ch <-chan Event) []Event {
	t.Helper()
	var got []Event
	deadline := time.After(testTimeout)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, e)
		case <-deadline:
			t.Fatalf("Events not closed within %v (%d trailing events)", testTimeout, len(got))
		}
	}
}

// expectNoEvent asserts that nothing is delivered within d.
func expectNoEvent(t *testing.T, ch <-chan Event, d time.Duration) {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatalf("Events closed unexpectedly")
		}
		t.Fatalf("unexpected event: %+v", e)
	case <-time.After(d):
	}
}

func seqsOf(evs []Event) []uint64 {
	out := make([]uint64, 0, len(evs))
	for _, e := range evs {
		if e.Kind != KindGap {
			out = append(out, e.Seq)
		}
	}
	return out
}

// checkAccounting verifies a subscription's bookkeeping for one stream: real
// events arrive strictly increasing, every gap describes a contiguous range
// that is disjoint from delivered events and other gaps, every seq from 1 to
// total is either delivered or reported dropped exactly once, and the gaps'
// counts sum to the subscription's Dropped counter. Overflow markers (Stream
// "") are ignored.
func checkAccounting(t *testing.T, evs []Event, stream string, total, dropped uint64) {
	t.Helper()
	seen := make([]bool, total+1)
	last := uint64(0)
	var reported uint64
	for i, e := range evs {
		if e.Kind == KindGap {
			if e.ID == "" {
				t.Fatalf("gap %d has no ID", i)
			}
			if e.Time.IsZero() {
				t.Fatalf("gap %d has no time", i)
			}
			if overflow, _ := e.Payload["overflow"].(bool); overflow {
				if e.Stream != "" || e.Seq != 0 {
					t.Fatalf("overflow marker carries stream %q seq %d, want none", e.Stream, e.Seq)
				}
				continue
			}
			if e.Stream != stream {
				t.Fatalf("gap %d describes stream %q, want %q", i, e.Stream, stream)
			}
			from, _ := e.Payload["from_seq"].(uint64)
			to, _ := e.Payload["to_seq"].(uint64)
			n, _ := e.Payload["dropped"].(uint64)
			if to < from || to-from+1 != n {
				t.Fatalf("gap %d range %d..%d does not match dropped=%d", i, from, to, n)
			}
			if e.Seq != to {
				t.Fatalf("gap %d Seq %d, want the last dropped seq %d", i, e.Seq, to)
			}
			for s := from; s <= to; s++ {
				if seen[s] {
					t.Fatalf("seq %d both delivered and reported dropped", s)
				}
				seen[s] = true
			}
			// The marker sits where its events were lost.
			for _, prev := range evs[:i] {
				if prev.Kind != KindGap && prev.Stream == stream && prev.Seq >= from {
					t.Fatalf("gap %d follows delivered seq %d from its own range %d..%d", i, prev.Seq, from, to)
				}
			}
			reported += n
			continue
		}
		if e.Stream != stream {
			t.Fatalf("event %d is for stream %q, want %q", i, e.Stream, stream)
		}
		if e.Seq <= last {
			t.Fatalf("seq %d after %d, want strictly increasing", e.Seq, last)
		}
		last = e.Seq
		if e.Seq > total {
			t.Fatalf("seq %d beyond total %d", e.Seq, total)
		}
		if seen[e.Seq] {
			t.Fatalf("seq %d delivered twice", e.Seq)
		}
		seen[e.Seq] = true
	}
	for s := uint64(1); s <= total; s++ {
		if !seen[s] {
			t.Fatalf("seq %d neither delivered nor reported dropped", s)
		}
	}
	if reported != dropped {
		t.Fatalf("gaps report %d dropped events, Dropped() is %d", reported, dropped)
	}
}

func TestKindConstants(t *testing.T) {
	tests := []struct {
		kind Kind
		want string
	}{
		{KindTaskStarted, "task.started"},
		{KindTaskProgress, "task.progress"},
		{KindTaskCompleted, "task.completed"},
		{KindTaskFailed, "task.failed"},
		{KindTaskCancelled, "task.cancelled"},
		{KindTaskUnknown, "task.unknown"},
		{KindSessionConnected, "session.connected"},
		{KindSessionDisconnected, "session.disconnected"},
		{KindSessionTakeover, "session.takeover"},
		{KindSessionReleased, "session.released"},
		{KindApprovalRequested, "approval.requested"},
		{KindApprovalApproved, "approval.approved"},
		{KindApprovalRejected, "approval.rejected"},
		{KindApprovalExpired, "approval.expired"},
		{KindApprovalRevoked, "approval.revoked"},
		{KindLogTriggered, "log.triggered"},
		{KindCaptureCompleted, "capture.completed"},
		{KindTransferProgress, "transfer.progress"},
		{KindTransferCompleted, "transfer.completed"},
		{KindTransferFailed, "transfer.failed"},
		{KindGap, "gap"},
	}
	for _, tt := range tests {
		if string(tt.kind) != tt.want {
			t.Errorf("kind %q, want %q", string(tt.kind), tt.want)
		}
	}
}

func TestTerminal(t *testing.T) {
	terminal := []Kind{
		KindTaskCompleted, KindTaskFailed, KindTaskCancelled, KindTaskUnknown,
		KindApprovalApproved, KindApprovalRejected, KindApprovalExpired, KindApprovalRevoked,
		KindCaptureCompleted, KindTransferCompleted, KindTransferFailed,
	}
	for _, k := range terminal {
		if !Terminal(k) {
			t.Errorf("Terminal(%s) = false, want true", k)
		}
	}
	other := []Kind{
		KindTaskStarted, KindTaskProgress,
		KindSessionConnected, KindSessionDisconnected, KindSessionTakeover, KindSessionReleased,
		KindApprovalRequested, KindLogTriggered, KindTransferProgress, KindGap,
		Kind("custom.thing"), Kind(""),
	}
	for _, k := range other {
		if Terminal(k) {
			t.Errorf("Terminal(%s) = true, want false", k)
		}
	}
	// The last two entries are probe kinds that are not defined constants, so
	// the defined kinds covered by both lists number two fewer.
	if got := len(terminal) + len(other) - 2; got != 21 {
		t.Fatalf("kind lists cover %d defined kinds, want all 21", got)
	}
}

func TestOptionsDefaults(t *testing.T) {
	for _, opt := range []Options{{}, {Retain: -1, MaxStreams: -1, Buffer: -1}} {
		got := opt.withDefaults()
		if got.Retain != DefaultRetain || got.MaxStreams != DefaultMaxStreams || got.Buffer != DefaultBuffer {
			t.Errorf("withDefaults() = %+v, want retain %d, streams %d, buffer %d", got, DefaultRetain, DefaultMaxStreams, DefaultBuffer)
		}
		if got.Now == nil || got.Redact == nil || got.Logger == nil {
			t.Errorf("withDefaults() left a nil hook: %+v", got)
		}
	}
	if DefaultRetain != 1024 || DefaultMaxStreams != 256 || DefaultBuffer != 64 {
		t.Fatalf("defaults are %d/%d/%d, want 1024/256/64", DefaultRetain, DefaultMaxStreams, DefaultBuffer)
	}
}

func TestPublish_AssignsPerStreamSequenceAndIdentity(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{})
	a1 := mustPublish(t, b, "task/a", KindTaskStarted, map[string]any{"n": 1})
	a2 := mustPublish(t, b, "task/a", KindTaskProgress, nil)
	b1 := mustPublish(t, b, "session/b", KindSessionConnected, nil)
	a3 := mustPublish(t, b, "task/a", KindTaskCompleted, nil)

	if a1.Seq != 1 || a2.Seq != 2 || a3.Seq != 3 {
		t.Errorf("task/a seqs %d,%d,%d, want 1,2,3", a1.Seq, a2.Seq, a3.Seq)
	}
	if b1.Seq != 1 {
		t.Errorf("session/b first seq %d, want 1", b1.Seq)
	}
	seen := map[string]bool{}
	for _, e := range []Event{a1, a2, a3, b1} {
		raw, err := hex.DecodeString(e.ID)
		if err != nil || len(raw) != 16 {
			t.Errorf("ID %q is not 16 bytes of hex (%v)", e.ID, err)
		}
		if seen[e.ID] {
			t.Errorf("ID %q reused", e.ID)
		}
		seen[e.ID] = true
		if e.RequestID != "req-1" || e.TargetID != "host-1" || e.CorrelationID != "corr-1" {
			t.Errorf("%+v lost the origin", e)
		}
	}
	if !a1.Time.Before(a2.Time) || !a2.Time.Before(b1.Time) || !b1.Time.Before(a3.Time) {
		t.Errorf("Time does not follow publish order: %v, %v, %v, %v", a1.Time, a2.Time, b1.Time, a3.Time)
	}

	// The returned event is exactly the one retained for replay.
	got, err := b.Replay(ctx, Cursor{Stream: "task/a"}, 0)
	if err != nil {
		t.Fatalf("Replay: %v", err)
	}
	if !reflect.DeepEqual(got, []Event{a1, a2, a3}) {
		t.Fatalf("Replay returned %+v, want the published events", got)
	}
}

func TestPublish_AcceptsCustomKindAndEmptyPayload(t *testing.T) {
	b := newBus(t, Options{})
	e := mustPublish(t, b, "daemon", Kind("daemon.custom"), nil)
	if e.Payload != nil {
		t.Errorf("nil payload became %v, want nil", e.Payload)
	}
	e = mustPublish(t, b, "daemon", Kind("daemon.custom"), map[string]any{})
	if e.Payload == nil || len(e.Payload) != 0 {
		t.Errorf("empty payload became %v, want an empty map", e.Payload)
	}
}

func TestPublish_RejectsInvalidInput(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{})
	tests := []struct {
		name   string
		ctx    context.Context
		stream string
		kind   Kind
		want   error
	}{
		{"nil context", nil, "daemon", KindTaskStarted, ErrInvalid},
		{"empty stream", ctx, "", KindTaskStarted, ErrInvalid},
		{"reserved kind", ctx, "daemon", KindGap, ErrInvalid},
	}
	for _, tt := range tests {
		e, err := b.Publish(tt.ctx, tt.stream, tt.kind, Origin{}, nil)
		if !errors.Is(err, tt.want) {
			t.Errorf("%s: Publish error %v, want %v", tt.name, err, tt.want)
		}
		if err == nil || e.ID != "" || e.Stream != "" {
			t.Errorf("%s: Publish returned %+v, %v; want zero event and an error", tt.name, e, err)
		}
	}
	if _, err := b.Oldest(ctx, "daemon"); !errors.Is(err, ErrNotFound) {
		t.Errorf("a rejected publish created the stream: Oldest error %v, want ErrNotFound", err)
	}
}

func TestPublish_CancelledContextDoesNotPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := newBus(t, Options{})
	_, err := b.Publish(ctx, "daemon", KindTaskStarted, Origin{}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Publish with a cancelled context: %v, want context.Canceled", err)
	}
	if _, err := b.Replay(ctx, Cursor{Stream: "daemon"}, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("Replay with a cancelled context: %v, want context.Canceled", err)
	}
	if _, err := b.Oldest(ctx, "daemon"); !errors.Is(err, context.Canceled) {
		t.Errorf("Oldest with a cancelled context: %v, want context.Canceled", err)
	}
	// Use a live context to prove nothing was published.
	if _, err := b.Oldest(context.Background(), "daemon"); !errors.Is(err, ErrNotFound) {
		t.Errorf("the cancelled publish created the stream: %v", err)
	}
}

func TestPublish_RedactsEveryPayloadString(t *testing.T) {
	ctx := context.Background()
	redact := func(s string) string { return "[" + s + "]" }
	b := newBus(t, Options{Redact: redact})
	nested := map[string]any{"password": "hunter2"}
	list := []any{"token", 42, nested}
	payload := map[string]any{
		"command":               "ls -la",
		"exit_code":             0,
		"ok":                    true,
		"nothing":               nil,
		"nested":                nested,
		"list":                  list,
		"strings":               []string{"a", "b"},
		"typed":                 map[string]string{"key": "value"},
		"password":              "top-level secret",
		"keys are not redacted": "value",
	}
	e := mustPublish(t, b, "task/1", KindTaskProgress, payload)
	want := map[string]any{
		"command":               "[ls -la]",
		"exit_code":             0,
		"ok":                    true,
		"nothing":               nil,
		"nested":                map[string]any{"password": "[hunter2]"},
		"list":                  []any{"[token]", 42, map[string]any{"password": "[hunter2]"}},
		"strings":               []string{"[a]", "[b]"},
		"typed":                 map[string]string{"key": "[value]"},
		"password":              "[top-level secret]",
		"keys are not redacted": "[value]",
	}
	if !reflect.DeepEqual(e.Payload, want) {
		t.Fatalf("Payload =\n%#v\nwant\n%#v", e.Payload, want)
	}
	// The caller's data is untouched.
	if payload["command"] != "ls -la" || nested["password"] != "hunter2" || list[0] != "token" {
		t.Fatalf("Publish mutated the caller's payload: %v", payload)
	}
	if payload["strings"].([]string)[0] != "a" || payload["typed"].(map[string]string)["key"] != "value" {
		t.Fatalf("Publish mutated the caller's typed containers: %v", payload)
	}
	// Replay and subscriptions see the same redacted copy.
	got, err := b.Replay(ctx, Cursor{Stream: "task/1"}, 0)
	if err != nil || len(got) != 1 || !reflect.DeepEqual(got[0].Payload, want) {
		t.Fatalf("Replay payload %+v (%v), want the redacted copy", got, err)
	}
}

func TestPublish_WithoutRedactHookKeepsStrings(t *testing.T) {
	b := newBus(t, Options{})
	e := mustPublish(t, b, "task/1", KindTaskProgress, map[string]any{"command": "ls -la", "list": []any{"x"}})
	if !reflect.DeepEqual(e.Payload, map[string]any{"command": "ls -la", "list": []any{"x"}}) {
		t.Fatalf("Payload = %#v, want unchanged strings", e.Payload)
	}
}

func TestPublish_PayloadDepthIsBounded(t *testing.T) {
	b := newBus(t, Options{})
	cycle := map[string]any{"secret": "s"}
	cycle["self"] = cycle
	done := make(chan Event, 1)
	go func() {
		e, err := b.Publish(context.Background(), "daemon", KindTaskStarted, Origin{}, cycle)
		if err != nil {
			done <- Event{}
			return
		}
		done <- e
	}()
	var e Event
	select {
	case e = <-done:
	case <-time.After(testTimeout):
		t.Fatal("Publish did not return: a self-referencing payload is not cut off")
	}
	if e.ID == "" {
		t.Fatal("Publish failed")
	}
	var v any = e.Payload
	for range maxPayloadDepth {
		m, ok := v.(map[string]any)
		if !ok {
			t.Fatalf("payload ended before depth %d: %T", maxPayloadDepth, v)
		}
		v = m["self"]
	}
	if s, ok := v.(string); !ok || s != payloadTooDeep {
		t.Fatalf("value at depth %d is %#v, want %q", maxPayloadDepth, v, payloadTooDeep)
	}
}

func TestReplay_ReturnsRetainedTail(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{Retain: 4})
	for range 6 {
		mustPublish(t, b, "task/1", KindTaskProgress, nil)
	}
	tests := []struct {
		name string
		cur  Cursor
		n    int
		want []uint64
	}{
		{"from start", Cursor{Stream: "task/1"}, 0, []uint64{3, 4, 5, 6}},
		{"from start limited", Cursor{Stream: "task/1"}, 2, []uint64{3, 4}},
		{"from start limit beyond", Cursor{Stream: "task/1"}, 99, []uint64{3, 4, 5, 6}},
		{"middle", Cursor{Stream: "task/1", Seq: 4}, 0, []uint64{5, 6}},
		{"middle limited", Cursor{Stream: "task/1", Seq: 4}, 1, []uint64{5}},
		{"at oldest-1", Cursor{Stream: "task/1", Seq: 2}, 0, []uint64{3, 4, 5, 6}},
		{"at newest", Cursor{Stream: "task/1", Seq: 6}, 0, nil},
		{"beyond newest", Cursor{Stream: "task/1", Seq: 99}, 0, nil},
	}
	for _, tt := range tests {
		got, err := b.Replay(ctx, tt.cur, tt.n)
		if err != nil {
			t.Errorf("%s: Replay: %v", tt.name, err)
			continue
		}
		if seqs := seqsOf(got); !slices.Equal(seqs, tt.want) {
			t.Errorf("%s: Replay seqs %v, want %v", tt.name, seqs, tt.want)
		}
	}
	oldest, err := b.Oldest(ctx, "task/1")
	if err != nil || oldest != (Cursor{Stream: "task/1", Seq: 3}) {
		t.Errorf("Oldest = %+v, %v; want task/1#3", oldest, err)
	}
}

func TestReplay_CursorBeforeRetentionExpires(t *testing.T) {
	ctx := context.Background()
	const retain = 8
	b := newBus(t, Options{Retain: retain})
	for range retain + 10 {
		mustPublish(t, b, "task/1", KindTaskProgress, nil)
	}
	oldestWant := Cursor{Stream: "task/1", Seq: 11}
	for _, seq := range []uint64{0, 1, 5, 9} {
		if seq == 0 {
			continue // seq 0 means "from the first retained event" and never expires
		}
		got, err := b.Replay(ctx, Cursor{Stream: "task/1", Seq: seq}, 0)
		if !errors.Is(err, ErrCursorExpired) {
			t.Errorf("Replay from %d: error %v, want ErrCursorExpired", seq, err)
			continue
		}
		var ce *CursorExpiredError
		if !errors.As(err, &ce) {
			t.Fatalf("Replay from %d: error %v is not a *CursorExpiredError", seq, err)
		}
		if ce.Oldest != oldestWant || ce.Cursor.Seq != seq {
			t.Errorf("Replay from %d: error reports cursor %+v oldest %+v, want oldest %+v", seq, ce.Cursor, ce.Oldest, oldestWant)
		}
		// The events that are still retained are returned together with the
		// error so that the caller can resume without a second round trip.
		if len(got) != 8 || got[0].Seq != 11 || got[7].Seq != 18 {
			t.Errorf("Replay from %d returned %d events with an error, want the 8 retained from 11 to 18", seq, len(got))
		}
	}
	// The boundary cursor (oldest-1) is still valid.
	got, err := b.Replay(ctx, Cursor{Stream: "task/1", Seq: 10}, 0)
	if err != nil || len(got) != 8 || got[0].Seq != 11 {
		t.Errorf("Replay from oldest-1: %d events, %v; want the 8 retained from 11", len(got), err)
	}
	if c, err := b.Oldest(ctx, "task/1"); err != nil || c != oldestWant {
		t.Errorf("Oldest = %+v, %v; want %+v", c, err, oldestWant)
	}
}

func TestReplay_UnknownAndInvalidStreams(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{})
	got, err := b.Replay(ctx, Cursor{Stream: "task/none"}, 0)
	if err != nil || len(got) != 0 {
		t.Errorf("Replay from the start of an unknown stream: %+v, %v; want nothing", got, err)
	}
	for _, c := range []Cursor{{Stream: "task/none", Seq: 5}, {Stream: "task/none", Seq: 1}} {
		_, err := b.Replay(ctx, c, 0)
		if !errors.Is(err, ErrCursorExpired) {
			t.Errorf("Replay %+v: %v, want ErrCursorExpired", c, err)
			continue
		}
		var ce *CursorExpiredError
		if errors.As(err, &ce) && ce.Oldest != (Cursor{Stream: c.Stream}) {
			t.Errorf("Replay %+v: error offers oldest %+v, want seq 0", c, ce.Oldest)
		}
	}
	if _, err := b.Oldest(ctx, "task/none"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Oldest of an unknown stream: %v, want ErrNotFound", err)
	}
	for _, tc := range []struct {
		ctx    context.Context
		stream string
	}{
		{nil, "daemon"},
		{ctx, ""},
	} {
		if _, err := b.Replay(tc.ctx, Cursor{Stream: tc.stream}, 0); !errors.Is(err, ErrInvalid) {
			t.Errorf("Replay (ctx nil=%v, stream %q): %v, want ErrInvalid", tc.ctx == nil, tc.stream, err)
		}
		if _, err := b.Oldest(tc.ctx, tc.stream); !errors.Is(err, ErrInvalid) {
			t.Errorf("Oldest (ctx nil=%v, stream %q): %v, want ErrInvalid", tc.ctx == nil, tc.stream, err)
		}
	}
}

func TestEviction_RemovesLeastRecentlyPublishedStream(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{MaxStreams: 2})
	mustPublish(t, b, "a", KindTaskProgress, nil) // a:1
	mustPublish(t, b, "b", KindTaskProgress, nil) // b:1
	mustPublish(t, b, "a", KindTaskProgress, nil) // a:2, a becomes most recent
	mustPublish(t, b, "c", KindTaskProgress, nil) // evicts b

	if _, err := b.Oldest(ctx, "b"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Oldest of evicted stream: %v, want ErrNotFound", err)
	}
	_, err := b.Replay(ctx, Cursor{Stream: "b", Seq: 1}, 0)
	if !errors.Is(err, ErrCursorExpired) {
		t.Fatalf("Replay of evicted stream: %v, want ErrCursorExpired", err)
	}
	var ce *CursorExpiredError
	if errors.As(err, &ce) && ce.Oldest != (Cursor{Stream: "b"}) {
		t.Errorf("evicted-stream error offers oldest %+v, want seq 0", ce.Oldest)
	}
	if got, err := b.Replay(ctx, Cursor{Stream: "a"}, 0); err != nil || !reflect.DeepEqual(seqsOf(got), []uint64{1, 2}) {
		t.Errorf("a after evicting b: %v, %v; want seqs 1,2", seqsOf(got), err)
	}
	if got, err := b.Replay(ctx, Cursor{Stream: "c"}, 0); err != nil || !reflect.DeepEqual(seqsOf(got), []uint64{1}) {
		t.Errorf("c after evicting b: %v, %v; want seq 1", seqsOf(got), err)
	}

	// Publishing to b again continues its sequence so that a cursor held
	// before the eviction resumes correctly, and evicts a (older than c).
	e := mustPublish(t, b, "b", KindTaskProgress, nil)
	if e.Seq != 2 {
		t.Errorf("re-created stream b starts at seq %d, want 2", e.Seq)
	}
	if got, err := b.Replay(ctx, Cursor{Stream: "b", Seq: 1}, 0); err != nil || !reflect.DeepEqual(seqsOf(got), []uint64{2}) {
		t.Errorf("stale cursor on re-created b: %v, %v; want seq 2", seqsOf(got), err)
	}
	if _, err := b.Oldest(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Oldest of a after evicting it: %v, want ErrNotFound", err)
	}
}

func TestClose_StopsPublishAndSubscriptions(t *testing.T) {
	ctx := context.Background()
	b := newBus(t, Options{})
	s1, err := b.Subscribe(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Subscribe(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	e := mustPublish(t, b, "daemon", KindTaskStarted, nil)
	receive(t, s1.Events(), 1)
	receive(t, s2.Events(), 1)

	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := b.Close(); err != nil {
		t.Fatalf("second Close: %v, want nil", err)
	}
	if _, err := b.Publish(ctx, "daemon", KindTaskStarted, Origin{}, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("Publish after Close: %v, want ErrClosed", err)
	}
	if _, err := b.Subscribe(ctx, Filter{}); !errors.Is(err, ErrClosed) {
		t.Errorf("Subscribe after Close: %v, want ErrClosed", err)
	}
	if got := receiveClosed(t, s1.Events()); len(got) != 0 {
		t.Errorf("s1 delivered %d events after Close, want none", len(got))
	}
	if got := receiveClosed(t, s2.Events()); len(got) != 0 {
		t.Errorf("s2 delivered %d events after Close, want none", len(got))
	}
	// Retained events stay readable for a final drain.
	got, err := b.Replay(ctx, Cursor{Stream: "daemon"}, 0)
	if err != nil || len(got) != 1 || got[0].ID != e.ID {
		t.Errorf("Replay after Close: %d events, %v; want the retained event", len(got), err)
	}
}

// syncBuffer is an io.Writer for a slog handler used from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestPublish_DebugLogNamesEventButNeverPayload(t *testing.T) {
	var logs syncBuffer
	b := newBus(t, Options{
		Logger: slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Redact: func(string) string { return "[REDACTED]" },
	})
	mustPublish(t, b, "task/1", KindTaskProgress, map[string]any{"command": "SECRET-COMMAND", "nested": map[string]any{"token": "SECRET-TOKEN"}})
	s, err := b.Subscribe(context.Background(), Filter{Streams: []string{"task/1"}})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		mustPublish(t, b, "task/1", KindTaskProgress, map[string]any{"command": "SECRET-COMMAND"})
	}
	// Fill the subscription's buffer so a drop is logged too.
	for range DefaultBuffer + 2 {
		mustPublish(t, b, "task/1", KindTaskProgress, map[string]any{"command": "SECRET-COMMAND"})
	}
	out := logs.String()
	if strings.Contains(out, "SECRET-COMMAND") || strings.Contains(out, "SECRET-TOKEN") {
		t.Fatalf("debug log contains payload text:\n%s", out)
	}
	if !strings.Contains(out, "task/1") || !strings.Contains(out, "task.progress") {
		t.Fatalf("debug log does not name the stream and kind:\n%s", out)
	}
	if !strings.Contains(out, "dropped") {
		t.Fatalf("debug log does not report the subscriber drop:\n%s", out)
	}
	_ = s
}

func TestNewID_IsUniqueHex(t *testing.T) {
	seen := map[string]bool{}
	for range 1000 {
		id, err := newID()
		if err != nil {
			t.Fatalf("newID: %v", err)
		}
		raw, err := hex.DecodeString(id)
		if err != nil || len(raw) != 16 {
			t.Fatalf("newID() = %q, want 16 bytes of hex (%v)", id, err)
		}
		if seen[id] {
			t.Fatalf("newID() repeated %q", id)
		}
		seen[id] = true
	}
}

func TestEviction_TombstonesAreBounded(t *testing.T) {
	b := newBus(t, Options{MaxStreams: 2})
	for i := range 20 {
		mustPublish(t, b, fmt.Sprintf("task/%d", i), KindTaskStarted, nil)
	}
	if got := len(b.tombstones); got > b.maxTombstones() {
		t.Fatalf("%d tombstones retained, want at most %d", got, b.maxTombstones())
	}
	// Recently evicted streams continue their sequence; a stream whose
	// tombstone was forgotten starts over like a brand-new stream.
	if e := mustPublish(t, b, "task/17", KindTaskCompleted, nil); e.Seq != 2 {
		t.Errorf("task/17 continued at seq %d, want 2", e.Seq)
	}
	if e := mustPublish(t, b, "task/0", KindTaskCompleted, nil); e.Seq != 1 {
		t.Errorf("task/0 restarted at seq %d, want 1", e.Seq)
	}
}
