package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

const fakeDockerScript = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
case "$1 $2" in
  "version --format") echo "24.0.7" ;;
  "version --") echo "Docker version 24.0.7, build fake" ;;
  "context show") echo "default" ;;
  "info --format") echo "false" ;;
  "compose version") echo "v2.24.0" ;;
  "compose ls") echo '[{"Name":"app","Status":"running(1)","ConfigFiles":"/srv/app/compose.yaml"}]' ;;
  "ps --no-trunc") if [ "$3" = "--format" ]; then echo '{"ID":"abc","Names":"web","Image":"nginx:1.25","Command":"nginx","State":"running","Status":"Up 1 minute","Ports":"0.0.0.0:8080->80/tcp"}'; fi ;;
  "inspect web"|"inspect abc") echo '[{"Id":"abc","Name":"/web","Config":{"Image":"nginx:1.25","Env":["TOKEN=secret","APP_ENV=prod"],"Labels":{"app":"web"}},"State":{"Status":"running","Running":true},"Mounts":[{"Type":"bind","Source":"/srv/data","Destination":"/data","Name":"data","RW":true}]}]' ;;
  "network ls") echo '{"ID":"n1","Name":"bridge","Driver":"bridge","Scope":"local","Labels":"TOKEN=secret"}' ;;
  "stats --no-stream") echo '{"Name":"web","CPUPerc":"1.00%","MemUsage":"1MiB / 10MiB","MemPerc":"10%","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}' ;;
  "top web") printf 'PID PPID USER STAT ELAPSED %%CPU %%MEM COMMAND\n1 0 root S 00:01 0.0 0.1 /bin/sh\n42 1 app R 00:00 1.5 2.0 worker --token=topsecret\n' ;;
  "logs --tail") echo "hello line" ;;
  exec*) echo "exec-ok" ;;
  "images --format") echo '{"ID":"sha256:x","Repository":"nginx","Tag":"1.25","Size":"1MB","Digest":"<none>"}' ;;
  "image inspect") echo '[{"Id":"sha256:x","RepoTags":["nginx:1.25"],"RepoDigests":["nginx@sha256:abc"],"Size":100}]' ;;
  compose*)
     case " $* " in
       *" config "*) echo '{"name":"app","services":{"web":{"image":"nginx:1.25","depends_on":["db"]},"db":{"image":"postgres:16"}}}' ;;
       *" up "*) echo "started" ;;
     esac ;;
  *) echo "" ;;
esac
`

func openContainerApp(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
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

func TestContainersFacadeLocalRuntime(t *testing.T) {
	a, logFile := openContainerApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	probes, err := a.Containers().Probe(ctx, agent, "local")
	if err != nil {
		t.Fatal(err)
	}
	var docker *container.Probe
	for i := range probes {
		if probes[i].Runtime == "docker" {
			docker = &probes[i]
		}
	}
	if docker == nil || !docker.Available || docker.Version != "24.0.7" || !docker.Compose {
		t.Fatalf("probes = %+v", probes)
	}

	list, err := a.Containers().ContainerList(ctx, agent, "", "", false, "")
	if err != nil || len(list) != 1 || list[0].Name != "web" || list[0].Host != "local" {
		t.Fatalf("list = %+v, %v", list, err)
	}
	info, err := a.Containers().ContainerInspect(ctx, agent, "local", "", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(info.Env, " ")
	if strings.Contains(joined, "TOKEN=secret") || !strings.Contains(joined, "APP_ENV=prod") {
		t.Fatalf("env not redacted correctly: %v", info.Env)
	}
	if got, err := a.Containers().ContainerLogs(ctx, agent, "local", "", "web", 10, false, ""); err != nil || !strings.Contains(got, "hello line") {
		t.Fatalf("logs = %q, %v", got, err)
	}
	pl, err := a.Containers().ContainerProcesses(ctx, agent, "local", "", "web", "")
	if err != nil || len(pl.Processes) != 2 || pl.Processes[0].PID != 1 {
		t.Fatalf("processes = %+v, %v", pl, err)
	}
	if strings.Contains(pl.Processes[1].Args, "topsecret") || !strings.Contains(pl.Processes[1].Args, "[REDACTED]") {
		t.Fatalf("process args not redacted: %q", pl.Processes[1].Args)
	}
	series, err := a.Containers().ContainerStatsSeries(ctx, agent, "local", "", "web", 2, 0, "")
	if err != nil || len(series.Samples) != 2 || series.Samples[0].CPUPerc != "1.00%" {
		t.Fatalf("samples = %+v, %v", series, err)
	}
	if _, err := a.Containers().ContainerStatsSeries(ctx, agent, "local", "", "web", 61, 0, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("oversized series should be invalid, got %v", err)
	}
	uses, err := a.Containers().ContainerMounts(ctx, agent, "local", "", "/srv/data", true, "")
	if err != nil || len(uses) != 1 || uses[0].Container != "web" || uses[0].Mount.Destination != "/data" {
		t.Fatalf("mount lookup = %+v, %v", uses, err)
	}
	nets, err := a.Containers().Networks(ctx, agent, "local", "", "")
	if err != nil || len(nets) != 1 || nets[0].Name != "bridge" || !strings.Contains(nets[0].Labels, "[REDACTED]") {
		t.Fatalf("networks = %+v, %v", nets, err)
	}
	// privileged runs need an explicit container.privileged grant
	_, err = a.Containers().ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "p", Image: "alpine", Privileged: true}, "")
	if errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("privileged run should be denied, got %v", err)
	}
	if _, err := a.Containers().ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "p", Image: "alpine", Mounts: []container.MountSpec{{Type: "bind", Source: "/etc", Target: "/hostetc"}}}, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("sensitive mount should be denied, got %v", err)
	}
	if _, err := a.Containers().ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "ok", Image: "alpine", Env: []string{"APP_ENV=prod"}}, ""); err != nil {
		t.Fatalf("normal run: %v", err)
	}
	if res, err := a.Containers().ContainerExec(ctx, agent, "local", "", "web", []string{"echo", "hi"}, container.ExecOptions{}, ""); err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "exec-ok") {
		t.Fatalf("exec = %+v, %v", res, err)
	}
	imgs, err := a.Containers().Images(ctx, agent, "local", "", false, "")
	if err != nil || len(imgs) != 1 || imgs[0].Repository != "nginx" {
		t.Fatalf("images = %+v, %v", imgs, err)
	}
	insp, err := a.Containers().ImageInspect(ctx, agent, "local", "", "nginx:1.25", "")
	if err != nil || insp.DigestOf("nginx") != "sha256:abc" {
		t.Fatalf("image inspect = %+v, %v", insp, err)
	}
	projects, err := a.Containers().ComposeList(ctx, agent, "local", "", "")
	if err != nil || len(projects) != 1 || projects[0].Name != "app" {
		t.Fatalf("compose list = %+v, %v", projects, err)
	}
	cfg, err := a.Containers().ComposeConfig(ctx, agent, "local", "", container.ComposeFile{Project: "app", File: "/srv/app/compose.yaml"}, "")
	if err != nil || len(cfg.Services) != 2 {
		t.Fatalf("compose config = %+v, %v", cfg, err)
	}
	if order := cfg.DependencyOrder(); len(order) != 2 || order[0] != "db" || order[1] != "web" {
		t.Fatalf("order = %v", order)
	}
	if err := a.Containers().ComposeAction(ctx, agent, "local", "", "up", container.ComposeFile{Project: "app", File: "/srv/app/compose.yaml"}, []string{"web"}, ""); err != nil {
		t.Fatal(err)
	}
	calls, _ := os.ReadFile(logFile)
	if !strings.Contains(string(calls), "run -d --name ok") {
		t.Fatalf("unexpected calls:\n%s", calls)
	}
	// Read/写 actions for an approval ASK in debug mode.
	a2, _ := openContainerAppDebug(t)
	if _, err := a2.Containers().ContainerRun(ctx, agent, "local", "", container.RunRequest{Name: "n", Image: "alpine"}, ""); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("debug mode run should ask approval, got %v", err)
	}
}

func openContainerAppDebug(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: debug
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
	return a, logFile
}
