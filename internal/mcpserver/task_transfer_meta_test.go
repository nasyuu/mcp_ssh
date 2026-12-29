package mcpserver_test

import (
	"encoding/json"
	"testing"

	"mssh/internal/wire"
)

// TestTaskToolSurfacesTransferProgressAndUnknownStatus verifies that transfer
// jobs projected by the daemon reach MCP clients through mssh_task with their
// unified status and progress metadata (Q88).
func TestTaskToolSurfacesTransferProgressAndUnknownStatus(t *testing.T) {
	f := newFeatureBackend()
	f.tasks = []wire.TaskInfo{
		{
			ID:          "job-1",
			Client:      "claude",
			Command:     "copy",
			Backend:     "transfer",
			Status:      "succeeded",
			RemoteState: "unknown",
			Progress: &wire.TaskProgress{
				Kind:        "copy",
				Label:       "nightly backup",
				Source:      "local:/export/report.bin",
				Destination: "user@node:/srv/report.bin",
				Bytes:       2048,
				Total:       8192,
				Percent:     25,
				SpeedBPS:    512,
				ETASeconds:  12,
				SHA256:      "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				Resumable:   true,
			},
		},
		{
			ID:          "job-2",
			Client:      "claude",
			Command:     "copy",
			Backend:     "transfer",
			Status:      "unknown",
			RemoteState: "unknown",
		},
	}
	h := startFeature(t, f, nil, nil)

	r, _ := h.callTool(t, "mssh_task", map[string]any{"action": "status", "task_id": "job-1"})
	if !r.OK {
		t.Fatalf("mssh_task status failed: %+v", r)
	}
	if r.Meta["status"] != "succeeded" || r.Meta["remote_state"] != "unknown" {
		t.Fatalf("unified status meta = %+v", r.Meta)
	}
	raw, err := json.Marshal(r.Meta["progress"])
	if err != nil {
		t.Fatalf("marshal progress meta: %v", err)
	}
	var p wire.TaskProgress
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatalf("decode progress meta: %v (%s)", err, raw)
	}
	if p.Kind != "copy" || p.Label != "nightly backup" ||
		p.Source != "local:/export/report.bin" || p.Destination != "user@node:/srv/report.bin" ||
		p.Bytes != 2048 || p.Total != 8192 || p.Percent != 25 ||
		p.SpeedBPS != 512 || p.ETASeconds != 12 || !p.Resumable ||
		p.SHA256 != "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" {
		t.Fatalf("progress meta = %+v", p)
	}

	unknown, _ := h.callTool(t, "mssh_task", map[string]any{"action": "status", "task_id": "job-2"})
	if !unknown.OK {
		t.Fatalf("mssh_task unknown status failed: %+v", unknown)
	}
	if unknown.Meta["status"] != "unknown" {
		t.Fatalf("unknown status meta = %+v", unknown.Meta)
	}
}
