package mcpserver_test

import (
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

func TestContainerToolFlattensRunAndDispatches(t *testing.T) {
	f := newFeatureBackend()
	f.containerResp = wire.ContainerResponse{
		Containers: []container.Summary{{ID: "abc", Name: "web", State: "running", Host: "node"}},
	}
	h := startContainerFeature(t, f)

	res, _ := h.callTool(t, "mssh_container", map[string]any{
		"action": "container.run", "host": "node", "name": "web", "image": "nginx:1.25",
		"command": []string{"nginx", "-g", "daemon off;"}, "env": []string{"A=1"},
		"ports":       []map[string]any{{"host_port": 8080, "container_port": 80}},
		"approval_id": "ap-1",
	})
	if !res.OK {
		t.Fatalf("container.run failed: %+v", res)
	}
	if f.containerReq.Action != "container.run" || f.containerReq.Host != "node" || f.containerReq.ApprovalID != "ap-1" || f.containerReq.Run == nil {
		t.Fatalf("request = %+v", f.containerReq)
	}
	if f.containerReq.Run.Image != "nginx:1.25" || f.containerReq.Run.Name != "web" || len(f.containerReq.Run.Ports) != 1 || f.containerReq.Run.Ports[0].HostPort != 8080 {
		t.Fatalf("run spec = %+v", *f.containerReq.Run)
	}

	f.containerResp = wire.ContainerResponse{Images: []container.Image{{Repository: "nginx", Tag: "1.25"}}}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "images.list", "host": "node", "all": true})
	if !res.OK {
		t.Fatalf("images.list failed: %+v", res)
	}
	if f.containerReq.Action != "images.list" || !f.containerReq.All {
		t.Fatalf("request = %+v", f.containerReq)
	}

	// Sampling requests carry the bounded count and interval to the backend.
	f.containerResp = wire.ContainerResponse{Samples: []container.Stats{{Container: "web", CPUPerc: "1.00%"}}}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.samples", "host": "node", "id": "web", "count": 5, "interval_ms": 250})
	if !res.OK || f.containerReq.Action != "container.samples" || f.containerReq.Count != 5 || f.containerReq.IntervalMS != 250 {
		t.Fatalf("samples request = %+v, res %+v", f.containerReq, res)
	}

	f.containerResp = wire.ContainerResponse{Mounts: []container.MountUse{{Container: "web", Mount: container.Mount{Source: "/srv/data", Destination: "/data"}}}}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "mounts.lookup", "host": "node", "source": "/srv/data", "all": true})
	if !res.OK || f.containerReq.Action != "mounts.lookup" || f.containerReq.Source != "/srv/data" || !f.containerReq.All {
		t.Fatalf("mounts lookup request = %+v, res %+v", f.containerReq, res)
	}

	f.containerResp = wire.ContainerResponse{Networks: []container.NetworkInfo{{ID: "n1", Name: "bridge", Driver: "bridge"}}}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "networks.list", "host": "node"})
	if !res.OK || f.containerReq.Action != "networks.list" {
		t.Fatalf("networks request = %+v, res %+v", f.containerReq, res)
	}

	f.containerResp = wire.ContainerResponse{Shell: &container.ShellInfo{ID: "csh-1", Container: "web", Owner: "agent"}}
	res, _ = h.callTool(t, "mssh_container", map[string]any{
		"action": "container.shell.open", "host": "node", "id": "web", "shell": "/bin/bash",
		"user": "app", "work_dir": "/srv", "env": []string{"A=1"}, "rows": 40, "cols": 120, "no_tty": true,
	})
	if !res.OK || f.containerReq.Action != "container.shell.open" || f.containerReq.Shell == nil {
		t.Fatalf("shell open request = %+v, res %+v", f.containerReq, res)
	}
	if sh := f.containerReq.Shell; sh.Container != "web" || sh.User != "app" || sh.WorkDir != "/srv" || sh.Env["A"] != "1" || sh.Rows != 40 || sh.Cols != 120 || !sh.NoTTY {
		t.Fatalf("shell options = %+v", sh)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.info", "shell_id": "csh-1"})
	if !res.OK || f.containerReq.ShellID != "csh-1" {
		t.Fatalf("shell info request = %+v, res %+v", f.containerReq, res)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.input", "shell_id": "csh-1", "input_base64": "aGVsbG8K"})
	if !res.OK || f.containerReq.ShellID != "csh-1" || string(f.containerReq.Input) != "hello\n" {
		t.Fatalf("shell input request = %+v, res %+v", f.containerReq, res)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.handover", "shell_id": "csh-1", "to": "bob", "force": true})
	if !res.OK || f.containerReq.To != "bob" || !f.containerReq.Force {
		t.Fatalf("shell handover request = %+v, res %+v", f.containerReq, res)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.resize", "shell_id": "csh-1", "rows": 30, "cols": 90})
	if !res.OK || f.containerReq.Rows != 30 || f.containerReq.Cols != 90 {
		t.Fatalf("shell resize request = %+v, res %+v", f.containerReq, res)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.input", "shell_id": "csh-1", "input_base64": "%%%"})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodeInvalidArgument {
		t.Fatalf("bad base64 accepted: %+v", res)
	}
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.shell.close"})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodeInvalidArgument {
		t.Fatalf("missing shell_id accepted: %+v", res)
	}

	// Backend errors surface with their code and the tool never silently succeeds.
	f.containerErr = errcode.New(errcode.CodePermissionDenied, "denied by policy")
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "compose.up", "compose": map[string]any{"project": "app", "file": "/srv/app/compose.yaml"}})
	if res.OK || res.Error == nil || res.Error.Code != errcode.CodePermissionDenied {
		t.Fatalf("expected permission error result, got %+v", res)
	}
	f.containerErr = nil
	// container.rename maps the flat name field into args.
	res, _ = h.callTool(t, "mssh_container", map[string]any{"action": "container.rename", "id": "abc", "name": "web2"})
	if !res.OK || f.containerReq.Args["name"] != "web2" {
		t.Fatalf("rename request = %+v, res %+v", f.containerReq, res)
	}
}

func startContainerFeature(t *testing.T, f *featureBackend) *featureHarness {
	t.Helper()
	srv, err := mcpserver.New(mcpserver.Options{Backend: f, Preset: "container", Version: "test"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "container-client", Version: "1"}, nil)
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
	return &featureHarness{f: f, cs: cs, srv: srv, cli: client}
}
