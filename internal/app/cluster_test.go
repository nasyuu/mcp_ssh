package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

const fakeKubectlScript = `#!/bin/sh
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
  " config get-contexts -o name") printf "cluster-a\ncluster-b\n";;
  " kustomize --help") echo "kustomize help";;
  " get namespaces -o json") echo '{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"prod"}}]}';;
  " get deployment web -n prod -o json"*) echo '{"metadata":{"name":"web","namespace":"prod"},"spec":{"selector":{"matchLabels":{"app":"web"}}}}';;
  " get pods -n prod -l app=web -o json"*|" get pods -n prod -o json"*) echo '{"metadata":{"resourceVersion":"2"},"items":[{"metadata":{"name":"web-1","namespace":"prod","uid":"u1","labels":{"app":"web"}},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":1}]}}]}';;
  " get pod web -o json"*|" get pod web -n prod -o json"*) echo '{"metadata":{"name":"web","namespace":"prod","uid":"u1"},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}';;
  " get configmaps cm -n prod -o json"*)
    if [ -f "$state/patched" ]; then echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"5"},"data":{"APP_ENV":"prod","NEW_KEY":"v2"}}'; else echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"4"},"data":{"APP_ENV":"prod","TOKEN":"ops-secret"}}'; fi;;
  " get configmaps other -n prod -o json"*) echo '{"metadata":{"name":"other","namespace":"prod","resourceVersion":"6"},"data":{"APP_ENV":"dev","NEW_KEY":"v2"}}';;
  " patch configmap cm "*) touch "$state/patched"; echo '{"metadata":{"name":"cm"}}';;
  " get secrets db -n prod -o json"*) echo '{"metadata":{"name":"db","namespace":"prod","uid":"s1","resourceVersion":"9","labels":{"app":"db"}},"type":"Opaque","data":{"password":"b3BzLXNlY3JldA=="}}';;
  " describe pod web -n prod") echo "Name: web";;
  " logs web -n prod") echo "GET /health 200 TOKEN=ops-secret";;
  " exec web -n prod -- echo hi") echo "hi TOKEN=ops-secret";;
  " get namespaces -o json "*) echo '{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"name":"prod"}}]}';;
  " kustomize "*) printf "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: demo\n";;
  *" port-forward "*) echo "Forwarding from 127.0.0.1:8080 -> 8080"; echo $$ > "$state/pf.pid"; trap 'exit 0' TERM; while true; do sleep 0.1; done;;
  " apply "*) cat > /dev/null; echo "applied";;
  *) echo '{"metadata":{"resourceVersion":"7"},"items":[]}' ;;
esac
`

const fakeHelmScript = `#!/bin/sh
echo "helm $*" >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
  case "$1" in
    --kubeconfig|--kube-context) shift 2;;
    *) args="$args $1"; shift;;
  esac
done
sub=""
case "$args" in
  *" version "*) sub="version";;
  *" list "*) sub="list";;
  *" template "*) sub="template";;
  *" history "*) sub="history";;
  *" status "*) sub="status";;
  *" values "*) sub="values";;
  *" install "*) sub="install";;
  *" upgrade "*) sub="upgrade";;
  *" uninstall "*) sub="uninstall";;
  *" rollback "*) sub="rollback";;
esac
case "$sub" in
  version) echo "v3.15.0";;
  list) echo '[{"name":"web","namespace":"prod","revision":"2","updated":"2026-01-01","status":"deployed","chart":"web-0.1.0","app_version":"1.0.0"}]';;
  template) printf "apiVersion: v1\nkind: Service\nmetadata:\n  name: web\n";;
  history) echo '[{"revision":"1","updated":"2026-01-01","status":"superseded","chart":"web-0.1.0","app_version":"1.0.0"}]';;
  status) echo "NAME: web";;
  values) echo "replicaCount: 1";;
  install|upgrade|rollback|uninstall) echo "release ok";;
  *) echo "";;
esac
`

func openClusterApp(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(fakeKubectlScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "helm"), []byte(fakeHelmScript), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_STATE", state)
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
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	t.Cleanup(func() {
		_ = a.Close()
		if t.Failed() {
			if b, rerr := os.ReadFile(logFile); rerr == nil {
				t.Logf("fake CLI log:\n%s", b)
			}
		}
	})
	return a, state
}

func TestClusterFacadeKubectlReadWrite(t *testing.T) {
	a, _ := openClusterApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	cl := a.Cluster()

	res, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "probe", Host: "local"})
	if err != nil || res.Probe == nil || !res.Probe.Available || res.Probe.Server != "v1.30.0" || !res.Probe.Helm {
		t.Fatalf("probe = %+v, %v", res.Probe, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "contexts"})
	if err != nil || len(res.Contexts) != 2 || res.Contexts[0] != "cluster-a" {
		t.Fatalf("contexts = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "namespaces", Kubeconfig: "/k.yaml", Context: "cluster-b"})
	if err != nil || len(res.Namespaces) != 2 || res.Namespaces[1] != "prod" {
		t.Fatalf("namespaces = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "pods", Namespace: "prod", WorkloadKind: "deployment", WorkloadName: "web"})
	if err != nil || len(res.Pods) != 1 || res.Pods[0].Name != "web-1" || res.Pods[0].RestartCount != 1 || !res.Pods[0].Ready {
		t.Fatalf("pods = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "logs", Namespace: "prod", Pod: "web"})
	if err != nil || !strings.Contains(res.Logs, "GET /health") || strings.Contains(res.Logs, "ops-secret") || !strings.Contains(res.Logs, "[REDACTED]") {
		t.Fatalf("logs = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "exec", Namespace: "prod", Pod: "web", Command: []string{"echo", "hi"}})
	if err != nil || res.Exec == nil || strings.Contains(res.Exec.Stdout, "ops-secret") || !strings.Contains(res.Exec.Stdout, "hi") {
		t.Fatalf("exec = %+v, %v", res.Exec, err)
	}
	// Secret metadata never carries values.
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "secret.metadata", Namespace: "prod", Name: "db"})
	if err != nil || len(res.Secrets) != 1 || res.Secrets[0].Name != "db" {
		t.Fatalf("secret metadata = %+v, %v", res, err)
	}
	data, _ := jsonMarshal(res)
	if strings.Contains(data, "ops-secret") || strings.Contains(data, "b3BzLXNlY3JldA") {
		t.Fatalf("secret values leaked: %s", data)
	}
}

func TestClusterFacadeConfigMapEditHistoryRollback(t *testing.T) {
	a, _ := openClusterApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	human := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	cl := a.Cluster()

	res, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.get", Namespace: "prod", Name: "cm"})
	if err != nil || len(res.ConfigMaps) != 1 || res.ConfigMaps[0].Data["TOKEN"] != "[REDACTED]" || strings.Contains(fmt.Sprint(res.ConfigMaps), "ops-secret") {
		t.Fatalf("configmap.get leaked token or failed: %+v, %v", res, err)
	}
	// Agents cannot write without an approval; humans confirm inline in operations mode.
	if _, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "cm", Data: map[string]string{"NEW_KEY": "v2"}}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent configmap.edit should require approval, got %v", err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "cm", Data: map[string]string{"APP_ENV": "prod", "NEW_KEY": "v2"}, ExpectedResourceVersion: "4"})
	if err != nil || len(res.ConfigMaps) != 1 || res.ConfigMaps[0].Data["NEW_KEY"] != "v2" {
		t.Fatalf("configmap.edit = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.history", Namespace: "prod", Name: "cm"})
	if err != nil || len(res.ConfigMaps) == 0 {
		t.Fatalf("configmap.history = %+v, %v", res, err)
	}
	hist := res.ConfigMaps
	// Pre-edit snapshot must not contain the secret in plaintext.
	for _, h := range hist {
		if strings.Contains(fmt.Sprint(h.Data), "ops-secret") {
			t.Fatalf("history leaked secret: %+v", h)
		}
	}
	if _, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.rollback", Namespace: "prod", Name: "cm"}); err != nil {
		t.Fatalf("configmap.rollback = %v", err)
	}
	if _, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.compare", Namespace: "prod", Name: "cm", CompareTo: "other"}); err != nil {
		t.Fatalf("configmap.compare = %v", err)
	}
}

func TestClusterFacadeHelmAndKustomize(t *testing.T) {
	a, _ := openClusterApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	cl := a.Cluster()

	res, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "helm.list", Namespace: "prod"})
	if err != nil || len(res.HelmReleases) != 1 || res.HelmReleases[0].Name != "web" {
		t.Fatalf("helm.list = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "helm.template", Namespace: "prod", Release: "web", Chart: "./chart"})
	if err != nil || !strings.Contains(res.Text, "kind: Service") {
		t.Fatalf("helm.template = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "helm.history", Release: "web", Namespace: "prod"})
	if err != nil || res.Text == "" {
		t.Fatalf("helm.history = %+v, %v", res, err)
	}
	human := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	if _, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.install", Release: "web", Chart: "./chart", Namespace: "prod", CreateNamespace: true, Wait: true}); err != nil {
		t.Fatalf("helm.install = %v", err)
	}
	dir := t.TempDir()
	res, err = cl.Execute(ctx, agent, wire.ClusterRequest{Action: "kustomize.build", Dir: dir})
	if err != nil || !strings.Contains(res.Text, "kind: ConfigMap") {
		t.Fatalf("kustomize.build = %+v, %v", res, err)
	}
}

func TestForwardLocalTunnelLifecycle(t *testing.T) {
	a, _ := openClusterApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

	// local echo target
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) { _, _ = io.Copy(c, c); _ = c.Close() }(c)
		}
	}()
	resp, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Mode: "local", Target: ln.Addr().String()})
	if err != nil || resp.Tunnel == nil || !strings.HasPrefix(resp.Tunnel.Listen, "127.0.0.1:") {
		t.Fatalf("open local = %+v, %v", resp, err)
	}
	c, err := net.DialTimeout("tcp", resp.Tunnel.Listen, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c.Write([]byte("echo"))
	buf := make([]byte, 4)
	if _, err := io.ReadFull(c, buf); err != nil || string(buf) != "echo" {
		t.Fatalf("echo = %q, %v", buf, err)
	}
	_ = c.Close()
	// A second client cannot close someone else's tunnel.
	other := policy.ClientInfo{Kind: "mcp", Name: "agent-b"}
	if _, err := a.Forward().Execute(ctx, other, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("foreign close = %v", err)
	}
	list, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "list"})
	if err != nil || len(list.Tunnels) != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	if _, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
		t.Fatalf("close = %v", err)
	}
	list, _ = a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "list"})
	if len(list.Tunnels) != 0 {
		t.Fatalf("tunnels after close = %+v", list.Tunnels)
	}
	// Remote forwarding remains opt-in: policy asks in automation? config disables at manager.
	if _, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Mode: "local", Target: "127.0.0.1:80", TTLSeconds: 100000}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("ttl over max = %v", err)
	}
}

func TestForwardKubernetesPodPortForward(t *testing.T) {
	a, state := openClusterApp(t)
	ctx := context.Background()
	agent := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

	// Fake kubectl port-forward expects to learn its listen port via args.
	// The manager assigns a random port; the script only needs a listening
	// address, so we inspect the eventual tunnel instead of passing a port.
	resp, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "open", Namespace: "prod", Pod: "web", Port: 8080, TTLSeconds: 60})
	if err != nil {
		t.Fatalf("kubectl port-forward failed: %v", err)
	}
	if resp.Tunnel == nil || !strings.HasPrefix(resp.Tunnel.Listen, "127.0.0.1:") {
		t.Fatalf("tunnel = %+v", resp.Tunnel)
	}
	// The fake kubectl prints a Forwarding line with empty port unless the
	// script parsed the argument; it still becomes ready, and closing must
	// tear the process down.
	pidData, rerr := os.ReadFile(filepath.Join(state, "pf.pid"))
	if _, err := a.Forward().Execute(ctx, agent, wire.ForwardRequest{Action: "close", ID: resp.Tunnel.ID}); err != nil {
		t.Fatalf("close k8s tunnel = %v", err)
	}
	if rerr == nil {
		pid, perr := strconv.Atoi(strings.TrimSpace(string(pidData)))
		if perr == nil && pid > 0 {
			deadline := time.Now().Add(2 * time.Second)
			alive := true
			for time.Now().Before(deadline) {
				if err := killSignal0(pid); err != nil {
					alive = false
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if alive {
				t.Fatalf("kubectl port-forward process %d still alive after close", pid)
			}
		}
	}
}

func jsonMarshal(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func TestClusterGetSecretDeniedAndRedactsObjects(t *testing.T) {
	ctx := context.Background()
	a, bin := openClusterApp(t)
	defer func() { _ = a.Close() }()
	kpath := filepath.Join(bin, "kubectl")
	script := `#!/bin/sh
echo '{"apiVersion":"v1","kind":"List","items":[{"kind":"Secret","metadata":{"name":"db","namespace":"prod"},"data":{"password":"SUPERSECRETVALUE"}}]}'
`
	if err := os.WriteFile(kpath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	client := policy.ClientInfo{ID: "c1", Name: "agent", Kind: "mcp", Human: false}
	for _, kind := range []string{"secret", "secrets", "Secret", "v1/secret"} {
		if _, err := a.Cluster().Execute(ctx, client, wire.ClusterRequest{
			Action: "get", Kind: kind, Name: "db", Namespace: "prod",
		}); errcode.Code(err) != errcode.CodePermissionDenied {
			t.Fatalf("get %s = %v, want PERMISSION_DENIED", kind, err)
		}
	}
	cmScript := `#!/bin/sh
echo '{"apiVersion":"v1","kind":"List","items":[{"kind":"ConfigMap","metadata":{"name":"app","namespace":"prod"},"data":{"TOKEN":"my-secret-token-123456","HOST":"example.internal"}}]}'
`
	if err := os.WriteFile(kpath, []byte(cmScript), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := a.Cluster().Execute(ctx, client, wire.ClusterRequest{
		Action: "get", Kind: "configmap", Name: "app", Namespace: "prod",
	})
	if err != nil {
		t.Fatalf("get configmap: %v", err)
	}
	raw, _ := json.Marshal(res.List)
	if strings.Contains(string(raw), "my-secret-token-123456") {
		t.Fatalf("get configmap leaked secret value: %s", raw)
	}
}
