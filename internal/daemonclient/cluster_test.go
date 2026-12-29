package daemonclient_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

const fakeClusterKubectl = `#!/bin/sh
echo "$*" >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
  case "$1" in
    --kubeconfig|--context) shift 2;;
    *) args="$args $1"; shift;;
  esac
done
state="$FAKE_STATE"
case "$args" in
  " version -o json") echo '{"clientVersion":{"gitVersion":"v1.30.0"},"serverVersion":{"gitVersion":"v1.30.0"}}';;
  " config current-context") echo "cluster-a";;
  " config get-contexts -o name") echo "cluster-a";;
  " get configmaps cm -n prod -o json"*)
    if [ -f "$state/patched" ]; then echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"5"},"data":{"APP_ENV":"prod","NEW_KEY":"v2"}}'; else echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"4"},"data":{"APP_ENV":"prod","TOKEN":"ops-secret"}}'; fi;;
  " patch configmap cm "*) touch "$state/patched"; echo '{"metadata":{"name":"cm"}}';;
  *) echo '{"metadata":{"resourceVersion":"7"},"items":[]}' ;;
esac
`

func TestDaemonClientClusterAndForwardActions(t *testing.T) {
	h := startHarness(t)
	bin := t.TempDir()
	script := filepath.Join(bin, "kubectl")
	if err := os.WriteFile(script, []byte(fakeClusterKubectl), 0o755); err != nil {
		t.Fatal(err)
	}
	logFile := filepath.Join(t.TempDir(), "kubectl.log")
	state := t.TempDir()
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_STATE", state)
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))

	ctx := context.Background()
	agent, err := daemonclient.New(ctx, daemonclient.Options{DataDir: h.dataDir, Name: "agent-cluster", Kind: "mcp", Version: "test", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("agent client: %v", err)
	}
	t.Cleanup(func() { _ = agent.Close() })
	human, err := daemonclient.New(ctx, daemonclient.Options{DataDir: h.dataDir, Name: "tester-cluster", Kind: "cli", Human: true, Version: "test", Timeout: 5 * time.Second})
	if err != nil {
		t.Fatalf("human client: %v", err)
	}
	t.Cleanup(func() { _ = human.Close() })

	probe, err := agent.ClusterExecute(ctx, wire.ClusterRequest{Action: "probe"})
	if err != nil || probe.Probe == nil || !probe.Probe.Available || probe.Probe.Server != "v1.30.0" {
		t.Fatalf("probe = %+v, err = %v", probe, err)
	}
	cm, err := agent.ClusterExecute(ctx, wire.ClusterRequest{Action: "configmap.get", Namespace: "prod", Name: "cm"})
	if err != nil || len(cm.ConfigMaps) != 1 || cm.ConfigMaps[0].Data["TOKEN"] != "[REDACTED]" || cm.ConfigMaps[0].Data["APP_ENV"] != "prod" {
		t.Fatalf("configmap.get = %+v, err = %v", cm, err)
	}

	// An automation client cannot write without a human approval; the stable
	// code and the approval id travel across the daemon transport.
	req := wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "cm", Data: map[string]string{"APP_ENV": "prod", "NEW_KEY": "v2"}, ExpectedResourceVersion: "4"}
	_, err = agent.ClusterExecute(ctx, req)
	if errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent edit code = %q, err = %v", errcode.Code(err), err)
	}
	var aid *daemonclient.ApprovalIDError
	if !errors.As(err, &aid) || aid.ID == "" {
		t.Fatalf("agent edit error = %v, want approval id", err)
	}

	// A confirming human applies the change.
	edited, err := human.ClusterExecute(ctx, req)
	if err != nil || len(edited.ConfigMaps) != 1 || edited.ConfigMaps[0].Data["NEW_KEY"] != "v2" {
		t.Fatalf("human edit = %+v, err = %v", edited, err)
	}
	for _, v := range edited.ConfigMaps[0].Data {
		if strings.Contains(v, "ops-secret") {
			t.Fatalf("human edit leaked secret: %+v", edited.ConfigMaps[0].Data)
		}
	}

	// Local forwarding over the daemon: a human opens a bounded tunnel, the
	// tunnel forwards bytes to the target, and another client cannot close it.
	echo, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echo.Close() })
	go func() {
		for {
			c, aerr := echo.Accept()
			if aerr != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				_, _ = io.Copy(c, c)
			}(c)
		}
	}()
	opened, err := human.ForwardExecute(ctx, wire.ForwardRequest{Action: "open", Mode: "local", Target: echo.Addr().String(), TTLSeconds: 60})
	if err != nil || opened.Tunnel == nil || opened.Tunnel.Listen == "" {
		t.Fatalf("open tunnel = %+v, err = %v", opened, err)
	}
	id := opened.Tunnel.ID
	conn, err := net.DialTimeout("tcp", opened.Tunnel.Listen, 3*time.Second)
	if err != nil {
		t.Fatalf("dial tunnel %s: %v", opened.Tunnel.Listen, err)
	}
	_, _ = conn.Write([]byte("ping\n"))
	line, err := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if err != nil || strings.TrimSpace(line) != "ping" {
		t.Fatalf("echo through tunnel = %q, err = %v", line, err)
	}
	list, err := agent.ForwardExecute(ctx, wire.ForwardRequest{Action: "list"})
	if err != nil || len(list.Tunnels) != 1 || list.Tunnels[0].ID != id {
		t.Fatalf("tunnel list = %+v, err = %v", list, err)
	}
	if _, err := agent.ForwardExecute(ctx, wire.ForwardRequest{Action: "close", ID: id}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("foreign close code = %q, err = %v", errcode.Code(err), err)
	}
	if _, err := human.ForwardExecute(ctx, wire.ForwardRequest{Action: "close", ID: id}); err != nil {
		t.Fatalf("close tunnel: %v", err)
	}
	list, err = human.ForwardExecute(ctx, wire.ForwardRequest{Action: "list"})
	if err != nil || len(list.Tunnels) != 0 {
		t.Fatalf("tunnel list after close = %+v, err = %v", list, err)
	}
}
