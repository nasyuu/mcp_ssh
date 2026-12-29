package mcpserver_test

import (
	"encoding/json"
	"testing"

	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

func TestMCPTransferSyncProtocolPlumbing(t *testing.T) {
	h := start(t, "full")
	_, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "sync", "path": "/src/dir", "to_path": "/dst/dir",
		"recursive": true, "protocol": "rsync", "include": []string{"*.txt"},
	})
	req := h.f.syncReq
	if req.Protocol != "rsync" || req.Source.Path != "/src/dir" || req.Destination.Path != "/dst/dir" {
		t.Fatalf("sync request = %+v", req)
	}
	if len(req.Include) != 1 || req.Include[0] != "*.txt" {
		t.Fatalf("sync include = %+v", req.Include)
	}
	_, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "sync_preview", "path": "/src/dir", "to_path": "/dst/dir", "protocol": "rsync",
	})
	if h.f.syncReq.Protocol != "rsync" || !h.f.syncReq.DryRun {
		t.Fatalf("sync_preview request = %+v", h.f.syncReq)
	}
	plan := wire.SyncPlan{
		Source:      wire.FileTarget{Path: "/src/dir"},
		Destination: wire.FileTarget{Path: "/dst/dir"},
		Protocol:    "rsync",
	}
	raw, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "sync_execute", "plan": json.RawMessage(raw),
	})
	if h.f.syncExecPlan.Protocol != "rsync" {
		t.Fatalf("sync_execute plan protocol = %q", h.f.syncExecPlan.Protocol)
	}
}
