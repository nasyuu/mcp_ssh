package app_test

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

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// nativeEngine is a fake local engine API on a private Unix socket. Tests
// never touch a real container engine or host (Q100, Q140).
type nativeEngine struct {
	socket string
	mu     sync.Mutex
	paths  []string
}

func newNativeEngine(t *testing.T) *nativeEngine {
	t.Helper()
	dir, err := os.MkdirTemp("", "mssh-native-app-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "engine.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	eng := &nativeEngine{socket: socket}
	srv := &http.Server{Handler: http.HandlerFunc(eng.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return eng
}

func (e *nativeEngine) serve(w http.ResponseWriter, r *http.Request) {
	e.mu.Lock()
	e.paths = append(e.paths, r.Method+" "+r.URL.Path)
	e.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/containers/create":
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "new123"})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/containers/broken/"):
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "engine exploded"})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/containers/missing/"):
			w.WriteHeader(http.StatusNotFound)
			_ = json.NewEncoder(w).Encode(map[string]string{"message": "No such container: missing"})
		case r.Method == http.MethodPost && (strings.HasSuffix(r.URL.Path, "/start") || strings.HasSuffix(r.URL.Path, "/stop") || strings.HasSuffix(r.URL.Path, "/kill") || strings.HasSuffix(r.URL.Path, "/pause") || strings.HasSuffix(r.URL.Path, "/unpause") || strings.HasSuffix(r.URL.Path, "/restart") || strings.HasSuffix(r.URL.Path, "/rename")):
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
		_ = json.NewEncoder(w).Encode(map[string]any{"Version": "27.1.0", "ApiVersion": "1.46", "Os": "linux", "Arch": "amd64"})
	case "/info":
		_ = json.NewEncoder(w).Encode(map[string]any{"SecurityOptions": []string{"name=rootless"}, "OperatingSystem": "Fake Linux"})
	case "/containers/json":
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"Id": "abc123", "Names": []string{"/web"}, "Image": "nginx:1.25", "Command": "run --token=topsecret",
			"State": "running", "Status": "Up 1 minute", "Labels": map[string]string{"app": "web", "token": "secret-label"},
			"Ports": []map[string]any{{"PrivatePort": 80, "PublicPort": 8080, "Type": "tcp", "IP": "0.0.0.0"}},
		}})
	case "/containers/web/json", "/containers/abc123/json":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": "abc123", "Name": "/web",
			"Config": map[string]any{"Image": "nginx:1.25", "Env": []string{"TOKEN=secret", "APP_ENV=prod"}, "Labels": map[string]string{"app": "web"}},
			"State":  map[string]any{"Status": "running", "Running": true},
			"Mounts": []map[string]any{{"Type": "bind", "Source": "/srv/data", "Destination": "/data", "RW": true}},
		})
	case "/containers/web/logs":
		_, _ = w.Write([]byte("hello line token=topsecret\n"))
	case "/networks":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "n1", "Name": "bridge", "Driver": "bridge", "Scope": "local", "Labels": map[string]string{"token": "netsecret"}}})
	case "/images/json":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "sha256:deadbeefcafe0000", "RepoTags": []string{"nginx:1.25"}, "Created": 1700000000, "Size": 1048576}})
	case "/images/nginx:1.25/json":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"Id": "sha256:deadbeefcafe0000", "RepoTags": []string{"nginx:1.25"}, "Size": 1048576,
			"Config": map[string]any{"Env": []string{"TOKEN=secret", "APP_ENV=prod"}},
		})
	case "/images/nginx:1.25/history":
		_ = json.NewEncoder(w).Encode([]map[string]any{{"Id": "sha256:deadbeefcafe0000", "Created": 1700000000, "CreatedBy": "COPY . /app --token=topsecret", "Size": 100}})
	default:
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"message": "page not found"})
	}
}

func (e *nativeEngine) requestCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.paths)
}

// openNativeApp opens the application with a local native engine socket and
// extra configuration (policies). PATH points at a fake docker CLI that
// records invocations so tests can prove the native path never falls back.
func openNativeApp(t *testing.T, socket, extra string) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	script := "#!/bin/sh\necho \"$@\" >> \"$FAKE_LOG\"\nexit 0\n"
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	dataDir := t.TempDir()
	body := "version: 1\nmode: operations\ncredential_store:\n  backend: file\nhosts: []\n"
	if socket != "" {
		body += "container:\n  native_socket: " + socket + "\n"
	}
	body += extra
	writeFile(t, dataDir, "config.yaml", body)
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	a, err := app.Open(context.Background(), app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatalf("open app: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, logFile
}

func cliLog(t *testing.T, path string) string {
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

const allowNativeRead = `
policies:
  - name: allow-native-read
    effect: allow
    match:
      actions: [container_native.read]
`

// TestNativeReadRequiresIndependentAuthorization proves the native adapter is
// not reachable through the ordinary container.read grant and that no request
// reaches the engine before an independent decision allows it (Q100, Q140).
func TestNativeReadRequiresIndependentAuthorization(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, "")
	if _, err := a.Containers().NativeProbe(ctx, agent, "local"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("default native probe = %v, want permission denied", err)
	}
	if eng.requestCount() != 0 {
		t.Fatalf("denied native probe still reached the engine: %d requests", eng.requestCount())
	}

	engList := newNativeEngine(t)
	aList, _ := openNativeApp(t, engList.socket, `
policies:
  - name: allow-cli-read
    effect: allow
    match:
      actions: [container.read]
`)
	if _, err := aList.Containers().NativeContainerList(ctx, agent, "local", "", false, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("container.read must not grant native read: %v", err)
	}
	if engList.requestCount() != 0 {
		t.Fatalf("engine reached without native read grant: %d", engList.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("native path fell back to the CLI: %q", got)
	}

	engAllow := newNativeEngine(t)
	aAllow, allowLog := openNativeApp(t, engAllow.socket, allowNativeRead)
	probes, err := aAllow.Containers().NativeProbe(ctx, agent, "local")
	if err != nil || len(probes) != 1 || !probes[0].Available || probes[0].Version != "27.1.0" || !probes[0].Rootless {
		t.Fatalf("native probe = %+v, %v", probes, err)
	}
	list, err := aAllow.Containers().NativeContainerList(ctx, agent, "local", "", false, "")
	if err != nil || len(list) != 1 || list[0].Name != "web" || list[0].Host != "local" || list[0].ID != "abc123" {
		t.Fatalf("native list = %+v, %v", list, err)
	}
	if want := "8080->80/tcp"; list[0].Ports != want && !strings.Contains(list[0].Ports, "80/tcp") {
		t.Fatalf("ports = %q", list[0].Ports)
	}
	joined := strings.Join([]string{list[0].Command, list[0].Labels}, " ")
	if strings.Contains(joined, "topsecret") || strings.Contains(joined, "secret-label") {
		t.Fatalf("list not redacted: %+v", list[0])
	}
	info, err := aAllow.Containers().NativeContainerInspect(ctx, agent, "local", "", "web", "")
	if err != nil || info.Host != "local" || info.ID != "abc123" {
		t.Fatalf("native inspect = %+v, %v", info, err)
	}
	if env := strings.Join(info.Env, " "); strings.Contains(env, "TOKEN=secret") || !strings.Contains(env, "APP_ENV=prod") {
		t.Fatalf("inspect env not redacted: %v", info.Env)
	}
	logs, err := aAllow.Containers().NativeContainerLogs(ctx, agent, "local", "", "web", 10, false, "")
	if err != nil || !strings.Contains(logs, "hello line") || strings.Contains(logs, "topsecret") {
		t.Fatalf("native logs = %q, %v", logs, err)
	}
	networks, err := aAllow.Containers().NativeNetworks(ctx, agent, "local", "", "")
	if err != nil || len(networks) != 1 || networks[0].Name != "bridge" || strings.Contains(networks[0].Labels, "netsecret") {
		t.Fatalf("native networks = %+v, %v", networks, err)
	}
	images, err := aAllow.Containers().NativeImages(ctx, agent, "local", "", false, "")
	if err != nil || len(images) != 1 || images[0].Repository != "nginx" || images[0].Tag != "1.25" {
		t.Fatalf("native images = %+v, %v", images, err)
	}
	img, err := aAllow.Containers().NativeImageInspect(ctx, agent, "local", "", "nginx:1.25", "")
	if err != nil || strings.Contains(strings.Join(img.Env, " "), "TOKEN=secret") {
		t.Fatalf("native image inspect = %+v, %v", img, err)
	}
	history, err := aAllow.Containers().NativeImageHistory(ctx, agent, "local", "", "nginx:1.25", "")
	if err != nil || len(history) != 1 || strings.Contains(history[0].CreatedBy, "topsecret") {
		t.Fatalf("native image history = %+v, %v", history, err)
	}
	if got := cliLog(t, allowLog); got != "" {
		t.Fatalf("native reads must not invoke the CLI: %q", got)
	}
}

// TestNativeReadUnavailableAndPermissionFailures covers an unconfigured
// adapter, a missing socket, a refused connection and a permission failure
// without ever falling back to the CLI (Q100, Q140).
func TestNativeReadUnavailableAndPermissionFailures(t *testing.T) {
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	// Configured socket that does not exist yet: the adapter must report the
	// engine as unavailable, not fall back.
	missingDir, err := os.MkdirTemp("", "mssh-native-miss-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(missingDir) })
	missing := filepath.Join(missingDir, "absent.sock")
	aMissing, missingLog := openNativeApp(t, missing, allowNativeRead)
	if _, err := aMissing.Containers().NativeProbe(ctx, agent, "local"); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("missing socket probe = %v, want capability unavailable", err)
	}
	if got := cliLog(t, missingLog); got != "" {
		t.Fatalf("missing socket fell back to the CLI: %q", got)
	}

	// No native socket configured at all.
	aNone, _ := openNativeApp(t, "", allowNativeRead)
	if _, err := aNone.Containers().NativeProbe(ctx, agent, "local"); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("unconfigured probe = %v, want capability unavailable", err)
	}

	// Socket that refuses connections (listener closed).
	closedDir, err := os.MkdirTemp("", "mssh-native-closed-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(closedDir) })
	closed := filepath.Join(closedDir, "closed.sock")
	ln, err := net.Listen("unix", closed)
	if err != nil {
		t.Fatal(err)
	}
	if ul, ok := ln.(*net.UnixListener); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = ln.Close()
	aClosed, closedLog := openNativeApp(t, closed, allowNativeRead)
	if _, err := aClosed.Containers().NativeProbe(ctx, agent, "local"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("closed socket probe = %v, want unavailable", err)
	}
	if got := cliLog(t, closedLog); got != "" {
		t.Fatalf("closed socket fell back to the CLI: %q", got)
	}

	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions on the socket")
	}
	// Socket that exists but is not accessible to this user.
	deniedDir, err := os.MkdirTemp("", "mssh-native-deny-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(deniedDir) })
	denied := filepath.Join(deniedDir, "denied.sock")
	ln2, err := net.Listen("unix", denied)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln2.Close() })
	if err := os.Chmod(denied, 0o000); err != nil {
		t.Fatal(err)
	}
	aDenied, deniedLog := openNativeApp(t, denied, allowNativeRead)
	if _, err := aDenied.Containers().NativeProbe(ctx, agent, "local"); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("inaccessible socket probe = %v, want permission denied", err)
	}
	if got := cliLog(t, deniedLog); got != "" {
		t.Fatalf("inaccessible socket fell back to the CLI: %q", got)
	}
}

// TestNativeReadRejectsRemoteHost proves the native adapter only ever talks to
// the local engine and refuses to dial a configured remote host (Q100).
func TestNativeReadRejectsRemoteHost(t *testing.T) {
	eng := newNativeEngine(t)
	a, logFile := openNativeApp(t, eng.socket, allowNativeRead)
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	for _, hostName := range []string{"node", "127.0.0.1"} {
		if _, err := a.Containers().NativeContainerList(context.Background(), agent, hostName, "", false, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
			t.Fatalf("native list on %q = %v, want invalid argument", hostName, err)
		}
	}
	if eng.requestCount() != 0 {
		t.Fatalf("remote host request reached the local engine: %d", eng.requestCount())
	}
	if got := cliLog(t, logFile); got != "" {
		t.Fatalf("remote host request invoked the CLI: %q", got)
	}
}

var _ = config.ModeOperations
