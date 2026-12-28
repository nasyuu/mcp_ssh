package event

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestSubscription_CloseIsIdempotent(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskStarted, nil)
	receive(t, s.Events(), 1)
	for range 2 {
		if err := s.Close(); err != nil {
			t.Errorf("Close: %v, want nil", err)
		}
	}
	if got := receiveClosed(t, s.Events()); len(got) != 0 {
		t.Errorf("%d events delivered after Close, want none", len(got))
	}
	// A closed subscription no longer receives anything and the bus keeps
	// working for everyone else.
	other, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	mustPublish(t, b, "task/a", KindTaskCompleted, nil)
	select {
	case e, ok := <-s.Events():
		if ok {
			t.Errorf("closed subscription received %s#%d", e.Stream, e.Seq)
		}
	case <-time.After(50 * time.Millisecond):
		t.Error("Events still open after Close")
	}
	if got := receive(t, other.Events(), 1); got[0].Seq != 2 {
		t.Errorf("other subscriber got seq %d, want 2", got[0].Seq)
	}
	if s.Dropped() != 0 {
		t.Errorf("Dropped() = %d, want 0", s.Dropped())
	}
}

func TestSubscription_CloseDiscardsBufferedEvents(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	for range 3 {
		mustPublish(t, b, "task/a", KindTaskProgress, nil)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	// Whatever the forwarder had not handed over yet is gone; the retained
	// events remain available through Replay for a resubscription.
	_ = receiveClosed(t, s.Events())
	got, err := b.Replay(context.Background(), Cursor{Stream: "task/a"}, 0)
	if err != nil || len(got) != 3 {
		t.Errorf("Replay after Subscription.Close: %d events, %v; want 3", len(got), err)
	}
}

func TestClose_SubscriptionCloseRacingBusClose(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _ = s.Close() }()
	go func() { defer wg.Done(); _ = b.Close() }()
	wg.Wait()
	if got := receiveClosed(t, s.Events()); len(got) != 0 {
		t.Errorf("%d events delivered after Close, want none", len(got))
	}
	if _, err := b.Publish(context.Background(), "task/a", KindTaskStarted, Origin{}, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("Publish after Close: %v, want ErrClosed", err)
	}
}
