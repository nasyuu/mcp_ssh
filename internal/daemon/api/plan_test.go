package api_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func TestPlanRoutesLifecycleAndIsolation(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	root := t.TempDir()
	src := filepath.Join(root, "src")
	dst := filepath.Join(root, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "a.txt"), []byte("daemon plan"), 0o644); err != nil {
		t.Fatal(err)
	}

	var created wire.PlanInfo
	mustCall(t, h.mcp, ctx, "plan.create", map[string]any{
		"kind": "sync",
		"sync": map[string]any{
			"source":      map[string]any{"path": src},
			"destination": map[string]any{"path": dst},
			"recursive":   true,
		},
	}, &created)
	if created.ID == "" || created.Status != "pending" || created.ApprovalID == "" || created.Hash == "" {
		t.Fatalf("created plan: %+v", created)
	}
	if len(created.Diff) == 0 {
		t.Fatal("created plan has no preview diff")
	}

	// Execution before approval returns APPROVAL_REQUIRED with the approval
	// id, and does not touch the destination.
	var applied wire.PlanInfo
	err := call(t, h.mcp, ctx, "plan.apply", map[string]any{"id": created.ID}, &applied)
	id := approvalIDFrom(t, err)
	if id != created.ApprovalID {
		t.Fatalf("approval id = %q, want %q", id, created.ApprovalID)
	}
	if _, statErr := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("destination modified before approval: %v", statErr)
	}

	// The plan is owned by the requesting client.
	var other wire.PlanInfo
	err = call(t, h.cli, ctx, "plan.get", map[string]any{"id": created.ID}, &other)
	wantCode(t, err, errcode.CodePlanNotFound)
	err = call(t, h.cli, ctx, "plan.cancel", map[string]any{"id": created.ID}, &other)
	wantCode(t, err, errcode.CodePlanNotFound)

	approve(t, h, ctx, created.ApprovalID)
	mustCall(t, h.mcp, ctx, "plan.apply", map[string]any{"id": created.ID}, &applied)
	if applied.Status != "applied" || len(applied.Result) == 0 {
		t.Fatalf("applied plan: %+v", applied)
	}
	got, readErr := os.ReadFile(filepath.Join(dst, "a.txt"))
	if readErr != nil || string(got) != "daemon plan" {
		t.Fatalf("destination content = %q, %v", got, readErr)
	}
	// Replaying the apply or cancelling a finished plan is a conflict.
	err = call(t, h.mcp, ctx, "plan.apply", map[string]any{"id": created.ID}, &applied)
	wantCode(t, err, errcode.CodePlanConflict)
	err = call(t, h.mcp, ctx, "plan.cancel", map[string]any{"id": created.ID}, &applied)
	wantCode(t, err, errcode.CodePlanConflict)

	var list []wire.PlanInfo
	mustCall(t, h.mcp, ctx, "plan.list", map[string]any{}, &list)
	if len(list) != 1 || list[0].ID != created.ID || list[0].Status != "applied" {
		t.Fatalf("plan list = %+v", list)
	}
	var empty []wire.PlanInfo
	mustCall(t, h.cli, ctx, "plan.list", map[string]any{}, &empty)
	if len(empty) != 0 {
		t.Fatalf("foreign list = %+v", empty)
	}
	// A missing id is a validation error, not a lookup miss.
	err = call(t, h.mcp, ctx, "plan.get", map[string]any{}, &other)
	wantCode(t, err, errcode.CodeInvalidArgument)
}
