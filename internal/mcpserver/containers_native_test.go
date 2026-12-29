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
