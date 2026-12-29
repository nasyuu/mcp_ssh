package mcpserver_test

import (
	"testing"
)

// TestContainerToolTransportArgument proves the MCP container tool forwards an
// explicit transport to the backend and leaves it empty when omitted, keeping
// the default CLI behaviour (Q100).
func TestContainerToolTransportArgument(t *testing.T) {
	f := newFeatureBackend()
	h := startContainerFeature(t, f)

	res, _ := h.callTool(t, "mssh_container", map[string]any{"action": "containers.list", "host": "local", "transport": "native"})
	if !res.OK {
		t.Fatalf("native list failed: %+v", res)
	}
	if f.containerReq.Action != "containers.list" || f.containerReq.Host != "local" || f.containerReq.Transport != "native" {
		t.Fatalf("native request = %+v", f.containerReq)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.inspect", "id": "web", "transport": "native"})
	if !res.OK || f.containerReq.Action != "container.inspect" || f.containerReq.ID != "web" || f.containerReq.Transport != "native" {
		t.Fatalf("native inspect request = %+v", f.containerReq)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "probe"})
	if !res.OK || f.containerReq.Transport != "" {
		t.Fatalf("default request = %+v", f.containerReq)
	}
}

// TestContainerToolTransportArgumentWrites proves the MCP container tool
// forwards an explicit native transport for change operations too, so the
// native adapter is reachable from MCP with per-action authorisation (Q100, Q140).
func TestContainerToolTransportArgumentWrites(t *testing.T) {
	f := newFeatureBackend()
	h := startContainerFeature(t, f)

	res, _ := h.callTool(t, "mssh_container", map[string]any{"action": "container.run", "image": "nginx:1.25", "name": "web", "transport": "native"})
	if !res.OK {
		t.Fatalf("native run failed: %+v", res)
	}
	if f.containerReq.Action != "container.run" || f.containerReq.Transport != "native" || f.containerReq.Run == nil || f.containerReq.Run.Image != "nginx:1.25" {
		t.Fatalf("native run request = %+v", f.containerReq)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.stop", "id": "web", "args": map[string]any{"timeout": 5}, "transport": "native"})
	if !res.OK {
		t.Fatalf("native stop failed: %+v", res)
	}
	if f.containerReq.Action != "container.stop" || f.containerReq.Transport != "native" || f.containerReq.ID != "web" {
		t.Fatalf("native stop request = %+v", f.containerReq)
	}
}
