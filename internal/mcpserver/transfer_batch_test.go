package mcpserver_test

import (
	"testing"

	"mssh/internal/mcpserver"
)

func TestMCPTransferCopyBatch(t *testing.T) {
	h := start(t, "full")
	_, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "copy_batch", "path": "/src/file.txt", "host": "node",
		"destinations": []map[string]any{
			{"host": "node", "path": "/dst/one.txt"},
			{"path": "/dst/two.txt", "container": "web"},
		},
	})
	req := h.f.transferBatchReq
	if len(req.Sources) != 1 || req.Sources[0].Host != "node" || req.Sources[0].Path != "/src/file.txt" {
		t.Fatalf("sources = %+v", req.Sources)
	}
	if len(req.Destinations) != 2 || req.Destinations[1].Container != "web" || req.Destinations[1].Path != "/dst/two.txt" {
		t.Fatalf("destinations = %+v", req.Destinations)
	}
	_, _ = h.call(mcpserver.ToolTransfer, map[string]any{
		"action": "copy_batch", "to_path": "/dst/dir",
		"source_targets": []map[string]any{
			{"path": "/a.txt"}, {"path": "/b.txt", "pod": "api-0", "namespace": "prod"},
		},
	})
	req = h.f.transferBatchReq
	if len(req.Sources) != 2 || req.Sources[1].Pod != "api-0" || req.Sources[1].Namespace != "prod" || req.Destinations[0].Path != "/dst/dir" {
		t.Fatalf("fan-in request = %+v", req)
	}
}
