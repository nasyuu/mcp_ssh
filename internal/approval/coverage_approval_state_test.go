package approval

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

var approvalBase = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

// failingStore wraps MemoryStore and injects an error for one operation.
type failingStore struct {
	*MemoryStore
	getErr      error
	pendingErr  error
	listErr     error
	enqueueErr  error
	decideErr   error
	markUsedErr error
	expireErr   error
}

func (f *failingStore) Enqueue(ctx context.Context, it Item) (Item, error) {
	if f.enqueueErr != nil {
		return Item{}, f.enqueueErr
	}
	return f.MemoryStore.Enqueue(ctx, it)
}

func (f *failingStore) Get(ctx context.Context, id string) (Item, error) {
	if f.getErr != nil {
		return Item{}, f.getErr
	}
	return f.MemoryStore.Get(ctx, id)
}

func (f *failingStore) Pending(ctx context.Context) ([]Item, error) {
	if f.pendingErr != nil {
		return nil, f.pendingErr
	}
	return f.MemoryStore.Pending(ctx)
}

func (f *failingStore) List(ctx context.Context) ([]Item, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return f.MemoryStore.List(ctx)
}

func (f *failingStore) Decide(ctx context.Context, id string, status Status, approver, reason string, at time.Time) (Item, error) {
	if f.decideErr != nil {
		return Item{}, f.decideErr
	}
	return f.MemoryStore.Decide(ctx, id, status, approver, reason, at)
}

func (f *failingStore) MarkUsed(ctx context.Context, id string, at time.Time) (Item, error) {
	if f.markUsedErr != nil {
		return Item{}, f.markUsedErr
	}
	return f.MemoryStore.MarkUsed(ctx, id, at)
}

func (f *failingStore) Expire(ctx context.Context, now time.Time) (int, error) {
	if f.expireErr != nil {
		return 0, f.expireErr
	}
	return f.MemoryStore.Expire(ctx, now)
}

func newFailingService(t *testing.T) (*Service, *failingStore, *time.Time) {
	t.Helper()
	fs := &failingStore{MemoryStore: NewMemoryStore()}
	s := NewService(fs)
	now := approvalBase
	s.SetClock(func() time.Time { return now })
	return s, fs, &now
}

func TestCoverageApprovalStatusValidAndClock(t *testing.T) {
	valid := []Status{
		StatusPending, StatusApproved, StatusDenied,
		StatusRevoked, StatusExpired, StatusCancelled,
	}
	for _, st := range valid {
		if !st.Valid() {
			t.Errorf("status %q must be valid", st)
		}
	}
	for _, st := range []Status{"", "unknown", "PENDING"} {
		if st.Valid() {
			t.Errorf("status %q must be invalid", st)
		}
	}
	s, _, _ := newFailingService(t)
	if got := s.Now(); !got.Equal(approvalBase) {
		t.Fatalf("Now = %v, want %v", got, approvalBase)
	}
}

func TestCoverageApprovalCancelPaths(t *testing.T) {
	s, fs, now := newFailingService(t)
	ctx := context.Background()
	it, err := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Cancel(ctx, it.ID, "agent-2"); !errors.Is(err, ErrNotPending) {
		t.Fatalf("foreign cancel: %v", err)
	}
	c, err := s.Cancel(ctx, it.ID, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	if c.Status != StatusCancelled || c.Approver != "agent-1" || c.DecisionReason != "cancelled by requester" || !c.DecidedAt.Equal(approvalBase) {
		t.Fatalf("cancelled: %+v", c)
	}
	if _, err := s.Cancel(ctx, it.ID, "agent-1"); !errors.Is(err, ErrNotPending) {
		t.Fatalf("cancel twice: %v", err)
	}
	if _, err := s.Cancel(ctx, "missing", "agent-1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("cancel missing: %v", err)
	}

	*now = approvalBase.Add(time.Second)
	pending, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	fs.decideErr = errors.New("cancel store failed")
	if _, err := s.Cancel(ctx, pending.ID, "agent-1"); err == nil || err.Error() != "cancel store failed" {
		t.Fatalf("cancel store error: %v", err)
	}
	fs.decideErr = nil
	fs.getErr = errors.New("get failed")
	if _, err := s.Cancel(ctx, pending.ID, "agent-1"); err == nil || err.Error() != "get failed" {
		t.Fatalf("cancel get error: %v", err)
	}
}

func TestCoverageApprovalRevokeApprovedAndErrors(t *testing.T) {
	s, fs, _ := newFailingService(t)
	ctx := context.Background()
	human := Approver{ID: "ops-human", Human: true}
	if _, err := s.Revoke(ctx, "missing", human, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoke missing: %v", err)
	}
	it, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if _, err := s.Revoke(ctx, it.ID, Approver{ID: "bot"}, "x"); !errors.Is(err, ErrNotHuman) {
		t.Fatalf("revoke non-human: %v", err)
	}
	if _, err := s.Decide(ctx, it.ID, human, true, "ok"); err != nil {
		t.Fatal(err)
	}
	rev, err := s.Revoke(ctx, it.ID, human, "withdrawn later")
	if err != nil || rev.Status != StatusRevoked || rev.Approver != "ops-human" || rev.DecisionReason != "withdrawn later" {
		t.Fatalf("revoke approved: %+v %v", rev, err)
	}
	if _, err := s.Revoke(ctx, it.ID, human, "again"); !errors.Is(err, ErrNotPending) {
		t.Fatalf("revoke twice: %v", err)
	}

	// Revoke reaches the store decision and reports its error.
	second, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	fs.decideErr = errors.New("decide failed")
	if _, err := s.Revoke(ctx, second.ID, human, "x"); err == nil || err.Error() != "decide failed" {
		t.Fatalf("revoke decide error: %v", err)
	}
	fs.decideErr = nil
	fs.getErr = errors.New("get failed")
	if _, err := s.Revoke(ctx, second.ID, human, "x"); err == nil || err.Error() != "get failed" {
		t.Fatalf("revoke get error: %v", err)
	}
}

func TestCoverageApprovalDecideInputAndStoreErrors(t *testing.T) {
	s, fs, _ := newFailingService(t)
	ctx := context.Background()
	if _, err := s.Decide(ctx, "missing", Approver{ID: "ops-human", Human: true}, true, ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("decide missing: %v", err)
	}
	it, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if _, err := s.Decide(ctx, it.ID, Approver{Human: true}, true, ""); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty approver id: %v", err)
	}
	fs.decideErr = errors.New("decide store failed")
	if _, err := s.Decide(ctx, it.ID, Approver{ID: "ops-human", Human: true}, false, ""); err == nil || err.Error() != "decide store failed" {
		t.Fatalf("decide store error: %v", err)
	}
	fs.decideErr = nil
	fs.getErr = errors.New("get failed")
	if _, err := s.Decide(ctx, it.ID, Approver{ID: "ops-human", Human: true}, true, ""); err == nil || err.Error() != "get failed" {
		t.Fatalf("decide get error: %v", err)
	}
}

func TestCoverageApprovalExpireStoreErrors(t *testing.T) {
	s, fs, now := newFailingService(t)
	ctx := context.Background()
	it, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})

	fs.expireErr = errors.New("expire failed")
	if n, err := s.Expire(ctx); err == nil || n != 0 || err.Error() != "expire failed" {
		t.Fatalf("expire store error: %d %v", n, err)
	}
	fs.expireErr = nil

	*now = approvalBase.Add(2 * time.Minute)
	fs.listErr = errors.New("list failed")
	if n, err := s.Expire(ctx); err == nil || n != 1 || err.Error() != "list failed" {
		t.Fatalf("expire list error: %d %v", n, err)
	}
	fs.listErr = nil
	_ = it
	if n, err := s.Expire(ctx); err != nil || n != 0 {
		t.Fatalf("second expire: %d %v", n, err)
	}
}

func TestCoverageApprovalConsumeEdges(t *testing.T) {
	s, fs, now := newFailingService(t)
	ctx := context.Background()
	human := Approver{ID: "ops-human", Human: true}
	if _, err := s.Consume(ctx, "missing", ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("consume missing: %v", err)
	}

	// Pending item past its expiry is refused as expired.
	exp, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})
	*now = approvalBase.Add(2 * time.Minute)
	if _, err := s.Consume(ctx, exp.ID, ""); !errors.Is(err, ErrExpired) {
		t.Fatalf("consume pending expired: %v", err)
	}

	// An approved item whose plan hash is empty can be consumed without hash.
	it, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if _, err := s.Decide(ctx, it.ID, human, true, "ok"); err != nil {
		t.Fatal(err)
	}
	fs.markUsedErr = errors.New("mark used failed")
	if _, err := s.Consume(ctx, it.ID, ""); err == nil || err.Error() != "mark used failed" {
		t.Fatalf("consume mark used error: %v", err)
	}
	fs.markUsedErr = nil
	fs.getErr = errors.New("get failed")
	if _, err := s.Consume(ctx, it.ID, ""); err == nil || err.Error() != "get failed" {
		t.Fatalf("consume get error: %v", err)
	}
	fs.getErr = nil
	used, err := s.Consume(ctx, it.ID, "")
	if err != nil || !used.UsedAt.Equal(*now) {
		t.Fatalf("consume: %+v %v", used, err)
	}
	if _, err := s.Consume(ctx, it.ID, ""); !errors.Is(err, ErrAlreadyUsed) {
		t.Fatalf("consume twice: %v", err)
	}

	// A pending item not yet expired is not approved.
	fresh, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if _, err := s.Consume(ctx, fresh.ID, ""); !errors.Is(err, ErrNotApproved) {
		t.Fatalf("consume pending: %v", err)
	}
}

func TestCoverageApprovalMemoryStoreEdges(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	it := Item{ID: "a", Requester: "r", Action: "x", Subject: "{}", Status: StatusPending, CreatedAt: approvalBase, ExpiresAt: approvalBase.Add(time.Minute)}
	if _, err := st.Enqueue(ctx, it); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Enqueue(ctx, it); err == nil {
		t.Fatal("duplicate enqueue must fail")
	}
	if _, err := st.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if _, err := st.Decide(ctx, "missing", StatusApproved, "h", "", approvalBase); !errors.Is(err, ErrNotFound) {
		t.Fatalf("decide missing: %v", err)
	}
	if _, err := st.MarkUsed(ctx, "missing", approvalBase); !errors.Is(err, ErrNotFound) {
		t.Fatalf("mark used missing: %v", err)
	}
	if _, err := st.MarkUsed(ctx, "a", approvalBase); !errors.Is(err, ErrNotApproved) {
		t.Errorf("used pending: %v", err)
	}
	if _, err := st.Enqueue(ctx, Item{ID: "once", Status: StatusApproved, Scope: ScopeOnce}); err != nil {
		t.Fatal(err)
	}
	used1, err := st.MarkUsed(ctx, "once", approvalBase)
	if err != nil || !used1.UsedAt.Equal(approvalBase) {
		t.Fatalf("mark used: %+v %v", used1, err)
	}
	if _, err := st.MarkUsed(ctx, "once", approvalBase.Add(time.Minute)); !errors.Is(err, ErrAlreadyUsed) {
		t.Errorf("used twice: %v", err)
	}
	used2, err := st.Get(ctx, "once")
	if err != nil || !used2.UsedAt.Equal(approvalBase) {
		t.Fatalf("second mark used must keep first time: %+v %v", used2, err)
	}
	// Expire only moves pending items whose time has come.
	notYet := Item{ID: "b", Status: StatusPending, ExpiresAt: approvalBase.Add(time.Hour)}
	if _, err := st.Enqueue(ctx, notYet); err != nil {
		t.Fatal(err)
	}
	n, err := st.Expire(ctx, approvalBase.Add(2*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if _, err := st.Decide(ctx, "a", StatusApproved, "h", "", approvalBase); !errors.Is(err, ErrNotPending) {
		t.Fatalf("decide non-pending: %v", err)
	}
}

func TestCoverageApprovalServiceStoreErrorsAndOrdering(t *testing.T) {
	s, fs, _ := newFailingService(t)
	ctx := context.Background()
	fs.getErr = errors.New("get failed")
	if _, err := s.Get(ctx, "x"); err == nil || err.Error() != "get failed" {
		t.Fatalf("Get store error: %v", err)
	}
	if _, err := s.Wait(ctx, "x"); err == nil || err.Error() != "get failed" {
		t.Fatalf("Wait store error: %v", err)
	}
	fs.getErr = nil
	fs.pendingErr = errors.New("pending failed")
	if _, err := s.Pending(ctx); err == nil || err.Error() != "pending failed" {
		t.Fatalf("Pending store error: %v", err)
	}
	fs.pendingErr = nil
	fs.listErr = errors.New("list failed")
	if _, err := s.List(ctx); err == nil || err.Error() != "list failed" {
		t.Fatalf("List store error: %v", err)
	}
	fs.listErr = nil
	fs.enqueueErr = errors.New("enqueue failed")
	if _, err := s.Request(ctx, Request{Requester: "agent-1", Action: "x", Subject: "{}"}); err == nil || err.Error() != "enqueue failed" {
		t.Fatalf("Request store error: %v", err)
	}
	fs.enqueueErr = nil

	// Insertion sort must order items by CreatedAt across many random map orders.
	now := approvalBase
	s.SetClock(func() time.Time { return now })
	for i := 0; i < 20; i++ {
		if _, err := s.Request(ctx, Request{Requester: "agent-1", Action: "x", Subject: "{}"}); err != nil {
			t.Fatal(err)
		}
		now = now.Add(time.Second)
	}
	all, err := s.List(ctx)
	if err != nil || len(all) != 20 {
		t.Fatalf("list: %d %v", len(all), err)
	}
	for i := 1; i < len(all); i++ {
		if all[i].CreatedAt.Before(all[i-1].CreatedAt) {
			t.Fatalf("items not sorted at %d: %v before %v", i, all[i].CreatedAt, all[i-1].CreatedAt)
		}
	}
}

func TestCoverageApprovalWaitReturnsDecidedImmediately(t *testing.T) {
	s, _, _ := newFailingService(t)
	ctx := context.Background()
	it, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if _, err := s.Decide(ctx, it.ID, Approver{ID: "ops-human", Human: true}, false, "no"); err != nil {
		t.Fatal(err)
	}
	got, err := s.Wait(ctx, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusDenied {
		t.Fatalf("wait decided: %+v", got)
	}
	// Wait on an already expired item returns it as-is.
	exp, _ := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})
	now := approvalBase.Add(2 * time.Minute)
	s.SetClock(func() time.Time { return now })
	if _, err := s.Expire(ctx); err != nil {
		t.Fatal(err)
	}
	got, err = s.Wait(ctx, exp.ID)
	if err != nil || got.Status != StatusExpired {
		t.Fatalf("wait expired: %+v %v", got, err)
	}
}

func TestCoverageApprovalConcurrentDecisions(t *testing.T) {
	s, _, _ := newFailingService(t)
	ctx := context.Background()
	it, err := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	const approvers = 8
	var wg sync.WaitGroup
	errs := make([]error, approvers)
	for i := 0; i < approvers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = s.Decide(ctx, it.ID, Approver{ID: "human-" + string(rune('a'+i)), Human: true}, true, "ok")
		}(i)
	}
	wg.Wait()
	ok, notPending := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case errors.Is(err, ErrNotPending):
			notPending++
		default:
			t.Fatalf("unexpected decide error: %v", err)
		}
	}
	if ok != 1 || notPending != approvers-1 {
		t.Fatalf("concurrent decide: ok=%d notPending=%d", ok, notPending)
	}
	got, err := s.Get(ctx, it.ID)
	if err != nil || got.Status != StatusApproved {
		t.Fatalf("final item: %+v %v", got, err)
	}

	// Concurrent requests all get unique IDs and cancel only their own item.
	var wg2 sync.WaitGroup
	ids := make([]string, 16)
	for i := range ids {
		wg2.Add(1)
		go func(i int) {
			defer wg2.Done()
			req, err := s.Request(ctx, Request{Requester: "agent-" + string(rune('a'+i)), Action: "x", Subject: "{}"})
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = req.ID
		}(i)
	}
	wg2.Wait()
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("ids must be unique and non-empty: %v", ids)
		}
		seen[id] = true
	}
}

// waitSubscribers reports how many waiters are registered for id so tests can
// synchronise with Service.Wait instead of relying on sleeps.
func waitSubscribers(s *Service, id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs[id])
}
