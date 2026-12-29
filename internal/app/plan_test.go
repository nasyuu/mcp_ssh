package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"mssh/internal/approval"
	"mssh/internal/changeplan"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

func planApp(t *testing.T, now func() time.Time) *App {
	t.Helper()
	dataDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte("version: 1\nmode: operations\ncredential_store:\n  backend: file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	opts := Options{DataDir: dataDir, Config: cfg}
	if now != nil {
		opts.Now = now
	}
	a, err := Open(context.Background(), opts)
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func planFixtures(t *testing.T) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	src = filepath.Join(root, "src")
	dst = filepath.Join(root, "dst")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "hello.txt"), []byte("hello plan"), 0o644); err != nil {
		t.Fatal(err)
	}
	return src, dst
}

func syncPlanRequest(src, dst string) PlanCreateRequest {
	return PlanCreateRequest{
		Kind: PlanKindSync,
		Sync: &SyncRequest{
			Source:      Target{Path: src},
			Destination: Target{Path: dst},
			Recursive:   true,
		},
	}
}

func TestPlanSyncCreateApproveApplyAndRejectReuse(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	src, dst := planFixtures(t)
	req := syncPlanRequest(src, dst)

	p, err := a.CreatePlan(ctx, who, req)
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if p.Status != changeplan.Pending || p.ApprovalID == "" || p.Hash == "" || len(p.Frozen) == 0 || len(p.Diff) == 0 {
		t.Fatalf("unexpected frozen plan: %+v", p)
	}
	if p.Revision != a.revision() || p.Owner != who.Name || p.Kind != PlanKindSync {
		t.Fatalf("plan identity/revision wrong: %+v", p)
	}
	// Creation only previews: the destination is untouched.
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("destination modified by plan creation: %v", err)
	}
	// Approval is required before execution.
	if _, err := a.ApplyPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("apply before approval = %v, want APPROVAL_REQUIRED", err)
	}
	var ae *ApprovalRequiredError
	if _, err := a.ApplyPlan(ctx, who, p.ID); !errors.As(err, &ae) || ae.ApprovalID != p.ApprovalID {
		t.Fatalf("apply error does not carry approval id: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("destination modified by pending apply: %v", err)
	}
	// Another client cannot see or apply the plan.
	other := policy.ClientInfo{Name: "agent-2", Kind: "mcp"}
	if _, err := a.GetPlan(ctx, other, p.ID); errcode.Code(err) != errcode.CodePlanNotFound {
		t.Fatalf("foreign get = %v, want PLAN_NOT_FOUND", err)
	}
	if _, err := a.ApplyPlan(ctx, other, p.ID); errcode.Code(err) != errcode.CodePlanNotFound {
		t.Fatalf("foreign apply = %v, want PLAN_NOT_FOUND", err)
	}
	if list, err := a.ListPlans(ctx, other); err != nil || len(list) != 0 {
		t.Fatalf("foreign list = %v, %v", list, err)
	}
	// A trusted human approves the frozen plan.
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, true, "looks right"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	applied, err := a.ApplyPlan(ctx, who, p.ID)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied.Status != changeplan.Applied || len(applied.Result) == 0 {
		t.Fatalf("apply result: %+v", applied)
	}
	got, err := os.ReadFile(filepath.Join(dst, "hello.txt"))
	if err != nil || string(got) != "hello plan" {
		t.Fatalf("destination content = %q, %v", got, err)
	}
	// Repeating execution must not run twice.
	if _, err := a.ApplyPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePlanConflict {
		t.Fatalf("second apply = %v, want PLAN_CONFLICT", err)
	}
	if _, err := a.CancelPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePlanConflict {
		t.Fatalf("cancel after applied = %v, want PLAN_CONFLICT", err)
	}
	gotPlan, err := a.GetPlan(ctx, who, p.ID)
	if err != nil || gotPlan.Status != changeplan.Applied {
		t.Fatalf("get applied plan = %+v, %v", gotPlan, err)
	}
}

func TestPlanDeniedApprovalAndCancelPending(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	src, dst := planFixtures(t)

	p, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, false, "no"); err != nil {
		t.Fatalf("deny: %v", err)
	}
	if _, err := a.ApplyPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("apply denied plan = %v, want PERMISSION_DENIED", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied plan modified destination: %v", err)
	}

	p2, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatalf("create second plan: %v", err)
	}
	cancelled, err := a.CancelPlan(ctx, who, p2.ID)
	if err != nil || cancelled.Status != changeplan.Cancelled {
		t.Fatalf("cancel pending: %+v, %v", cancelled, err)
	}
	again, err := a.CancelPlan(ctx, who, p2.ID)
	if err != nil || again.Status != changeplan.Cancelled {
		t.Fatalf("cancel pending repeat: %+v, %v", again, err)
	}
	if _, err := a.ApplyPlan(ctx, who, p2.ID); errcode.Code(err) != errcode.CodePlanConflict {
		t.Fatalf("apply cancelled = %v, want PLAN_CONFLICT", err)
	}
}

func TestPlanExpiresAndReportsExpired(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	a := planApp(t, func() time.Time { return now })
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	src, dst := planFixtures(t)

	p, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	now = now.Add(changeplan.DefaultTTL + time.Minute)
	got, err := a.GetPlan(ctx, who, p.ID)
	if err != nil || got.Status != changeplan.Expired {
		t.Fatalf("expired plan = %+v, %v", got, err)
	}
	if _, err := a.ApplyPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePlanExpired {
		t.Fatalf("apply expired = %v, want PLAN_EXPIRED", err)
	}
	if _, err := a.CancelPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePlanConflict {
		t.Fatalf("cancel expired = %v, want PLAN_CONFLICT", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("expired plan modified destination: %v", err)
	}
}

func TestPlanRevisionChangeConflictsBeforeExecution(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	src, dst := planFixtures(t)

	p, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Reload a changed configuration: the frozen revision no longer matches.
	if err := os.WriteFile(filepath.Join(a.opts.DataDir, "config.yaml"), []byte("version: 1\nmode: debug\ncredential_store:\n  backend: file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.Reload(ctx); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if a.revision() == p.Revision {
		t.Fatalf("revision did not change after reload")
	}
	if _, err := a.ApplyPlan(ctx, who, p.ID); errcode.Code(err) != errcode.CodePlanConflict {
		t.Fatalf("apply stale revision = %v, want PLAN_CONFLICT", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale plan modified destination: %v", err)
	}
	// The plan stays pending so the owner can still cancel it.
	if got, err := a.CancelPlan(ctx, who, p.ID); err != nil || got.Status != changeplan.Cancelled {
		t.Fatalf("cancel stale plan = %+v, %v", got, err)
	}
}

func TestPlanConcurrentApplyOnlyOneRuns(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	src, dst := planFixtures(t)
	p, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatalf("create plan: %v", err)
	}
	if _, err := a.Approvals().Decide(ctx, p.ApprovalID, approval.Approver{ID: "human-1", Human: true}, true, "ok"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = a.ApplyPlan(ctx, who, p.ID)
		}(i)
	}
	wg.Wait()
	success := 0
	for _, err := range errs {
		if err == nil {
			success++
		} else if errcode.Code(err) != errcode.CodePlanConflict {
			t.Fatalf("concurrent apply error = %v, want PLAN_CONFLICT", err)
		}
	}
	if success != 1 {
		t.Fatalf("successful applies = %d, want exactly 1", success)
	}
}

func TestPlanInvalidRequests(t *testing.T) {
	a := planApp(t, nil)
	ctx := context.Background()
	who := policy.ClientInfo{Name: "agent-1", Kind: "mcp"}
	if _, err := a.CreatePlan(ctx, who, PlanCreateRequest{Kind: PlanKindSync}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("nil sync request = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := a.CreatePlan(ctx, who, PlanCreateRequest{Kind: "nope"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown kind = %v, want INVALID_ARGUMENT", err)
	}
	if _, err := a.GetPlan(ctx, who, "plan_missing"); errcode.Code(err) != errcode.CodePlanNotFound {
		t.Fatalf("missing plan = %v, want PLAN_NOT_FOUND", err)
	}
}
