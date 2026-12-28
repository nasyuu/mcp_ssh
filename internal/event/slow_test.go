package event

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

// drainAccounted reads from s until every one of total real events has been
// either delivered or counted by Dropped. Publishing must have stopped; the
// gap marker for a drop is queued before Dropped reports it, so the loop
// terminates exactly when the subscription's bookkeeping is complete.
func drainAccounted(t *testing.T, s *Subscription, total uint64) []Event {
	t.Helper()
	var got []Event
	var delivered uint64
	deadline := time.After(testTimeout)
	for delivered+s.Dropped() < total {
		select {
		case e, ok := <-s.Events():
			if !ok {
				t.Fatalf("Events closed after %d of %d events were accounted for", delivered+s.Dropped(), total)
			}
			got = append(got, e)
			if e.Kind != KindGap {
				delivered++
			}
		case <-deadline:
			t.Fatalf("timeout: %d delivered + %d dropped of %d", delivered, s.Dropped(), total)
		}
	}
	return got
}

func split(events []Event) (real []Event, gaps []Event) {
	for _, e := range events {
		if e.Kind == KindGap {
			gaps = append(gaps, e)
		} else {
			real = append(real, e)
		}
	}
	return real, gaps
}

func isOverflow(e Event) bool {
	v, _ := e.Payload["overflow"].(bool)
	return v
}

// drainIdle reads everything still queued, returning once nothing arrives
// for d. It picks up markers that the bus appends after the last real event.
func drainIdle(t *testing.T, ch <-chan Event, d time.Duration) []Event {
	t.Helper()
	var got []Event
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return got
			}
			got = append(got, e)
		case <-time.After(d):
			return got
		}
	}
}

func TestSlowSubscriber_DropsOldestAndReportsGap(t *testing.T) {
	const total = 20
	b := newBus(t, Options{Buffer: 4})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= total; i++ {
		mustPublish(t, b, "task/slow", KindTaskProgress, map[string]any{"n": i})
	}
	evs := drainAccounted(t, s, total)
	dropped := s.Dropped()
	if dropped < 1 || dropped > total-4 {
		t.Fatalf("Dropped() = %d, want between 1 and %d", dropped, total-4)
	}
	real, gaps := split(evs)
	if len(real)+int(dropped) != total {
		t.Errorf("%d delivered + %d dropped = %d, want %d", len(real), dropped, len(real)+int(dropped), total)
	}
	if len(gaps) == 0 {
		t.Fatal("no gap marker delivered")
	}
	tail := seqsOf(real)
	if len(tail) < 3 || !slices.Equal(tail[len(tail)-3:], []uint64{total - 2, total - 1, total}) {
		t.Errorf("delivered tail is %v, want the newest events ending at %d", tail, total)
	}
	checkAccounting(t, evs, "task/slow", total, dropped)
	// Every real event delivered after a gap marker is newer than the range
	// the marker reports: a subscriber resuming from the marker's to_seq
	// never sees an event it already has.
	for i, g := range gaps {
		if isOverflow(g) {
			continue
		}
		to, _ := g.Payload["to_seq"].(uint64)
		for _, later := range evs[i+1:] {
			if later.Kind != KindGap && later.Stream == g.Stream && later.Seq <= to {
				t.Errorf("event %s#%d delivered after gap ending at %d", later.Stream, later.Seq, to)
			}
		}
	}
}

func TestSlowSubscriber_TerminalEventsDisplaceProgress(t *testing.T) {
	b := newBus(t, Options{Buffer: 4})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		mustPublish(t, b, "task/slow", KindTaskProgress, nil)
	}
	for range 10 {
		mustPublish(t, b, "task/slow", KindTaskCompleted, nil)
	}
	evs := drainAccounted(t, s, 14)
	if got := s.Dropped(); got != 4 {
		t.Errorf("Dropped() = %d, want the 4 buffered progress events", got)
	}
	real, gaps := split(evs)
	if len(gaps) == 0 {
		t.Error("no gap marker delivered for the displaced progress events")
	}
	want := []uint64{5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	if !slices.Equal(seqsOf(real), want) {
		t.Errorf("delivered seqs %v, want the 10 terminal events %v", seqsOf(real), want)
	}
	checkAccounting(t, evs, "task/slow", 14, s.Dropped())
}

func TestSlowSubscriber_TerminalEventsOverflowInsteadOfDropping(t *testing.T) {
	b := newBus(t, Options{Buffer: 4})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		mustPublish(t, b, "task/slow", KindTaskCompleted, nil)
	}
	for range 10 {
		mustPublish(t, b, "task/slow", KindTaskFailed, nil)
	}
	evs := drainAccounted(t, s, 14)
	if got := s.Dropped(); got != 0 {
		t.Errorf("Dropped() = %d, want 0: terminal events are never dropped", got)
	}
	want := make([]uint64, 14)
	for i := range want {
		want[i] = uint64(i + 1)
	}
	if got := seqsOf(evs); !slices.Equal(got, want) {
		t.Errorf("delivered seqs %v, want all 14 in order %v", got, want)
	}
	overflowAt := -1
	for i, e := range evs {
		if e.Kind == KindGap && isOverflow(e) {
			overflowAt = i
			break
		}
	}
	if overflowAt < 4 {
		t.Errorf("first overflow marker at index %d, want one after the 4 buffered events", overflowAt)
	}
	checkAccounting(t, evs, "task/slow", 14, 0)
}

func TestSlowSubscriber_ProgressAfterFullTerminalBufferIsDroppedNotBuffered(t *testing.T) {
	b := newBus(t, Options{Buffer: 4})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for range 4 {
		mustPublish(t, b, "task/slow", KindTaskCompleted, nil)
	}
	for range 5 {
		mustPublish(t, b, "task/slow", KindTaskProgress, nil)
	}
	// The marker for the dropped arrivals follows the terminal events, so
	// read on past the accounted real events to pick it up.
	evs := append(drainAccounted(t, s, 9), drainIdle(t, s.Events(), 50*time.Millisecond)...)
	if got := s.Dropped(); got != 5 {
		t.Errorf("Dropped() = %d, want the 5 progress events that did not fit", got)
	}
	real, gaps := split(evs)
	if !slices.Equal(seqsOf(real), []uint64{1, 2, 3, 4}) {
		t.Errorf("delivered seqs %v, want the 4 terminal events [1 2 3 4]", seqsOf(real))
	}
	if len(gaps) == 0 {
		t.Fatal("no gap marker delivered for the dropped progress events")
	}
	var reported uint64
	for _, g := range gaps {
		if isOverflow(g) {
			continue
		}
		n, _ := g.Payload["dropped"].(uint64)
		reported += n
	}
	if reported != 5 {
		t.Errorf("gap markers report %d dropped, want 5", reported)
	}
	checkAccounting(t, evs, "task/slow", 9, 5)
}

func TestSlowSubscriber_GapIsNotCountedAsDropped(t *testing.T) {
	const total = 100
	b := newBus(t, Options{Buffer: 2})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= total; i++ {
		mustPublish(t, b, "task/slow", KindTaskProgress, map[string]any{"i": i})
	}
	evs := drainAccounted(t, s, total)
	real, _ := split(evs)
	if uint64(len(real))+s.Dropped() != total {
		t.Errorf("%d delivered + %d dropped = %d, want %d", len(real), s.Dropped(), uint64(len(real))+s.Dropped(), total)
	}
	if s.Dropped() > total-2 {
		t.Errorf("Dropped() = %d, want at most %d: the newest two events are kept", s.Dropped(), total-2)
	}
	checkAccounting(t, evs, "task/slow", total, s.Dropped())
}

func TestReplay_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b := newBus(t, Options{})
	mustPublish(t, b, "task/a", KindTaskProgress, nil)
	if _, err := b.Replay(ctx, Cursor{Stream: "task/a"}, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("Replay with a cancelled context: %v, want context.Canceled", err)
	}
	if _, err := b.Oldest(ctx, "task/a"); !errors.Is(err, context.Canceled) {
		t.Errorf("Oldest with a cancelled context: %v, want context.Canceled", err)
	}
}
