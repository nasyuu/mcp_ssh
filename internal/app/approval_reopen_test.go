package app

import (
	"errors"
	"path/filepath"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/storage"
)

func TestApprovalRevocationSurvivesRestart(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "approvals.db")
	open := func() (*storage.Store, *approval.Service) {
		db, err := storage.Open(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
		return db, approval.NewService(newApprovalStore(db))
	}
	db, q := open()
	ap := approval.Approver{ID: "operator", Human: true}
	request := func(subject string) string {
		item, err := q.Request(ctx, approval.Request{Action: "file.write", Requester: "agent", Subject: subject})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := q.Decide(ctx, item.ID, ap, true, "confirmed"); err != nil {
			t.Fatal(err)
		}
		return item.ID
	}
	id := request("revoked")
	if _, err := q.Revoke(ctx, id, ap, "withdrawn"); err != nil {
		t.Fatal(err)
	}
	used := request("used")
	if _, err := q.Consume(ctx, used, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, q = open()
	defer func() { _ = db.Close() }()
	if _, err := q.Consume(ctx, id, ""); !errors.Is(err, approval.ErrNotApproved) {
		t.Errorf("revoked consumed: %v", err)
	}
	if got, err := q.Get(ctx, id); err != nil || got.Status != approval.StatusRevoked || got.DecisionReason != "withdrawn" || got.Approver != ap.ID {
		t.Errorf("lost revocation: %+v %v", got, err)
	}
	if got, err := q.Get(ctx, used); err != nil || got.UsedAt.IsZero() {
		t.Errorf("lost use time: %+v %v", got, err)
	}
	if got, err := q.List(ctx); err != nil || len(got) != 2 {
		t.Errorf("list: %+v %v", got, err)
	}
	now := time.Now()
	q.SetClock(func() time.Time { return now })
	expired := request("expired")
	now = now.Add(approval.DefaultTTL)
	if _, err := q.Consume(ctx, expired, ""); !errors.Is(err, approval.ErrExpired) {
		t.Errorf("expired approval consumed: %v", err)
	}
}
