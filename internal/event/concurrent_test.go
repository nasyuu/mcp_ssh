package event

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

// collector drains a subscription channel on its own goroutine so that slow
// consumers never hold up the publishers under test.
type collector struct {
	mu     sync.Mutex
	events []Event
}

func (c *collector) run(ch <-chan Event, done chan<- struct{}) {
	defer close(done)
	for e := range ch {
		c.mu.Lock()
		c.events = append(c.events, e)
		c.mu.Unlock()
	}
}

// realLen counts delivered real events only. Gap markers document dropped
// events that are already counted by Dropped, so counting them as delivered
// would let the progress loop stop while real events are still queued.
func (c *collector) realLen() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, e := range c.events {
		if e.Kind != KindGap {
			n++
		}
	}
	return n
}

func (c *collector) snapshot() []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.events)
}

// waitForAccounting blocks until the subscription has delivered or dropped
// total real events, which is stable once publishing has stopped.
func waitForAccounting(t *testing.T, c *collector, s *Subscription, total uint64) {
	t.Helper()
	deadline := time.Now().Add(testTimeout)
	for uint64(c.realLen())+s.Dropped() < total {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %d delivered + %d dropped of %d", c.realLen(), s.Dropped(), total)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestConcurrent_PublishersAndSubscribers(t *testing.T) {
	const (
		publishers   = 16
		perPublisher = 100
		total        = publishers * perPublisher
		stream       = "task/conc"
	)
	b := newBus(t, Options{})
	filters := []Filter{
		{},
		{Streams: []string{stream}},
		{Kinds: []Kind{KindTaskProgress}},
		{Streams: []string{stream, "task/other"}, Kinds: []Kind{KindTaskProgress, KindTaskCompleted}},
	}
	subs := make([]*Subscription, len(filters))
	collectors := make([]*collector, len(filters))
	dones := make([]chan struct{}, len(filters))
	for i, f := range filters {
		s, err := b.Subscribe(context.Background(), f)
		if err != nil {
			t.Fatal(err)
		}
		subs[i] = s
		collectors[i] = &collector{}
		dones[i] = make(chan struct{})
		go collectors[i].run(s.Events(), dones[i])
	}

	var wg sync.WaitGroup
	errs := make(chan error, publishers)
	for p := range publishers {
		wg.Add(1)
		go func(p int) {
			defer wg.Done()
			for i := range perPublisher {
				_, err := b.Publish(context.Background(), stream, KindTaskProgress,
					Origin{RequestID: fmt.Sprintf("req-%d", p)},
					map[string]any{"publisher": p, "i": i})
				if err != nil {
					errs <- err
					return
				}
			}
		}(p)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Publish: %v", err)
	}

	for i := range subs {
		waitForAccounting(t, collectors[i], subs[i], total)
		if err := subs[i].Close(); err != nil {
			t.Fatalf("Close subscription %d: %v", i, err)
		}
		<-dones[i]
		evs := collectors[i].snapshot()
		real, _ := split(evs)
		if uint64(len(real))+subs[i].Dropped() != total {
			t.Errorf("subscriber %d: %d delivered + %d dropped, want %d", i, len(real), subs[i].Dropped(), total)
		}
		ids := make(map[string]struct{}, len(real))
		for _, e := range real {
			if e.Stream != stream {
				t.Errorf("subscriber %d: event from stream %q, want %q", i, e.Stream, stream)
			}
			ids[e.ID] = struct{}{}
		}
		if len(ids) != len(real) {
			t.Errorf("subscriber %d: %d distinct IDs for %d events, want no duplicates", i, len(ids), len(real))
		}
		seqs := seqsOf(evs)
		if !slices.IsSorted(seqs) || hasAdjacentDuplicates(seqs) {
			t.Errorf("subscriber %d: seqs are not strictly increasing", i)
		}
		if subs[i].Dropped() == 0 && !slices.Equal(seqs, allSeqs(total)) {
			t.Errorf("subscriber %d: without drops the seqs must be exactly 1..%d", i, total)
		}
		checkAccounting(t, evs, stream, total, subs[i].Dropped())
	}

	// The retained ring holds the newest events with their sequence intact.
	retained, err := b.Replay(context.Background(), Cursor{Stream: stream}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(retained) != DefaultRetain || retained[0].Seq != total-DefaultRetain+1 || retained[len(retained)-1].Seq != total {
		t.Errorf("Replay retained %d events from %d to %d, want %d ending at %d", len(retained), retained[0].Seq, retained[len(retained)-1].Seq, DefaultRetain, total)
	}
}

func hasAdjacentDuplicates(seqs []uint64) bool {
	for i := 1; i < len(seqs); i++ {
		if seqs[i] == seqs[i-1] {
			return true
		}
	}
	return false
}

func allSeqs(n uint64) []uint64 {
	out := make([]uint64, n)
	for i := range out {
		out[i] = uint64(i) + 1
	}
	return out
}

func TestConcurrent_CloseWhilePublishing(t *testing.T) {
	b := newBus(t, Options{})
	s, err := b.Subscribe(context.Background(), Filter{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range s.Events() {
		}
	}()

	const publishers = 8
	var wg sync.WaitGroup
	errs := make(chan error, publishers)
	for range publishers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 1000 {
				if _, err := b.Publish(context.Background(), "task/closing", KindTaskProgress, Origin{}, nil); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	time.Sleep(2 * time.Millisecond)
	if err := b.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrClosed) {
			t.Errorf("Publish during Close: %v, want nil or ErrClosed", err)
		}
	}
	select {
	case <-done:
	case <-time.After(testTimeout):
		t.Fatal("subscription channel not closed after Close")
	}
}
