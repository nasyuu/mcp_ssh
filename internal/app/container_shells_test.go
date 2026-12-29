package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/policy"
)

const fakeDockerShellScript = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_LOG"
case "$1" in
  exec)
    shift
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -i|-t) shift ;;
        -u|-w|-e) shift 2 ;;
        *) break ;;
      esac
    done
    shift || exit 0
    exec "$@"
    ;;
esac
`

func openContainerShellApp(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(fakeDockerShellScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", "version: 1\nmode: operations\ncredential_store:\n  backend: file\nhosts: []\n")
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

func waitShellOutput(t *testing.T, a *app.App, client policy.ClientInfo, id, want string) container.ShellInfo {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var info container.ShellInfo
	for time.Now().Before(deadline) {
		got, err := a.Containers().ContainerShellInfo(context.Background(), client, id, "")
		if err != nil {
			t.Fatalf("shell info: %v", err)
		}
		info = got
		if strings.Contains(got.Screen, want) {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("screen %q does not contain %q", info.Screen, want)
	return info
}

func TestContainerShellFacadeLifecycleAndHandover(t *testing.T) {
	a, logFile := openContainerShellApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	bob := policy.ClientInfo{Kind: "mcp", Name: "bob"}
	human := policy.ClientInfo{Kind: "cli", Name: "human", Human: true}

	info, err := a.Containers().OpenContainerShell(ctx, agent, "local", "docker", container.ShellOptions{
		Container: "web", Env: map[string]string{"TOKEN": "topsecret"}, Rows: 30, Cols: 100,
	}, "")
	if err != nil {
		t.Fatalf("OpenContainerShell: %v", err)
	}
	id := info.ID
	if id == "" || info.Owner != "agent-a" || info.Container != "web" || info.Runtime != "docker" || info.Shell != "/bin/sh" {
		t.Fatalf("opened shell = %+v", info)
	}
	if len(info.Env) != 1 || !strings.HasPrefix(info.Env[0], "TOKEN=") || !strings.Contains(info.Env[0], "REDACTED") || strings.Contains(info.Env[0], "topsecret") {
		t.Fatalf("redacted env = %v", info.Env)
	}
	if info.Rows != 30 || info.Cols != 100 || info.Exited {
		t.Fatalf("shell geometry/state = %+v", info)
	}
	if err := a.Containers().ContainerShellInput(ctx, agent, id, []byte("echo READY-$((40+2))\n"), ""); err != nil {
		t.Fatalf("input: %v", err)
	}
	info = waitShellOutput(t, a, agent, id, "READY-42")
	if strings.Contains(info.Screen, "topsecret") {
		t.Fatalf("screen leaked environment secret: %q", info.Screen)
	}
	if err := a.Containers().ContainerShellInput(ctx, bob, id, []byte("echo NOPE\n"), ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("non-owner input = %v, want permission denied", err)
	}
	if err := a.Containers().ContainerShellHandover(ctx, agent, id, "bob", false, ""); err != nil {
		t.Fatalf("handover to bob: %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, agent, id, []byte("echo OLD\n"), ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("old owner input = %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, bob, id, []byte("echo FROMBOB\n"), ""); err != nil {
		t.Fatalf("bob input: %v", err)
	}
	waitShellOutput(t, a, bob, id, "FROMBOB")
	if err := a.Containers().ContainerShellHandover(ctx, bob, id, "human", true, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("non-human force handover = %v, want permission denied", err)
	}
	if err := a.Containers().ContainerShellHandover(ctx, human, id, "human", true, ""); err != nil {
		t.Fatalf("human force handover: %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, human, id, []byte("echo FROMHUMAN\n"), ""); err != nil {
		t.Fatalf("human input: %v", err)
	}
	waitShellOutput(t, a, human, id, "FROMHUMAN")
	if err := a.Containers().ContainerShellResize(ctx, human, id, 50, 150, ""); err != nil {
		t.Fatalf("resize: %v", err)
	}
	if err := a.Containers().ContainerShellResize(ctx, human, id, 0, 150, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("resize invalid = %v", err)
	}
	info, err = a.Containers().ContainerShellInfo(ctx, human, id, "")
	if err != nil || info.Rows != 50 || info.Cols != 150 {
		t.Fatalf("resized info = %+v, err=%v", info, err)
	}
	if err := a.Containers().ContainerShellRelease(ctx, human, id, ""); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, human, id, []byte("x"), ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("input after release = %v", err)
	}
	if err := a.Containers().ContainerShellHandover(ctx, human, id, "", true, ""); err != nil {
		t.Fatalf("reclaim after release: %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, human, id, []byte("echo AGAIN\n"), ""); err != nil {
		t.Fatalf("input after reclaim: %v", err)
	}
	waitShellOutput(t, a, human, id, "AGAIN")
	list, err := a.Containers().ContainerShellList(ctx, agent, "")
	if err != nil || len(list) != 1 || list[0].ID != id {
		t.Fatalf("list = %+v, err=%v", list, err)
	}
	if err := a.Containers().ContainerShellClose(ctx, agent, id, ""); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("non-owner close = %v", err)
	}
	if err := a.Containers().ContainerShellClose(ctx, human, id, ""); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := a.Containers().ContainerShellInfo(ctx, human, id, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("info after close = %v", err)
	}
	list, err = a.Containers().ContainerShellList(ctx, agent, "")
	if err != nil || len(list) != 0 {
		t.Fatalf("list after close = %+v, err=%v", list, err)
	}
	log, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read runtime log: %v", err)
	}
	if !strings.Contains(string(log), "exec -i -t -e TOKEN=topsecret web /bin/sh") {
		t.Fatalf("runtime invocation = %q", log)
	}
}

func TestContainerShellFacadeErrorsAndShutdown(t *testing.T) {
	a, _ := openContainerShellApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	if _, err := a.Containers().OpenContainerShell(ctx, agent, "local", "docker", container.ShellOptions{}, ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty container = %v", err)
	}
	if _, err := a.Containers().ContainerShellInfo(ctx, agent, "missing", ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell info = %v", err)
	}
	if err := a.Containers().ContainerShellInput(ctx, agent, "missing", []byte("x"), ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell input = %v", err)
	}
	if err := a.Containers().ContainerShellHandover(ctx, agent, "missing", "b", false, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell handover = %v", err)
	}
	if err := a.Containers().ContainerShellRelease(ctx, agent, "missing", ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell release = %v", err)
	}
	if err := a.Containers().ContainerShellResize(ctx, agent, "missing", 1, 1, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell resize = %v", err)
	}
	if err := a.Containers().ContainerShellClose(ctx, agent, "missing", ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing shell close = %v", err)
	}
	info, err := a.Containers().OpenContainerShell(ctx, agent, "local", "docker", container.ShellOptions{Container: "web"}, "")
	if err != nil {
		t.Fatalf("open shell: %v", err)
	}
	// App shutdown terminates persistent shells and releases their runtime holds.
	if err := a.Close(); err != nil {
		t.Fatalf("close app: %v", err)
	}
	if _, err := a.Containers().ContainerShellInfo(ctx, agent, info.ID, ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("shell survived app close: %v", err)
	}
}
