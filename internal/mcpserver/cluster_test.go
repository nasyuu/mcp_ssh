package mcpserver_test

import (
	"context"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/cluster"
	"mssh/internal/errcode"
	"mssh/internal/forward"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

// clusterBackend captures Phase 10 cluster and tunnel tool requests.
type clusterBackend struct {
	*featureBackend
	clusterReq  wire.ClusterRequest
	clusterResp wire.ClusterResponse
	clusterErr  error
	forwardReq  wire.ForwardRequest
	forwardResp wire.ForwardResponse
	forwardErr  error
}

func (b *clusterBackend) ClusterExecute(_ context.Context, req wire.ClusterRequest) (*wire.ClusterResponse, error) {
	b.clusterReq = req
	if b.clusterErr != nil {
		return nil, b.clusterErr
	}
	out := b.clusterResp
	return &out, nil
}

func (b *clusterBackend) ForwardExecute(_ context.Context, req wire.ForwardRequest) (*wire.ForwardResponse, error) {
	b.forwardReq = req
	if b.forwardErr != nil {
		return nil, b.forwardErr
	}
	out := b.forwardResp
	return &out, nil
}

func startClusterFeature(t *testing.T, b *clusterBackend, preset string) *featureHarness {
	t.Helper()
	srv, err := mcpserver.New(mcpserver.Options{Backend: b, Preset: preset, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "k8s-client", Version: "1"}, nil)
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		srv.Close()
	})
	return &featureHarness{f: b.featureBackend, cs: cs, srv: srv, cli: client}
}

func TestClusterToolDispatchesAndReturnsStructuredResult(t *testing.T) {
	b := &clusterBackend{featureBackend: newFeatureBackend()}
	b.clusterResp = wire.ClusterResponse{Probe: &cluster.Probe{Available: true, Server: "v1.30.0", Context: "cluster-a"}}
	h := startClusterFeature(t, b, "kubernetes")

	res, _ := h.callTool(t, "mssh_k8s", map[string]any{
		"action": "probe", "host": "node", "kubeconfig": "/k.yaml", "context": "cluster-b", "approval_id": "ap-1",
	})
	if !res.OK {
		t.Fatalf("cluster probe failed: %+v", res)
	}
	if b.clusterReq.Action != "probe" || b.clusterReq.Host != "node" || b.clusterReq.Kubeconfig != "/k.yaml" || b.clusterReq.Context != "cluster-b" || b.clusterReq.ApprovalID != "ap-1" {
		t.Fatalf("cluster request = %+v", b.clusterReq)
	}
	if len(res.Data) == 0 {
		t.Fatalf("expected structured content, got %+v", res)
	}

	// A backend error keeps its stable code and never reports ok.
	b.clusterErr = errcode.New(errcode.CodePermissionDenied, "denied by policy")
	res, _ = h.callTool(t, "mssh_k8s", map[string]any{"action": "delete", "namespace": "prod", "name": "web"})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodePermissionDenied {
		t.Fatalf("expected permission error, got %+v", res)
	}
	b.clusterErr = nil

	// A blank action is rejected before reaching the backend.
	before := b.clusterReq.Action
	res, _ = h.callTool(t, "mssh_k8s", map[string]any{"action": "  "})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodeInvalidArgument {
		t.Fatalf("expected invalid argument for blank action, got %+v", res)
	}
	if b.clusterReq.Action != before {
		t.Fatalf("blank action reached the backend: %q", b.clusterReq.Action)
	}
}

func TestTunnelToolMapsActionsAndFields(t *testing.T) {
	b := &clusterBackend{featureBackend: newFeatureBackend()}
	b.forwardResp = wire.ForwardResponse{Tunnel: &forward.Info{ID: "fw-1", Mode: "local", Listen: "127.0.0.1:40000"}}
	h := startClusterFeature(t, b, "kubernetes")

	res, _ := h.callTool(t, "mssh_tunnel", map[string]any{
		"action": "open", "mode": "kubernetes", "host": "node", "namespace": "prod",
		"pod": "web", "port": 8080, "ttl_seconds": 60, "approval_id": "ap-2",
	})
	if !res.OK {
		t.Fatalf("tunnel open failed: %+v", res)
	}
	got := b.forwardReq
	if got.Action != "open" || got.Mode != "kubernetes" || got.Pod != "web" || got.Port != 8080 || got.TTLSeconds != 60 || got.ApprovalID != "ap-2" {
		t.Fatalf("forward request = %+v", got)
	}

	// status is an alias for list.
	if _, _ = h.callTool(t, "mssh_tunnel", map[string]any{"action": "status"}); b.forwardReq.Action != "list" {
		t.Fatalf("status should map to list, got %q", b.forwardReq.Action)
	}
	if _, _ = h.callTool(t, "mssh_tunnel", map[string]any{"id": "fw-1"}); b.forwardReq.Action != "list" {
		t.Fatalf("default action should be list, got %q", b.forwardReq.Action)
	}

	// Unknown actions are rejected locally.
	res, _ = h.callTool(t, "mssh_tunnel", map[string]any{"action": "explode"})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodeInvalidArgument {
		t.Fatalf("expected invalid argument for unknown tunnel action, got %+v", res)
	}

	// Backend failures surface with their code.
	b.forwardErr = errcode.New(errcode.CodePermissionDenied, "tunnel belongs to another client")
	res, _ = h.callTool(t, "mssh_tunnel", map[string]any{"action": "close", "id": "fw-1"})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodePermissionDenied {
		t.Fatalf("expected permission error, got %+v", res)
	}
}
