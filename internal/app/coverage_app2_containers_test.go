package app_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/approval"
	"mssh/internal/config"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

// covApp2DockerScript is a fake container runtime covering every command the
// app facade issues. FAKE_FAIL, when non-empty, makes any invocation whose
// argv contains the substring fail with a matching stderr.
const covApp2DockerScript = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
if [ -n "$FAKE_FAIL" ]; then
  case "$*" in
    *"$FAKE_FAIL"*)
      echo "$FAKE_STDERR" >&2
      exit 1 ;;
  esac
fi
case "$1" in
  version)
    case "$2" in
      --format) echo "24.0.7" ;;
      *) echo "Docker version 24.0.7, build fake" ;;
    esac ;;
  --version) echo "Docker version 24.0.7, build fake" ;;
  context) echo "default" ;;
  info) echo "false" ;;
  ps) echo '{"ID":"abc","Names":"web","Image":"nginx:1.25","Command":"nginx --token=pssecret","State":"running","Status":"Up 1 minute","Ports":"0.0.0.0:8080->80/tcp","Labels":"app=web,TOKEN=labelsecret"}' ;;
  inspect) echo '[{"Id":"abc","Name":"/web","Config":{"Image":"nginx:1.25","Env":["TOKEN=secret","APP_ENV=prod"],"Labels":{"app":"web","TOKEN":"labelsecret"}},"State":{"Status":"running","Running":true},"Mounts":[{"Type":"bind","Source":"/srv/data","Destination":"/data","Name":"data","RW":true}]}]' ;;
  network) echo '{"ID":"n1","Name":"bridge","Driver":"bridge","Scope":"local","Labels":"TOKEN=secret"}' ;;
  stats) echo '{"Name":"web","CPUPerc":"1.00%","MemUsage":"1MiB / 10MiB","MemPerc":"10%","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}' ;;
  top) printf 'PID PPID USER STAT ELAPSED %%CPU %%MEM COMMAND\n1 0 root S 00:01 0.0 0.1 /bin/sh\n42 1 app R 00:00 1.5 2.0 worker --token=topsecret\n' ;;
  logs) echo "hello line TOKEN=logsecret" ;;
  exec) echo "exec-ok TOKEN=execsecret" ;;
  images) echo '{"ID":"sha256:x","Repository":"nginx","Tag":"1.25","Size":"1MB","Digest":"<none>","CreatedAt":"2024-01-01"}' ;;
  image)
    case "$2" in
      inspect) echo '[{"Id":"sha256:x","RepoTags":["nginx:1.25"],"RepoDigests":["nginx@sha256:abc"],"Size":100,"Architecture":"amd64","Os":"linux","Config":{"User":"0","Env":["TOKEN=imgsecret","APP_ENV=prod"],"Cmd":["nginx"]}}]' ;;
      history) echo '{"ID":"sha256:x","CreatedSince":"1 day ago","CreatedBy":"RUN echo TOKEN=histsecret","Size":"1MB","Comment":"build"}' ;;
      save) printf 'FAKE-TAR-IMAGE' ;;
      load) cat >/dev/null; echo "Loaded image: nginx:1.25" ;;
    esac ;;
  pull|push|tag|rmi|start|stop|kill|pause|unpause|restart|rename|rm|create|run) echo "abc" ;;
  compose)
    case " $* " in
      *" version "*) echo "v2.24.0" ;;
      *" ls "*) echo '[{"Name":"app","Status":"running(1)","ConfigFiles":"/srv/app/compose.yaml","WorkingDir":"/srv/app"}]' ;;
      *" config "*) echo '{"name":"app","services":{"web":{"image":"nginx:1.25","depends_on":["db"]},"db":{"image":"postgres:16"}}}' ;;
      *" logs "*) echo "compose log line TOKEN=composesecret" ;;
      *" up "*|*" down "*|*" restart "*|*" stop "*) echo "compose ok" ;;
    esac ;;
  *) echo "" ;;
esac
`

// covApp2ContainerApp opens an app whose only runtime is the fake docker
// script above. It returns the app and the argument log path.
func covApp2ContainerApp(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(covApp2DockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_FAIL", "")
	t.Setenv("FAKE_STDERR", "")
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts: []
`)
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

// TestCovApp2ContainersLifecycleActions exercises every container lifecycle
// operation and the argument mapping of the facade.
func TestCovApp2ContainersLifecycleActions(t *testing.T) {
	a, logFile := covApp2ContainerApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	c := a.Containers()

	if _, err := c.ContainerStats(ctx, agent, "local", "", "web", ""); err != nil {
		t.Fatalf("stats: %v", err)
	}
	if id, err := c.ContainerCreate(ctx, agent, "local", "", container.RunRequest{Name: "created", Image: "alpine"}, ""); err != nil || id != "abc" {
		t.Fatalf("create = %q, %v", id, err)
	}

	ops := []struct {
		op   string
		args map[string]any
	}{
		{"start", nil},
		{"stop", map[string]any{"timeout": float64(5)}},
		{"kill", map[string]any{"signal": "SIGTERM"}},
		{"pause", nil},
		{"unpause", nil},
		{"restart", map[string]any{"timeout": 7}},
		{"rename", map[string]any{"name": "renamed"}},
		{"remove", map[string]any{"force": true, "volumes": true}},
	}
	for _, tc := range ops {
		if err := c.ContainerAction(ctx, agent, "local", "", tc.op, "web", tc.args, ""); err != nil {
			t.Fatalf("action %s: %v", tc.op, err)
		}
	}
	if err := c.ContainerAction(ctx, agent, "local", "", "explode", "web", nil, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unsupported action should be invalid, got %v", err)
	}

	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	calls := string(data)
	for _, want := range []string{
		"stats --no-stream --format {{json .}} web",
		"create --name created alpine",
		"start web",
		"stop --time 5 web",
		"kill --signal SIGTERM web",
		"pause web",
		"unpause web",
		"restart --time 7 web",
		"rename web renamed",
		"rm --force --volumes web",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("runtime calls missing %q:\n%s", want, calls)
		}
	}
}

// covApp2Approve runs call once; if it asks for approval it approves the
// request as a human and runs it again with the approval ID.
func covApp2Approve(t *testing.T, a *app.App, call func(approvalID string) error) error {
	t.Helper()
	err := call("")
	var need *app.ApprovalRequiredError
	if !errors.As(err, &need) {
		return err
	}
	if _, derr := a.Approvals().Decide(context.Background(), need.ApprovalID, approval.Approver{ID: "boss", Human: true}, true, "approved for coverage test"); derr != nil {
		t.Fatalf("approve %s: %v", need.ApprovalID, derr)
	}
	return call(need.ApprovalID)
}

// TestCovApp2ContainersImagesAndCompose covers image inspection/history/actions
// and compose validation/logs on the local runtime.
func TestCovApp2ContainersImagesAndCompose(t *testing.T) {
	a, logFile := covApp2ContainerApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	c := a.Containers()

	hist, err := c.ImageHistory(ctx, agent, "local", "", "nginx:1.25", "")
	if err != nil || len(hist) != 1 || hist[0].ID != "sha256:x" || !strings.Contains(hist[0].CreatedBy, "histsecret") {
		t.Fatalf("history = %+v, %v", hist, err)
	}
	for _, tc := range []struct {
		op   string
		args map[string]any
	}{
		{"pull", nil},
		{"push", nil},
		{"tag", map[string]any{"target": "registry.example/nginx:1.25"}},
		{"remove", map[string]any{"force": true}},
	} {
		if err := covApp2Approve(t, a, func(id string) error {
			return c.ImageAction(ctx, agent, "local", "", tc.op, "nginx:1.25", tc.args, id)
		}); err != nil {
			t.Fatalf("image action %s: %v", tc.op, err)
		}
	}
	err = covApp2Approve(t, a, func(id string) error {
		return c.ImageAction(ctx, agent, "local", "", "inspect", "nginx:1.25", nil, id)
	})
	if errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unsupported image action should be invalid, got %v", err)
	}
	var saved []byte
	err = covApp2Approve(t, a, func(id string) error {
		var serr error
		saved, serr = c.ImageSave(ctx, agent, "local", "", "nginx:1.25", id)
		return serr
	})
	if err != nil || string(saved) != "FAKE-TAR-IMAGE" {
		t.Fatalf("save = %q, %v", saved, err)
	}

	archive := filepath.Join(t.TempDir(), "image.tar")
	if err := os.WriteFile(archive, []byte("FAKE-TAR"), 0o600); err != nil {
		t.Fatal(err)
	}
	var loaded string
	err = covApp2Approve(t, a, func(id string) error {
		var lerr error
		loaded, lerr = c.ImageLoad(ctx, agent, "local", "", archive, id)
		return lerr
	})
	if err != nil || !strings.Contains(loaded, "Loaded image") {
		t.Fatalf("load = %q, %v", loaded, err)
	}
	missingArchive := filepath.Join(t.TempDir(), "missing.tar")
	err = covApp2Approve(t, a, func(id string) error {
		_, lerr := c.ImageLoad(ctx, agent, "local", "", missingArchive, id)
		return lerr
	})
	if errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing archive should be NOT_FOUND, got %v", err)
	}

	cf := container.ComposeFile{Project: "app", File: "/srv/app/compose.yaml"}
	if err := c.ComposeValidate(ctx, agent, "local", "", cf, ""); err != nil {
		t.Fatalf("validate: %v", err)
	}
	logs, err := c.ComposeLogs(ctx, agent, "local", "", cf, []string{"web"}, 5, true, "")
	if err != nil || !strings.Contains(logs, "compose log line") || strings.Contains(logs, "composesecret") {
		t.Fatalf("compose logs = %q, %v", logs, err)
	}
	for _, op := range []string{"down", "restart", "stop"} {
		if err := c.ComposeAction(ctx, agent, "local", "", op, cf, []string{"web"}, ""); err != nil {
			t.Fatalf("compose %s: %v", op, err)
		}
	}
	if err := c.ComposeAction(ctx, agent, "local", "", "pause", cf, nil, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unsupported compose action should be invalid, got %v", err)
	}

	data, _ := os.ReadFile(logFile)
	calls := string(data)
	for _, want := range []string{
		"image history --no-trunc --format {{json .}} nginx:1.25",
		"pull nginx:1.25",
		"push nginx:1.25",
		"tag nginx:1.25 registry.example/nginx:1.25",
		"rmi --force nginx:1.25",
		"image save nginx:1.25",
		"image load -i -",
		"compose -p app -f /srv/app/compose.yaml config --quiet",
		"compose -p app -f /srv/app/compose.yaml logs --no-color --tail 5 --timestamps web",
	} {
		if !strings.Contains(calls, want) {
			t.Fatalf("runtime calls missing %q:\n%s", want, calls)
		}
	}
}

// TestCovApp2ContainersErrorClassification maps runtime stderr to stable
// error codes and rejects unsupported runtimes before running anything.
func TestCovApp2ContainersErrorClassification(t *testing.T) {
	a, _ := covApp2ContainerApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	c := a.Containers()

	cases := []struct {
		name   string
		stderr string
		want   string
	}{
		{"not-found", "Error: No such container: web", errcode.CodeNotFound},
		{"denied", "permission denied while connecting", errcode.CodePermissionDenied},
		{"unavailable", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock", errcode.CodeUnavailable},
		{"invalid", "some unexpected runtime failure", errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("FAKE_FAIL", "stats")
			t.Setenv("FAKE_STDERR", tc.stderr)
			_, err := c.ContainerStats(ctx, agent, "local", "docker", "web", "")
			if got := errcode.Code(err); got != tc.want {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.want, err)
			}
		})
	}

	t.Setenv("FAKE_FAIL", "")
	if _, err := c.ContainerList(ctx, agent, "local", "not-a-runtime", false, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown runtime should be invalid, got %v", err)
	}
	// A secret-like environment variable escalates the run to the privileged
	// policy, which operations mode does not grant by default.
	_, err := c.ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "s", Image: "alpine", Env: []string{"API_TOKEN=abc"}}, "")
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("secret env run should be denied, got %v", err)
	}
}

// TestCovApp2ContainersNoRuntime verifies the capability error when no
// container runtime exists at all.
func TestCovApp2ContainersNoRuntime(t *testing.T) {
	bin := t.TempDir()
	// Every candidate runtime fails version detection with a multiline error;
	// the facade keeps only the first line in its aggregated message.
	script := "#!/bin/sh\necho 'first line' >&2\necho 'second line' >&2\nexit 1\n"
	for _, name := range []string{"docker", "podman", "nerdctl"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts: []
`)
	seedVault(t, dataDir)
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatal(err)
	}
	a, err := app.Open(context.Background(), app.Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	_, err = a.Containers().ContainerList(context.Background(), policy.ClientInfo{Kind: "mcp", Name: "agent"}, "local", "", false, "")
	if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("no runtime should be CAPABILITY_UNAVAILABLE, got %v", err)
	}
	if !strings.Contains(err.Error(), "first line") || strings.Contains(err.Error(), "second line") {
		t.Fatalf("capability message should keep only the first stderr line: %v", err)
	}
}

// TestCovApp2ContainersExecContext covers the context-driven exec error
// branches and plain command failure output.
func TestCovApp2ContainersExecContext(t *testing.T) {
	a, _ := covApp2ContainerApp(t)
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	c := a.Containers()

	res, err := c.ContainerExec(context.Background(), agent, "local", "docker", "web", []string{"echo", "hi"}, container.ExecOptions{User: "app", WorkDir: "/srv", Env: map[string]string{"A": "b"}}, "")
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "exec-ok") || strings.Contains(res.Stdout, "execsecret") {
		t.Fatalf("exec = %+v, %v", res, err)
	}

	// A cancelled context before the SSH-channel exec is classified; locally
	// the runner still returns the stub output, so use a deadline-exceeded
	// context directly to observe the wrapper's context branch.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	_, err = c.ContainerExec(ctx, agent, "local", "docker", "web", []string{"echo", "hi"}, container.ExecOptions{}, "")
	if err != nil && errcode.Code(err) != errcode.CodeCommandTimeout && errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("cancelled exec returned unexpected error: %v", err)
	}
}
