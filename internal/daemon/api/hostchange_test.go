package api_test

import (
	"context"
	"testing"

	"mssh/internal/errcode"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

const hostChangeAPIPolicy = `
policies:
  - name: allow-hosts
    effect: allow
    match:
      actions: [host.write, host.delete]
`

func TestHostChangeRoutesPreviewApproveApply(t *testing.T) {
	h := startHarnessWithPolicy(t, hostChangeAPIPolicy)
	ctx := context.Background()
	addReq := map[string]any{
		"kind": "add",
		"host": map[string]any{"name": "web", "address": "10.0.0.5", "port": 22, "user": "ops"},
	}

	// Preview computes the diff but never persists it.
	var preview wire.HostChangePreview
	mustCall(t, h.mcp, ctx, "host.preview", addReq, &preview)
	if preview.Kind != "add" || preview.ApprovalID == "" || preview.Revision == "" || preview.Added != 1 || len(preview.Changes) != 1 || preview.Applied {
		t.Fatalf("preview = %+v", preview)
	}
	var hosts []wire.HostInfo
	mustCall(t, h.mcp, ctx, "host.list", nil, &hosts)
	if len(hosts) != 1 || hosts[0].Name != "node" {
		t.Fatalf("hosts changed by preview: %+v", hosts)
	}

	// Applying without an approval id is rejected; applying with the pending
	// approval id returns APPROVAL_REQUIRED carrying that id. Neither touches
	// the catalog.
	var applied wire.HostChangePreview
	applyReq := map[string]any{
		"kind": "add",
		"host": map[string]any{"name": "web", "address": "10.0.0.5", "port": 22, "user": "ops"},
	}
	err := call(t, h.mcp, ctx, "host.apply", applyReq, &applied)
	wantCode(t, err, errcode.CodeApprovalRequired)
	applyReq["approval_id"] = preview.ApprovalID
	err = call(t, h.mcp, ctx, "host.apply", applyReq, &applied)
	id := approvalIDFrom(t, err)
	if id != preview.ApprovalID {
		t.Fatalf("approval id %q != preview %q", id, preview.ApprovalID)
	}
	mustCall(t, h.mcp, ctx, "host.list", nil, &hosts)
	if len(hosts) != 1 {
		t.Fatalf("hosts changed before approval: %+v", hosts)
	}

	// A non-human client cannot decide the human approval itself.
	var decided map[string]any
	err = call(t, h.mcp, ctx, "approval.decide", map[string]any{"id": preview.ApprovalID, "approve": true}, &decided)
	wantCode(t, err, ipc.CodeUnauthorized)

	approve(t, h, ctx, preview.ApprovalID)
	applyReq["approval_id"] = preview.ApprovalID
	mustCall(t, h.mcp, ctx, "host.apply", applyReq, &applied)
	if !applied.Applied || applied.Added != 1 || applied.Revision == "" {
		t.Fatalf("applied = %+v", applied)
	}
	mustCall(t, h.mcp, ctx, "host.list", nil, &hosts)
	found := false
	for _, host := range hosts {
		if host.Name == "web" && host.Address == "10.0.0.5" {
			found = true
		}
	}
	if !found {
		t.Fatalf("host web missing after apply: %+v", hosts)
	}

	// Replaying the consumed approval is a conflict, never a second write.
	err = call(t, h.mcp, ctx, "host.apply", applyReq, &applied)
	wantCode(t, err, errcode.CodeConfigConflict)

	// Delete follows the same preview/approval/apply path.
	var delPreview wire.HostChangePreview
	mustCall(t, h.mcp, ctx, "host.preview", map[string]any{"kind": "delete", "name": "web"}, &delPreview)
	if delPreview.Kind != "delete" || delPreview.Deleted != 1 || delPreview.ApprovalID == "" {
		t.Fatalf("delete preview = %+v", delPreview)
	}
	approve(t, h, ctx, delPreview.ApprovalID)
	var delApplied wire.HostChangePreview
	mustCall(t, h.mcp, ctx, "host.apply", map[string]any{"kind": "delete", "name": "web", "approval_id": delPreview.ApprovalID}, &delApplied)
	if !delApplied.Applied || delApplied.Deleted != 1 {
		t.Fatalf("delete applied = %+v", delApplied)
	}
	mustCall(t, h.mcp, ctx, "host.list", nil, &hosts)
	if len(hosts) != 1 {
		t.Fatalf("hosts after delete = %+v", hosts)
	}

	// External hosts are reported as conflicts and refused.
	var conflict wire.HostChangePreview
	mustCall(t, h.mcp, ctx, "host.preview", map[string]any{"kind": "delete", "name": "node"}, &conflict)
	if len(conflict.Conflicts) != 1 || conflict.Conflicts[0].Name != "node" || conflict.ApprovalID != "" {
		t.Fatalf("external delete preview = %+v", conflict)
	}
	err = call(t, h.mcp, ctx, "host.apply", map[string]any{"kind": "delete", "name": "node"}, &conflict)
	wantCode(t, err, errcode.CodeConfigConflict)

	// Malformed requests are rejected at the route boundary.
	err = call(t, h.mcp, ctx, "host.preview", map[string]any{"kind": "add"}, &preview)
	wantCode(t, err, errcode.CodeInvalidArgument)
	err = call(t, h.mcp, ctx, "host.preview", map[string]any{"kind": "add", "extra": true}, &preview)
	wantCode(t, err, ipc.CodeInvalidParams)
}

func TestHostChangeRoutesDeniedWithoutPolicy(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()
	var preview wire.HostChangePreview
	err := call(t, h.mcp, ctx, "host.preview", map[string]any{
		"kind": "add",
		"host": map[string]any{"name": "web", "address": "10.0.0.5", "port": 22, "user": "ops"},
	}, &preview)
	wantCode(t, err, errcode.CodePermissionDenied)

	// The audited denial must not have created managed host state.
	var hosts []wire.HostInfo
	mustCall(t, h.mcp, ctx, "host.list", nil, &hosts)
	if len(hosts) != 1 || hosts[0].Name != "node" {
		t.Fatalf("denied preview changed hosts: %+v", hosts)
	}
}
