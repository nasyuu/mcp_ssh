package app

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/policy"
)

func TestAuthorizeSubjectBeforeUse(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		a := localApp(t)
		ctx := t.Context()
		req := policy.Request{Action: policy.ActionCommandRun, Client: policy.ClientInfo{Name: "agent", Kind: "mcp"}}
		subject := Subject{Action: req.Action, Target: "one", User: "ops", Detail: map[string]string{"command": "reviewed"}}
		run := func(s Subject, id string) error {
			if confirmed {
				return a.authorizeConfirmed(ctx, req.Client, req, s, id, "confirm")
			}
			_, err := a.Authorize(ctx, req, s, AuthorizeOptions{ApprovalID: id})
			return err
		}
		var pending *ApprovalRequiredError
		if err := run(subject, ""); !errors.As(err, &pending) {
			t.Fatal(err)
		}
		id := pending.ApprovalID
		approveHostChange(t, a, id)
		changed := subject
		changed.Detail = map[string]string{"command": "different"}
		if err := run(changed, id); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Errorf("confirmed=%t allowed different command: %v", confirmed, err)
		}
		req.Client.Name = "other"
		if err := run(subject, id); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Errorf("allowed foreign request: %v", err)
		}
		req.Client.Name = "agent"
		if err := run(subject, id); err != nil {
			t.Errorf("confirmed=%t lost original approval: %v", confirmed, err)
		}
	}
}

func TestAuditOutageBlocksChangesUntilRecovery(t *testing.T) {
	a, dir := hostChangeApp(t, hostChangeAllowPolicy)
	ctx := t.Context()
	who := policy.ClientInfo{Name: "agent", Kind: "mcp"}
	src, dst := planFixtures(t)
	plan, err := a.CreatePlan(ctx, who, syncPlanRequest(src, dst))
	if err != nil {
		t.Fatal(err)
	}
	approveHostChange(t, a, plan.ApprovalID)
	req := HostChangeRequest{Kind: HostKindImport, Hosts: []config.Host{{Name: "node", Address: "192.0.2.1", Port: 22, User: "ops"}}}
	preview, err := a.PreviewHostChange(ctx, who, req)
	if err != nil {
		t.Fatal(err)
	}
	approveHostChange(t, a, preview.ApprovalID)
	run := func(action, id string) error {
		_, err := a.Authorize(ctx, policy.Request{Action: action, Client: who}, Subject{Action: action, Target: "node"}, AuthorizeOptions{ApprovalID: id})
		return err
	}
	var pending *ApprovalRequiredError
	if err := run(policy.ActionSystemChange, ""); !errors.As(err, &pending) {
		t.Fatal(err)
	}
	approveHostChange(t, a, pending.ApprovalID)
	path := filepath.Join(dir, "audit")
	if err := os.Rename(path, path+"-offline"); err != nil {
		t.Fatal(err)
	}
	blocked := func(name string, err error) {
		if errcode.Code(err) != errcode.CodeUnavailable || !errors.Is(err, audit.ErrDegraded) {
			t.Errorf("%s should be unavailable: %v", name, err)
		}
	}
	blocked("write", run(policy.ActionFileWrite, ""))
	blocked("approved", run(policy.ActionSystemChange, pending.ApprovalID))
	_, err = a.ApplyPlan(ctx, who, plan.ID)
	blocked("plan", err)
	_, err = a.ApplyHostChange(ctx, who, withApproval(req, preview.ApprovalID))
	blocked("host", err)
	if err := run(policy.ActionHostRead, ""); err != nil {
		t.Errorf("read: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, "hello.txt")); !os.IsNotExist(err) {
		t.Error("unexpected sync write")
	}
	if _, err := os.Stat(managedHostsPath(dir)); !os.IsNotExist(err) {
		t.Error("unexpected host write")
	}
	for _, id := range []string{pending.ApprovalID, plan.ApprovalID, preview.ApprovalID} {
		if it, err := a.Approvals().Get(ctx, id); err != nil || !it.UsedAt.IsZero() {
			t.Errorf("lost approval %s: %v", id, err)
		}
	}
	events, err := a.Events().Replay(ctx, event.Cursor{Stream: "audit"}, 10)
	if err != nil || len(events) == 0 || events[0].Kind != "audit.degraded" {
		t.Errorf("missing alert: %+v %v", events, err)
	}
	if err := os.Rename(path+"-offline", path); err != nil {
		t.Fatal(err)
	}
	if err := run(policy.ActionSystemChange, pending.ApprovalID); err != nil || !a.Audit().Health().Healthy {
		t.Errorf("recovery: %v", err)
	}
}
