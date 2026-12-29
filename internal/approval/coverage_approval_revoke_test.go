package approval

import (
	"context"
	"errors"
	"testing"
)

// TestCoverageApprovalRevokeApprovedItem pins the documented Revoke contract:
// an approved item can still be withdrawn, and a second revoke is refused.
func TestCoverageApprovalRevokeApprovedItem(t *testing.T) {
	s, _, _ := newFailingService(t)
	ctx := context.Background()
	human := Approver{ID: "ops-human", Human: true}
	it, err := s.Request(ctx, Request{Requester: "agent-1", Action: "task.exec", Subject: "{}"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Decide(ctx, it.ID, human, true, "ok"); err != nil {
		t.Fatal(err)
	}
	rev, err := s.Revoke(ctx, it.ID, human, "withdrawn later")
	if err != nil || rev.Status != StatusRevoked || rev.Approver != "ops-human" {
		t.Fatalf("revoke approved: %+v %v", rev, err)
	}
	if _, err := s.Revoke(ctx, it.ID, human, "again"); !errors.Is(err, ErrNotPending) {
		t.Fatalf("revoke twice: %v", err)
	}
}
