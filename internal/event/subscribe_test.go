package event

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestSubscribe_DeliversMatchingEventsInOrder(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{
		mustPublish(t, b, "task/a", KindTaskStarted, nil),
		mustPublish(t, b, "task/a", KindTaskProgress, map[string]any{"n": 1}),
		mustPublish(t, b, "task/a", KindTaskCompleted, nil),
	}
	got := receive(t, s.Events(), len(want))
	if len(got) != len(want) {
		t.Fatalf("got %d events, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].ID != want[i].ID || got[i].Stream != want[i].Stream || got[i].Seq != want[i].Seq || got[i].Kind != want[i].Kind {
			t.Errorf("event %d = %s#%d %s %s, want %s#%d %s %s", i, got[i].Stream, got[i].Seq, got[i].Kind, got[i].ID, want[i].Stream, want[i].Seq, want[i].Kind, want[i].ID)
		}
	}
	if !slices.Equal(seqsOf(got), []uint64{1, 2, 3}) {
		t.Errorf("seqs %v, want [1 2 3]", seqsOf(got))
	}
}

func TestSubscribe_FiltersByStream(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{Streams: []string{"task/a", "session/x"}})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/b", KindTaskStarted, nil)
	mustPublish(t, b, "task/a", KindTaskStarted, nil)
	mustPublish(t, b, "daemon", KindLogTriggered, nil)
	mustPublish(t, b, "session/x", KindSessionConnected, nil)
	mustPublish(t, b, "session/y", KindSessionDisconnected, nil)
	mustPublish(t, b, "task/a", KindTaskCompleted, nil)

	got := receive(t, s.Events(), 3)
	var streams []string
	for _, e := range got {
		streams = append(streams, e.Stream)
	}
	if !slices.Equal(streams, []string{"task/a", "session/x", "task/a"}) {
		t.Errorf("delivered streams %v, want [task/a session/x task/a]", streams)
	}
	expectNoEvent(t, s.Events(), 50*time.Millisecond)
}

func TestSubscribe_FiltersByKind(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{Kinds: []Kind{KindTaskCompleted, KindTaskFailed}})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskStarted, nil)
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	mustPublish(t, b, "task/a", KindTaskCompleted, nil)
	mustPublish(t, b, "task/b", KindTaskFailed, nil)
	mustPublish(t, b, "task/b", KindTaskProgress, nil)
	mustPublish(t, b, "task/c", KindSessionConnected, nil)

	got := receive(t, s.Events(), 2)
	if got[0].Kind != KindTaskCompleted || got[0].Stream != "task/a" || got[1].Kind != KindTaskFailed || got[1].Stream != "task/b" {
		t.Errorf("got %s %s and %s %s, want task/a completed then task/b failed", got[0].Stream, got[0].Kind, got[1].Stream, got[1].Kind)
	}
	expectNoEvent(t, s.Events(), 50*time.Millisecond)
}

func TestSubscribe_NoRetroactiveDelivery(t *testing.T) {
	b := newBus(t, Options{})
	for range 3 {
		mustPublish(t, b, "task/a", KindTaskProgress, nil)
	}
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	expectNoEvent(t, s.Events(), 50*time.Millisecond)
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	got := receive(t, s.Events(), 1)
	if got[0].Seq != 4 {
		t.Errorf("first live event has seq %d, want 4", got[0].Seq)
	}
}

func TestSubscribe_CursorReplaysThenLiveWithoutDuplicates(t *testing.T) {
	b := newBus(t, Options{})
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	mustPublish(t, b, "task/b", KindTaskProgress, nil)
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	mustPublish(t, b, "task/b", KindTaskProgress, nil)
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	s, err := b.Subscribe(context.Background(), Filter{}, Cursor{Stream: "task/a", Seq: 2}, Cursor{Stream: "task/b"})
	if err != nil {
		t.Fatal(err)
	}
	live := mustPublish(t, b, "task/a", KindTaskCompleted, nil)

	got := receive(t, s.Events(), 5)
	type key struct {
		stream string
		seq    uint64
	}
	want := []key{{"task/a", 3}, {"task/a", 4}, {"task/b", 1}, {"task/b", 2}, {"task/a", 5}}
	ids := make(map[string]struct{}, len(got))
	for i, e := range got {
		if i < len(want) && (e.Stream != want[i].stream || e.Seq != want[i].seq) {
			t.Errorf("event %d = %s#%d, want %s#%d", i, e.Stream, e.Seq, want[i].stream, want[i].seq)
		}
		ids[e.ID] = struct{}{}
	}
	if got[len(got)-1].ID != live.ID || got[len(got)-1].Kind != KindTaskCompleted {
		t.Errorf("last event %s#%d %s, want the live completed event %s", got[4].Stream, got[4].Seq, got[4].Kind, live.ID)
	}
	if len(ids) != len(got) {
		t.Errorf("%d distinct IDs for %d events, want no duplicates", len(ids), len(got))
	}
	expectNoEvent(t, s.Events(), 50*time.Millisecond)
}

func TestSubscribe_CursorBeyondRetainedEventsIsRejected(t *testing.T) {
	b := newBus(t, Options{Retain: 4})
	for range 6 {
		mustPublish(t, b, "task/a", KindTaskProgress, nil)
	}
	// A zero cursor names the first retained event and never expires; a
	// cursor before the oldest retained event is rejected without creating
	// a subscription.
	if _, err := b.Subscribe(context.Background(), Filter{}, Cursor{Stream: "task/a", Seq: 1}); !errors.Is(err, ErrCursorExpired) {
		t.Errorf("Subscribe with cursor 1: %v, want ErrCursorExpired", err)
	}
	s, err := b.Subscribe(context.Background(), Filter{}, Cursor{Stream: "task/a", Seq: 2})
	if err != nil {
		t.Fatalf("Subscribe with cursor 2 (oldest-1): %v", err)
	}
	got := receive(t, s.Events(), 4)
	if !slices.Equal(seqsOf(got), []uint64{3, 4, 5, 6}) {
		t.Errorf("replayed seqs %v, want [3 4 5 6]", seqsOf(got))
	}
}

func TestSubscribe_CursorOnUnknownStream(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{}, Cursor{Stream: "task/new"})
	if err != nil {
		t.Fatalf("Subscribe with cursor 0 on an unknown stream: %v", err)
	}
	mustPublish(t, b, "task/new", KindTaskStarted, nil)
	if got := receive(t, s.Events(), 1); got[0].Stream != "task/new" || got[0].Seq != 1 {
		t.Errorf("got %s#%d, want task/new#1", got[0].Stream, got[0].Seq)
	}
	_, err = b.Subscribe(context.Background(), Filter{}, Cursor{Stream: "task/other", Seq: 5})
	if !errors.Is(err, ErrCursorExpired) || !errors.Is(err, ErrNotFound) {
		t.Errorf("Subscribe with cursor 5 on an unknown stream: %v, want ErrCursorExpired and ErrNotFound", err)
	}
}

func TestSubscribe_RejectsInvalidCursors(t *testing.T) {
	b := newBus(t, Options{})
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	for _, cursors := range [][]Cursor{
		{{Stream: "task/a"}, {Stream: "task/a", Seq: 1}},
		{{Stream: ""}},
		{{Stream: "task/a", Seq: 1}, {}},
	} {
		if _, err := b.Subscribe(context.Background(), Filter{}, cursors...); !errors.Is(err, ErrInvalid) {
			t.Errorf("Subscribe with cursors %+v: %v, want ErrInvalid", cursors, err)
		}
	}
	// A rejected Subscribe must not leave a subscription behind: the next
	// publish reaches no one but the subscriber created afterwards.
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	if got := receive(t, s.Events(), 1); got[0].Seq != 2 {
		t.Errorf("got seq %d, want 2", got[0].Seq)
	}
}

func TestSubscribe_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := newBus(t, Options{})
	if _, err := b.Subscribe(ctx, Filter{}); !errors.Is(err, context.Canceled) {
		t.Errorf("Subscribe with a cancelled context: %v, want context.Canceled", err)
	}
	// A nil context is rejected the same way as any other invalid argument.
	var nilCtx context.Context
	if _, err := b.Subscribe(nilCtx, Filter{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Subscribe with a nil context: %v, want ErrInvalid", err)
	}
}

func TestSubscribe_ContextDoneClosesTheChannel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b := newBus(t, Options{})
	s, err := b.Subscribe(ctx, Filter{})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskStarted, nil)
	receive(t, s.Events(), 1)
	cancel()
	if got := receiveClosed(t, s.Events()); len(got) != 0 {
		t.Errorf("%d events delivered after the context ended, want none", len(got))
	}
	mustPublish(t, b, "task/a", KindTaskStarted, nil)
	select {
	case e, ok := <-s.Events():
		if ok {
			t.Errorf("event %s#%d delivered after the context ended, want a closed channel", e.Stream, e.Seq)
		}
	case <-time.After(50 * time.Millisecond):
		t.Error("Events still open after the context ended")
	}
}

func TestSubscribe_EachRecipientOwnsItsPayload(t *testing.T) {
	b := newBus(t, Options{})
	s1, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	s2, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskProgress, map[string]any{"nested": map[string]any{"n": 1}})
	e1 := receive(t, s1.Events(), 1)[0]
	e1.Payload["nested"].(map[string]any)["n"] = 99
	e1.Payload["extra"] = true
	e2 := receive(t, s2.Events(), 1)[0]
	if got, _ := e2.Payload["nested"].(map[string]any)["n"]; got != 1 {
		t.Errorf("second recipient sees n=%v after the first mutated its copy, want 1", got)
	}
	if _, ok := e2.Payload["extra"]; ok {
		t.Error("second recipient sees a key added to the first recipient's copy")
	}
}
