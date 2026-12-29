package changeplan_test

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"mssh/internal/changeplan"
)

var base = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

type memStore struct {
	mu    sync.Mutex
	plans map[string]changeplan.Plan
	saves int
}

func newStore() *memStore { return &memStore{plans: map[string]changeplan.Plan{}} }

func (s *memStore) Load(context.Context) ([]changeplan.Plan, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]changeplan.Plan, 0, len(s.plans))
	for _, p := range s.plans {
		out = append(out, p)
	}
	return out, nil
}

func (s *memStore) Save(_ context.Context, p changeplan.Plan) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	s.plans[p.ID] = p
	return nil
}

func open(t *testing.T, st changeplan.Store, now *time.Time) *changeplan.Manager {
	t.Helper()
	m, err := changeplan.Open(context.Background(), changeplan.Options{
		Store: st,
		TTL:   10 * time.Minute,
		Now:   func() time.Time { return *now },
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func spec(owner string) changeplan.Spec {
	return changeplan.Spec{
		Owner:    owner,
		Kind:     "sync",
		Revision: "rev-1",
		Frozen:   json.RawMessage(`{"action":"sync","args":{"recursive":true}}`),
		Diff:     json.RawMessage(`{"changes":[{"path":"a.txt","action":"create"}]}`),
	}
}

func TestCreateFreezesContentAndHash(t *testing.T) {
	ctx := context.Background()
	now := base
	st := newStore()
	m := open(t, st, &now)
	p, err := m.Create(ctx, spec("agent-1"))
	if err != nil {
		t.Fatal(err)
	}
	if p.ID == "" || p.Status != changeplan.Pending || p.Owner != "agent-1" || p.Kind != "sync" {
		t.Fatalf("plan: %+v", p)
	}
	if p.Hash == "" || len(p.Hash) < 16 {
		t.Fatalf("hash: %q", p.Hash)
	}
	if !p.ExpiresAt.Equal(base.Add(10*time.Minute)) || !p.CreatedAt.Equal(base) {
		t.Fatalf("times: %+v", p)
	}
	if string(p.Frozen) != string(spec("agent-1").Frozen) || string(p.Diff) != string(spec("agent-1").Diff) {
		t.Fatalf("frozen content: %s %s", p.Frozen, p.Diff)
	}
	p2, err := m.Create(ctx, spec("agent-1"))
	if err != nil {
		t.Fatal(err)
	}
	if p2.Hash != p.Hash || p2.ID == p.ID {
		t.Fatalf("hash must be deterministic and ID unique: %q %q ids %q %q", p.Hash, p2.Hash, p.ID, p2.ID)
	}
	changed := spec("agent-1")
	changed.Revision = "rev-2"
	p3, _ := m.Create(ctx, changed)
	if p3.Hash == p.Hash {
		t.Fatal("revision change must change the hash")
	}
	changed = spec("agent-1")
	changed.Frozen = json.RawMessage(`{"action":"sync","args":{"recursive":false}}`)
	p4, _ := m.Create(ctx, changed)
	if p4.Hash == p.Hash {
		t.Fatal("frozen argument change must change the hash")
	}
}

func TestCreateValidatesInput(t *testing.T) {
	now := base
	m := open(t, newStore(), &now)
	for name, s := range map[string]changeplan.Spec{
		"no owner":     {Kind: "sync", Frozen: json.RawMessage(`{}`)},
		"no kind":      {Owner: "a", Frozen: json.RawMessage(`{}`)},
		"no frozen":    {Owner: "a", Kind: "sync"},
		"negative ttl": func() changeplan.Spec { s := spec("a"); s.TTL = -time.Second; return s }(),
	} {
		if _, err := m.Create(context.Background(), s); !errors.Is(err, changeplan.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOwnerIsolationAndQuery(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	mine, _ := m.Create(ctx, spec("agent-1"))
	if _, err := m.Create(ctx, spec("agent-2")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Get(ctx, mine.ID, "agent-2"); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("other owner must not see the plan: %v", err)
	}
	if _, err := m.Get(ctx, "missing", "agent-1"); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := m.Cancel(ctx, mine.ID, "agent-2"); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("other owner must not cancel: %v", err)
	}
	if _, _, err := m.Begin(ctx, mine.ID, "agent-2"); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("other owner must not apply: %v", err)
	}
	list, err := m.List(ctx, "agent-1")
	if err != nil || len(list) != 1 || list[0].ID != mine.ID {
		t.Fatalf("list: %+v %v", list, err)
	}
	got, err := m.Get(ctx, mine.ID, "agent-1")
	if err != nil || got.Status != changeplan.Pending {
		t.Fatalf("get: %+v %v", got, err)
	}
}

func TestPendingPlanExpiresAndCannotRun(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	now = base.Add(11 * time.Minute)
	got, err := m.Get(ctx, p.ID, "agent-1")
	if err != nil || got.Status != changeplan.Expired || got.FinishedAt.IsZero() {
		t.Fatalf("expired view: %+v %v", got, err)
	}
	if _, _, err := m.Begin(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrExpired) {
		t.Fatalf("begin expired: %v", err)
	}
	// Expiry is terminal: a late cancel must not rewrite it.
	if _, err := m.Cancel(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("cancel expired: %v", err)
	}
	if _, err := m.Finish(ctx, p.ID, changeplan.Applied, nil, ""); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("finish expired: %v", err)
	}
}

func TestBeginFinishSingleExecution(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	runCtx, started, err := m.Begin(ctx, p.ID, "agent-1")
	if err != nil || started.Status != changeplan.Running || started.StartedAt.IsZero() {
		t.Fatalf("begin: %+v %v", started, err)
	}
	if runCtx == nil || runCtx.Err() != nil {
		t.Fatalf("run context: %v", runCtx)
	}
	if _, _, err := m.Begin(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrConflict) {
		t.Fatalf("second begin: %v", err)
	}
	if _, err := m.Cancel(ctx, p.ID, "agent-2"); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("other owner cancel: %v", err)
	}
	done, err := m.Finish(ctx, p.ID, changeplan.Applied, json.RawMessage(`{"files":2}`), "")
	if err != nil || done.Status != changeplan.Applied || done.FinishedAt.IsZero() || !done.StartedAt.Equal(base) {
		t.Fatalf("finish: %+v %v", done, err)
	}
	if _, err := m.Finish(ctx, p.ID, changeplan.Failed, nil, "late failure"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("second finish must not overwrite applied: %v", err)
	}
	if _, err := m.Cancel(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("cancel after applied: %v", err)
	}
	got, _ := m.Get(ctx, p.ID, "agent-1")
	if got.Status != changeplan.Applied || string(got.Result) != `{"files":2}` {
		t.Fatalf("terminal record changed: %+v", got)
	}
	if got.StartedAt.IsZero() {
		t.Fatalf("applied plan lost its start time: %+v", got)
	}
	now = base.Add(time.Hour)
	if got, _ := m.Get(ctx, p.ID, "agent-1"); got.Status != changeplan.Applied {
		t.Fatalf("finished plan must not expire: %+v", got)
	}
}

func TestRunningPlanDoesNotExpire(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	if _, _, err := m.Begin(ctx, p.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	now = base.Add(2 * time.Hour)
	got, err := m.Get(ctx, p.ID, "agent-1")
	if err != nil || got.Status != changeplan.Running {
		t.Fatalf("running plan expired: %+v %v", got, err)
	}
}

func TestCancelPending(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	cancelled, err := m.Cancel(ctx, p.ID, "agent-1")
	if err != nil || cancelled.Status != changeplan.Cancelled || cancelled.FinishedAt.IsZero() {
		t.Fatalf("cancel: %+v %v", cancelled, err)
	}
	if _, _, err := m.Begin(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("begin cancelled: %v", err)
	}
	// Repeating cancel is idempotent and keeps the single terminal state.
	again, err := m.Cancel(ctx, p.ID, "agent-1")
	if err != nil || again.Status != changeplan.Cancelled || !again.FinishedAt.Equal(cancelled.FinishedAt) {
		t.Fatalf("repeat cancel: %+v %v", again, err)
	}
}

func TestCancelRunningWinsOverExecutionResult(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	runCtx, _, err := m.Begin(ctx, p.ID, "agent-1")
	if err != nil {
		t.Fatal(err)
	}
	req, err := m.Cancel(ctx, p.ID, "agent-1")
	if err != nil || req.Status != changeplan.Running || !req.CancelRequested {
		t.Fatalf("cancel running: %+v %v", req, err)
	}
	select {
	case <-runCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("running context was not cancelled")
	}
	// The executor reports success anyway; the single terminal state is
	// cancelled, never applied.
	final, err := m.Finish(ctx, p.ID, changeplan.Applied, json.RawMessage(`{"ok":true}`), "")
	if err != nil || final.Status != changeplan.Cancelled || final.Result != nil {
		t.Fatalf("finish after cancel: %+v %v", final, err)
	}
	if again, err := m.Cancel(ctx, p.ID, "agent-1"); err != nil || again.Status != changeplan.Cancelled {
		t.Fatalf("repeat cancel after running cancel: %+v %v", again, err)
	}
	if _, err := m.Finish(ctx, p.ID, changeplan.Failed, nil, "late"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("finish after terminal: %v", err)
	}
}

func TestFinishFailedKeepsError(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	if _, _, err := m.Begin(ctx, p.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	final, err := m.Finish(ctx, p.ID, changeplan.Failed, nil, "remote failed")
	if err != nil || final.Status != changeplan.Failed || final.Error != "remote failed" {
		t.Fatalf("failed finish: %+v %v", final, err)
	}
	if _, err := m.Finish(ctx, p.ID, changeplan.Applied, nil, ""); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("failed plan must stay failed: %v", err)
	}
	if _, err := m.Cancel(ctx, p.ID, "agent-1"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("cancel failed plan: %v", err)
	}
}

func TestConcurrentBeginHasOneRunner(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)
	p, _ := m.Create(ctx, spec("agent-1"))
	var wg sync.WaitGroup
	var mu sync.Mutex
	started := 0
	conflicts := 0
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := m.Begin(ctx, p.ID, "agent-1")
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				started++
			case errors.Is(err, changeplan.ErrConflict):
				conflicts++
			default:
				t.Errorf("unexpected begin error: %v", err)
			}
		}()
	}
	wg.Wait()
	if started != 1 || conflicts != 7 {
		t.Fatalf("started=%d conflicts=%d", started, conflicts)
	}
}

func TestConcurrentCancelAndFinishSingleTerminal(t *testing.T) {
	for i := 0; i < 50; i++ {
		ctx := context.Background()
		now := base
		m := open(t, newStore(), &now)
		p, _ := m.Create(ctx, spec("agent-1"))
		if _, _, err := m.Begin(ctx, p.ID, "agent-1"); err != nil {
			t.Fatal(err)
		}
		start := make(chan struct{})
		var wg sync.WaitGroup
		var cancelErr, finishErr error
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			_, cancelErr = m.Cancel(ctx, p.ID, "agent-1")
		}()
		go func() {
			defer wg.Done()
			<-start
			_, finishErr = m.Finish(ctx, p.ID, changeplan.Applied, nil, "")
		}()
		close(start)
		wg.Wait()
		got, err := m.Get(ctx, p.ID, "agent-1")
		if err != nil {
			t.Fatal(err)
		}
		if got.Status != changeplan.Applied && got.Status != changeplan.Cancelled {
			t.Fatalf("status: %s", got.Status)
		}
		// Exactly one side wins: either cancel failed because the plan was
		// already applied, or finish was forced to the cancelled terminal.
		if got.Status == changeplan.Applied && cancelErr == nil {
			t.Fatal("cancel reported success on an applied plan")
		}
		if got.Status == changeplan.Cancelled && finishErr != nil {
			t.Fatalf("finish must settle a cancelled running plan: %v", finishErr)
		}
		// The stored record is terminal and can never change again.
		if _, err := m.Finish(ctx, p.ID, changeplan.Failed, nil, "x"); !errors.Is(err, changeplan.ErrTerminal) {
			t.Fatalf("late finish: %v", err)
		}
	}
}

func TestPersistenceAndRestartRecovery(t *testing.T) {
	ctx := context.Background()
	now := base
	st := newStore()
	m := open(t, st, &now)
	pending, _ := m.Create(ctx, spec("agent-1"))
	running, _ := m.Create(ctx, spec("agent-1"))
	if _, _, err := m.Begin(ctx, running.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	stopped, _ := m.Create(ctx, spec("agent-1"))
	if _, _, err := m.Begin(ctx, stopped.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Cancel(ctx, stopped.ID, "agent-1"); err != nil {
		t.Fatal(err)
	}
	// Restart with the same store.
	m2 := open(t, st, &now)
	if got, err := m2.Get(ctx, pending.ID, "agent-1"); err != nil || got.Status != changeplan.Pending {
		t.Fatalf("pending after restart: %+v %v", got, err)
	}
	got, err := m2.Get(ctx, running.ID, "agent-1")
	if err != nil || got.Status != changeplan.Failed || got.Error == "" {
		t.Fatalf("running after restart must fail, not stay stuck: %+v %v", got, err)
	}
	if _, _, err := m2.Begin(ctx, running.ID, "agent-1"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("recovered running plan must not run again: %v", err)
	}
	cancelled, err := m2.Get(ctx, stopped.ID, "agent-1")
	if err != nil || cancelled.Status != changeplan.Cancelled || !cancelled.CancelRequested {
		t.Fatalf("cancel-requested plan after restart: %+v %v", cancelled, err)
	}
}

func TestStatusTerminal(t *testing.T) {
	terminal := []changeplan.Status{changeplan.Applied, changeplan.Cancelled, changeplan.Failed, changeplan.Expired}
	for _, s := range terminal {
		if !s.Terminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range []changeplan.Status{changeplan.Pending, changeplan.Running} {
		if s.Terminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
	if !changeplan.Status("applied").Terminal() || changeplan.Status("").Terminal() {
		t.Fatal("terminal check")
	}
}
