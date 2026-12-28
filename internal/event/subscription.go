package event

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
)

// Filter selects the events a subscription receives. An empty filter matches
// every event.
type Filter struct {
	Streams []string // stream names; empty means every stream
	Kinds   []Kind   // event kinds; empty means every kind
}

// Subscription is a live stream of events. Events are delivered in Seq order
// per stream through Events; a subscriber that falls behind has its buffer
// pruned as described in the package documentation. Call Close when done.
type Subscription struct {
	bus      *Bus
	ctx      context.Context
	out      chan Event
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	wake     chan struct{}
	buffer   int
	Streams  map[string]struct{}
	Kinds    map[Kind]struct{}

	mu         sync.Mutex
	queue      []entry // real events and synthetic markers, oldest first
	waiting    int     // real events in queue
	inHand     bool    // the forwarder holds a real event it is trying to send
	inHandKind Kind    // kind of that event
	overflowed bool    // an overflow marker is already queued for this episode
	closing    bool

	dropped atomic.Uint64
}

// entry is one queued item: a published event or a synthetic gap marker.
type entry struct {
	ev  Event
	gap bool
}

func (s *Subscription) matches(e Event) bool {
	if len(s.Streams) > 0 {
		if _, ok := s.Streams[e.Stream]; !ok {
			return false
		}
	}
	if len(s.Kinds) > 0 {
		if _, ok := s.Kinds[e.Kind]; !ok {
			return false
		}
	}
	return true
}

// Subscribe returns a subscription for the events matching f that are
// published after the call. Each cursor first replays the retained events of
// its stream with Seq greater than the cursor, in Seq order, before the live
// events; a cursor on a stream that retains nothing replays nothing.
//
// A nil context, an empty cursor stream and two cursors for one stream are
// ErrInvalid. A cursor older than the retained events is a
// *CursorExpiredError and no subscription is created. When ctx is done the
// subscription's channel is closed.
func (b *Bus) Subscribe(ctx context.Context, f Filter, cursors ...Cursor) (*Subscription, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	s := &Subscription{
		bus:     b,
		ctx:     ctx,
		out:     make(chan Event),
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
		wake:    make(chan struct{}, 1),
		buffer:  b.buffer,
		Streams: make(map[string]struct{}, len(f.Streams)),
		Kinds:   make(map[Kind]struct{}, len(f.Kinds)),
	}
	for _, name := range f.Streams {
		s.Streams[name] = struct{}{}
	}
	for _, k := range f.Kinds {
		s.Kinds[k] = struct{}{}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ErrClosed
	}
	replay, err := b.replayPlan(cursors)
	if err != nil {
		b.mu.Unlock()
		return nil, err
	}
	b.subs[s] = struct{}{}
	for _, e := range replay {
		s.enqueue(e)
	}
	b.mu.Unlock()
	go s.run()
	return s, nil
}

// replayPlan returns the retained events following each cursor, in cursor
// order, with cloned payloads. It must be called with b.mu held.
func (b *Bus) replayPlan(cursors []Cursor) ([]Event, error) {
	var plan []Event
	seen := make(map[string]struct{}, len(cursors))
	for _, c := range cursors {
		if c.Stream == "" {
			return nil, fmt.Errorf("%w: cursor with an empty stream", ErrInvalid)
		}
		if _, dup := seen[c.Stream]; dup {
			return nil, fmt.Errorf("%w: duplicate cursor for stream %q", ErrInvalid, c.Stream)
		}
		seen[c.Stream] = struct{}{}
		events, err := b.since(c, 0)
		if err != nil {
			return nil, err
		}
		for i := range events {
			events[i].Payload = copyPayload(events[i].Payload)
		}
		plan = append(plan, events...)
	}
	return plan, nil
}

// Events returns the channel the subscription delivers on. It is closed when
// the subscription ends.
func (s *Subscription) Events() <-chan Event {
	return s.out
}

// Dropped returns the number of real events the subscription dropped because
// its buffer was full. Gap markers are not counted.
func (s *Subscription) Dropped() uint64 {
	return s.dropped.Load()
}

// Close ends the subscription: its channel is closed before Close returns and
// events still buffered are discarded. Close is idempotent.
func (s *Subscription) Close() error {
	s.bus.remove(s)
	s.shutdown()
	return nil
}

func (s *Subscription) shutdown() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
	s.stopOnce.Do(func() { close(s.stop) })
	s.signal()
	<-s.done
}

func (s *Subscription) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// enqueue buffers e for delivery. The bus calls it with b.mu held, so events
// reach the queue in Seq order.
//
// When the buffer is full the oldest non-terminal event is dropped and a gap
// marker takes its place, so the subscriber always holds the newest events.
// Terminal events are never dropped: a buffer that holds only terminal events
// grows for them and reports an overflow marker, while non-terminal arrivals
// on such a buffer are dropped instead.
func (s *Subscription) enqueue(e Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closing {
		return
	}
	if !s.full() {
		s.overflowed = false
		s.push(entry{ev: e})
		return
	}
	// The forwarder holds the oldest event. When it is non-terminal the
	// forwarder drops it as soon as it wakes, so this arrival may take the
	// one slot that frees, unless an earlier arrival already did.
	if s.inHand && !Terminal(s.inHandKind) && s.waiting < s.buffer {
		s.push(entry{ev: e})
		return
	}
	if i := s.oldestDroppable(); i >= 0 {
		victim := s.dropAt(i)
		s.logDrop(victim)
		s.push(entry{ev: e})
		return
	}
	if Terminal(e.Kind) {
		s.push(entry{ev: e})
		if !s.overflowed {
			s.overflowed = true
			s.push(overflowMarker(e))
			s.bus.logger.Warn("event: subscription buffer overflowed with terminal events",
				"stream", e.Stream, "seq", e.Seq, "buffer", s.buffer)
		}
		return
	}
	s.dropped.Add(1)
	s.recordTailGap(e)
	s.logDrop(e)
}

func (s *Subscription) logDrop(e Event) {
	s.bus.logger.Debug("event: subscription dropped event", "stream", e.Stream, "seq", e.Seq, "dropped", s.dropped.Load())
}

func (s *Subscription) full() bool {
	held := 0
	if s.inHand {
		held = 1
	}
	return s.waiting+held >= s.buffer
}

func (s *Subscription) push(it entry) {
	s.queue = append(s.queue, it)
	if !it.gap {
		s.waiting++
	}
}

// oldestDroppable returns the index of the oldest non-terminal real event in
// the queue, or -1 when there is none.
func (s *Subscription) oldestDroppable() int {
	for i := range s.queue {
		if !s.queue[i].gap && !Terminal(s.queue[i].ev.Kind) {
			return i
		}
	}
	return -1
}

// dropAt removes the real event at index i, counts it as dropped and places a
// gap marker at its position, extending the preceding marker of the same
// stream when the dropped range is contiguous with it. It returns the event
// that was dropped.
func (s *Subscription) dropAt(i int) Event {
	victim := s.queue[i].ev
	s.queue = append(s.queue[:i], s.queue[i+1:]...)
	s.waiting--
	s.dropped.Add(1)
	s.insertGap(i, victim)
	return victim
}

// recordTailGap appends a gap marker for an arrival that was dropped outright,
// extending the last marker of the same stream when contiguous.
func (s *Subscription) recordTailGap(e Event) {
	if n := len(s.queue); n > 0 && extendGap(&s.queue[n-1], e) {
		return
	}
	s.push(gapMarker(e))
}

// insertGap places a gap marker for one dropped event at index i, extending
// the marker before it when that describes the preceding range of the same
// stream.
func (s *Subscription) insertGap(i int, victim Event) {
	if i > 0 && extendGap(&s.queue[i-1], victim) {
		return
	}
	s.queue = append(s.queue, entry{})
	copy(s.queue[i+1:], s.queue[i:])
	s.queue[i] = gapMarker(victim)
}

// extendGap widens the gap marker in dst by victim's sequence when it
// describes the range ending right before it of the same stream, and reports
// whether it did.
func extendGap(dst *entry, victim Event) bool {
	if !dst.gap || dst.ev.Stream != victim.Stream || victim.Seq != dst.ev.Seq+1 {
		return false
	}
	dst.ev.Seq = victim.Seq
	dst.ev.Payload["to_seq"] = victim.Seq
	dst.ev.Payload["dropped"] = victim.Seq - dst.ev.Payload["from_seq"].(uint64) + 1
	return true
}

func gapMarker(victim Event) entry {
	return entry{
		gap: true,
		ev: Event{
			ID:     newIDOr(victim.ID),
			Stream: victim.Stream,
			Seq:    victim.Seq,
			Time:   victim.Time,
			Kind:   KindGap,
			Payload: map[string]any{
				"stream":   victim.Stream,
				"from_seq": victim.Seq,
				"to_seq":   victim.Seq,
				"dropped":  uint64(1),
			},
		},
	}
}

func overflowMarker(e Event) entry {
	return entry{
		gap: true,
		ev: Event{
			ID:      newIDOr(e.ID),
			Stream:  "",
			Seq:     0,
			Time:    e.Time,
			Kind:    KindGap,
			Payload: map[string]any{"overflow": true, "stream": e.Stream},
		},
	}
}

// newIDOr returns a fresh identifier for a synthetic marker, falling back to
// fallback when the random source fails.
func newIDOr(fallback string) string {
	if id, err := newID(); err == nil {
		return id
	}
	return fallback
}

// run forwards queued entries to the consumer until the subscription ends.
func (s *Subscription) run() {
	defer close(s.done)
	defer close(s.out)
	defer s.bus.remove(s)
	for {
		head, ok := s.next()
		if !ok {
			return
		}
		if !s.offer(head) {
			return
		}
	}
}

// next returns the oldest queued entry, waiting for one when the queue is
// empty. It reports false once the subscription is shutting down.
func (s *Subscription) next() (entry, bool) {
	for {
		s.mu.Lock()
		if s.closing {
			s.mu.Unlock()
			return entry{}, false
		}
		if len(s.queue) > 0 {
			head := s.queue[0]
			s.queue[0] = entry{}
			s.queue = s.queue[1:]
			if head.gap {
				s.inHand = false
			} else {
				s.inHand = true
				s.inHandKind = head.ev.Kind
				s.waiting--
			}
			s.mu.Unlock()
			return head, true
		}
		s.mu.Unlock()
		select {
		case <-s.wake:
		case <-s.stop:
			s.markClosing()
		case <-s.ctx.Done():
			s.markClosing()
		}
	}
}

func (s *Subscription) markClosing() {
	s.mu.Lock()
	s.closing = true
	s.mu.Unlock()
}

// offer hands head to the consumer. A real non-terminal event held while the
// buffer is full is the oldest event of the subscription, so it is dropped in
// favour of the newer queued ones. It reports false when the subscription
// ends.
func (s *Subscription) offer(head entry) bool {
	for {
		if !head.gap && s.displaceIfFull(head.ev) {
			return true
		}
		select {
		case s.out <- head.ev:
			if !head.gap {
				s.clearInHand()
			}
			return true
		case <-s.wake:
		case <-s.stop:
			return false
		case <-s.ctx.Done():
			return false
		}
	}
}

// clearInHand records that the event the forwarder held has been delivered, so
// that enqueue stops counting it against the buffer.
func (s *Subscription) clearInHand() {
	s.mu.Lock()
	s.inHand = false
	s.mu.Unlock()
}

// displaceIfFull drops e, which the forwarder holds, when the queue alone
// already fills the buffer. It reports whether e was dropped.
func (s *Subscription) displaceIfFull(e Event) bool {
	if Terminal(e.Kind) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.inHand || s.waiting < s.buffer {
		return false
	}
	s.inHand = false
	s.dropped.Add(1)
	s.insertGap(0, e)
	s.logDrop(e)
	return true
}
