package mcpserver_test

import (
	"context"
	"testing"

	"mssh/internal/files"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

func (f *fakeBackend) FileRead(_ context.Context, req wire.FilePreviewRequest) (*files.Preview, error) {
	f.sessionRead = req
	return &files.Preview{Path: req.Target.Path}, nil
}
func (f *fakeBackend) TransferCopy(_ context.Context, req wire.TransferCopyRequest) (*wire.TransferResult, error) {
	f.sessionCopy = req
	return &wire.TransferResult{}, nil
}

func TestMCPSessionTargets(t *testing.T) {
	h := start(t, "full")
	r, _ := h.call(mcpserver.ToolFile, map[string]any{"action": "read", "session": "s1", "host": "lab", "user": "app", "path": "/a", "approval_id": "grant"})
	read := h.f.sessionRead
	if !r.OK || read.Target.Session != "s1" || read.Target.User != "app" || read.ApprovalID != "grant" {
		t.Fatalf("read: %+v, %+v", r, read)
	}
	r, _ = h.call(mcpserver.ToolTransfer, map[string]any{"action": "copy", "host": "lab", "session": "s1", "path": "/a", "to_host": "sink", "to_session": "s2", "to_path": "/b", "async": true})
	req := h.f.sessionCopy
	if !r.OK || req.Source.Session != "s1" || req.Destination.Session != "s2" || !req.Async {
		t.Fatalf("copy: %+v, %+v", r, req)
	}
	for _, args := range []map[string]any{
		{"action": "read", "host": "lab", "path": "/a", "session": ""},
		{"action": "read", "path": "/a", "session": "s"},
		{"action": "read", "host": "lab", "path": "/a", "session": "s", "port": 22},
		{"action": "delete", "host": "lab", "path": "/a", "session": "s"},
	} {
		if r, _ := h.call(mcpserver.ToolFile, args); r.OK {
			t.Fatalf("accepted %v", args)
		}
	}
	if r, _ := h.call(mcpserver.ToolTransfer, map[string]any{"action": "copy", "path": "/a", "to_path": "/b", "to_session": "s"}); r.OK {
		t.Fatal("local session destination")
	}
}
