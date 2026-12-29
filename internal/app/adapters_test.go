package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/daemon"
)

func TestApprovalStoreAdapterLifecycle(t *testing.T) {
	a := localApp(t)
	store := newApprovalStore(a.store)
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	if _, err := store.Enqueue(ctx, approval.Item{}); err == nil {
		t.Fatal("invalid approval must fail")
	}
	base := approval.Item{
		Requester: "alice", Action: "session.open", Subject: `{"host":"node"}`,
		Reason: "work", Scope: approval.ScopeOnce, PlanHash: "plan-1", CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	mk := func(id string) approval.Item {
		it := base
		it.ID = id
		return it
	}

	a1, err := store.Enqueue(ctx, mk("a1"))
	if err != nil {
		t.Fatalf("enqueue a1: %v", err)
	}
	if a1.ID != "a1" || a1.Status != approval.StatusPending {
		t.Fatalf("enqueued = %+v", a1)
	}
	if _, err := store.Enqueue(ctx, mk("a1-dup")); err == nil {
		t.Fatal("duplicate pending approval must fail")
	}
	got, err := store.Get(ctx, "a1")
	if err != nil || got.Action != "session.open" || got.PlanHash != "plan-1" {
		t.Fatalf("get = %+v, %v", got, err)
	}
	if _, err := store.Get(ctx, "missing"); err == nil {
		t.Fatal("missing approval must fail")
	}
	pending, err := store.Pending(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != "a1" {
		t.Fatalf("pending = %+v, %v", pending, err)
	}
	listed, err := store.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != "a1" {
		t.Fatalf("list = %+v, %v", listed, err)
	}

	if _, err := store.MarkUsed(ctx, "a1", now); !errors.Is(err, approval.ErrNotApproved) {
		t.Fatalf("mark used pending = %v", err)
	}
	if _, err := store.Decide(ctx, "a1", approval.StatusPending, "bob", "", now); !errors.Is(err, approval.ErrInvalidRequest) {
		t.Fatalf("invalid decide status = %v", err)
	}
	// A withdrawal is terminal and must survive a subsequent read.
	for _, st := range []approval.Status{approval.StatusRevoked, approval.StatusExpired} {
		record := mk(string(st))
		record.Subject = string(st)
		if _, err := store.Enqueue(ctx, record); err != nil {
			t.Fatal(err)
		}
		out, err := store.Decide(ctx, record.ID, st, "bob", "audit", now)
		if got, readErr := store.Get(ctx, record.ID); readErr != nil || got.Status != st {
			t.Fatalf("stored decision = %+v: %v", got, readErr)
		}
		if err != nil || out.Status != st || out.DecisionReason != "audit" {
			t.Fatalf("decide %s = %+v, %v", st, out, err)
		}
	}
	approved, err := store.Decide(ctx, "a1", approval.StatusApproved, "bob", "ok", now)
	if err != nil || approved.Status != approval.StatusApproved || approved.Approver != "bob" {
		t.Fatalf("approve = %+v, %v", approved, err)
	}
	if _, err := store.Decide(ctx, "a1", approval.StatusDenied, "bob", "", now); err == nil {
		t.Fatal("deciding a settled approval must fail")
	}
	if _, err := store.MarkUsed(ctx, "a1", now); err != nil {
		t.Fatalf("first MarkUsed: %v", err)
	}
	if _, err := store.MarkUsed(ctx, "a1", now); !errors.Is(err, approval.ErrAlreadyUsed) {
		t.Fatalf("second MarkUsed = %v", err)
	}

	// Cancellation path.
	a2, err := store.Enqueue(ctx, mk("a2"))
	if err != nil {
		t.Fatalf("enqueue a2: %v", err)
	}
	a2.ID = "a2"
	cancelled, err := store.Decide(ctx, "a2", approval.StatusCancelled, "", "", now)
	if err != nil || cancelled.Status != approval.StatusCancelled {
		t.Fatalf("cancel = %+v, %v", cancelled, err)
	}
	if _, err := store.Decide(ctx, "a2", approval.StatusCancelled, "", "", now); err == nil {
		t.Fatal("cancelling twice must fail")
	}

	// Expiry path.
	a3 := mk("a3")
	a3.Action, a3.Subject = "host.read", `{"host":"other"}`
	a3.ExpiresAt = now.Add(-time.Minute)
	if _, err := store.Enqueue(ctx, a3); err != nil {
		t.Fatalf("enqueue a3: %v", err)
	}
	n, err := store.Expire(ctx, now)
	if err != nil || n < 1 {
		t.Fatalf("expire = %d, %v", n, err)
	}
	expired, err := store.Get(ctx, "a3")
	if err != nil || expired.Status != approval.StatusExpired {
		t.Fatalf("expired = %+v, %v", expired, err)
	}
	if _, err := store.MarkUsed(ctx, "a3", now); !errors.Is(err, approval.ErrNotApproved) {
		t.Fatalf("mark used expired = %v", err)
	}
	// The same request may be re-queued after the earlier one settled.
	a3.ID = "a3b"
	if _, err := store.Enqueue(ctx, a3); err != nil {
		t.Fatalf("re-enqueue settled request: %v", err)
	}

	// Conversion helpers preserve fields in both directions.
	rec := toApprovalRecord(approval.Item{ID: "x", Scope: approval.ScopePlan, Status: approval.StatusApproved, PlanHash: "h", DecisionReason: "r"})
	back := fromApprovalRecord(rec)
	if back.Scope != approval.ScopePlan || back.Status != approval.StatusApproved || back.PlanHash != "h" || back.DecisionReason != "r" {
		t.Fatalf("round trip = %+v", back)
	}
	if items := mapApprovals(nil); len(items) != 0 {
		t.Fatalf("mapApprovals(nil) = %+v", items)
	}
}

func TestClientStoreAdapterLifecycle(t *testing.T) {
	a := localApp(t)
	store := a.ClientStore()
	ctx := context.Background()
	created := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)

	if _, err := store.Create(ctx, daemon.ClientRecord{}); err == nil {
		t.Fatal("invalid client record must fail")
	}
	rec, err := store.Create(ctx, daemon.ClientRecord{
		ID: "c1", Name: "agent", Kind: "mcp", Human: true,
		TokenHash: "hash-1", CreatedAt: created,
	})
	if err != nil || rec.ID != "c1" || rec.Name != "agent" || !rec.Human || rec.TokenHash != "hash-1" {
		t.Fatalf("create = %+v, %v", rec, err)
	}
	got, err := store.ByTokenHash(ctx, "hash-1")
	if err != nil || got.ID != "c1" || got.Kind != "mcp" {
		t.Fatalf("by hash = %+v, %v", got, err)
	}
	if _, err := store.ByTokenHash(ctx, "missing"); err == nil {
		t.Fatal("missing token hash must fail")
	}
	list, err := store.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "c1" {
		t.Fatalf("list = %+v, %v", list, err)
	}

	seen := created.Add(time.Minute)
	if err := store.Touch(ctx, "c1", seen); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if err := store.Touch(ctx, "missing", seen); err == nil {
		t.Fatal("touch missing client must fail")
	}
	revokedAt := created.Add(2 * time.Minute)
	if err := store.Revoke(ctx, "c1", revokedAt); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	// Revoking again is a no-op that keeps the original time.
	if err := store.Revoke(ctx, "c1", revokedAt.Add(time.Hour)); err != nil {
		t.Fatalf("revoke again: %v", err)
	}
	if err := store.Revoke(ctx, "missing", revokedAt); err == nil {
		t.Fatal("revoke missing client must fail")
	}
	list, err = store.List(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list after mutations = %+v, %v", list, err)
	}
	if !list[0].LastSeenAt.Equal(seen) || !list[0].RevokedAt.Equal(revokedAt) || list[0].Active() {
		t.Fatalf("mutated record = %+v", list[0])
	}

	// Conversion helpers preserve every field.
	stored := ToClientRecord(daemon.ClientRecord{ID: "id", Name: "n", Kind: "cli", Human: true, TokenHash: "t", CreatedAt: created, LastSeenAt: seen, RevokedAt: revokedAt})
	back := FromClientRecord(stored)
	if back.ID != "id" || back.Name != "n" || back.Kind != "cli" || !back.Human || back.TokenHash != "t" || !back.CreatedAt.Equal(created) || !back.LastSeenAt.Equal(seen) || !back.RevokedAt.Equal(revokedAt) {
		t.Fatalf("client round trip = %+v", back)
	}
}
