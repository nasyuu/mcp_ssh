package mcpserver_test

import (
	"strings"
	"testing"

	"mssh/internal/wire"
)

func TestExecAndTaskInputArguments(t *testing.T) {
	h := start(t, "debug")
	r, _ := h.call("mssh_exec", map[string]any{
		"session_id": "s-1", "command": "read pw", "mode": "async",
		"input_pattern": "Password: ", "complete_pattern": "done", "interactive": true,
	})
	if !r.OK {
		t.Fatalf("mssh_exec failed: %+v", r)
	}
	if h.f.execReq.InputPattern != "Password: " || h.f.execReq.CompletePattern != "done" || !h.f.execReq.Interactive {
		t.Fatalf("exec request = %+v", h.f.execReq)
	}
	h.f.exec = wire.TaskInfo{ID: "t-1", Status: "waiting_input", CompletedBy: "pattern"}
	r, _ = h.call("mssh_task", map[string]any{"action": "input", "task_id": "t-1", "input": "secret\n", "secret": true})
	if !r.OK {
		t.Fatalf("mssh_task input failed: %+v", r)
	}
	if h.f.inputReq.TaskID != "t-1" || h.f.inputReq.Input != "secret\n" || !h.f.inputReq.Secret {
		t.Fatalf("input request = %+v", h.f.inputReq)
	}
	if string(r.Data) == "" || !strings.Contains(string(r.Data), "completed_by") {
		t.Fatalf("task metadata missing completed_by: %s", r.Data)
	}
	r, _ = h.call("mssh_task", map[string]any{"action": "input", "task_id": "t-1"})
	if r.OK || r.Error == nil || r.Error.Code != "INVALID_ARGUMENT" {
		t.Fatalf("empty input = %+v", r)
	}
}
