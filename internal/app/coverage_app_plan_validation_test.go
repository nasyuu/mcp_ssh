package app_test

import (
	"context"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func TestCoveragePlanCreateValidation(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	var empty policy.ClientInfo
	if _, err := a.CreatePlan(ctx, empty, app.PlanCreateRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty client = %v, want INVALID_ARGUMENT", err)
	}
	client := policy.ClientInfo{Name: "claude"}
	if _, err := a.CreatePlan(ctx, client, app.PlanCreateRequest{Kind: app.PlanKindSync}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("nil sync = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := a.CreatePlan(ctx, client, app.PlanCreateRequest{Kind: "no-such-kind"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown kind = %v, want INVALID_ARGUMENT", err)
	}
}
