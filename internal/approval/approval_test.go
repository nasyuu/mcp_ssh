package approval_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"mssh/internal/approval"
)

var base = time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)

func newService(t *testing.T) (*approval.Service, *approval.MemoryStore, *time.Time) {
	t.Helper()
	st := approval.NewMemoryStore()
	s := approval.NewService(st)
	now := base
	s.SetClock(func() time.Time { return now })
	return s, st, &now
}

func TestRequestCreatesPendingItemWithExpiry(t *testing.T) {
	s, _, _ := newService(t)
	it, err := s.Request(context.Background(), approval.Request{
		Requester: "agent-1", Action: "task.exec", Subject: `{"command":"systemctl restart api"}`,
		Reason: "restart after deploy", PlanHash: "sha256:abc", TTL: 5 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	if it.ID == "" || it.Status != approval.StatusPending || it.Scope != approval.ScopeOnce {
		t.Fatalf("item: %+v", it)
	}
	if !it.ExpiresAt.Equal(base.Add(5 * time.Minute)) {
		t.Fatalf("expiry: %v", it.ExpiresAt)
	}
	got, err := s.Get(context.Background(), it.ID)
	if err != nil || got.ID != it.ID || got.PlanHash != "sha256:abc" {
		t.Fatalf("get: %+v %v", got, err)
	}
}

func TestRequestValidatesInputAndDefaultsTTL(t *testing.T) {
	s, _, _ := newService(t)
	cases := map[string]approval.Request{
		"empty requester": {Action: "task.exec", Subject: "{}"},
		"empty action":    {Requester: "agent-1", Subject: "{}"},
		"no subject":      {Requester: "agent-1", Action: "task.exec"},
		"negative ttl":    {Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: -time.Second},
		"bad scope":       {Requester: "agent-1", Action: "task.exec", Subject: "{}", Scope: "forever"},
	}
	for name, r := range cases {
		if _, err := s.Request(context.Background(), r); !errors.Is(err, approval.ErrInvalidRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	it, err := s.Request(context.Background(), approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if err != nil || !it.ExpiresAt.Equal(base.Add(approval.DefaultTTL)) {
		t.Fatalf("default ttl: %+v %v", it, err)
	}
}

func TestDecideLifecycleAndNoSelfApproval(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	human := approval.Approver{ID: "ops-human", Human: true}
	agent := approval.Approver{ID: "approver-bot", Human: false}

	if _, err := s.Decide(ctx, it.ID, approval.Approver{ID: "agent-1", Human: true}, true, "self"); !errors.Is(err, approval.ErrSelfApproval) {
		t.Fatalf("self approval must be rejected: %v", err)
	}
	if _, err := s.Decide(ctx, it.ID, agent, true, "ok"); !errors.Is(err, approval.ErrNotHuman) {
		t.Fatalf("non-human approver must be rejected: %v", err)
	}
	dec, err := s.Decide(ctx, it.ID, human, true, "change window open")
	if err != nil {
		t.Fatal(err)
	}
	if dec.Status != approval.StatusApproved || dec.Approver != "ops-human" || !dec.DecidedAt.Equal(base) || dec.DecisionReason != "change window open" {
		t.Fatalf("decided: %+v", dec)
	}
	if _, err := s.Decide(ctx, it.ID, human, false, "again"); !errors.Is(err, approval.ErrNotPending) {
		t.Fatalf("second decision: %v", err)
	}

	denied, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "file.delete", Subject: "{}"})
	if d, err := s.Decide(ctx, denied.ID, human, false, "not today"); err != nil || d.Status != approval.StatusDenied {
		t.Fatalf("deny: %+v %v", d, err)
	}
}

func TestRevokePendingAndExpiredItems(t *testing.T) {
	s, _, now := newService(t)
	ctx := context.Background()
	it, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})
	human := approval.Approver{ID: "ops-human", Human: true}

	if d, err := s.Revoke(ctx, it.ID, human, "withdrawn"); err != nil || d.Status != approval.StatusRevoked {
		t.Fatalf("revoke: %+v %v", d, err)
	}
	if _, err := s.Decide(ctx, it.ID, human, true, "late"); !errors.Is(err, approval.ErrNotPending) {
		t.Fatalf("decide after revoke: %v", err)
	}

	exp, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", TTL: time.Minute})
	*now = base.Add(2 * time.Minute)
	n, err := s.Expire(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expire: %d %v", n, err)
	}
	if got, _ := s.Get(ctx, exp.ID); got.Status != approval.StatusExpired {
		t.Fatalf("expired status: %+v", got)
	}
	if _, err := s.Decide(ctx, exp.ID, human, true, "late"); !errors.Is(err, approval.ErrExpired) {
		t.Fatalf("decide after expiry must report ErrExpired: %v", err)
	}
}

func TestConsumeIsSingleUseAndPlanBound(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	human := approval.Approver{ID: "ops-human", Human: true}
	it, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "plan.execute", Subject: "{}", PlanHash: "sha256:plan1"})

	if _, err := s.Consume(ctx, it.ID, "sha256:plan1"); !errors.Is(err, approval.ErrNotApproved) {
		t.Fatalf("consume before approval: %v", err)
	}
	if _, err := s.Decide(ctx, it.ID, human, true, "ok"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Consume(ctx, it.ID, "sha256:plan2"); !errors.Is(err, approval.ErrPlanChanged) {
		t.Fatalf("changed plan must be refused: %v", err)
	}
	if used, err := s.Consume(ctx, it.ID, "sha256:plan1"); err != nil || !used.UsedAt.Equal(base) {
		t.Fatalf("consume: %+v %v", used, err)
	}
	if _, err := s.Consume(ctx, it.ID, "sha256:plan1"); !errors.Is(err, approval.ErrAlreadyUsed) {
		t.Fatalf("second consume: %v", err)
	}
	// Session-scoped approvals may be reused within the session.
	sess, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}", Scope: approval.ScopeSession})
	_, _ = s.Decide(ctx, sess.ID, human, true, "ok")
	for i := 0; i < 2; i++ {
		if _, err := s.Consume(ctx, sess.ID, ""); err != nil {
			t.Fatalf("session consume %d: %v", i, err)
		}
	}
}

func TestWaitReturnsDecisionOrContextError(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	it, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	human := approval.Approver{ID: "ops-human", Human: true}

	done := make(chan approval.Item, 1)
	go func() {
		got, err := s.Wait(ctx, it.ID)
		if err != nil {
			t.Error(err)
		}
		done <- got
	}()
	// Decide in a goroutine so Wait is already blocked.
	go func() {
		time.Sleep(20 * time.Millisecond)
		_, _ = s.Decide(ctx, it.ID, human, true, "ok")
	}()
	select {
	case got := <-done:
		if got.Status != approval.StatusApproved {
			t.Fatalf("wait result: %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Wait did not return")
	}

	other, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	cctx, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := s.Wait(cctx, other.ID); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait must honour ctx: %v", err)
	}
	if _, err := s.Wait(ctx, "missing"); !errors.Is(err, approval.ErrNotFound) {
		t.Fatalf("wait unknown: %v", err)
	}
}

func TestListPendingAndAll(t *testing.T) {
	s, _, _ := newService(t)
	ctx := context.Background()
	a, _ := s.Request(ctx, approval.Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	b, _ := s.Request(ctx, approval.Request{Requester: "agent-2", Action: "file.write", Subject: "{}"})
	human := approval.Approver{ID: "ops-human", Human: true}
	_, _ = s.Decide(ctx, b.ID, human, true, "ok")

	pending, err := s.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != a.ID {
		t.Fatalf("pending: %+v %v", pending, err)
	}
	all, err := s.List(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("list: %+v %v", all, err)
	}
}
