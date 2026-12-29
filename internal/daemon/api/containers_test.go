package api_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/container"
	"mssh/internal/ipc"
	"mssh/internal/wire"
)

const apiFakeDocker = `#!/bin/sh
echo "$@" >> "$FAKE_LOG"
case "$1 $2" in
  "version --format") echo "24.0.7" ;;
  "version --") echo "Docker version 24.0.7, build fake" ;;
  "context show") echo "default" ;;
  "info --format") echo "false" ;;
  "compose version") echo "v2.24.0" ;;
  "ps --no-trunc") echo '{"ID":"abc","Names":"web","Image":"nginx:1.25","State":"running","Status":"Up"}' ;;
  "inspect web"|"inspect abc") echo '[{"Id":"abc","Name":"/web","Config":{"Image":"nginx:1.25","Env":["TOKEN=secret","APP_ENV=prod"]},"State":{"Status":"running","Running":true},"Mounts":[{"Type":"bind","Source":"/srv/data","Destination":"/data","RW":true}]}]' ;;
  "network ls") echo '{"ID":"n1","Name":"bridge","Driver":"bridge","Scope":"local"}' ;;
  "stats --no-stream") echo '{"Name":"web","CPUPerc":"1.00%","MemUsage":"1MiB / 10MiB","MemPerc":"10%","NetIO":"1kB / 2kB","BlockIO":"0B / 0B","PIDs":"3"}' ;;
  "top web") printf 'PID PPID USER STAT ELAPSED %%CPU %%MEM COMMAND\n1 0 root S 00:01 0.0 0.1 /bin/sh\n42 1 app R 00:00 1.5 2.0 worker --token=topsecret\n' ;;
  "exec "*)
    shift
    while [ "$#" -gt 0 ]; do
      case "$1" in
        -i|-t) shift ;;
        -u|-w|-e) shift 2 ;;
        --) shift; break ;;
        *) break ;;
      esac
    done
    shift || exit 0
    exec "$@"
    ;;
  *) echo "" ;;
esac
`

func TestContainerRouteEndToEnd(t *testing.T) {
	h := startHarness(t)
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(apiFakeDocker), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	t.Setenv("FAKE_LOG", logFile)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var probe wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "probe", Host: "local"}, &probe); err != nil {
		t.Fatalf("probe: %v", err)
	}
	found := false
	for _, p := range probe.Probe {
		if p.Runtime == "docker" && p.Available && p.Version == "24.0.7" && p.Compose {
			found = true
		}
	}
	if !found {
		t.Fatalf("probe = %+v", probe.Probe)
	}

	var list wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "containers.list", Host: "local"}, &list); err != nil {
		t.Fatalf("containers.list: %v", err)
	}
	if len(list.Containers) != 1 || list.Containers[0].Name != "web" {
		t.Fatalf("containers = %+v", list.Containers)
	}

	var insp wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.inspect", Host: "local", ID: "web"}, &insp); err != nil {
		t.Fatalf("container.inspect: %v", err)
	}
	if insp.Inspect == nil || strings.Contains(strings.Join(insp.Inspect.Env, " "), "TOKEN=secret") {
		t.Fatalf("inspect = %+v", insp.Inspect)
	}
	var proc wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.processes", Host: "local", ID: "web"}, &proc); err != nil {
		t.Fatalf("container.processes: %v", err)
	}
	if proc.Processes == nil || len(proc.Processes.Processes) != 2 || strings.Contains(proc.Processes.Processes[1].Args, "topsecret") {
		t.Fatalf("processes = %+v", proc.Processes)
	}
	var samples wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.samples", Host: "local", ID: "web", Count: 2}, &samples); err != nil {
		t.Fatalf("container.samples: %v", err)
	}
	if len(samples.Samples) != 2 || samples.Samples[0].CPUPerc != "1.00%" {
		t.Fatalf("samples = %+v", samples.Samples)
	}
	var mounts wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "mounts.lookup", Host: "local", Source: "/srv/data"}, &mounts); err != nil {
		t.Fatalf("mounts.lookup: %v", err)
	}
	if len(mounts.Mounts) != 1 || mounts.Mounts[0].Container != "web" || mounts.Mounts[0].Mount.Destination != "/data" {
		t.Fatalf("mounts = %+v", mounts.Mounts)
	}
	var networks wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "networks.list", Host: "local"}, &networks); err != nil {
		t.Fatalf("networks.list: %v", err)
	}
	if len(networks.Networks) != 1 || networks.Networks[0].Name != "bridge" || networks.Networks[0].Driver != "bridge" {
		t.Fatalf("networks = %+v", networks.Networks)
	}

	// Persistent container shells: open, type, observe, resize and hand over
	// without restarting the container process (Q103).
	var opened wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{
		Action: "container.shell.open", Host: "local", ID: "web",
		Shell: &container.ShellOptions{Env: map[string]string{"TOKEN": "topsecret"}, Rows: 24, Cols: 80},
	}, &opened); err != nil {
		t.Fatalf("shell.open: %v", err)
	}
	if opened.Shell == nil || !strings.HasPrefix(opened.Shell.ID, "csh-") || opened.Shell.Owner != "agent-a" {
		t.Fatalf("opened shell = %+v", opened.Shell)
	}
	shellID := opened.Shell.ID
	if strings.Contains(strings.Join(opened.Shell.Env, " "), "topsecret") {
		t.Fatalf("shell env was not redacted: %+v", opened.Shell.Env)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{
		Action: "container.shell.input", ShellID: shellID, Input: []byte("echo API-$((20+3))\n"),
	}, &wire.ContainerResponse{}); err != nil {
		t.Fatalf("shell.input: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	var state wire.ContainerResponse
	for {
		if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.info", ShellID: shellID}, &state); err != nil {
			t.Fatalf("shell.info: %v", err)
		}
		if state.Shell != nil && strings.Contains(state.Shell.Screen, "API-23") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("shell screen = %+v", state.Shell)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.resize", ShellID: shellID, Rows: 30, Cols: 100}, &wire.ContainerResponse{}); err != nil {
		t.Fatalf("shell.resize: %v", err)
	}
	var listed wire.ContainerResponse
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.list"}, &listed); err != nil {
		t.Fatalf("shell.list: %v", err)
	}
	if len(listed.Shells) != 1 || listed.Shells[0].ID != shellID || listed.Shells[0].Rows != 30 || listed.Shells[0].Cols != 100 {
		t.Fatalf("shell.list = %+v", listed.Shells)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.handover", ShellID: shellID, To: "bob"}, &wire.ContainerResponse{}); err != nil {
		t.Fatalf("shell.handover: %v", err)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.info", ShellID: shellID}, &state); err != nil || state.Shell.Owner != "bob" {
		t.Fatalf("after handover = %+v, err %v", state.Shell, err)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.input", ShellID: shellID, Input: []byte("id\n")}, &wire.ContainerResponse{}); err == nil {
		t.Fatalf("input by a non-owner succeeded")
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.shell.info", ShellID: "csh-missing"}, &wire.ContainerResponse{}); err == nil {
		t.Fatalf("missing shell was accepted")
	}

	// Privileged container requests are denied unless explicitly granted.
	err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.run", Host: "local", Run: &container.RunRequest{Name: "p", Image: "alpine", Privileged: true}}, &wire.ContainerResponse{})
	if err == nil {
		t.Fatalf("privileged run succeeded")
	}
	var ierr *ipc.Error
	if !errors.As(err, &ierr) || ierr.Code != "PERMISSION_DENIED" {
		t.Fatalf("privileged run err = %v", err)
	}
	if err := call(t, h.mcp, ctx, "container.execute", wire.ContainerRequest{Action: "container.teleport"}, &wire.ContainerResponse{}); err == nil {
		t.Fatalf("unknown action accepted")
	}
}
