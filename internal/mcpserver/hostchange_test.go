package mcpserver_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/errcode"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

type hostChangeMCPBackend struct {
	*featureBackend
	previews []wire.HostChangeRequest
	applies  []wire.HostChangeRequest
	preview  wire.HostChangePreview
	err      error
}

func (b *hostChangeMCPBackend) HostChangePreview(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.previews = append(b.previews, req)
	if b.err != nil {
		return nil, b.err
	}
	out := b.preview
	out.Kind = req.Kind
	return &out, nil
}

func (b *hostChangeMCPBackend) HostChangeApply(_ context.Context, req wire.HostChangeRequest) (*wire.HostChangePreview, error) {
	b.applies = append(b.applies, req)
	if b.err != nil {
		return nil, b.err
	}
	out := b.preview
	out.Kind = req.Kind
	out.ApprovalID = req.ApprovalID
	out.Applied = true
	return &out, nil
}

func startHostChangeMCP(t *testing.T, preset string) (*harness, *hostChangeMCPBackend) {
	t.Helper()
	b := &hostChangeMCPBackend{featureBackend: newFeatureBackend(), preview: wire.HostChangePreview{Kind: "add", Revision: "rev_1", Hash: "sha256:abc", Added: 1}}
	srv, err := mcpserver.New(mcpserver.Options{Backend: b, Preset: preset, Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.SDKServer().Connect(t.Context(), st, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &harness{t: t, srv: srv, cs: cs}, b
}

func TestHostChangeMCPPreviewApproveApply(t *testing.T) {
	h, b := startHostChangeMCP(t, "full")
	host := map[string]any{"name": "web", "address": "10.0.0.5", "port": 22, "user": "ops", "groups": []string{"prod"}, "tags": map[string]string{"env": "prod"}}

	var preview wire.HostChangePreview
	r, _ := h.call("mssh_host", map[string]any{"action": "add", "host": host})
	if !r.OK {
		t.Fatalf("preview failed: %+v", r.Error)
	}
	decodeData(t, r, &preview)
	if preview.Revision != "rev_1" || preview.Hash != "sha256:abc" {
		t.Fatalf("preview = %+v", preview)
	}
	if len(b.previews) != 1 || b.previews[0].Kind != "add" || b.previews[0].Host == nil || b.previews[0].Host.Name != "web" || b.previews[0].Host.Port != 22 || b.previews[0].Host.Tags["env"] != "prod" || b.previews[0].ApprovalID != "" {
		t.Fatalf("preview request = %+v", b.previews)
	}

	// With approval_id the same request applies instead of previewing.
	var applied wire.HostChangePreview
	r, _ = h.call("mssh_host", map[string]any{"action": "add", "host": host, "approval_id": "ap-1"})
	decodeData(t, r, &applied)
	if !applied.Applied || applied.ApprovalID != "ap-1" || len(b.applies) != 1 || b.applies[0].ApprovalID != "ap-1" {
		t.Fatalf("apply = %+v requests=%+v", applied, b.applies)
	}
	if len(b.previews) != 1 {
		t.Fatalf("apply also previewed: %v", len(b.previews))
	}

	// Import carries the whole hosts array.
	r, _ = h.call("mssh_host", map[string]any{"action": "import", "hosts": []any{
		map[string]any{"name": "a", "address": "10.0.0.1", "user": "ops"},
		map[string]any{"name": "b", "address": "10.0.0.2", "user": "ops"},
	}})
	decodeData(t, r, &preview)
	if len(b.previews) != 2 || b.previews[1].Kind != "import" || len(b.previews[1].Hosts) != 2 || b.previews[1].Hosts[1].Name != "b" {
		t.Fatalf("import request = %+v", b.previews)
	}

	// Update uses the single host object; delete uses the positional name.
	r, _ = h.call("mssh_host", map[string]any{"action": "update", "host": map[string]any{"name": "web", "address": "10.0.0.7", "user": "ops"}})
	decodeData(t, r, &preview)
	r, _ = h.call("mssh_host", map[string]any{"action": "delete", "name": "web"})
	decodeData(t, r, &preview)
	if len(b.previews) != 4 || b.previews[2].Kind != "update" || b.previews[2].Host.Address != "10.0.0.7" || b.previews[3].Kind != "delete" || b.previews[3].Name != "web" {
		t.Fatalf("update/delete requests = %+v", b.previews)
	}
}

func TestHostChangeMCPStrictArgumentsAndErrors(t *testing.T) {
	h, b := startHostChangeMCP(t, "full")
	validHost := map[string]any{"name": "web", "address": "10.0.0.5", "user": "ops"}
	invalids := []map[string]any{
		{"action": "add"},
		{"action": "add", "host": map[string]any{"name": "web", "address": "10.0.0.5", "unknown": true}},
		{"action": "add", "host": validHost, "hosts": []any{validHost}},
		{"action": "add", "host": validHost, "name": "web"},
		{"action": "update", "name": "web"},
		{"action": "import"},
		{"action": "import", "hosts": []any{}},
		{"action": "import", "hosts": []any{map[string]any{"name": "web", "address": "10.0.0.5", "bogus": "x"}}},
		{"action": "import", "host": validHost},
		{"action": "delete"},
		{"action": "delete", "name": "web", "host": validHost},
		{"action": "add", "host": validHost, "group": "prod"},
		{"action": "add", "host": validHost, "limit": 1},
		{"action": "list", "approval_id": "ap-1"},
		{"action": "group", "host": validHost},
		{"action": "bogus"},
		{"action": "add", "host": validHost, "secret": "x"},
	}
	for _, in := range invalids {
		r, res := h.call("mssh_host", in)
		if r.OK || !res.IsError || r.Error == nil || r.Error.Code != errcode.CodeInvalidArgument {
			t.Fatalf("accepted %v: %+v", in, r)
		}
	}
	if len(b.previews) != 0 || len(b.applies) != 0 {
		t.Fatalf("invalid arguments reached backend: %v %v", b.previews, b.applies)
	}

	// Backend/authorization errors are surfaced without result data.
	b.err = errcode.New(errcode.CodePermissionDenied, "host write denied")
	r, res := h.call("mssh_host", map[string]any{"action": "add", "host": validHost})
	if r.OK || !res.IsError || r.Error == nil || r.Error.Code != errcode.CodePermissionDenied || len(r.Data) > 0 {
		t.Fatalf("denial = %+v", r)
	}
}

func TestHostChangeMCPToolSchema(t *testing.T) {
	h, _ := startHostChangeMCP(t, "full")
	if !contains(h.srv.Tools(), "mssh_host") {
		t.Fatal("mssh_host missing from debug preset")
	}
	list, err := h.cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Tools {
		if tool.Name != "mssh_host" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var schema struct {
			Properties map[string]struct {
				Enum  []string       `json:"enum"`
				Items map[string]any `json:"items"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		action := schema.Properties["action"]
		want := []string{"list", "group", "import", "add", "update", "delete"}
		if len(action.Enum) != len(want) {
			t.Fatalf("action enum = %v", action.Enum)
		}
		for i, v := range want {
			if action.Enum[i] != v {
				t.Fatalf("action enum = %v", action.Enum)
			}
		}
		hosts := schema.Properties["hosts"]
		if hosts.Items["type"] != "object" || hosts.Items["additionalProperties"] != false {
			t.Fatalf("hosts items schema = %+v", hosts.Items)
		}
		host := schema.Properties["host"]
		if host.Items != nil || schema.Properties["approval_id"].Enum != nil {
			t.Fatalf("host/approval schema = %+v", schema.Properties)
		}
		return
	}
	t.Fatal("mssh_host tool not listed")
}
