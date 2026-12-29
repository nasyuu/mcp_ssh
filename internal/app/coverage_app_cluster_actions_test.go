package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

const coverageKubectlScript = `#!/bin/sh
echo "$*" >> "$FAKE_LOG"
while [ $# -gt 0 ]; do
  case "$1" in
    --kubeconfig|--context) shift 2;;
    *) args="$args $1"; shift;;
  esac
done
state="$FAKE_STATE"
args=$(printf '%s' "$args" | sed 's/ -n [^ ]*//g')
args="$args "
ERR_MISSING='{"items":[]}'
case "$args" in
  " version -o json"*) echo '{"clientVersion":{"gitVersion":"v1.30.0"},"serverVersion":{"gitVersion":"v1.30.0"}}';;
  " config current-context"*) echo "cluster-a";;
  " config get-contexts -o name"*) printf "cluster-a\ncluster-b\n";;
  " kustomize --help"*) echo "kustomize help";;
  " get namespaces -o json"*) echo '{"metadata":{"resourceVersion":"1"},"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"prod"}}]}';;
  " get deployments -o json"*) echo '{"metadata":{"resourceVersion":"2"},"items":[{"metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}},"template":{"spec":{"volumes":[{"name":"cfg","configMap":{"name":"cm"}}],"containers":[{"name":"web","envFrom":[{"configMapRef":{"name":"cm"}}],"env":[{"name":"TOKEN","valueFrom":{"secretKeyRef":{"name":"db","key":"password"}}}]}]}}},"status":{"readyReplicas":2,"availableReplicas":2}}]}';;
  " get statefulsets -o json"*) echo '{"metadata":{"resourceVersion":"2"},"items":[{"metadata":{"name":"db","namespace":"prod"},"spec":{"replicas":1},"status":{"readyReplicas":1}}]}';;
  " get daemonsets -o json"*) echo '{"metadata":{"resourceVersion":"2"},"items":[{"metadata":{"name":"agent","namespace":"prod"},"status":{"desiredNumberScheduled":1,"numberReady":1}}]}';;
  " get deployment demo -o json"*) echo '{"metadata":{"name":"demo","namespace":"prod"},"spec":{"replicas":1},"status":{"readyReplicas":1,"availableReplicas":1}}';;
  " get deployment web -o json"*) echo '{"metadata":{"name":"web","namespace":"prod"},"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}}}}';;
  " get deployment web -o json"*) echo '{"metadata":{"name":"web"},"spec":{"replicas":2,"selector":{"matchLabels":{"app":"web"}}}}';;
  " get deployment broken -o json"*) echo 'Error from server (NotFound): deployments.apps "broken" not found' >&2; exit 1;;
  *"--watch-only"*) printf '%s\n' '{"type":"ADDED","object":{"metadata":{"name":"web-1"}}}' '{"type":"MODIFIED","object":{"metadata":{"name":"web-1"}}}';;
  " get pods -l app=multi -o json"*) echo '{"metadata":{"resourceVersion":"3"},"items":[{"metadata":{"name":"web-1","namespace":"prod","uid":"u1","labels":{"app":"multi"}},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}},{"metadata":{"name":"web-2","namespace":"prod","uid":"u2","labels":{"app":"multi"}},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}]}';;
  " get pods -l app=web -o json"*) echo '{"metadata":{"resourceVersion":"3"},"items":[{"metadata":{"name":"web-1","namespace":"prod","uid":"u1","labels":{"app":"web"}},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","podIP":"10.0.0.5","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}]}';;
  " get pods -l tier=api -o json"*) echo '{"metadata":{"resourceVersion":"3"},"items":[]}';;
  " get pods -o json"*) echo '{"metadata":{"resourceVersion":"3"},"items":[{"metadata":{"name":"web-1","namespace":"prod","uid":"u1","labels":{"app":"web"}},"spec":{"volumes":[{"name":"cfg","configMap":{"name":"cm"}}],"containers":[{"name":"web","envFrom":[{"configMapRef":{"name":"cm"}}]}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}},{"metadata":{"name":"web-2","namespace":"prod","uid":"u2","labels":{"app":"web"}},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Pending","containerStatuses":[{"name":"web","ready":false,"restartCount":2}]}}]}';;
  " get pod web -o json"*) echo '{"metadata":{"name":"web","namespace":"prod","uid":"u1"},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}';;
  " get pod web -o json"*) echo '{"metadata":{"name":"web","namespace":"prod","uid":"u1"},"spec":{"containers":[{"name":"web"}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}';;
  " get pod web-1 -o json"*) echo '{"metadata":{"name":"web-1","namespace":"prod","uid":"u1"},"spec":{"volumes":[{"name":"cfg","configMap":{"name":"cm"}},{"name":"sec","secret":{"secretName":"db"}},{"name":"vol","persistentVolumeClaim":{"claimName":"data"}}],"containers":[{"name":"web","envFrom":[{"configMapRef":{"name":"cm"}},{"secretRef":{"name":"db"}}],"env":[{"name":"A","valueFrom":{"configMapKeyRef":{"name":"cm","key":"k"}}},{"name":"B","valueFrom":{"secretKeyRef":{"name":"db","key":"password"}}}]}],"initContainers":[{"name":"init","envFrom":[{"configMapRef":{"name":"cm"}}]}]},"status":{"phase":"Running","containerStatuses":[{"name":"web","ready":true,"restartCount":0}]}}';;
  *" get events "*) echo '{"metadata":{"resourceVersion":"4"},"items":[{"metadata":{"name":"ev1","namespace":"prod"},"reason":"BackOff","message":"back-off restarting container","type":"Warning"}]}';;
  " get configmaps -o json"*) echo '{"metadata":{"resourceVersion":"4"},"items":[{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"4"},"data":{"APP_ENV":"prod","TOKEN":"ops-secret"}},{"metadata":{"name":"other","namespace":"prod","resourceVersion":"6"},"data":{"APP_ENV":"dev"}}]}';;
  " get configmaps cm -o json"*)
    if [ -f "$state/patched" ]; then echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"5"},"data":{"APP_ENV":"prod","NEW_KEY":"v2","TOKEN":"[REDACTED]"}}'; else echo '{"metadata":{"name":"cm","namespace":"prod","resourceVersion":"4"},"data":{"APP_ENV":"prod","TOKEN":"ops-secret"}}'; fi;;
  " get configmaps other -o json"*) echo '{"metadata":{"name":"other","namespace":"prod","resourceVersion":"6"},"data":{"APP_ENV":"dev","NEW_KEY":"v2"}}';;
  " get configmaps missing -o json"*) echo "$ERR_MISSING";;
  " get secrets db -o json"*) echo '{"metadata":{"name":"db","namespace":"prod","uid":"s1","resourceVersion":"9","labels":{"app":"db"}},"type":"Opaque","data":{"password":"b3BzLXNlY3JldA=="}}';;
  " get secrets missing -o json"*) echo "$ERR_MISSING";;
  " get ingress ing -o json"*) echo '{"metadata":{"name":"ing","namespace":"prod"},"spec":{"ingressClassName":"nginx","rules":[{"host":"example.test","http":{"paths":[{"path":"/","pathType":"Prefix","backend":{"service":{"name":"svc","port":{"number":80}}}}]}}]}}';;
  " get service svc -o json"*) echo '{"metadata":{"name":"svc","namespace":"prod"},"spec":{"type":"ClusterIP","clusterIP":"10.0.0.1","selector":{"app":"web"},"ports":[{"name":"http","port":80,"targetPort":8080}]}}';;
  " get pvc data -o json"*) echo '{"metadata":{"name":"data","namespace":"prod"},"status":{"phase":"Bound"}}';;
  " get node node-1 -o json"*) echo '{"metadata":{"name":"node-1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"allocatable":{"cpu":"4","memory":"8Gi"}}}';;
  " get nodes -o json"*) echo '{"metadata":{"resourceVersion":"8"},"items":[{"metadata":{"name":"node-1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"allocatable":{"cpu":"4","memory":"8Gi"}}}]}';;
  " get persistentvolumeclaims -o json"*) echo '{"metadata":{"resourceVersion":"8"},"items":[{"metadata":{"name":"data","namespace":"prod"},"spec":{"storageClassName":"standard"},"status":{"phase":"Bound","capacity":{"storage":"1Gi"}}}]}';;
  " get endpoints -o json"*) echo '{"metadata":{"resourceVersion":"8"},"items":[{"metadata":{"name":"svc","namespace":"prod"},"subsets":[{"addresses":[{"ip":"10.0.0.5"}]}]}]}';;
  " describe pod web "*) echo "Name: web TOKEN=ops-secret";;
  " logs web "*) echo "GET /health 200 TOKEN=ops-secret";;
  " logs web-1 "*) echo "web-1 line TOKEN=ops-secret";;
  " logs web-2 "*) echo "web-2 line";;
  *" logs "*) echo "log line";;
  " exec web -- echo hi"*) echo "hi TOKEN=ops-secret";;
  " top pod web --no-headers"*) echo "web 1m 2Mi";;
  " patch configmap cm "*) touch "$state/patched"; echo '{"metadata":{"name":"cm"}}';;
  " patch deployment web "*) echo "deployment.apps/web patched";;
  " scale deployment web "*) echo "deployment.apps/web scaled";;
  " rollout restart deployment web "*) echo "deployment.apps/web restarted";;
  " rollout status deployment web "*) echo "deployment web rolled out";;
  " rollout history deployment web "*) echo "REVISION 1";;
  " rollout undo deployment web "*) echo "deployment.apps/web rolled back";;
  " delete "*) echo "deleted";;
  " wait "*) echo "condition met";;
  " apply -f -"*) cat > /dev/null; echo "applied";;
  " diff -f -"*) if [ -f "$state/diff" ]; then printf -- '--- a/deployment.yaml\n+++ b/deployment.yaml\n'; exit 1; fi; echo "no differences";;
  " kustomize "*) printf 'apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n  namespace: prod\nspec:\n  replicas: 1\n';;
  " port-forward "*) echo "Forwarding from 127.0.0.1:8080 -> 8080"; echo $$ > "$state/pf.pid"; trap 'exit 0' TERM; while true; do sleep 0.1; done;;
  *) echo '{"metadata":{"resourceVersion":"7"},"items":[]}' ;;
esac
`

func openClusterCoverageApp(t *testing.T) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kubectl"), []byte(coverageKubectlScript), 0o755); err != nil {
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

func coverageHuman() policy.ClientInfo {
	return policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
}

func TestCoverageClusterReadOperations(t *testing.T) {
	a, _ := openClusterCoverageApp(t)
	ctx := context.Background()
	cl := a.Cluster()
	human := coverageHuman()

	// Boundary validation before touching a host.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty action = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "cluster.ghost"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown action = %v", err)
	}

	// get + describe with redaction of describe text.
	res, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "get", Kind: "deployment", Name: "web", Namespace: "prod"})
	if err != nil || res.List == nil || len(res.List.Items) != 1 || res.List.Items[0]["metadata"].(map[string]any)["name"] != "web" {
		t.Fatalf("get = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "describe", Kind: "pod", Name: "web", Namespace: "prod"})
	if err != nil || !strings.Contains(res.Text, "[REDACTED]") || strings.Contains(res.Text, "ops-secret") {
		t.Fatalf("describe = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "get", Kind: "deployment", Name: "broken", Namespace: "prod"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("broken get = %v", err)
	}

	// events with a kind filter and default resource label.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "events", Namespace: "prod", Kind: "deployment", Name: "web"})
	if err != nil || res.List == nil || len(res.List.Items) != 1 || res.List.Items[0]["reason"] != "BackOff" {
		t.Fatalf("events = %+v, %v", res, err)
	}

	// watch: limit stops the stream early, and timeout/limit bounds are clamped.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "watch", Namespace: "prod", Kind: "pods", Selector: "app=web", Limit: 1, TimeoutSeconds: 1})
	if err != nil || len(res.Events) != 1 {
		t.Fatalf("watch limited = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "watch", Namespace: "prod", Kind: "pods", Selector: "app=web", Limit: 500, TimeoutSeconds: -1})
	if err != nil || len(res.Events) != 2 {
		t.Fatalf("watch clamped = %+v, %v", res, err)
	}

	// pods resolution by pod, workload, service and label selector.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "pods", Namespace: "prod", Pod: "web"})
	if err != nil || len(res.Pods) != 1 || res.Pods[0].Name != "web" {
		t.Fatalf("pods by pod = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "pods", Namespace: "prod", WorkloadKind: "deployment", WorkloadName: "web"})
	if err != nil || len(res.Pods) != 1 || res.Pods[0].Name != "web-1" {
		t.Fatalf("pods by workload = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "pods", Namespace: "prod", Selector: "app=multi"})
	if err != nil || len(res.Pods) != 2 {
		t.Fatalf("pods by selector = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "pods", Namespace: "prod"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("pods without selector = %v", err)
	}

	// logs: direct pod, multi-pod selector, and no matches.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "logs", Namespace: "prod", Pod: "web"})
	if err != nil || !strings.Contains(res.Logs, "[REDACTED]") || strings.Contains(res.Logs, "ops-secret") {
		t.Fatalf("logs pod = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "logs", Namespace: "prod", Selector: "app=multi"})
	if err != nil || len(res.PodLogs) != 2 || strings.Contains(res.PodLogs[0].Text, "ops-secret") || res.Logs != "" {
		t.Fatalf("logs selector = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "logs", Namespace: "prod", Selector: "tier=api"})
	if errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("logs no match = %+v, %v", res, err)
	}

	// exec: empty command rejected, normal command redacted.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "exec", Namespace: "prod", Pod: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("exec empty = %v", err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "exec", Namespace: "prod", Pod: "web", Command: []string{"echo", "hi"}})
	if err != nil || res.Exec == nil || strings.Contains(res.Exec.Stdout, "ops-secret") || !strings.Contains(res.Exec.Stdout, "hi") {
		t.Fatalf("exec = %+v, %v", res, err)
	}
}

func TestCoverageClusterDiagnoseInspectTrace(t *testing.T) {
	a, _ := openClusterCoverageApp(t)
	ctx := context.Background()
	cl := a.Cluster()
	human := coverageHuman()

	res, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "diagnose", Namespace: "prod", Pod: "web"})
	if err != nil || res.Diagnosis == nil || res.Diagnosis.Pod != "web" || len(res.Diagnosis.Logs) == 0 {
		t.Fatalf("diagnose = %+v, %v", res, err)
	}
	data, _ := jsonMarshal(res)
	if strings.Contains(data, "ops-secret") {
		t.Fatalf("diagnose leaked secret: %s", data)
	}

	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "inspect", Namespace: "prod"})
	if err != nil || res.Inspection == nil || len(res.Inspection.Items) == 0 || res.Inspection.Namespace != "prod" {
		t.Fatalf("inspect = %+v, %v", res, err)
	}
	if strings.Contains(res.Inspection.GeneratedAt, "") == false || res.Inspection.GeneratedAt == "" {
		t.Fatalf("inspect generated_at missing")
	}

	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "trace", Namespace: "prod", Ingress: "ing", Service: "svc"})
	if err != nil || res.Trace == nil || res.Trace.Ingress != "ing" || len(res.Trace.Nodes) == 0 || len(res.Trace.Chain) == 0 {
		t.Fatalf("trace = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "trace", Namespace: "prod"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("trace without names = %v", err)
	}
}

func TestCoverageClusterConfigMapAndSecrets(t *testing.T) {
	a, _ := openClusterCoverageApp(t)
	ctx := context.Background()
	cl := a.Cluster()
	human := coverageHuman()
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}

	// list + redaction in list
	res, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.list", Namespace: "prod"})
	if err != nil || len(res.ConfigMaps) == 0 || res.ConfigMaps[0].Data["TOKEN"] != "[REDACTED]" {
		t.Fatalf("configmap.list = %+v, %v", res, err)
	}
	// get
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.get", Namespace: "prod", Name: "cm"})
	if err != nil || len(res.ConfigMaps) != 1 || res.ConfigMaps[0].Data["APP_ENV"] != "prod" {
		t.Fatalf("configmap.get = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.get", Namespace: "prod", Name: "missing"})
	if err != nil || len(res.ConfigMaps) != 0 {
		t.Fatalf("configmap missing = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "cm", Data: map[string]string{"NEW_KEY": "v2"}}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent edit = %v", err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "cm", Data: map[string]string{"APP_ENV": "prod", "NEW_KEY": "v2"}, ExpectedResourceVersion: "4"})
	if err != nil || len(res.ConfigMaps) != 1 || res.ConfigMaps[0].Data["NEW_KEY"] != "v2" {
		t.Fatalf("configmap.edit = %+v, %v", res, err)
	}
	// A second pending request with a distinct subject is queued and still requires approval.
	if _, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "other", Data: map[string]string{"K": "v"}, ApprovalID: ""}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent edit without approval = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: ""}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("edit without name = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.edit", Namespace: "prod", Name: "missing", Data: map[string]string{"K": "v"}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("edit missing = %v", err)
	}

	// history + rollback save and replay snapshots.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.history", Namespace: "prod", Name: "cm"})
	if err != nil || len(res.ConfigMaps) == 0 {
		t.Fatalf("configmap.history = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.rollback", Namespace: "prod", Name: "cm", Revision: 1})
	if err != nil || len(res.ConfigMaps) != 1 {
		t.Fatalf("configmap.rollback = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.history", Namespace: "prod", Name: "none"}); err != nil {
		t.Fatalf("empty history should be empty not error: %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.rollback", Namespace: "prod", Name: "none"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("rollback without history = %v", err)
	}

	// compare checks both the missing-argument and diff paths.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.compare", Namespace: "prod", Name: "cm"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("compare without target = %v", err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.compare", Namespace: "prod", Name: "cm", CompareTo: "other"})
	if err != nil || res.ConfigMapDiff == nil || res.ConfigMapDiff.Equal {
		t.Fatalf("compare = %+v, %v", res, err)
	}
	// references scans workloads and pods.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.references", Namespace: "prod", Name: "cm"})
	if err != nil || len(res.ConfigMapRefs) == 0 {
		t.Fatalf("references = %+v, %v", res, err)
	}

	// secrets metadata never returns data; unknown names are empty.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "secret.metadata", Namespace: "prod", Name: "db"})
	if err != nil || len(res.Secrets) != 1 || len(res.Secrets[0].Keys) != 1 {
		t.Fatalf("secret.metadata = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "secret.metadata", Namespace: "prod", Name: "missing"})
	if err != nil || len(res.Secrets) != 0 {
		t.Fatalf("secret.metadata missing = %+v, %v", res, err)
	}

	// Unknown configmap action is rejected.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "configmap.ghost"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("configmap.ghost = %v", err)
	}
}

func TestCoverageClusterWriteOperations(t *testing.T) {
	a, state := openClusterCoverageApp(t)
	ctx := context.Background()
	cl := a.Cluster()
	human := coverageHuman()

	// apply without dry-run runs CheckWorkloads for deployment documents.
	manifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n  namespace: prod\n"
	res, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "apply", Namespace: "prod", Manifests: manifest})
	if err != nil || res.Apply == nil || !strings.Contains(res.Text, "applied") || len(res.Checks) != 1 || !res.Checks[0].Available {
		t.Fatalf("apply = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "apply", Namespace: "prod", Manifests: manifest, DryRun: "client", ServerSide: true, Force: true, FieldManager: "ops"})
	if err != nil || res.Apply == nil {
		t.Fatalf("apply dry-run = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "apply", Namespace: "prod", Manifests: ""}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("apply empty = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "apply", Namespace: "prod", Manifests: "not: [valid"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("apply invalid yaml = %v", err)
	}

	// diff clean, then diff with changes (exit 1).
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "diff", Namespace: "prod", Manifests: manifest})
	if err != nil || res.HasDiff {
		t.Fatalf("diff clean = %+v, %v", res, err)
	}
	if err := os.WriteFile(filepath.Join(state, "diff"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "diff", Namespace: "prod", Manifests: manifest})
	if err != nil || !res.HasDiff || !strings.Contains(res.Text, "+++") {
		t.Fatalf("diff changed = %+v, %v", res, err)
	}

	// patch / scale / restart / rollout.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "patch", Namespace: "prod", Kind: "deployment", Name: "web", Patch: `{"spec":{"replicas":3}}`, PatchType: "merge"})
	if err != nil || !strings.Contains(res.Text, "patched") {
		t.Fatalf("patch = %+v, %v", res, err)
	}
	replicas := 3
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "scale", Namespace: "prod", Kind: "deployment", Name: "web", Replicas: &replicas})
	if err != nil || !strings.Contains(res.Text, "scaled") {
		t.Fatalf("scale = %+v, %v", res, err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "scale", Namespace: "prod", Kind: "deployment", Name: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("scale missing replicas = %v", err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "restart", Namespace: "prod", Kind: "deployment", Name: "web"})
	if err != nil || !strings.Contains(res.Text, "restarted") {
		t.Fatalf("restart = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "rollout.status", Namespace: "prod", Kind: "deployment", Name: "web", TimeoutSeconds: 5})
	if err != nil || !strings.Contains(res.Text, "rolled out") {
		t.Fatalf("rollout.status = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "rollout.history", Namespace: "prod", Kind: "deployment", Name: "web", Revision: 2})
	if err != nil || !strings.Contains(res.Text, "REVISION") {
		t.Fatalf("rollout.history = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "rollout.undo", Namespace: "prod", Kind: "deployment", Name: "web", Revision: 1})
	if err != nil || !strings.Contains(res.Text, "rolled back") {
		t.Fatalf("rollout.undo = %+v, %v", res, err)
	}

	// delete option validation and flags.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "delete", Namespace: "prod", Kind: "pod"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("delete without target = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "delete"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("delete without kind = %v", err)
	}
	grace := int64(0)
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "delete", Namespace: "prod", Kind: "pod", Name: "web", Force: true, GracePeriod: &grace, Cascade: "background", DryRun: "client"})
	if err != nil || !strings.Contains(res.Text, "deleted") {
		t.Fatalf("delete = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "delete", Namespace: "prod", Kind: "pod", All: true, Selector: "app=web"})
	if err != nil || !strings.Contains(res.Text, "deleted") {
		t.Fatalf("delete all = %+v, %v", res, err)
	}

	// wait with default condition and with explicit condition/timeout.
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "wait", Namespace: "prod", Kind: "deployment", Name: "web", TimeoutSeconds: 5})
	if err != nil || !strings.Contains(res.Text, "condition met") {
		t.Fatalf("wait = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "wait", Namespace: "prod", Kind: "deployment", Name: "web", Condition: "condition=Available"})
	if err != nil || !strings.Contains(res.Text, "condition met") {
		t.Fatalf("wait explicit = %+v, %v", res, err)
	}

	// permission denied for an agent write without approval.
	agent := policy.ClientInfo{Kind: "mcp", Name: "agent-a"}
	if _, err := cl.Execute(ctx, agent, wire.ClusterRequest{Action: "patch", Namespace: "prod", Kind: "deployment", Name: "web", Patch: `{"spec":{}}`}); errcode.Code(err) != errcode.CodeApprovalRequired {
		t.Fatalf("agent patch without approval = %v", err)
	}
}

func TestCoverageClusterHelmAndKustomize(t *testing.T) {
	a, _ := openClusterCoverageApp(t)
	ctx := context.Background()
	cl := a.Cluster()
	human := coverageHuman()

	// Helm validation branches.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.template", Chart: "./chart"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("template without release = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.install", Release: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("install without chart = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.upgrade", Release: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("upgrade without chart = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.uninstall"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("uninstall without release = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.ghost", Release: "web"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown helm action = %v", err)
	}

	res, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.list", Namespace: "prod", AllNamespaces: true})
	if err != nil || len(res.HelmReleases) != 1 || res.HelmReleases[0].Name != "web" {
		t.Fatalf("helm.list = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.status", Namespace: "prod", Release: "web"})
	if err != nil || !strings.Contains(res.Text, "NAME") {
		t.Fatalf("helm.status = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.values", Namespace: "prod", Release: "web", AllValues: true, Revision: 2})
	if err != nil || !strings.Contains(res.Text, "replicaCount") {
		t.Fatalf("helm.values = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.history", Namespace: "prod", Release: "web"})
	if err != nil || !strings.Contains(res.Text, "superseded") {
		t.Fatalf("helm.history = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.rollback", Namespace: "prod", Release: "web", Revision: 1, Wait: true, DryRun: "client", TimeoutSeconds: 5})
	if err != nil || !strings.Contains(res.Text, "release ok") {
		t.Fatalf("helm.rollback = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.uninstall", Namespace: "prod", Release: "web", KeepHistory: true})
	if err != nil || !strings.Contains(res.Text, "release ok") {
		t.Fatalf("helm.uninstall = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.template", Namespace: "prod", Release: "web", Chart: "./chart", Values: "replicaCount: 1", CreateNamespace: true, Wait: true, Atomic: true, Offline: true, ChartVersion: "0.1.0", TimeoutSeconds: 5})
	if err != nil || !strings.Contains(res.Text, "metadata") {
		t.Fatalf("helm.template = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "helm.upgrade", Namespace: "prod", Release: "web", Chart: "./chart"})
	if err != nil || !strings.Contains(res.Text, "release ok") {
		t.Fatalf("helm.upgrade = %+v, %v", res, err)
	}

	// Kustomize validation and operations.
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "kustomize.build"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("kustomize without dir = %v", err)
	}
	if _, err := cl.Execute(ctx, human, wire.ClusterRequest{Action: "kustomize.ghost", Dir: "./overlay"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("kustomize ghost = %v", err)
	}
	manifest := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n  namespace: prod\n"
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "kustomize.build", Dir: "./overlay", LoadRestrictorNone: true, EnableHelm: true})
	if err != nil || !strings.Contains(res.Text, "kind: Deployment") {
		t.Fatalf("kustomize.build = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "kustomize.diff", Dir: "./overlay"})
	if err != nil || res.HasDiff {
		t.Fatalf("kustomize.diff = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, human, wire.ClusterRequest{Action: "kustomize.apply", Dir: "./overlay"})
	if err != nil || res.Apply == nil || len(res.Checks) != 1 {
		t.Fatalf("kustomize.apply = %+v, %v", res, err)
	}
	_ = manifest
}
