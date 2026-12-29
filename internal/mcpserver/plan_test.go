package mcpserver_test

import (
	"context"
	"strings"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func (f *fakeBackend) PlanCreate(_ context.Context, req wire.PlanCreateRequest) (*wire.PlanInfo, error) {
	f.record("plan.create", req)
	f.planCreateReq = req
	if f.planErr != nil {
		return nil, f.planErr
	}
	return &wire.PlanInfo{ID: "plan_1", Kind: req.Kind, Owner: "agent", Status: "pending", ApprovalID: "ap-1"}, nil
}

func (f *fakeBackend) PlanGet(_ context.Context, id string) (*wire.PlanInfo, error) {
	f.record("plan.get", id)
	if f.planErr != nil {
		return nil, f.planErr
	}
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "pending"}, nil
}

func (f *fakeBackend) PlanList(_ context.Context) ([]wire.PlanInfo, error) {
	f.record("plan.list", nil)
	if f.planErr != nil {
		return nil, f.planErr
	}
	return []wire.PlanInfo{{ID: "plan_1", Kind: "sync", Status: "pending"}}, nil
}

func (f *fakeBackend) PlanApply(_ context.Context, id string) (*wire.PlanInfo, error) {
	f.record("plan.apply", id)
	if f.planErr != nil {
		return nil, f.planErr
	}
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "applied"}, nil
}

func (f *fakeBackend) PlanCancel(_ context.Context, id string) (*wire.PlanInfo, error) {
	f.record("plan.cancel", id)
	if f.planErr != nil {
		return nil, f.planErr
	}
	return &wire.PlanInfo{ID: id, Kind: "sync", Status: "cancelled"}, nil
}

func TestPlanToolCreateQueryApplyCancel(t *testing.T) {
	h := start(t, "deployment")
	if !contains(h.srv.Tools(), "mssh_plan") {
		t.Fatalf("deployment preset missing mssh_plan: %v", h.srv.Tools())
	}
	if contains(start(t, "minimal").srv.Tools(), "mssh_plan") {
		t.Fatal("minimal preset must not expose mssh_plan")
	}
	if !contains(start(t, "full").srv.Tools(), "mssh_plan") {
		t.Fatal("full preset must expose mssh_plan")
	}

	r, _ := h.call("mssh_plan", map[string]any{
		"action": "create", "kind": "sync", "path": "/src", "to_path": "/dst", "recursive": true,
	})
	if !r.OK {
		t.Fatalf("plan create: %+v", r)
	}
	var created wire.PlanInfo
	decodeData(t, r, &created)
	if created.ID != "plan_1" || created.ApprovalID != "ap-1" {
		t.Fatalf("created plan: %+v", created)
	}
	if h.f.planCreateReq.Sync == nil || h.f.planCreateReq.Sync.Source.Path != "/src" || h.f.planCreateReq.Sync.Destination.Path != "/dst" || !h.f.planCreateReq.Sync.Recursive {
		t.Fatalf("frozen create request: %+v", h.f.planCreateReq)
	}

	for _, tc := range []struct {
		action string
		status string
	}{
		{"get", "pending"},
		{"apply", "applied"},
		{"cancel", "cancelled"},
	} {
		r, _ := h.call("mssh_plan", map[string]any{"action": tc.action, "plan_id": "plan_1"})
		if !r.OK {
			t.Fatalf("plan %s: %+v", tc.action, r)
		}
		var got wire.PlanInfo
		decodeData(t, r, &got)
		if got.ID != "plan_1" || got.Status != tc.status {
			t.Fatalf("plan %s = %+v", tc.action, got)
		}
	}
	r, _ = h.call("mssh_plan", map[string]any{"action": "list"})
	var list []wire.PlanInfo
	decodeData(t, r, &list)
	if len(list) != 1 || list[0].ID != "plan_1" {
		t.Fatalf("plan list = %+v", list)
	}
	want := "plan.create,plan.get,plan.apply,plan.cancel,plan.list"
	if got := strings.Join(h.f.calls, ","); got != want {
		t.Fatalf("backend calls = %s, want %s", got, want)
	}
}

func TestPlanToolValidationAndErrorPassthrough(t *testing.T) {
	h := start(t, "deployment")
	for _, args := range []map[string]any{
		{"action": "create", "kind": "sync", "path": "/src"},
		{"action": "create", "kind": "hosts", "path": "/src", "to_path": "/dst"},
		{"action": "create"},
		{"action": "get"},
		{"action": "apply"},
		{"action": "cancel"},
		{"action": "bogus"},
		{"action": "create", "kind": "sync", "path": "/src", "to_path": "/dst", "unknown": true},
	} {
		r, _ := h.call("mssh_plan", args)
		if r.OK || r.Error == nil || r.Error.Code != "INVALID_ARGUMENT" {
			t.Fatalf("args %v: want INVALID_ARGUMENT, got %+v", args, r)
		}
	}
	h.f.planErr = errcode.New(errcode.CodePlanConflict, "change plan already finished")
	r, _ := h.call("mssh_plan", map[string]any{"action": "apply", "plan_id": "plan_1"})
	if r.OK || r.Error == nil || r.Error.Code != "PLAN_CONFLICT" {
		t.Fatalf("want PLAN_CONFLICT, got %+v", r)
	}
}
