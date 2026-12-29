package lease_test

import (
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"mssh/internal/lease"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time          { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

func newClock() *clock { return &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)} }

func TestPOC04_AcquireRenewValidateRelease(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(10*time.Second, lease.WithClock(ck.Now))
	l, err := m.Acquire("s1", "agent-a", 0)
	if err != nil || l.Epoch != 1 || l.Mode != lease.ModeAcquired {
		t.Fatalf("acquire = %+v, %v", l, err)
	}
	if err := m.Validate("s1", "agent-a", 1); err != nil {
		t.Fatalf("validate: %v", err)
	}
	ck.Advance(9 * time.Second)
	if got := l.Remaining(ck.Now()); got != time.Second {
		t.Fatalf("remaining = %v, want 1s", got)
	}
	if _, err := m.Renew("s1", "agent-a", 1, 0); err != nil {
		t.Fatalf("renew: %v", err)
	}
	ck.Advance(9 * time.Second)
	if err := m.Validate("s1", "agent-a", 1); err != nil {
		t.Fatalf("validate after renew: %v", err)
	}
	// Wrong holder / wrong epoch are rejected.
	if err := m.Validate("s1", "agent-b", 1); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("other holder: %v", err)
	}
	if err := m.Validate("s1", "agent-a", 0); !errors.Is(err, lease.ErrStale) {
		t.Fatalf("wrong epoch: %v", err)
	}
	if err := m.Release("s1", "agent-a", 1); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := m.Validate("s1", "agent-a", 1); !errors.Is(err, lease.ErrReleased) {
		t.Fatalf("validate after release: %v", err)
	}
	if err := m.Validate("s2", "agent-a", 1); !errors.Is(err, lease.ErrNone) {
		t.Fatalf("unknown session: %v", err)
	}
	// A new holder after release gets a fresh epoch; the old one is stale.
	l2, err := m.Acquire("s1", "agent-b", 0)
	if err != nil || l2.Epoch != 2 {
		t.Fatalf("second acquire = %+v, %v", l2, err)
	}
	if err := m.Validate("s1", "agent-a", 1); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("old holder after re-acquire: %v", err)
	}
}

func TestPOC04_SecondWriterRejectedWhileActive(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(10*time.Second, lease.WithClock(ck.Now))
	if _, err := m.Acquire("s1", "agent-a", 0); err != nil {
		t.Fatal(err)
	}
	_, err := m.Acquire("s1", "agent-b", 0)
	if !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("want ErrTaken, got %v", err)
	}
	if err.Error() != "lease: session is held by another writer: holder=\"agent-a\" epoch=1" {
		t.Fatalf("error text = %q", err.Error())
	}
	// Same holder re-acquiring just refreshes (keeps the epoch).
	l, err := m.Acquire("s1", "agent-a", 0)
	if err != nil || l.Epoch != 1 || l.Mode != lease.ModeRenewed {
		t.Fatalf("re-acquire = %+v, %v", l, err)
	}
}

func TestPOC04_ExpiryAndReclaim(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(5*time.Second, lease.WithClock(ck.Now))
	l, _ := m.Acquire("s1", "agent-a", 0)
	ck.Advance(6 * time.Second)
	// Expired holder may not write.
	if err := m.WithWrite("s1", "agent-a", l.Epoch, func() error { return nil }); !errors.Is(err, lease.ErrExpired) {
		t.Fatalf("write after expiry: %v", err)
	}
	// Expired lease cannot be renewed; the holder must re-acquire.
	if _, err := m.Renew("s1", "agent-a", l.Epoch, 0); !errors.Is(err, lease.ErrExpired) {
		t.Fatalf("renew after expiry: %v", err)
	}
	// Anyone (including the same holder) may reclaim; epoch advances.
	l2, err := m.Acquire("s1", "agent-b", 0)
	if err != nil || l2.Mode != lease.ModeReclaimed || l2.Epoch != 2 {
		t.Fatalf("reclaim = %+v, %v", l2, err)
	}
	// The expired holder's old epoch is now stale *and* taken: holder check first.
	if err := m.Validate("s1", "agent-a", l.Epoch); !errors.Is(err, lease.ErrTaken) {
		t.Fatalf("old holder after reclaim: %v", err)
	}
}

func TestPOC04_ForceTakeoverInvalidatesPreviousWriter(t *testing.T) {
	ck := newClock()
	var events []string
	m := lease.NewManager(10*time.Second, lease.WithClock(ck.Now), lease.WithObserver(func(l lease.Lease, ev string) {
		events = append(events, ev+":"+l.Holder)
	}))
	if _, err := m.Acquire("s1", "agent-a", 0); err != nil {
		t.Fatal(err)
	}
	var ran int32
	if err := m.WithWrite("s1", "agent-a", 1, func() error { atomic.AddInt32(&ran, 1); return nil }); err != nil {
		t.Fatal(err)
	}
	l, err := m.ForceTakeover("s1", "human-1", "operator intervention")
	if err != nil || l.Mode != lease.ModeTakeover || l.Epoch != 2 || l.Reason != "operator intervention" {
		t.Fatalf("takeover = %+v, %v", l, err)
	}
	// Previous writer: every write is refused and never runs.
	err = m.WithWrite("s1", "agent-a", 1, func() error { atomic.AddInt32(&ran, 1); return nil })
	if !errors.Is(err, lease.ErrTaken) || atomic.LoadInt32(&ran) != 1 {
		t.Fatalf("old writer after takeover: err=%v ran=%d", err, ran)
	}
	if err := m.Validate("s1", "human-1", 2); err != nil {
		t.Fatalf("new holder validate: %v", err)
	}
	cur, ok := m.Current("s1")
	if !ok || cur.Holder != "human-1" {
		t.Fatalf("current = %+v", cur)
	}
	want := []string{"acquired:agent-a", "takeover:human-1"}
	if len(events) != 2 || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("events = %v", events)
	}
	m.Forget("s1")
	if _, ok := m.Current("s1"); ok {
		t.Fatal("lease survived Forget")
	}
}

// Two writers race for one session: exactly one wins, and the loser's writes
// never run. This mirrors "two clients grab the same terminal at once".
func TestPOC04_ConcurrentGrabHasSingleWinner(t *testing.T) {
	m := lease.NewManager(time.Minute)
	const n = 16
	var wg sync.WaitGroup
	var wins, losses atomic.Int32
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			holder := "h" + string(rune('a'+i))
			_, err := m.Acquire("race", holder, 0)
			if err == nil {
				wins.Add(1)
				return
			}
			if errors.Is(err, lease.ErrTaken) {
				losses.Add(1)
				return
			}
			t.Errorf("unexpected error: %v", err)
		}(i)
	}
	wg.Wait()
	if wins.Load() != 1 || losses.Load() != n-1 {
		t.Fatalf("wins=%d losses=%d", wins.Load(), losses.Load())
	}
	cur, _ := m.Current("race")
	if cur.Epoch != 1 || len(cur.Holder) != 2 {
		t.Fatalf("winner = %+v", cur)
	}
}

// A writer that keeps renewing keeps the lease across many TTLs; a writer
// that stops renewing loses it at expiry.
func TestPOC04_HeartbeatKeepsLease(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(time.Second, lease.WithClock(ck.Now))
	l, _ := m.Acquire("s1", "agent-a", 0)
	for i := 0; i < 10; i++ {
		ck.Advance(500 * time.Millisecond)
		var err error
		l, err = m.Renew("s1", "agent-a", l.Epoch, 0)
		if err != nil {
			t.Fatalf("renew %d: %v", i, err)
		}
	}
	if err := m.Validate("s1", "agent-a", l.Epoch); err != nil {
		t.Fatalf("still held: %v", err)
	}
	ck.Advance(2 * time.Second)
	if err := m.Validate("s1", "agent-a", l.Epoch); !errors.Is(err, lease.ErrExpired) {
		t.Fatalf("after silence: %v", err)
	}
}

func TestPOC04_InvalidArguments(t *testing.T) {
	m := lease.NewManager(0)
	if m.TTL() != 30*time.Second {
		t.Fatalf("default ttl = %v", m.TTL())
	}
	if _, err := m.Acquire("s", "", 0); err == nil {
		t.Fatal("empty holder accepted")
	}
	if _, err := m.ForceTakeover("s", "", ""); err == nil {
		t.Fatal("empty takeover holder accepted")
	}
}

func TestReturnedLeasesAreCopies(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(10*time.Second, lease.WithClock(ck.Now))
	l, err := m.Acquire("s1", "agent-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Renew("s1", "agent-a", 1, 0); err != nil {
		t.Fatal(err)
	}
	if got := l.Remaining(ck.Now()); got != 10*time.Second {
		t.Fatalf("returned lease aliased manager state: remaining=%v, want 10s (the value at acquisition)", got)
	}
	if _, err := m.ForceTakeover("s1", "human", "ops"); err != nil {
		t.Fatal(err)
	}
	if l.Holder != "agent-a" || l.Epoch != 1 || l.Released {
		t.Fatalf("acquired lease mutated by takeover: %+v", *l)
	}
	// A concurrent reader of a returned lease never races with renewals.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			_ = l.Remaining(ck.Now())
			_ = l.Epoch
		}
	}()
	for i := 0; i < 200; i++ {
		if _, err := m.Renew("s1", "human", 2, 0); err != nil {
			t.Fatal(err)
		}
	}
	<-done
}

func TestObserverMayCallBackIntoManager(t *testing.T) {
	ck := newClock()
	var seen []string
	var m *lease.Manager
	m = lease.NewManager(10*time.Second, lease.WithClock(ck.Now), lease.WithObserver(func(l lease.Lease, event string) {
		// Observers run without the manager lock, so this must not deadlock.
		if _, ok := m.Current(l.Session); !ok && event != "released" {
			t.Errorf("observer: lease not visible during %s", event)
		}
		seen = append(seen, event)
	}))
	if _, err := m.Acquire("s1", "agent-a", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Renew("s1", "agent-a", 1, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.Release("s1", "agent-a", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := m.ForceTakeover("s1", "human", "ops"); err != nil {
		t.Fatal(err)
	}
	want := []string{"acquired", "renewed", "released", "takeover"}
	if len(seen) != len(want) {
		t.Fatalf("events = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("events = %v, want %v", seen, want)
		}
	}
}

func TestForgetKeepsEpochCounter(t *testing.T) {
	ck := newClock()
	m := lease.NewManager(10*time.Second, lease.WithClock(ck.Now))
	if _, err := m.Acquire("s1", "agent-a", 0); err != nil {
		t.Fatal(err)
	}
	m.Forget("s1")
	l, err := m.Acquire("s1", "agent-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if l.Epoch != 2 {
		t.Fatalf("epoch after Forget+Acquire = %d, want 2 (counter must not reset)", l.Epoch)
	}
	if err := m.Validate("s1", "agent-a", 1); !errors.Is(err, lease.ErrStale) {
		t.Fatalf("stale epoch accepted after session id reuse: %v", err)
	}
}

func TestRevokeHolderAndAllMakeWritesFail(t *testing.T) {
	var events []string
	m := lease.NewManager(10*time.Second, lease.WithObserver(func(_ lease.Lease, event string) {
		events = append(events, event)
	}))
	a1, err := m.Acquire("s1", "agent-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire("s2", "agent-a", 0); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Acquire("s3", "agent-b", 0); err != nil {
		t.Fatal(err)
	}
	revoked := m.RevokeHolder("agent-a", "client revoked")
	if len(revoked) != 2 {
		t.Fatalf("RevokeHolder revoked %d leases, want 2", len(revoked))
	}
	for _, l := range revoked {
		if !l.Released || l.Reason != "client revoked" {
			t.Errorf("revoked lease = %+v, want released with reason", l)
		}
	}
	if err := m.Validate("s1", "agent-a", a1.Epoch); !errors.Is(err, lease.ErrReleased) {
		t.Errorf("revoked holder Validate err = %v, want ErrReleased", err)
	}
	if err := m.Validate("s3", "agent-b", 1); err != nil {
		t.Errorf("other holder Validate: %v", err)
	}
	// Revoking the same holder again is a no-op: released leases are skipped.
	if again := m.RevokeHolder("agent-a", "again"); len(again) != 0 {
		t.Errorf("second RevokeHolder = %d, want 0", len(again))
	}
	rest := m.RevokeAll("emergency stop")
	if len(rest) != 1 || rest[0].Holder != "agent-b" || rest[0].Reason != "emergency stop" {
		t.Fatalf("RevokeAll = %+v, want the remaining holder", rest)
	}
	if err := m.Validate("s3", "agent-b", 1); !errors.Is(err, lease.ErrReleased) {
		t.Errorf("RevokeAll left s3 writable: %v", err)
	}
	if len(events) != 6 {
		t.Errorf("events = %v, want 3 acquires and 3 revocations", events)
	}
}

func TestRevokeDoesNotRenewEpochButAcquireCanReuse(t *testing.T) {
	m := lease.NewManager(10 * time.Second)
	l, err := m.Acquire("s1", "agent-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	m.RevokeHolder("agent-a", "paused")
	next, err := m.Acquire("s1", "agent-b", 0)
	if err != nil {
		t.Fatal(err)
	}
	if next.Epoch <= l.Epoch {
		t.Fatalf("epoch after revocation = %d, want > %d", next.Epoch, l.Epoch)
	}
	if err := m.Validate("s1", "agent-a", l.Epoch); !errors.Is(err, lease.ErrTaken) {
		t.Errorf("revoked holder after takeover Validate = %v, want ErrTaken", err)
	}
}
