package container

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"mssh/internal/errcode"
)

// nativeCreateBody mirrors the engine API subset produced by the native write
// adapter. It is decoded from the request the fake engine received.
type nativeCreateBody struct {
	Image      string            `json:"Image"`
	Cmd        []string          `json:"Cmd"`
	Entrypoint []string          `json:"Entrypoint"`
	Env        []string          `json:"Env"`
	Labels     map[string]string `json:"Labels"`
	User       string            `json:"User"`
	WorkingDir string            `json:"WorkingDir"`
	Hostname   string            `json:"Hostname"`
	Tty        bool              `json:"Tty"`
	OpenStdin  bool              `json:"OpenStdin"`
	HostConfig struct {
		NetworkMode   string `json:"NetworkMode"`
		RestartPolicy struct {
			Name              string `json:"Name"`
			MaximumRetryCount int    `json:"MaximumRetryCount"`
		} `json:"RestartPolicy"`
		Memory         int64 `json:"Memory"`
		NanoCpus       int64 `json:"NanoCpus"`
		Privileged     bool  `json:"Privileged"`
		ReadonlyRootfs bool  `json:"ReadonlyRootfs"`
		AutoRemove     bool  `json:"AutoRemove"`
		Mounts         []struct {
			Type        string `json:"Type"`
			Source      string `json:"Source"`
			Target      string `json:"Target"`
			ReadOnly    bool   `json:"ReadOnly"`
			BindOptions struct {
				Propagation string `json:"Propagation"`
			} `json:"BindOptions"`
		} `json:"Mounts"`
		PortBindings map[string][]struct {
			HostIP   string `json:"HostIp"`
			HostPort string `json:"HostPort"`
		} `json:"PortBindings"`
	} `json:"HostConfig"`
}

func nativeRunRequest() RunRequest {
	return RunRequest{
		Name: "web", Image: "nginx:1.25", Command: []string{"nginx", "-g", "daemon off;"},
		Entrypoint: "/init", Env: []string{"A=1"}, Labels: []string{"app=web", "tier=backend"},
		Mounts: []MountSpec{
			{Type: "bind", Source: "/srv/data", Target: "/data", ReadOnly: true, Propagation: "rprivate"},
			{Type: "volume", Source: "cache", Target: "/cache"},
			{Type: "tmpfs", Target: "/tmp"},
		},
		Ports:         []PortSpec{{HostIP: "127.0.0.1", HostPort: 8080, ContainerPort: 80, Protocol: "tcp"}},
		User:          "app",
		WorkDir:       "/srv",
		Network:       "bridge",
		Hostname:      "webhost",
		RestartPolicy: "on-failure",
		Memory:        1048576,
		NanoCPUs:      500000000,
		ReadOnlyRoot:  true,
		Tty:           true,
		Interactive:   true,
		AutoRemove:    true,
	}
}

// TestNativeCreateBuildsEngineRequest proves Create talks only to the
// configured local engine socket, sends the engine API configuration for
// every supported run option, and returns the created container id (Q100).
func TestNativeCreateBuildsEngineRequest(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"POST /containers/create": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, http.StatusCreated, map[string]any{"Id": "created123", "Warnings": []string{}})
		},
	})
	client := NewNativeClient("podman", eng.socket)
	id, err := client.Create(context.Background(), nativeRunRequest())
	if err != nil || id != "created123" {
		t.Fatalf("create = %q, %v", id, err)
	}
	reqs := eng.all()
	if len(reqs) != 1 {
		t.Fatalf("requests = %+v", reqs)
	}
	got := reqs[0]
	if got.Method != http.MethodPost || got.Path != "/containers/create" {
		t.Fatalf("request = %+v", got)
	}
	if got.ContentType != "application/json" {
		t.Fatalf("content type = %q", got.ContentType)
	}
	if q := engineQuery(t, got.RawQuery); q.Get("name") != "web" {
		t.Fatalf("create query = %q", got.RawQuery)
	}
	var body nativeCreateBody
	if err := json.Unmarshal(got.Body, &body); err != nil {
		t.Fatalf("create body %s: %v", got.Body, err)
	}
	if body.Image != "nginx:1.25" || body.User != "app" || body.WorkingDir != "/srv" || body.Hostname != "webhost" {
		t.Fatalf("image/config = %+v", body)
	}
	if strings.Join(body.Cmd, " ") != "nginx -g daemon off;" || strings.Join(body.Entrypoint, " ") != "/init" {
		t.Fatalf("cmd/entrypoint = %v / %v", body.Cmd, body.Entrypoint)
	}
	if len(body.Env) != 1 || body.Env[0] != "A=1" || body.Labels["app"] != "web" || body.Labels["tier"] != "backend" || len(body.Labels) != 2 {
		t.Fatalf("env/labels = %v / %v", body.Env, body.Labels)
	}
	if !body.Tty || !body.OpenStdin {
		t.Fatalf("tty/stdin = %v/%v", body.Tty, body.OpenStdin)
	}
	hc := body.HostConfig
	if hc.NetworkMode != "bridge" || hc.RestartPolicy.Name != "on-failure" || hc.Memory != 1048576 || hc.NanoCpus != 500000000 {
		t.Fatalf("host config = %+v", hc)
	}
	if hc.Privileged || !hc.ReadonlyRootfs || hc.AutoRemove {
		t.Fatalf("privilege flags = %+v", hc)
	}
	if len(hc.Mounts) != 3 {
		t.Fatalf("mounts = %+v", hc.Mounts)
	}
	if m := hc.Mounts[0]; m.Type != "bind" || m.Source != "/srv/data" || m.Target != "/data" || !m.ReadOnly || m.BindOptions.Propagation != "rprivate" {
		t.Fatalf("bind mount = %+v", m)
	}
	if m := hc.Mounts[1]; m.Type != "volume" || m.Source != "cache" || m.Target != "/cache" || m.ReadOnly {
		t.Fatalf("volume mount = %+v", m)
	}
	if m := hc.Mounts[2]; m.Type != "tmpfs" || m.Source != "" || m.Target != "/tmp" {
		t.Fatalf("tmpfs mount = %+v", m)
	}
	binds := hc.PortBindings["80/tcp"]
	if len(binds) != 1 || binds[0].HostIP != "127.0.0.1" || binds[0].HostPort != "8080" {
		t.Fatalf("port bindings = %+v", hc.PortBindings)
	}
}

// TestNativeRunCreatesThenStarts proves Run is create followed by start on
// the same id and reports the created id (Q100).
func TestNativeRunCreatesThenStarts(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"POST /containers/create": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, http.StatusCreated, map[string]any{"Id": "run123"})
		},
		"POST /containers/run123/start": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	client := NewNativeClient("", eng.socket)
	req := RunRequest{Image: "nginx:1.25", AutoRemove: true}
	id, err := client.Run(context.Background(), req)
	if err != nil || id != "run123" {
		t.Fatalf("run = %q, %v", id, err)
	}
	reqs := eng.all()
	if len(reqs) != 2 || reqs[0].Method != http.MethodPost || reqs[0].Path != "/containers/create" ||
		reqs[1].Method != http.MethodPost || reqs[1].Path != "/containers/run123/start" {
		t.Fatalf("requests = %+v", reqs)
	}
	var body nativeCreateBody
	if err := json.Unmarshal(reqs[0].Body, &body); err != nil {
		t.Fatalf("create body: %v", err)
	}
	if body.Image != "nginx:1.25" || !body.HostConfig.AutoRemove {
		t.Fatalf("create body = %+v", body)
	}
	if q := engineQuery(t, reqs[0].RawQuery); q.Get("name") != "" {
		t.Fatalf("unexpected name query = %q", reqs[0].RawQuery)
	}
	// Create must not start the container: only Run issues the start request.
	eng2 := newFakeEngine(t, map[string]http.HandlerFunc{
		"POST /containers/create": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, http.StatusCreated, map[string]any{"Id": "c1"})
		},
	})
	if _, err := NewNativeClient("docker", eng2.socket).Create(context.Background(), RunRequest{Image: "nginx:1.25"}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(eng2.all()) != 1 {
		t.Fatalf("create issued extra requests: %+v", eng2.all())
	}
	// Foreground (attached) runs cannot be represented by the native adapter.
	eng3 := newFakeEngine(t, nil)
	detach := false
	if _, err := NewNativeClient("docker", eng3.socket).Run(context.Background(), RunRequest{Image: "nginx:1.25", Detach: &detach}); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("attached run error = %v", err)
	}
	if len(eng3.all()) != 0 {
		t.Fatalf("attached run reached the engine: %+v", eng3.all())
	}
}

// TestNativeLifecycleRequests proves every lifecycle mutation uses the engine
// endpoint and query parameters matching the CLI flags (Q100).
func TestNativeLifecycleRequests(t *testing.T) {
	ok := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"POST /containers/web/start":   ok,
		"POST /containers/web/stop":    ok,
		"POST /containers/web/kill":    ok,
		"POST /containers/web/pause":   ok,
		"POST /containers/web/unpause": ok,
		"POST /containers/web/restart": ok,
		"POST /containers/web/rename":  ok,
		"DELETE /containers/web":       ok,
		"DELETE /containers/quiet":     ok,
	})
	client := NewNativeClient("docker", eng.socket)
	ctx := context.Background()
	if err := client.Start(ctx, "web"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := client.Stop(ctx, "web", 7); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := client.Kill(ctx, "web", "SIGTERM"); err != nil {
		t.Fatalf("kill: %v", err)
	}
	if err := client.Pause(ctx, "web"); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := client.Unpause(ctx, "web"); err != nil {
		t.Fatalf("unpause: %v", err)
	}
	if err := client.Restart(ctx, "web", 3); err != nil {
		t.Fatalf("restart: %v", err)
	}
	if err := client.Rename(ctx, "web", "web2"); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := client.Remove(ctx, "web", true, true); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if err := client.Remove(ctx, "quiet", false, false); err != nil {
		t.Fatalf("quiet remove: %v", err)
	}
	reqs := eng.all()
	if len(reqs) != 9 {
		t.Fatalf("requests = %d: %+v", len(reqs), reqs)
	}
	want := []struct {
		method, path, query string
	}{
		{http.MethodPost, "/containers/web/start", ""},
		{http.MethodPost, "/containers/web/stop", "t=7"},
		{http.MethodPost, "/containers/web/kill", "signal=SIGTERM"},
		{http.MethodPost, "/containers/web/pause", ""},
		{http.MethodPost, "/containers/web/unpause", ""},
		{http.MethodPost, "/containers/web/restart", "t=3"},
		{http.MethodPost, "/containers/web/rename", "name=web2"},
		{http.MethodDelete, "/containers/web", "force=1&v=1"},
		{http.MethodDelete, "/containers/quiet", ""},
	}
	for i, w := range want {
		got := reqs[i]
		if got.Method != w.method || got.Path != w.path {
			t.Fatalf("request %d = %s %s, want %s %s", i, got.Method, got.Path, w.method, w.path)
		}
		if got.RawQuery != w.query {
			t.Fatalf("request %d query = %q, want %q", i, got.RawQuery, w.query)
		}
	}
}

// TestNativeWriteValidationAndErrors proves invalid input is rejected before
// any engine request and engine failures map to the same stable codes the CLI
// path uses (Q100, Q140).
func TestNativeWriteValidationAndErrors(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"POST /containers/create": func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Query().Get("name") {
			case "conflict":
				writeEngineJSON(w, http.StatusConflict, map[string]string{"message": "Conflict. The container name is already in use"})
			case "missing":
				writeEngineJSON(w, http.StatusNotFound, map[string]string{"message": "No such image: missing"})
			case "denied":
				writeEngineJSON(w, http.StatusForbidden, map[string]string{"message": "permission denied"})
			default:
				writeEngineJSON(w, http.StatusInternalServerError, map[string]string{"message": "engine failure"})
			}
		},
	})
	client := NewNativeClient("docker", eng.socket)
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		code string
	}{
		{"conflict", errcode.CodeInvalidArgument},
		{"missing", errcode.CodeNotFound},
		{"denied", errcode.CodePermissionDenied},
		{"broken", errcode.CodeUnavailable},
	} {
		req := RunRequest{Name: tc.name, Image: "nginx:1.25"}
		if _, err := client.Create(ctx, req); errcode.Code(err) != tc.code {
			t.Fatalf("%s: code = %v, want %s (%v)", tc.name, errcode.Code(err), tc.code, err)
		}
	}
	before := len(eng.all())
	for _, tc := range []struct {
		name string
		req  RunRequest
	}{
		{"empty image", RunRequest{}},
		{"bad port", RunRequest{Image: "nginx", Ports: []PortSpec{{ContainerPort: 70000}}}},
		{"bad restart", RunRequest{Image: "nginx", RestartPolicy: "sometimes"}},
		{"mount target", RunRequest{Image: "nginx", Mounts: []MountSpec{{Type: "bind", Source: "/a"}}}},
		{"mount source", RunRequest{Image: "nginx", Mounts: []MountSpec{{Type: "volume", Target: "/data"}}}},
		{"mount type", RunRequest{Image: "nginx", Mounts: []MountSpec{{Type: "nfs", Source: "x", Target: "/data"}}}},
		{"bad name", RunRequest{Image: "nginx", Name: "bad name"}},
	} {
		if _, err := client.Create(ctx, tc.req); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("%s: error = %v", tc.name, err)
		}
	}
	if len(eng.all()) != before {
		t.Fatalf("invalid requests reached the engine: %+v", eng.all()[before:])
	}
	if err := client.Rename(ctx, "web", "bad name"); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("rename validation = %v", err)
	}
	if err := client.Remove(ctx, "-rf", false, false); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("remove validation = %v", err)
	}
	if len(eng.all()) != before {
		t.Fatalf("invalid lifecycle requests reached the engine")
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := client.Create(cctx, RunRequest{Image: "nginx:1.25"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled create = %v", err)
	}
}
