package app

import (
	"context"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// TestCoveragePlansUnavailable verifies that plan methods report a stable
// error instead of panicking when the plan manager was not initialised.
func TestCoveragePlansUnavailable(t *testing.T) {
	a := &App{}
	ctx := context.Background()
	client := policy.ClientInfo{Name: "claude"}
	if _, err := a.CreatePlan(ctx, client, PlanCreateRequest{Kind: PlanKindSync, Sync: &SyncRequest{}}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("create = %v", err)
	}
	if _, err := a.GetPlan(ctx, client, "p"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("get = %v", err)
	}
	if _, err := a.ListPlans(ctx, client); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("list = %v", err)
	}
	if _, err := a.CancelPlan(ctx, client, "p"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("cancel = %v", err)
	}
	if _, err := a.ApplyPlan(ctx, client, "p"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("apply = %v", err)
	}
}
