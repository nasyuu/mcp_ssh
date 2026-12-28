package event

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"
)

// Bus is the in-process event bus. Publish, Subscribe, Replay and Oldest are
// safe for concurrent use.
type Bus struct {
	now        func() time.Time
	retain     int
	maxStreams int
	buffer     int
	redact     func(string) string
	logger     *slog.Logger

	mu      sync.Mutex
	streams map[string]*stream
	// tombstones remembers the next sequence of evicted streams so that a
	// stream published to again continues its sequence and a cursor held
	// before the eviction cannot silently resume at the wrong event. It is
	// bounded (see maxTombstones) and forgets the least recently evicted
	// stream first.
	tombstones map[string]tombstone
	subs       map[*Subscription]struct{}
	tick       uint64
	closed     bool
}

// tombstone is what the bus remembers about an evicted stream.
type tombstone struct {
	name string
	next uint64 // sequence the stream's next event would take
	tick uint64 // eviction order
}

// maxTombstones bounds the memory spent on evicted stream names.
func (b *Bus) maxTombstones() int {
	return 4 * b.maxStreams
}

// stream retains the most recent events of one stream in a ring.
type stream struct {
	name string
	ring []Event // circular buffer, capacity <= retain
	head int     // index of the oldest retained event
	n    int     // number of retained events
	next uint64  // sequence assigned to the next event
	tick uint64  // last publish counter, for least-recently-published eviction
}

// append stores e, overwriting the oldest retained event when the ring is full.
func (s *stream) append(e Event) {
	if s.n < cap(s.ring) {
		s.ring[(s.head+s.n)%cap(s.ring)] = e
		s.n++
		return
	}
	s.ring[s.head] = e
	s.head = (s.head + 1) % cap(s.ring)
}

// grow doubles the ring while it is full and still below retain.
func (s *stream) grow(retain int) {
	if s.n < cap(s.ring) || cap(s.ring) >= retain {
		return
	}
	newCap := 2 * cap(s.ring)
	if newCap == 0 {
		newCap = 1
	}
	if newCap > retain {
		newCap = retain
	}
	ring := make([]Event, newCap)
	for i := 0; i < s.n; i++ {
		ring[i] = s.ring[(s.head+i)%cap(s.ring)]
	}
	s.ring, s.head = ring, 0
}

// since appends the retained events with Seq greater than after to dst, in
// sequence order, at most limit of them when limit > 0.
func (s *stream) since(dst []Event, after uint64, limit int) []Event {
	for i := 0; i < s.n; i++ {
		if limit > 0 && len(dst) >= limit {
			break
		}
		e := s.ring[(s.head+i)%cap(s.ring)]
		if e.Seq > after {
			dst = append(dst, e)
		}
	}
	return dst
}

func (s *stream) oldest() uint64 {
	return s.ring[s.head].Seq
}

// checkContext rejects a nil context with ErrInvalid and reports a context
// that is already done.
func checkContext(ctx context.Context) error {
	if ctx == nil {
		return fmt.Errorf("%w: nil context", ErrInvalid)
	}
	return ctx.Err()
}

// Publish appends an event to stream and delivers it to every matching
// subscription without waiting for slow ones. The returned event carries the
// assigned ID, Seq and Time and its own copy of the redacted payload.
//
// A nil context, an empty stream name, an empty kind and the reserved
// KindGap are ErrInvalid; a context that is already done makes Publish
// return its error without publishing anything; after Close Publish fails
// with ErrClosed.
func (b *Bus) Publish(ctx context.Context, streamName string, kind Kind, origin Origin, payload map[string]any) (Event, error) {
	if err := checkContext(ctx); err != nil {
		return Event{}, err
	}
	if streamName == "" {
		return Event{}, fmt.Errorf("%w: empty stream", ErrInvalid)
	}
	if kind == "" || kind == KindGap {
		return Event{}, fmt.Errorf("%w: kind %q cannot be published", ErrInvalid, kind)
	}
	id, err := newID()
	if err != nil {
		return Event{}, err
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return Event{}, ErrClosed
	}
	st := b.stream(streamName)
	e := Event{
		ID:            id,
		Stream:        streamName,
		Seq:           st.next,
		Time:          b.now(),
		Kind:          kind,
		RequestID:     origin.RequestID,
		TargetID:      origin.TargetID,
		CorrelationID: origin.CorrelationID,
	}
	st.next++
	st.tick = b.tick
	b.tick++
	st.grow(b.retain)
	retained := e
	retained.Payload = b.clonePayload(payload)
	st.append(retained)
	b.logger.Debug("event: published", "stream", streamName, "kind", kind, "seq", e.Seq)

	for s := range b.subs {
		if !s.matches(e) {
			continue
		}
		delivered := e
		delivered.Payload = b.clonePayload(payload)
		s.enqueue(delivered)
		s.signal()
	}

	out := e
	out.Payload = b.clonePayload(payload)
	return out, nil
}

// stream returns the named stream, creating it and evicting the least
// recently published stream when MaxStreams would be exceeded. It must be
// called with b.mu held.
func (b *Bus) stream(name string) *stream {
	if st, ok := b.streams[name]; ok {
		return st
	}
	if len(b.streams) >= b.maxStreams {
		var victim *stream
		for _, st := range b.streams {
			if victim == nil || st.tick < victim.tick {
				victim = st
			}
		}
		b.remember(tombstone{name: victim.name, next: victim.next, tick: b.tick})
		delete(b.streams, victim.name)
		b.logger.Info("event: stream evicted", "stream", victim.name, "max_streams", b.maxStreams)
	}
	st := &stream{name: name, next: b.tombstones[name].next}
	if st.next == 0 {
		st.next = 1
	}
	b.streams[name] = st
	return st
}

// remember stores the tombstone of an evicted stream, dropping the least
// recently evicted one when the bound is reached.
func (b *Bus) remember(t tombstone) {
	if _, ok := b.tombstones[t.name]; !ok && len(b.tombstones) >= b.maxTombstones() {
		var oldest string
		var oldestTick uint64
		for name, tb := range b.tombstones {
			if oldest == "" || tb.tick < oldestTick {
				oldest, oldestTick = name, tb.tick
			}
		}
		delete(b.tombstones, oldest)
	}
	b.tombstones[t.name] = t
}

// Replay returns up to n retained events of c.Stream with Seq greater than
// c.Seq, oldest first. n <= 0 returns all of them.
//
// When events between the cursor and the oldest retained event are gone,
// Replay returns the events still available together with a
// *CursorExpiredError wrapping ErrCursorExpired; its Oldest field is the
// cursor to resume from. A stream that was never published to, or was
// evicted, replays nothing from Seq 0 and reports ErrCursorExpired for a
// later cursor (also wrapping ErrNotFound). Replay keeps working after Close.
func (b *Bus) Replay(ctx context.Context, c Cursor, n int) ([]Event, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	if c.Stream == "" {
		return nil, fmt.Errorf("%w: empty stream", ErrInvalid)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	events, err := b.since(c, n)
	for i := range events {
		events[i].Payload = copyPayload(events[i].Payload)
	}
	return events, err
}

// since returns the retained events of c.Stream after c.Seq. When they are
// not all retained it returns what is left together with the expiry error.
// A zero cursor names the first retained event and never expires. It must be
// called with b.mu held.
func (b *Bus) since(c Cursor, n int) ([]Event, error) {
	st, ok := b.streams[c.Stream]
	if !ok {
		if c.Seq > 0 {
			return nil, expiredCursor(c, 0)
		}
		return nil, nil
	}
	events := st.since(nil, c.Seq, n)
	if c.Seq > 0 && st.n > 0 && st.oldest() > c.Seq+1 {
		return events, expiredCursor(c, st.oldest())
	}
	return events, nil
}

// Oldest returns the cursor of the oldest retained event of stream. An empty
// stream name or a nil context is ErrInvalid; an unknown or evicted stream is
// ErrNotFound.
func (b *Bus) Oldest(ctx context.Context, streamName string) (Cursor, error) {
	if err := checkContext(ctx); err != nil {
		return Cursor{}, err
	}
	if streamName == "" {
		return Cursor{}, fmt.Errorf("%w: empty stream", ErrInvalid)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.streams[streamName]
	if !ok {
		return Cursor{}, fmt.Errorf("%w: %q", ErrNotFound, streamName)
	}
	return Cursor{Stream: streamName, Seq: st.oldest()}, nil
}

// Close stops the bus: every subscription channel is closed before Close
// returns, and Publish and Subscribe fail with ErrClosed. Retained events
// stay available to Replay and Oldest. Close is idempotent.
func (b *Bus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	subs := make([]*Subscription, 0, len(b.subs))
	for s := range b.subs {
		subs = append(subs, s)
	}
	b.mu.Unlock()
	for _, s := range subs {
		s.shutdown()
	}
	return nil
}

// remove forgets s so that Publish stops delivering to it.
func (b *Bus) remove(s *Subscription) {
	b.mu.Lock()
	delete(b.subs, s)
	b.mu.Unlock()
}
