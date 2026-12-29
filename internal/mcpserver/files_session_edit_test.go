package mcpserver_test

import (
	"context"
	"testing"

	"mssh/internal/files"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

func (f *fakeBackend) FileEdit(_ context.Context, req wire.FileEditRequest) (*files.EditResult, error) {
	f.sessionEdit = req
	return &files.EditResult{}, nil
}

func (f *fakeBackend) FileStructuredEdit(_ context.Context, req wire.FileStructuredEditRequest) (*files.EditResult, error) {
	f.sessionStructured = req
	return &files.EditResult{}, nil
}

func TestMCPSessionLayerEdit(t *testing.T) {
	h := start(t, "full")
	r, _ := h.call(mcpserver.ToolFile, map[string]any{"action": "edit", "session": "s1", "host": "lab", "user": "appuser", "path": "/home/appuser/a", "overwrite": true, "content": "new", "approval_id": "grant"})
	edit := h.f.sessionEdit
	if !r.OK || edit.Target.Session != "s1" || edit.Target.User != "appuser" || edit.Target.Path != "/home/appuser/a" || edit.ApprovalID != "grant" || string(edit.Content) != "new" {
		t.Fatalf("edit: %+v, %+v", r, edit)
	}
	r, _ = h.call(mcpserver.ToolFile, map[string]any{"action": "structured_edit", "session": "s1", "host": "lab", "user": "appuser", "path": "/home/appuser/c.json", "key_path": "name", "value": "v", "approval_id": "grant"})
	sedit := h.f.sessionStructured
	if !r.OK || sedit.Target.Session != "s1" || sedit.Target.User != "appuser" || sedit.Target.Path != "/home/appuser/c.json" || sedit.Path != "name" || sedit.ApprovalID != "grant" {
		t.Fatalf("structured edit: %+v, %+v", r, sedit)
	}
	for _, args := range []map[string]any{
		{"action": "edit", "host": "lab", "path": "/a", "session": "s1", "user": "appuser", "port": 22, "overwrite": true, "content": "x"},
		{"action": "edit", "host": "lab", "path": "/a", "session": "s1", "user": "appuser", "container": "c", "overwrite": true, "content": "x"},
		{"action": "edit", "host": "local", "path": "/a", "session": "s1", "user": "appuser", "overwrite": true, "content": "x"},
		{"action": "delete", "host": "lab", "path": "/a", "session": "s1", "user": "appuser"},
	} {
		if r, _ := h.call(mcpserver.ToolFile, args); r.OK {
			t.Fatalf("accepted %v", args)
		}
	}
}
