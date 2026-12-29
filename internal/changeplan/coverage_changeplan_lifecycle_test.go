package changeplan_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"mssh/internal/changeplan"
)

func TestCovMid2ChangeplanDefaults(t *testing.T) {
	ctx := context.Background()
	// Default Now and TTL are filled in when omitted.
	m, err := changeplan.Open(ctx, changeplan.Options{})
	if err != nil {
		t.Fatalf("open defaults: %v", err)
	}
	s := changeplan.Spec{
		Owner:  "owner",
		Kind:   "sync",
		Frozen: json.RawMessage(`{}`),
		TTL:    time.Minute,
	}
	p, err := m.Create(ctx, s)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if !p.ExpiresAt.After(p.CreatedAt) {
		t.Fatalf("expiry not set from TTL: %+v", p)
	}

	// List orders plans by creation time and then by ID.
	now := base
	lm := open(t, newStore(), &now)
	first, err := lm.Create(ctx, spec("owner"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := lm.Create(ctx, spec("owner"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := lm.List(ctx, "owner")
	if err != nil || len(list) != 2 {
		t.Fatalf("list = %+v err=%v", list, err)
	}
	wantFirst, wantSecond := first.ID, second.ID
	if wantSecond < wantFirst {
		wantFirst, wantSecond = wantSecond, wantFirst
	}
	if list[0].ID != wantFirst || list[1].ID != wantSecond {
		t.Fatalf("same-time list order = %s,%s want %s,%s", list[0].ID, list[1].ID, wantFirst, wantSecond)
	}
	// Advancing time orders by CreatedAt.
	now = base.Add(time.Hour)
	third, err := lm.Create(ctx, spec("owner"))
	if err != nil {
		t.Fatal(err)
	}
	list, err = lm.List(ctx, "owner")
	if err != nil || len(list) != 3 || list[2].ID != third.ID {
		t.Fatalf("time list = %+v err=%v", list, err)
	}
}

func TestCovMid2ChangeplanFinishEdges(t *testing.T) {
	ctx := context.Background()
	now := base
	m := open(t, newStore(), &now)

	// Finishing an unknown plan reports ErrNotFound.
	if _, err := m.Finish(ctx, "missing", changeplan.Applied, nil, ""); !errors.Is(err, changeplan.ErrNotFound) {
		t.Fatalf("finish missing = %v", err)
	}

	// Finishing a plan that was never begun settles it as failed with the
	// default error when none is supplied.
	p, err := m.Create(ctx, spec("owner"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := m.Finish(ctx, p.ID, changeplan.Applied, json.RawMessage(`{"ok":true}`), "")
	if err != nil {
		t.Fatalf("finish pending: %v", err)
	}
	if got.Status != changeplan.Failed || got.Error != "execution failed" {
		t.Fatalf("pending finish = %+v", got)
	}
	// A second Finish on a terminal plan is rejected.
	if _, err := m.Finish(ctx, p.ID, changeplan.Applied, nil, ""); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("finish terminal = %v", err)
	}

	// Finishing a running plan with a non-terminal status is invalid.
	rp, err := m.Create(ctx, spec("owner"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.Begin(ctx, rp.ID, "owner"); err != nil {
		t.Fatalf("begin: %v", err)
	}
	if _, err := m.Finish(ctx, rp.ID, changeplan.Pending, nil, ""); !errors.Is(err, changeplan.ErrInvalid) {
		t.Fatalf("finish invalid status = %v", err)
	}
	// Failed without an error message gets the default.
	got, err = m.Finish(ctx, rp.ID, changeplan.Failed, nil, "")
	if err != nil || got.Status != changeplan.Failed || got.Error != "execution failed" {
		t.Fatalf("finish failed default = %+v err=%v", got, err)
	}

	// Cancel on an expired pending plan reports ErrTerminal.
	ep, err := m.Create(ctx, changeplan.Spec{
		Owner: "owner", Kind: "sync", Frozen: json.RawMessage(`{}`), TTL: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Hour)
	if _, err := m.Cancel(ctx, ep.ID, "owner"); !errors.Is(err, changeplan.ErrTerminal) {
		t.Fatalf("cancel expired = %v", err)
	}
	// Begin on the now-expired plan reports ErrExpired.
	if _, _, err := m.Begin(ctx, ep.ID, "owner"); !errors.Is(err, changeplan.ErrExpired) {
		t.Fatalf("begin expired = %v", err)
	}
}
