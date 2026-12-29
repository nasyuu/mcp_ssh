package api_test

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/container"
	"mssh/internal/wire"
)

// apiNativeEngine is a fake local engine API on a private Unix socket.
type apiNativeEngine struct {
	socket string
	mu     sync.Mutex
	hits   int
}

func newAPINativeEngine(t *testing.T) *apiNativeEngine {
	t.Helper()
	dir, err := os.MkdirTemp("", "mssh-api-native-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	eng := &apiNativeEngine{socket: socket}
	srv := &http.Server{Handler: http.HandlerFunc(eng.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return eng
}

func (e *apiNativeEngine) serve(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.hits++
	e.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "new123"})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/containers/") &&
			(strings.HasSuffix(r.URL.Path, "/start") || strings.HasSuffix(r.URL.Path, "/stop") || strings.HasSuffix(r.URL.Path, "/kill") ||
				strings.HasSuffix(r.URL.Path, "/pause") || strings.HasSuffix(r.URL.Path, "/unpause") || strings.HasSuffix(r.URL.Path, "/restart") ||
				strings.HasSuffix(r.URL.Path, "/rename")):
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/containers/"):
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "page not found"})
		}
		return
	}
	switch r.URL.Path {
	case "/version":
		_ = json.NewEncoder(w).Encode(map[string]any{"Version": "27.1.0", "ApiVersion": "1.46"})
	case "/info":
		_ = json.NewEncoder(w).Encode(map[string]any{"SecurityOptions": []string{}, "OperatingSystem": "Fake Linux"})
	case "/containers/json":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "abc123", "Names": []string{"/web"}, "Image": "nginx:1.25", "State": "running", "Status": "Up"}})
	case "/containers/web/json":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": "abc123", "Name": "/web",
			"Config": map[string]any{"Image": "nginx:1.25", "Env": []string{"TOKEN=secret", "APP_ENV=prod"}},
			"State":  map[string]any{"Status": "running", "Running": true},
		})
	case "/containers/web/logs":
		_, _ = w.Write([]byte("hello line\n"))
	case "/networks":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "n1", "Name": "bridge", "Driver": "bridge", "Scope": "local"}})
	case "/images/json":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "sha256:deadbeefcafe", "RepoTags": []string{"nginx:1.25"}, "Created": 1700000000, "Size": 1048576}})
	case "/images/nginx:1.25/json":
		_ = json.NewEncoder(w).Encode(map[string]any{"Id": "sha256:deadbeefcafe", "RepoTags": []string{"nginx:1.25"}, "Size": 1})
	case "/images/nginx:1.25/history":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "sha256:deadbeefcafe", "Created": 1700000000, "Size": 1}})
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "page not found"})
	}
}

func (e *apiNativeEngine) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.hits
}

const apiAllowNativeRead = `
policies:
  - name: allow-native-read
    effect: allow
    match:
      actions: [container_native.read]
`

func installAPIFakeDocker(t *testing.T) (bin, logFile string) {
	t.Helper()
	bin = t.TempDir()
	logFile = filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(apiFakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	return bin, logFile
}

func readAPILog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatal(err)
	}
	return string(b)
}

// TestContainerNativeTransportRouting proves the daemon only selects the
// native adapter on an explicit, authorised transport and keeps the CLI path
// as the default (Q100, Q140).
func TestContainerNativeTransportRouting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	eng := newAPINativeEngine(t)
	h := startHarnessWithPolicy(t, "\ncontainer:\n  native_socket: "+eng.socket+"\n"+apiAllowNativeRead)
	installAPIFakeDocker(t)

	// Native reads work on explicit transport.
	var probe wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "probe", Host: "local", Transport: "native"}, &probe); err != nil {
		t.Fatalf("native probe: %v", err)
	}
	if len(probe.Probe) != 1 || !probe.Probe[0].Available || probe.Probe[0].Version != "27.1.0" {
		t.Fatalf("native probe = %+v", probe.Probe)
	}
	var list wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "containers.list", Host: "local", Transport: "native"}, &list); err != nil {
		t.Fatalf("native list: %v", err)
	}
	if len(list.Containers) != 1 || list.Containers[0].Name != "web" || list.Containers[0].Host != "local" {
		t.Fatalf("native list = %+v", list.Containers)
	}
	var insp wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.inspect", Host: "local", ID: "web", Transport: "native"}, &insp); err != nil {
		t.Fatalf("native inspect: %v", err)
	}
	if insp.Inspect == nil || strings.Contains(strings.Join(insp.Inspect.Env, " "), "TOKEN=secret") {
		t.Fatalf("native inspect = %+v", insp.Inspect)
	}
	var logs wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.logs", Host: "local", ID: "web", Transport: "native"}, &logs); err != nil || !strings.Contains(logs.Logs, "hello line") {
		t.Fatalf("native logs = %q, %v", logs.Logs, err)
	}
	var nets wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "networks.list", Host: "local", Transport: "native"}, &nets); err != nil || len(nets.Networks) != 1 {
		t.Fatalf("native networks = %+v, %v", nets.Networks, err)
	}
	var imgs wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "images.list", Host: "local", Transport: "native"}, &imgs); err != nil || len(imgs.Images) != 1 {
		t.Fatalf("native images = %+v, %v", imgs.Images, err)
	}

	// The default CLI transport still uses the CLI and does not touch the
	// native engine for the list call: fake docker must have been invoked.
	before := eng.count()
	var cliList wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "containers.list", Host: "local"}, &cliList); err != nil {
		t.Fatalf("cli list: %v", err)
	}
	if eng.count() != before {
		t.Fatalf("default CLI transport touched the native engine")
	}
	if got := readAPILog(t, os.Getenv("FAKE_LOG")); !strings.Contains(got, "ps --no-trunc") {
		t.Fatalf("default CLI transport did not call the CLI: %q", got)
	}

	// Unsupported transport and unsupported native actions are rejected.
	wantCode(t, call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "probe", Host: "local", Transport: "ssh"}, &wire.ContainerResponse{}), "INVALID_ARGUMENT")
	wantCode(t, call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.exec", Host: "local", ID: "web", Transport: "native"}, &wire.ContainerResponse{}), "INVALID_ARGUMENT")
	// Native transport refuses a remote host without dialing it.
	wantCode(t, call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "containers.list", Host: "node", Transport: "native"}, &wire.ContainerResponse{}), "INVALID_ARGUMENT")
}

// TestContainerNativeTransportDenied proves that without the independent
// native read grant the native route is denied before any engine request and
// that the ordinary container.read grant does not enable it (Q100, Q140).
func TestContainerNativeTransportDenied(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	eng := newAPINativeEngine(t)
	h := startHarnessWithPolicy(t, "\ncontainer:\n  native_socket: "+eng.socket+"\n"+`
policies:
  - name: allow-cli-read
    effect: allow
    match:
      actions: [container.read]
`)
	var resp wire.ContainerResponse
	wantCode(t, call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "containers.list", Host: "local", Transport: "native"}, &resp), "PERMISSION_DENIED")
	if eng.count() != 0 {
		t.Fatalf("denied native request reached the engine: %d", eng.count())
	}
}

// TestContainerNativeWriteRouting proves change operations route through the
// native adapter on explicit transport with the independent write grant and
// never touch the CLI (Q100, Q140).
func TestContainerNativeWriteRouting(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	eng := newAPINativeEngine(t)
	h := startHarnessWithPolicy(t, "\ncontainer:\n  native_socket: "+eng.socket+"\n"+`
policies:
  - name: allow-native-write
    effect: allow
    match:
      actions: [container_native.write]
`)
	_, logFile := installAPIFakeDocker(t)

	var run wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{
		Action: "container.run", Host: "local", Transport: "native",
		Run: &container.RunRequest{Name: "web", Image: "nginx:1.25"},
	}, &run); err != nil {
		t.Fatalf("native run: %v", err)
	}
	if run.ID != "new123" {
		t.Fatalf("native run id = %q", run.ID)
	}
	for _, action := range []string{"start", "stop", "kill", "pause", "unpause", "restart", "remove"} {
		if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container." + action, Host: "local", ID: "web", Transport: "native"}, &wire.ContainerResponse{}); err != nil {
			t.Fatalf("native %s: %v", action, err)
		}
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.rename", Host: "local", ID: "web", Transport: "native", Args: map[string]any{"name": "web2"}}, &wire.ContainerResponse{}); err != nil {
		t.Fatalf("native rename: %v", err)
	}
	if got := readAPILog(t, logFile); got != "" {
		t.Fatalf("native writes invoked the CLI: %q", got)
	}
	if eng.count() < 9 {
		t.Fatalf("native writes engine hits = %d, want >= 9", eng.count())
	}

	// Without the independent write grant the native write route is denied
	// before reaching the engine; the ordinary container.write grant is not
	// enough.
	eng2 := newAPINativeEngine(t)
	h2 := startHarnessWithPolicy(t, "\ncontainer:\n  native_socket: "+eng2.socket+"\n"+`
policies:
  - name: allow-cli-write
    effect: allow
    match:
      actions: [container.write]
`)
	wantCode(t, call(t, h2.mcp, ctx, "container.execute", wire.ContainerRequest{
		Action: "container.run", Host: "local", Transport: "native",
		Run: &container.RunRequest{Name: "web", Image: "nginx:1.25"},
	}, &wire.ContainerResponse{}), "PERMISSION_DENIED")
	if eng2.count() != 0 {
		t.Fatalf("denied native write reached the engine: %d", eng2.count())
	}
}
