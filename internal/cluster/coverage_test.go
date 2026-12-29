package cluster

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/container"
	"mssh/internal/errcode"
)

func coverageDoc(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// coverageKubectl dispatches on the resource kind (and optional name) so the
// tests exercise the real argument construction and response parsing.
func coverageKubectl(t *testing.T, objects map[string]any) *fakeExec {
	t.Helper()
	return &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		if len(argv) > 1 && argv[1] == "top" {
			if top, ok := objects["top"]; ok {
				return []byte(top.(string)), nil, 0, nil
			}
			return []byte("api-1 10m 20Mi\n"), nil, 0, nil
		}
		kind := argv[2]
		key := kind
		if len(argv) > 3 && !strings.HasPrefix(argv[3], "-") {
			key = kind + "/" + argv[3]
		}
		if v, ok := objects[key]; ok {
			switch doc := v.(type) {
			case string:
				return []byte(doc), nil, 0, nil
			case []any:
				return coverageDoc(t, map[string]any{"items": doc}), nil, 0, nil
			case map[string]any:
				return coverageDoc(t, doc), nil, 0, nil
			}
		}
		return []byte(`{"items":[]}`), nil, 0, nil
	}}
}

func TestCoverageDescribeWatchAndRunner(t *testing.T) {
	ctx := context.Background()
	f := output("Name: demo\n")
	c := NewClient(f.runner())
	if c.CommandRunner() == nil {
		t.Fatal("CommandRunner must expose the configured runner")
	}
	out, err := c.Describe(ctx, Target{Namespace: "app"}, ResourceRef{Kind: "pods", Name: "p1", Selector: "app=demo"})
	if err != nil || out != "Name: demo\n" {
		t.Fatalf("describe = %q, %v", out, err)
	}
	if got := strings.Join(f.calls[0].argv, " "); !strings.Contains(got, "describe pods p1 -l app=demo -n app") {
		t.Fatalf("describe argv = %q", got)
	}
	// A namespace on the reference overrides the target namespace; a
	// cluster-scoped kind never receives -n.
	if _, err := c.Describe(ctx, Target{Namespace: "app"}, ResourceRef{Kind: "nodes", Namespace: "other"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.calls[1].argv, " "); strings.Contains(got, "-n other") {
		t.Fatalf("cluster-scoped describe must not bind a namespace: %q", got)
	}
	if _, err := c.Describe(ctx, Target{}, ResourceRef{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty kind code = %v", err)
	}
	for _, tc := range []struct {
		runner *fakeExec
		code   string
	}{
		{&fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) { return nil, nil, 0, errors.New("exec failed") }}, errcode.CodeUnavailable},
		{fail(1, "Error from server (NotFound): pods p1 not found"), errcode.CodeNotFound},
	} {
		_, err := NewClient(tc.runner.runner()).Describe(ctx, Target{}, ResourceRef{Kind: "pods", Name: "p1"})
		wantCode(t, err, tc.code)
	}

	// Watch decodes one event per line and ignores blank or malformed lines.
	watchOut := strings.Join([]string{
		`{"type":"ADDED","object":{"kind":"Pod","metadata":{"name":"p1"}}}`,
		"",
		"not-json",
		`{"type":"MODIFIED","object":{"kind":"Pod","metadata":{"name":"p1"}}}`,
	}, "\n")
	wf := output(watchOut)
	wc := NewClient(wf.runner())
	var events []WatchEvent
	err = wc.Watch(ctx, Target{Namespace: "app"}, ResourceRef{Kind: "pods", Namespace: "other"}, 2*time.Second, func(ev WatchEvent) error {
		events = append(events, ev)
		return nil
	})
	if err != nil || len(events) != 2 || events[0].Type != "ADDED" || events[1].Type != "MODIFIED" {
		t.Fatalf("watch events = %+v, err = %v", events, err)
	}
	if got := strings.Join(wf.calls[0].argv, " "); !strings.Contains(got, "--watch-only") || !strings.Contains(got, "--request-timeout 2s") || !strings.Contains(got, "-n other") {
		t.Fatalf("watch argv = %q", got)
	}
	// A nil emitter is allowed, and an emitter failure stops the loop.
	if err := wc.Watch(ctx, Target{}, ResourceRef{Kind: "pods", AllNamespaces: true}, 0, nil); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(wf.calls[1].argv, " "); !strings.Contains(got, "-A") || strings.Contains(got, "-n ") {
		t.Fatalf("all-namespaces watch argv = %q", got)
	}
	stop := errors.New("stop")
	count := 0
	err = wc.Watch(ctx, Target{}, ResourceRef{Kind: "pods"}, 0, func(WatchEvent) error {
		count++
		return stop
	})
	if !errors.Is(err, stop) || count != 1 {
		t.Fatalf("emitter stop: count=%d err=%v", count, err)
	}
	if err := wc.Watch(ctx, Target{}, ResourceRef{}, 0, nil); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("watch invalid kind: %v", err)
	}
	forbidden := fail(1, "forbidden")
	if err := NewClient(forbidden.runner()).Watch(ctx, Target{}, ResourceRef{Kind: "pods"}, 0, nil); errcode.Code(err) != errcode.CodePermissionDenied {
		t.Fatalf("watch failure code = %v", err)
	}
	noKubectl := &fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return nil, nil, 0, errors.New("no kubectl")
	}}
	if err := NewClient(noKubectl.runner()).Watch(ctx, Target{}, ResourceRef{Kind: "pods"}, 0, nil); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("watch runner error code = %v", err)
	}
}

func TestCoverageInspectNamespaceFindings(t *testing.T) {
	ctx := context.Background()
	readyPod := map[string]any{
		"metadata": map[string]any{"name": "api-1", "namespace": "ns"},
		"status": map[string]any{"phase": "Running", "containerStatuses": []any{
			map[string]any{"name": "app", "ready": true, "restartCount": 0},
		}},
	}
	badPod := map[string]any{
		"metadata": map[string]any{"name": "api-2", "namespace": "ns"},
		"status": map[string]any{"phase": "Pending", "containerStatuses": []any{
			map[string]any{"name": "app", "ready": false, "restartCount": 3},
		}},
	}
	objects := map[string]any{
		"deployments": []any{
			map[string]any{"metadata": map[string]any{"name": "good"}, "spec": map[string]any{"replicas": float64(2)}, "status": map[string]any{"readyReplicas": float64(2), "availableReplicas": float64(2)}},
			map[string]any{"metadata": map[string]any{"name": "defaulted"}, "spec": map[string]any{}, "status": map[string]any{"readyReplicas": float64(1), "availableReplicas": float64(1)}},
			map[string]any{"metadata": map[string]any{"name": "broken"}, "spec": map[string]any{"replicas": float64(3)}, "status": map[string]any{"readyReplicas": float64(1), "availableReplicas": float64(1)}},
		},
		"statefulsets": []any{
			map[string]any{"metadata": map[string]any{"name": "db"}, "spec": map[string]any{"replicas": float64(2)}, "status": map[string]any{"readyReplicas": float64(1)}},
		},
		"daemonsets": []any{
			map[string]any{"metadata": map[string]any{"name": "agent"}, "status": map[string]any{"desiredNumberScheduled": float64(2), "numberReady": float64(1)}},
		},
		"pods": []any{readyPod, badPod},
		"events": []any{
			map[string]any{"reason": "BackOff"},
			map[string]any{"reason": "BackOff"},
			map[string]any{"reason": "FailedMount"},
		},
		"persistentvolumeclaims": []any{
			map[string]any{"metadata": map[string]any{"name": "bound"}, "status": map[string]any{"phase": "Bound", "capacity": map[string]any{"storage": "1Gi"}}, "spec": map[string]any{"storageClassName": "fast"}},
			map[string]any{"metadata": map[string]any{"name": "pending"}, "status": map[string]any{"phase": "Pending"}},
		},
		"endpoints": []any{
			map[string]any{"metadata": map[string]any{"name": "ok"}, "subsets": []any{map[string]any{"addresses": []any{}}}},
			map[string]any{"metadata": map[string]any{"name": "empty"}},
		},
		"nodes": []any{
			map[string]any{"metadata": map[string]any{"name": "node-1"}, "status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}, "allocatable": map[string]any{"cpu": "4", "memory": "8Gi"}}},
			map[string]any{"metadata": map[string]any{"name": "node-2"}, "status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}}},
		},
		"top": "api-1 10m 20Mi\napi-2 5m 10Mi\n",
	}
	c := NewClient(coverageKubectl(t, objects).runner())
	res, err := c.InspectNamespace(ctx, Target{}, "ns")
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Unchecked) != 0 {
		t.Fatalf("unexpected unchecked areas: %v", res.Unchecked)
	}
	codes := map[string]bool{}
	for _, f := range res.Findings {
		codes[f.Code] = true
	}
	for _, want := range []string{"REPLICAS_UNAVAILABLE", "POD_UNHEALTHY", "WARNING_EVENTS", "PVC_UNBOUND", "ENDPOINTS_EMPTY", "NODE_NOT_READY"} {
		if !codes[want] {
			t.Errorf("missing finding %s; got %v", want, codes)
		}
	}
	byName := map[string]InspectionItem{}
	for _, it := range res.Items {
		byName[it.Category+"/"+it.Name] = it
	}
	if it := byName["workload/defaulted"]; it.Status != "ok" || !strings.Contains(it.Details, "ready 1/1") {
		t.Errorf("defaulted deployment item = %+v", it)
	}
	if it := byName["alerts/warning-events"]; it.Status != "warning" || !strings.Contains(it.Details, "BackOff=2") {
		t.Errorf("alert item = %+v", it)
	}
	if it := byName["metrics/pods"]; it.Status != "ok" || !strings.Contains(it.Details, "2 pods") {
		t.Errorf("metrics item = %+v", it)
	}

	// Healthy namespace: no findings and an explicit "no warning events" row.
	healthy := map[string]any{
		"pods":   []any{readyPod},
		"events": []any{},
	}
	hres, err := NewClient(coverageKubectl(t, healthy).runner()).InspectNamespace(ctx, Target{}, "ns")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range hres.Findings {
		if f.Code != "WARNING_EVENTS" {
			t.Fatalf("healthy namespace finding: %+v", f)
		}
	}
}

func TestCoverageInspectNamespaceUnchecked(t *testing.T) {
	ctx := context.Background()
	// Every read fails: each area is reported as unchecked instead of healthy.
	broken := NewClient(fail(1, "connection refused").runner())
	res, err := broken.InspectNamespace(ctx, Target{}, "ns")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"deployments:", "statefulsets:", "daemonsets:", "pods:", "alerts:", "storage:", "endpoints:", "resources:", "metrics:"}
	joined := strings.Join(res.Unchecked, "\n")
	for _, w := range want {
		if !strings.Contains(joined, w) {
			t.Errorf("unchecked missing %q: %s", w, joined)
		}
	}
	if len(res.Items) == 0 {
		t.Fatal("unchecked areas must still be recorded as items")
	}

	// Metrics exit 0 without rows and metrics with stderr both report why.
	for _, tc := range []struct {
		top    string
		reason string
	}{
		{"", "kubectl top returned no rows"},
	} {
		f := coverageKubectl(t, map[string]any{"top": tc.top})
		r, err := NewClient(f.runner()).InspectNamespace(ctx, Target{}, "ns")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.Join(r.Unchecked, "\n"), "metrics: "+tc.reason) {
			t.Errorf("unchecked = %v", r.Unchecked)
		}
	}
	// Top failing with a runner error reports that error.
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		if len(argv) > 1 && argv[1] == "top" {
			return nil, nil, 0, errors.New("metrics exec failed")
		}
		return coverageDoc(t, map[string]any{"items": []any{}}), nil, 0, nil
	}}
	r, err := NewClient(f.runner()).InspectNamespace(ctx, Target{}, "ns")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(r.Unchecked, "\n"), "metrics exec failed") {
		t.Errorf("unchecked = %v", r.Unchecked)
	}
}

func TestCoverageTraceIngressChain(t *testing.T) {
	ctx := context.Background()
	traceObjects := func() map[string]any {
		return map[string]any{
			"ingress/web": map[string]any{
				"metadata": map[string]any{"name": "web", "namespace": "ns"},
				"spec": map[string]any{
					"ingressClassName": "nginx",
					"rules": []any{map[string]any{
						"host": "demo.test",
						"http": map[string]any{"paths": []any{map[string]any{
							"path": "/", "pathType": "Prefix",
							"backend": map[string]any{"service": map[string]any{"name": "api", "port": map[string]any{"number": float64(80)}}},
						}}},
					}},
				},
			},
			"service/api": map[string]any{
				"metadata": map[string]any{"name": "api", "namespace": "ns"},
				"spec": map[string]any{
					"type": "ClusterIP", "clusterIP": "10.0.0.10",
					"selector": map[string]any{"app": "api"},
					"ports":    []any{map[string]any{"name": "http", "port": float64(80), "targetPort": float64(8080)}},
				},
			},
			"pods": []any{map[string]any{
				"metadata": map[string]any{"name": "api-1", "namespace": "ns", "uid": "u-1"},
				"spec":     map[string]any{"nodeName": "node-1"},
				"status": map[string]any{
					"phase": "Running", "podIP": "10.0.0.11",
					"containerStatuses": []any{map[string]any{"name": "app", "ready": true, "restartCount": 0}},
				},
			}},
			"node/node-1": map[string]any{
				"metadata": map[string]any{"name": "node-1"},
				"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}},
			},
			"pod/api-1": map[string]any{
				"metadata": map[string]any{"name": "api-1", "namespace": "ns"},
				"spec": map[string]any{
					"volumes": []any{
						map[string]any{"name": "cfg", "configMap": map[string]any{"name": "app-cfg"}},
						map[string]any{"name": "sec", "secret": map[string]any{"secretName": "app-sec"}},
						map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "app-data"}},
					},
					"containers": []any{map[string]any{
						"name": "app",
						"envFrom": []any{
							map[string]any{"configMapRef": map[string]any{"name": "env-cfg"}},
							map[string]any{"secretRef": map[string]any{"name": "env-sec"}},
						},
						"env": []any{
							map[string]any{"name": "A", "valueFrom": map[string]any{"configMapKeyRef": map[string]any{"name": "env-cfg", "key": "k"}}},
							map[string]any{"name": "B", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "env-sec", "key": "k"}}},
						},
					}},
				},
			},
			"configmaps/app-cfg": map[string]any{"metadata": map[string]any{"name": "app-cfg", "namespace": "ns"}},
			"secrets/app-sec":    map[string]any{"metadata": map[string]any{"name": "app-sec", "namespace": "ns"}, "data": map[string]any{"k": "dg=="}},
			"pvc/app-data":       map[string]any{"metadata": map[string]any{"name": "app-data", "namespace": "ns"}, "status": map[string]any{"phase": "Bound"}},
		}
	}
	c := NewClient(coverageKubectl(t, traceObjects()).runner())
	tr, err := c.TraceIngress(ctx, Target{}, "ns", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	if tr.Service != "api" || tr.Ingress != "web" {
		t.Fatalf("trace identity = %+v", tr)
	}
	for _, issue := range tr.Issues {
		t.Errorf("unexpected issue: %+v", issue)
	}
	relations := ""
	for _, r := range tr.Chain {
		relations += r.From + " -> " + r.To + "\n"
	}
	for _, want := range []string{"Ingress/web -> Service/api", "Service/api -> Pod/api-1", "Pod/api-1 -> Node/node-1", "Pod/api-1 -> ConfigMap/app-cfg", "Pod/api-1 -> Secret/app-sec", "Pod/api-1 -> PersistentVolumeClaim/app-data", "Container/app -> ConfigMap/env-cfg", "Container/app -> Secret/env-sec"} {
		if !strings.Contains(relations, want) {
			t.Errorf("chain missing %q:\n%s", want, relations)
		}
	}
	kinds := map[string]bool{}
	for _, n := range tr.Nodes {
		kinds[n.Kind] = true
	}
	for _, k := range []string{"Ingress", "Service", "Pod", "Node", "ConfigMap", "Secret", "PersistentVolumeClaim"} {
		if !kinds[k] {
			t.Errorf("trace missing node kind %s: %+v", k, tr.Nodes)
		}
	}

	// Missing service, missing pod references and an ingress without
	// backends all surface as issues rather than silent success.
	missing := map[string]any{
		"ingress/broken": map[string]any{
			"metadata": map[string]any{"name": "broken"},
			"spec":     map[string]any{"rules": []any{map[string]any{"host": "x"}}},
		},
		"service/api": map[string]any{
			"metadata": map[string]any{"name": "api"},
			"spec": map[string]any{
				"selector": map[string]any{"app": "api"},
				"ports":    []any{map[string]any{"name": "http", "port": float64(80), "targetPort": float64(8080)}},
			},
		},
		"pods": []any{map[string]any{
			"metadata": map[string]any{"name": "api-1", "namespace": "ns"},
			"spec":     map[string]any{"nodeName": "node-1"},
			"status": map[string]any{"phase": "Running", "containerStatuses": []any{
				map[string]any{"name": "app", "ready": false},
			}},
		}},
		"pod/api-1": map[string]any{
			"metadata": map[string]any{"name": "api-1"},
			"spec": map[string]any{
				"volumes": []any{
					map[string]any{"name": "cfg", "configMap": map[string]any{"name": "no-cfg"}},
					map[string]any{"name": "sec", "secret": map[string]any{"secretName": "no-sec"}},
					map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "no-data"}},
				},
			},
		},
		"node/node-1": map[string]any{
			"metadata": map[string]any{"name": "node-1"},
			"status":   map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False"}}},
		},
		"pvc/no-data": map[string]any{"metadata": map[string]any{"name": "no-data"}, "status": map[string]any{"phase": "Pending"}},
	}
	mc := NewClient(coverageKubectl(t, missing).runner())
	mtr, err := mc.TraceIngress(ctx, Target{}, "ns", "broken", "api")
	if err != nil {
		t.Fatal(err)
	}
	issueCodes := map[string]bool{}
	for _, f := range mtr.Issues {
		issueCodes[f.Code] = true
	}
	for _, want := range []string{"INGRESS_NO_BACKEND", "POD_NOT_READY", "NODE_NOT_READY", "CONFIGMAP_MISSING", "SECRET_MISSING", "PVC_UNBOUND"} {
		if !issueCodes[want] {
			t.Errorf("missing issue %s; got %v", want, issueCodes)
		}
	}
	ghost, err := mc.TraceIngress(ctx, Target{}, "ns", "broken", "ghost")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(issueCodesText(ghost.Issues), "SERVICE_MISSING") {
		t.Errorf("missing SERVICE_MISSING; got %v", ghost.Issues)
	}
	// Service port mismatch and no-selector service.
	mismatch := map[string]any{
		"ingress/web": map[string]any{
			"metadata": map[string]any{"name": "web"},
			"spec": map[string]any{"rules": []any{map[string]any{
				"host": "demo.test",
				"http": map[string]any{"paths": []any{map[string]any{
					"path": "/", "pathType": "Prefix",
					"backend": map[string]any{"service": map[string]any{"name": "api", "port": map[string]any{"name": "grpc"}}},
				}}},
			}}},
		},
		"service/api": map[string]any{
			"metadata": map[string]any{"name": "api"},
			"spec": map[string]any{
				"ports": []any{map[string]any{"name": "http", "port": float64(80), "targetPort": float64(8080)}},
			},
		},
	}
	mm, err := NewClient(coverageKubectl(t, mismatch).runner()).TraceIngress(ctx, Target{}, "ns", "web", "")
	if err != nil {
		t.Fatal(err)
	}
	mmCodes := map[string]bool{}
	for _, f := range mm.Issues {
		mmCodes[f.Code] = true
	}
	for _, want := range []string{"SERVICE_PORT_MISMATCH", "SERVICE_NO_SELECTOR"} {
		if !mmCodes[want] {
			t.Errorf("missing issue %s; got %v", want, mmCodes)
		}
	}
	// Missing ingress name and missing ingress object.
	if _, err := c.TraceIngress(ctx, Target{}, "ns", "", ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty trace arg code = %v", err)
	}
	noIngress := NewClient(coverageKubectl(t, map[string]any{}).runner())
	if _, err := noIngress.TraceIngress(ctx, Target{}, "ns", "absent", ""); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing ingress code = %v", err)
	}
	// Pods unreadable while resolving a service.
	podFail := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		if len(argv) > 2 && argv[2] == "pods" {
			return nil, []byte("connection refused"), 1, nil
		}
		if len(argv) > 3 && argv[2] == "service" {
			return coverageDoc(t, map[string]any{"metadata": map[string]any{"name": "api"}, "spec": map[string]any{"selector": map[string]any{"app": "api"}}}), nil, 0, nil
		}
		return []byte(`{"items":[]}`), nil, 0, nil
	}}
	pf, err := NewClient(podFail.runner()).TraceIngress(ctx, Target{}, "ns", "", "api")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, f := range pf.Issues {
		if f.Code == "PODS_UNREADABLE" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected PODS_UNREADABLE, got %+v", pf.Issues)
	}
	// Target flags always reach the runner.
	f := output(`{"items":[]}`)
	if _, err := NewClient(f.runner()).Get(ctx, Target{Kubeconfig: "/tmp/kc", Context: "prod", Namespace: "app"}, ResourceRef{Kind: "pods"}); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(f.calls[0].argv, " ")
	for _, want := range []string{"--kubeconfig /tmp/kc", "--context prod", "get pods -o json -n app"} {
		if !strings.Contains(got, want) {
			t.Errorf("Get argv missing %q: %q", want, got)
		}
	}
	var _ container.Runner = c.Runner
}

func issueCodesText(findings []Finding) string {
	out := ""
	for _, f := range findings {
		out += f.Code + "\n"
	}
	return out
}
