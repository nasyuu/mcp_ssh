package container

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/errcode"
)

type engineRequest struct {
	Method      string
	Path        string
	RawQuery    string
	Body        []byte
	ContentType string
}

type fakeEngine struct {
	t        *testing.T
	socket   string
	routes   map[string]http.HandlerFunc
	mu       sync.Mutex
	requests []engineRequest
}

// newFakeEngine starts an HTTP server on a private Unix socket. Tests never
// touch a real container engine (Q100, Q140).
func newFakeEngine(t *testing.T, routes map[string]http.HandlerFunc) *fakeEngine {
	t.Helper()
	dir, err := os.MkdirTemp("", "mssh-native-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return newFakeEngineAt(t, filepath.Join(dir, "engine.sock"), routes)
}

func newFakeEngineAt(t *testing.T, socket string, routes map[string]http.HandlerFunc) *fakeEngine {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatalf("listen unix %s: %v", socket, err)
	}
	eng := &fakeEngine{t: t, socket: socket, routes: routes}
	srv := &http.Server{Handler: http.HandlerFunc(eng.serve)}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() {
		_ = srv.Close()
		_ = ln.Close()
	})
	return eng
}

func (e *fakeEngine) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	_ = r.Body.Close()
	e.mu.Lock()
	e.requests = append(e.requests, engineRequest{
		Method: r.Method, Path: r.URL.Path, RawQuery: r.URL.RawQuery,
		Body: body, ContentType: r.Header.Get("Content-Type"),
	})
	e.mu.Unlock()
	if h := e.routes[r.Method+" "+r.URL.Path]; h != nil {
		h(w, r)
		return
	}
	writeEngineJSON(w, http.StatusNotFound, map[string]string{"message": "page not found"})
}

func (e *fakeEngine) all() []engineRequest {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]engineRequest(nil), e.requests...)
}

func writeEngineJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func engineQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatalf("bad query %q: %v", raw, err)
	}
	return q
}

func TestNativeProbeOverUnixSocket(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /version": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, map[string]any{"Version": "27.1.0", "ApiVersion": "1.46", "Os": "linux", "Arch": "amd64"})
		},
		"GET /info": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, map[string]any{"SecurityOptions": []string{"name=seccomp,profile=builtin", "name=rootless"}, "OperatingSystem": "Fake Linux"})
		},
	})
	client := NewNativeClient("", eng.socket)
	probe, err := client.Probe(context.Background())
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !probe.Available || probe.Version != "27.1.0" || probe.Runtime != "docker" || !probe.Rootless || probe.Context != "" || probe.DetectedAt == "" {
		t.Fatalf("probe = %+v", probe)
	}
	reqs := eng.all()
	if len(reqs) != 2 || reqs[0].Path != "/version" || reqs[1].Path != "/info" {
		t.Fatalf("requests = %+v", reqs)
	}
}

func TestNativeProbeReportsFailures(t *testing.T) {
	cases := []struct {
		name   string
		status int
		body   any
		want   string
		msg    string
	}{
		{"unavailable", 503, map[string]string{"message": "daemon exploded"}, errcode.CodeUnavailable, "daemon exploded"},
		{"unauthorized", 401, map[string]string{"message": "unauthorized"}, errcode.CodePermissionDenied, "unauthorized"},
		{"forbidden", 403, map[string]string{"message": "access denied"}, errcode.CodePermissionDenied, "access denied"},
		{"badrequest", 400, map[string]string{"message": "bad version query"}, errcode.CodeInvalidArgument, "bad version query"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eng := newFakeEngine(t, map[string]http.HandlerFunc{
				"GET /version": func(w http.ResponseWriter, _ *http.Request) { writeEngineJSON(w, tc.status, tc.body) },
			})
			_, err := NewNativeClient("docker", eng.socket).Probe(context.Background())
			if errcode.Code(err) != tc.want || !strings.Contains(err.Error(), tc.msg) {
				t.Fatalf("probe error = %v (code %q), want code %q containing %q", err, errcode.Code(err), tc.want, tc.msg)
			}
		})
	}

	t.Run("malformed", func(t *testing.T) {
		eng := newFakeEngine(t, map[string]http.HandlerFunc{
			"GET /version": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "not json") },
		})
		_, err := NewNativeClient("docker", eng.socket).Probe(context.Background())
		if errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("malformed response error = %v (code %q)", err, errcode.Code(err))
		}
	})
}

func TestNativeDialAndConfigurationFailures(t *testing.T) {
	if _, err := NewNativeClient("docker", "").Probe(context.Background()); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("empty socket error = %v (code %q)", err, errcode.Code(err))
	}
	if _, err := NewNativeClient("docker", "relative.sock").Probe(context.Background()); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("relative socket error = %v (code %q)", err, errcode.Code(err))
	}

	// A short directory keeps the Unix socket path within the platform's
	// sun_path limit (104 bytes on macOS).
	dir, err := os.MkdirTemp("", "mssh-dial-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Run("missing", func(t *testing.T) {
		_, err := NewNativeClient("docker", filepath.Join(dir, "missing.sock")).Probe(context.Background())
		if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
			t.Fatalf("missing socket error = %v (code %q)", err, errcode.Code(err))
		}
	})

	t.Run("not a socket", func(t *testing.T) {
		path := filepath.Join(dir, "plain.file")
		if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewNativeClient("docker", path).Probe(context.Background()); errcode.Code(err) != errcode.CodeCapabilityUnavailable {
			t.Fatalf("non-socket error = %v (code %q)", err, errcode.Code(err))
		}
	})

	t.Run("connection refused", func(t *testing.T) {
		path := filepath.Join(dir, "closed.sock")
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		ul := ln.(*net.UnixListener)
		ul.SetUnlinkOnClose(false)
		_ = ul.Close()
		if _, err := NewNativeClient("docker", path).Probe(context.Background()); errcode.Code(err) != errcode.CodeUnavailable {
			t.Fatalf("refused socket error = %v (code %q)", err, errcode.Code(err))
		}
	})

	t.Run("permission denied", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores socket file permissions")
		}
		path := filepath.Join(dir, "private.sock")
		eng := newFakeEngineAt(t, path, map[string]http.HandlerFunc{})
		if err := os.Chmod(path, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(path, 0o600) })
		if _, err := NewNativeClient("docker", eng.socket).Probe(context.Background()); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("unreadable socket error = %v (code %q)", err, errcode.Code(err))
		}
	})
}

func TestNativeRequestHonoursCancellationAndTimeout(t *testing.T) {
	arrived := make(chan struct{})
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /version": func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-arrived:
			default:
				close(arrived)
			}
			<-r.Context().Done()
		},
	})
	client := NewNativeClient("docker", eng.socket)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-arrived
		cancel()
	}()
	if _, err := client.Probe(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled probe error = %v", err)
	}
	if len(eng.all()) != 1 {
		t.Fatalf("cancelled request should have reached the engine once: %+v", eng.all())
	}

	// A fresh engine whose handler never answers exercises the deadline.
	eng2 := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /version": func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() },
	})
	dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer dcancel()
	_, err := NewNativeClient("docker", eng2.socket).Probe(dctx)
	if errcode.Code(err) != errcode.CodeCommandTimeout || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timed-out probe error = %v (code %q)", err, errcode.Code(err))
	}
}

func TestNativeListContainers(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /containers/json": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, []map[string]any{
				{
					"Id": "abc123", "Names": []string{"/web"}, "Image": "nginx:1.25", "Command": "nginx -g 'daemon off;'",
					"Created": 1704164645, "State": "running", "Status": "Up 2 hours",
					"Ports": []map[string]any{
						{"IP": "0.0.0.0", "PrivatePort": 80, "PublicPort": 8080, "Type": "tcp"},
						{"PrivatePort": 443, "Type": "tcp"},
					},
					"Labels": map[string]string{"app": "web", "tier": "frontend"},
				},
				{
					"Id": "def456", "Names": []string{"/db", "/database"}, "Image": "postgres:16",
					"Created": 1704000000, "State": "exited", "Status": "Exited (0) 1 hour ago", "Labels": map[string]string{},
				},
			})
		},
	})
	client := NewNativeClient("docker", eng.socket)
	list, err := client.ListContainers(context.Background(), true)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if q := engineQuery(t, eng.all()[0].RawQuery); q.Get("all") != "1" {
		t.Fatalf("list query = %q", eng.all()[0].RawQuery)
	}
	if len(list) != 2 {
		t.Fatalf("list = %+v", list)
	}
	want := Summary{
		ID: "abc123", Name: "web", Image: "nginx:1.25", Command: "nginx -g 'daemon off;'", State: "running",
		Status: "Up 2 hours", CreatedAt: "2024-01-02 03:04:05 +0000 UTC",
		Ports: "0.0.0.0:8080->80/tcp, 443/tcp", Labels: "app=web,tier=frontend", Runtime: "docker",
	}
	if list[0] != want {
		t.Fatalf("first summary = %+v, want %+v", list[0], want)
	}
	if list[1].Name != "db" || list[1].Runtime != "docker" || list[1].Labels != "" {
		t.Fatalf("second summary = %+v", list[1])
	}

	if _, err := client.ListContainers(context.Background(), false); err != nil {
		t.Fatalf("list all=false: %v", err)
	}
	if q := engineQuery(t, eng.all()[1].RawQuery); q.Get("all") != "" {
		t.Fatalf("all=false query = %q", eng.all()[1].RawQuery)
	}
}

func TestNativeInspectContainer(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /containers/web/json": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, map[string]any{
				"Id": "abc123", "Name": "/web", "Created": "2024-01-01T00:00:00Z", "Image": "sha256:img", "RestartCount": 2,
				"State": map[string]any{
					"Status": "running", "Running": true, "Paused": false, "Restarting": false, "OOMKilled": true,
					"Pid": 42, "ExitCode": 0, "StartedAt": "2024-01-01T00:00:01Z", "FinishedAt": "0001-01-01T00:00:00Z",
					"Health": map[string]any{"Status": "healthy", "Log": []map[string]string{{"Output": "ok"}}},
				},
				"Config": map[string]any{
					"Hostname": "abc123", "User": "root", "Env": []string{"TOKEN=secret", "APP_ENV=prod"},
					"Cmd": []string{"nginx", "-g", "daemon off;"}, "Entrypoint": []string{"/docker-entrypoint.sh"},
					"Image": "nginx:1.25", "WorkingDir": "/srv", "Labels": map[string]string{"app": "web", "api_token": "x"},
				},
				"HostConfig": map[string]any{
					"Privileged": false, "CapAdd": []string{"NET_ADMIN"}, "CapDrop": []string{"MKNOD"},
					"SecurityOpt": []string{"no-new-privileges"}, "ReadonlyRootfs": true, "NetworkMode": "bridge",
					"RestartPolicy": map[string]string{"Name": "always"}, "Memory": int64(1024), "NanoCpus": int64(500),
				},
				"Mounts": []map[string]any{{"Type": "bind", "Source": "/srv/data", "Destination": "/data", "RW": true}},
				"NetworkSettings": map[string]any{
					"Networks": map[string]any{
						"net2": map[string]any{"IPAddress": "10.0.0.3", "Gateway": "10.0.0.1"},
						"net1": map[string]any{"IPAddress": "10.0.0.2", "NetworkID": "n1"},
					},
					"Ports": map[string]any{
						"443/tcp": []map[string]string{},
						"80/tcp":  []map[string]string{{"HostIp": "0.0.0.0", "HostPort": "8080"}},
					},
				},
			})
		},
	})
	info, err := NewNativeClient("docker", eng.socket).InspectContainer(context.Background(), "web")
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if info.ID != "abc123" || info.Name != "web" || info.Runtime != "docker" || info.Image != "nginx:1.25" || info.ImageID != "sha256:img" {
		t.Fatalf("inspect identity = %+v", info)
	}
	if info.State != "running" || !info.Running || !info.OOMKilled || info.Pid != 42 || info.Health != "healthy" || info.HealthLog != "ok" {
		t.Fatalf("inspect state = %+v", info)
	}
	if info.RestartCount != 2 || info.RestartPolicy != "always" || len(info.Env) != 2 || len(info.Mounts) != 1 || len(info.CapAdd) != 1 {
		t.Fatalf("inspect config = %+v", info)
	}
	if len(info.Networks) != 2 || info.Networks[0].Name != "net1" || info.Networks[1].Name != "net2" {
		t.Fatalf("networks = %+v", info.Networks)
	}
	if len(info.Ports) != 2 || info.Ports[0].ContainerPort != "443/tcp" || info.Ports[1].HostPort != "8080" {
		t.Fatalf("ports = %+v", info.Ports)
	}

	t.Run("404", func(t *testing.T) {
		eng := newFakeEngine(t, map[string]http.HandlerFunc{
			"GET /containers/nope/json": func(w http.ResponseWriter, _ *http.Request) {
				writeEngineJSON(w, 404, map[string]string{"message": "No such container: nope"})
			},
		})
		_, err := NewNativeClient("docker", eng.socket).InspectContainer(context.Background(), "nope")
		if errcode.Code(err) != errcode.CodeNotFound || !strings.Contains(err.Error(), "No such container: nope") {
			t.Fatalf("404 error = %v (code %q)", err, errcode.Code(err))
		}
	})
}

func dockerFrame(stream byte, payload string) []byte {
	out := make([]byte, 8+len(payload))
	out[0] = stream
	binary.BigEndian.PutUint32(out[4:8], uint32(len(payload)))
	copy(out[8:], payload)
	return out
}

func TestNativeLogsDemultiplexes(t *testing.T) {
	var body []byte
	body = append(body, dockerFrame(1, "out1\n")...)
	body = append(body, dockerFrame(2, "warn\n")...)
	body = append(body, dockerFrame(1, "out2\n")...)
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /containers/web/logs": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
			_, _ = w.Write(body)
		},
	})
	client := NewNativeClient("docker", eng.socket)
	logs, err := client.Logs(context.Background(), "web", 10, true)
	if err != nil {
		t.Fatalf("logs: %v", err)
	}
	if logs != "out1\nwarn\nout2\n" {
		t.Fatalf("logs = %q", logs)
	}
	q := engineQuery(t, eng.all()[0].RawQuery)
	if q.Get("stdout") != "1" || q.Get("stderr") != "1" || q.Get("tail") != "10" || q.Get("timestamps") != "1" || q.Get("follow") != "" {
		t.Fatalf("logs query = %q", eng.all()[0].RawQuery)
	}

	// A TTY container returns raw bytes without a multiplex header.
	eng2 := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /containers/web/logs": func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/vnd.docker.raw-stream")
			_, _ = io.WriteString(w, "tty line\n")
		},
	})
	logs, err = NewNativeClient("docker", eng2.socket).Logs(context.Background(), "web", 0, false)
	if err != nil || logs != "tty line\n" {
		t.Fatalf("raw logs = %q, %v", logs, err)
	}
	q = engineQuery(t, eng2.all()[0].RawQuery)
	if q.Get("tail") != "" || q.Get("timestamps") != "" {
		t.Fatalf("raw logs query = %q", eng2.all()[0].RawQuery)
	}
}

func TestNativeNetworks(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /networks": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, []map[string]any{
				{"Id": "n1", "Name": "bridge", "Driver": "bridge", "Scope": "local", "Internal": true, "Labels": map[string]string{"tier": "web", "com.example.a": "1"}},
				{"Name": ""},
			})
		},
	})
	nets, err := NewNativeClient("docker", eng.socket).Networks(context.Background())
	if err != nil {
		t.Fatalf("networks: %v", err)
	}
	if len(nets) != 2 || nets[0].ID != "n1" || nets[0].Name != "bridge" || nets[0].Driver != "bridge" || nets[0].Scope != "local" || !nets[0].Internal || nets[0].Labels != "com.example.a=1,tier=web" {
		t.Fatalf("networks = %+v", nets)
	}
	if len(nets[1].Missing) != 4 {
		t.Fatalf("second network missing = %+v", nets[1])
	}
}

func TestNativeImages(t *testing.T) {
	now := time.Date(2024, 1, 1, 0, 5, 0, 0, time.UTC)
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /images/json": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, []map[string]any{
				{
					"Id":          "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
					"RepoTags":    []string{"nginx:1.25", "registry.example:5000/team/app:latest"},
					"RepoDigests": []string{"nginx@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"},
					"Created":     1704067200, "Size": 1234567,
				},
				{"Id": "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "RepoTags": nil, "Created": 1704067200, "Size": 0},
			})
		},
	})
	client := NewNativeClient("docker", eng.socket)
	client.Now = func() time.Time { return now }
	images, err := client.Images(context.Background(), true)
	if err != nil {
		t.Fatalf("images: %v", err)
	}
	if q := engineQuery(t, eng.all()[0].RawQuery); q.Get("all") != "1" {
		t.Fatalf("images query = %q", eng.all()[0].RawQuery)
	}
	if len(images) != 3 {
		t.Fatalf("images = %+v", images)
	}
	if images[0].ID != "0123456789ab" || images[0].Repository != "nginx" || images[0].Tag != "1.25" || images[0].Digest != "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210" || images[0].Size != "1.235MB" || images[0].CreatedAt != "2024-01-01 00:00:00 +0000 UTC" || images[0].CreatedSince != "5 minutes ago" || images[0].Runtime != "docker" {
		t.Fatalf("first image = %+v", images[0])
	}
	if images[1].Repository != "registry.example:5000/team/app" || images[1].Tag != "latest" {
		t.Fatalf("registry image = %+v", images[1])
	}
	if images[2].ID != "aaaaaaaaaaaa" || images[2].Repository != "<none>" || images[2].Tag != "<none>" || images[2].Digest != "<none>" || images[2].Size != "0B" {
		t.Fatalf("untagged image = %+v", images[2])
	}
}

func TestNativeInspectAndHistoryImage(t *testing.T) {
	eng := newFakeEngine(t, map[string]http.HandlerFunc{
		"GET /images/nginx:1.25/json": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, map[string]any{
				"Id": "sha256:abc", "RepoTags": []string{"nginx:1.25"}, "RepoDigests": []string{"nginx@sha256:def"},
				"Created": "2024-01-01T00:00:00Z", "Size": 1000, "Architecture": "amd64", "Os": "linux",
				"Config": map[string]any{
					"User": "root", "Entrypoint": []string{"/docker-entrypoint.sh"}, "Cmd": []string{"nginx"},
					"Env": []string{"APP_ENV=prod"}, "Labels": map[string]string{"app": "x"},
				},
			})
		},
		"GET /images/nginx:1.25/history": func(w http.ResponseWriter, _ *http.Request) {
			writeEngineJSON(w, 200, []map[string]any{
				{"Id": "sha256:1111", "Created": 1704067200, "CreatedBy": `CMD ["nginx"]`, "Size": 1000, "Comment": "buildkit.dockerfile.v0"},
				{"Id": "<missing>", "Created": 1704000000, "CreatedBy": "", "Size": 0, "Comment": ""},
			})
		},
	})
	client := NewNativeClient("docker", eng.socket)
	client.Now = func() time.Time { return time.Date(2024, 1, 1, 0, 5, 0, 0, time.UTC) }
	insp, err := client.InspectImage(context.Background(), "nginx:1.25")
	if err != nil {
		t.Fatalf("inspect image: %v", err)
	}
	if insp.ID != "sha256:abc" || len(insp.RepoTags) != 1 || insp.RepoDigests[0] != "nginx@sha256:def" || insp.Size != 1000 || insp.Architecture != "amd64" || insp.OS != "linux" || insp.User != "root" || insp.Labels["app"] != "x" || insp.Runtime != "docker" {
		t.Fatalf("image inspect = %+v", insp)
	}
	hist, err := client.ImageHistory(context.Background(), "nginx:1.25")
	if err != nil {
		t.Fatalf("image history: %v", err)
	}
	if len(hist) != 2 {
		t.Fatalf("history = %+v", hist)
	}
	if hist[0].ID != "sha256:1111" || hist[0].CreatedSince != "5 minutes ago" || hist[0].CreatedAt != "2024-01-01 00:00:00 +0000 UTC" || hist[0].CreatedBy != `CMD ["nginx"]` || hist[0].Size != "1kB" || hist[0].Comment != "buildkit.dockerfile.v0" {
		t.Fatalf("first history entry = %+v", hist[0])
	}
	if hist[1].ID != "<missing>" || hist[1].Size != "0B" {
		t.Fatalf("second history entry = %+v", hist[1])
	}
}
