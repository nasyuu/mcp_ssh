package mcpserver_test

import (
	"testing"

	"mssh/internal/mcpserver"
)

// TestMCPSessionLayerTransferTargets covers the switched-layer user on copy
// targets while keeping port, container and local overrides rejected
// (08.3f Q90).
func TestMCPSessionLayerTransferTargets(t *testing.T) {
	h := start(t, "full")
	r, _ := h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "path": "/home/appuser/a",
		"to_host": "sink", "to_session": "s2", "to_user": "appuser", "to_path": "/home/appuser/b",
		"overwrite": true, "async": true, "resume": true, "rate_limit": 2048, "approval_id": "grant",
	})
	req := h.f.sessionCopy
	if !r.OK || req.Source.Session != "s1" || req.Source.User != "appuser" || req.Destination.Session != "s2" || req.Destination.User != "appuser" || !req.Async || !req.Resume || req.RateLimit != 2048 || req.ApprovalID != "grant" {
		t.Fatalf("copy: %+v, %+v", r, req)
	}
	r, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "path": "/home/appuser/a",
		"to_path": "/tmp/b", "to_host": "local",
	})
	if !r.OK || h.f.sessionCopy.Destination.Session != "" || h.f.sessionCopy.Source.User != "appuser" {
		t.Fatalf("download: %+v, %+v", r, h.f.sessionCopy)
	}
	for _, args := range []map[string]any{
		{"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "port": 22, "path": "/a", "to_path": "/b", "to_host": "sink"},
		{"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "path": "/a", "to_host": "sink", "to_session": "s2", "to_user": "appuser", "to_port": 22, "to_path": "/b"},
		{"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "container": "c", "path": "/a", "to_path": "/b", "to_host": "sink"},
		{"action": "copy", "host": "local", "session": "s1", "user": "appuser", "path": "/a", "to_path": "/b", "to_host": "sink"},
		{"action": "copy", "session": "s1", "user": "appuser", "path": "/a", "to_path": "/b", "to_host": "sink"},
		{"action": "copy", "host": "lab", "session": "s1", "user": "appuser", "path": "/a", "to_path": "/b", "to_host": "sink", "to_session": " "},
	} {
		if r, _ := h.call(mcpserver.ToolTransfer, args); r.OK {
			t.Fatalf("accepted %v", args)
		}
	}
}
