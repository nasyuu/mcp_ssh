package cluster

import (
	"context"
	"strings"
	"testing"
	"time"

	"mssh/internal/container"
	"mssh/internal/errcode"
)

type recordedCall struct {
	argv  []string
	stdin []byte
}

type fakeExec struct {
	calls []recordedCall
	fn    func(argv []string, stdin []byte) ([]byte, []byte, int, error)
}

func (f *fakeExec) runner() container.RunnerFunc {
	return func(_ context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
		f.calls = append(f.calls, recordedCall{argv: append([]string(nil), argv...), stdin: append([]byte(nil), stdin...)})
		return f.fn(argv, stdin)
	}
}

func output(stdout string) *fakeExec {
	return &fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return []byte(stdout), nil, 0, nil
	}}
}

func fail(code int, stderr string) *fakeExec {
	return &fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return nil, []byte(stderr), code, nil
	}}
}

func callsJoined(f *fakeExec) []string {
	out := make([]string, len(f.calls))
	for i, c := range f.calls {
		out[i] = strings.Join(c.argv, " ")
	}
	return out
}

func wantCallContains(t *testing.T, got []string, want string) {
	t.Helper()
	for _, c := range got {
		if strings.Contains(c, want) {
			return
		}
	}
	t.Fatalf("no call contains %q; calls=%q", want, got)
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if errcode.Code(err) != code {
		t.Fatalf("code = %q, want %q (err=%v)", errcode.Code(err), code, err)
	}
}

func TestTargetFlagsAndKubectlErrors(t *testing.T) {
	tg := Target{Kubeconfig: "/tmp/kube", Context: "prod", Namespace: "app"}
	if got := strings.Join(tg.flags(), " "); got != "--kubeconfig /tmp/kube --context prod" {
		t.Fatalf("flags = %q", got)
	}
	if got := strings.Join(tg.helmFlags(), " "); got != "--kubeconfig /tmp/kube --kube-context prod" {
		t.Fatalf("helmFlags = %q", got)
	}
	if got := tg.namespace("other").Namespace; got != "other" {
		t.Fatalf("namespace override = %q", got)
	}
	if got := tg.namespace("").Namespace; got != "app" {
		t.Fatalf("empty namespace override changed target: %q", got)
	}
	cases := []struct {
		stderr string
		code   string
	}{
		{"Error from server (NotFound): pods x not found", errcode.CodeNotFound},
		{"forbidden: user cannot get pods", errcode.CodePermissionDenied},
		{"error: invalid argument", errcode.CodeInvalidArgument},
		{"connection refused", errcode.CodeUnavailable},
		{"", errcode.CodeUnavailable},
	}
	for _, tc := range cases {
		wantCode(t, kubectlError([]string{"get", "pods"}, 1, []byte(tc.stderr)), tc.code)
	}
}

func TestResourceRefArgs(t *testing.T) {
	if _, err := (ResourceRef{}).args(); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := (ResourceRef{Kind: "-x"}).args(); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := (ResourceRef{Kind: "pod", Name: "-x"}).args(); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	args, err := ResourceRef{Kind: "pods", Name: "web", Namespace: "app", Selector: "a=b", FieldSelector: "status.phase=Running", Limit: 10, Continue: "tok", AllNamespaces: true}.args()
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Join(args, " ")
	want := "get pods web -n app -A -l a=b --field-selector status.phase=Running --limit 10 --continue tok -o json"
	if got != want {
		t.Fatalf("args = %q, want %q", got, want)
	}
	for _, k := range []string{"nodes", "ns", "clusterrole", "storageclass", "crd"} {
		if !isClusterScoped(k) {
			t.Fatalf("%s should be cluster scoped", k)
		}
	}
	if isClusterScoped("pods") {
		t.Fatal("pods should be namespaced")
	}
}

func TestGetListSingleAndErrors(t *testing.T) {
	f := output(`{"kind":"List","metadata":{"resourceVersion":"7","continue":"tok"},"items":[{"metadata":{"name":"a"}}]}`)
	c := NewClient(f.runner())
	res, err := c.Get(context.Background(), Target{Kubeconfig: "/k", Context: "prod", Namespace: "app"}, ResourceRef{Kind: "pods", Selector: "a=b"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 1 || res.ResourceVersion != "7" || res.Continue != "tok" {
		t.Fatalf("res = %+v", res)
	}
	wantCallContains(t, callsJoined(f), "kubectl --kubeconfig /k --context prod get pods -l a=b -o json -n app")

	f2 := output(`{"metadata":{"name":"node-1","resourceVersion":"3"}}`)
	c2 := NewClient(f2.runner())
	res2, err := c2.Get(context.Background(), Target{Namespace: "ignored"}, ResourceRef{Kind: "node", Name: "node-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res2.Items) != 1 || res2.ResourceVersion != "3" {
		t.Fatalf("res2 = %+v", res2)
	}
	if strings.Contains(strings.Join(f2.calls[0].argv, " "), "-n") {
		t.Fatalf("cluster scoped call got namespace: %v", f2.calls[0].argv)
	}

	if _, err := c.Get(context.Background(), Target{}, ResourceRef{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	f3 := &fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return nil, nil, 0, errcode.New(errcode.CodeUnavailable, "no binary")
	}}
	if _, err := NewClient(f3.runner()).Get(context.Background(), Target{}, ResourceRef{Kind: "pods"}); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}
	if _, err := NewClient(fail(1, "forbidden").runner()).Get(context.Background(), Target{}, ResourceRef{Kind: "pods"}); err != nil {
		wantCode(t, err, errcode.CodePermissionDenied)
	}
	if _, err := NewClient(output("not json").runner()).Get(context.Background(), Target{}, ResourceRef{Kind: "pods"}); err != nil {
		wantCode(t, err, errcode.CodeInternal)
	}
}

func TestProbeContextsAndNamespaces(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.HasPrefix(joined, "kubectl --context prod version"):
			return []byte(`{"clientVersion":{"gitVersion":"v1.31.0"},"serverVersion":{"gitVersion":"v1.31.1"}}`), nil, 0, nil
		case strings.HasPrefix(joined, "kubectl --context prod config current-context"):
			return []byte("prod\n"), nil, 0, nil
		case strings.HasPrefix(joined, "kubectl --context prod config get-contexts"):
			return []byte("prod\ndev\n\n"), nil, 0, nil
		case joined == "helm version --short":
			return []byte("v3.15.0"), nil, 0, nil
		case strings.HasPrefix(joined, "kubectl --context prod kustomize --help"):
			return nil, nil, 0, nil
		case strings.HasPrefix(joined, "kubectl --context prod get namespaces"):
			return []byte(`{"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"app"}}]}`), nil, 0, nil
		}
		return nil, []byte("unexpected"), 1, nil
	}}
	c := NewClient(f.runner())
	tg := Target{Context: "prod"}
	p := c.Probe(context.Background(), tg)
	if !p.Available || p.Version != "v1.31.0" || p.Server != "v1.31.1" || p.Context != "prod" || len(p.Contexts) != 2 || !p.Helm || !p.Kustomize || p.DetectedAt == "" {
		t.Fatalf("probe = %+v", p)
	}
	ctxs, err := c.Contexts(context.Background(), tg)
	if err != nil || len(ctxs) != 2 || ctxs[0] != "prod" {
		t.Fatalf("contexts=%v err=%v", ctxs, err)
	}
	nss, err := c.Namespaces(context.Background(), tg)
	if err != nil || len(nss) != 2 || nss[1] != "app" {
		t.Fatalf("namespaces=%v err=%v", nss, err)
	}
	if _, err := c.Contexts(context.Background(), tg); err != nil {
		t.Fatal(err)
	}

	probeErr := (&fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return nil, nil, 0, errcode.New(errcode.CodeUnavailable, "missing")
	}}).runner()
	p2 := NewClient(probeErr).Probe(context.Background(), Target{})
	if p2.Available || p2.Error == "" {
		t.Fatalf("probe error = %+v", p2)
	}
	if _, err := NewClient(fail(1, "forbidden").runner()).Contexts(context.Background(), Target{}); err != nil {
		wantCode(t, err, errcode.CodePermissionDenied)
	}
}

const podJSON = `{"metadata":{"name":"web-1","namespace":"app","uid":"u1","labels":{"app":"web"}},"spec":{"nodeName":"n1","containers":[{"name":"app"},{"name":"sidecar"}],"initContainers":[{"name":"init"}]},"status":{"phase":"Running","podIP":"10.1.0.2","containerStatuses":[{"name":"app","restartCount":2,"ready":true},{"name":"sidecar","restartCount":0,"ready":false}]}}`

func TestPodsResolveAndSinglePod(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "get pod web-1"):
			return []byte(podJSON), nil, 0, nil
		case strings.Contains(joined, "get deployment web"):
			return []byte(`{"spec":{"selector":{"matchLabels":{"app":"web"}}}}`), nil, 0, nil
		case strings.Contains(joined, "get service web"):
			return []byte(`{"spec":{"selector":{"app":"web"}}}`), nil, 0, nil
		case strings.Contains(joined, "get service headless"):
			return []byte(`{"spec":{}}`), nil, 0, nil
		case strings.Contains(joined, "get pods") && strings.Contains(joined, "app=web"):
			return []byte(`{"items":[` + podJSON + `]}`), nil, 0, nil
		}
		return nil, []byte("unexpected: " + joined), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	pods, err := c.ResolvePods(ctx, Target{Namespace: "app"}, PodSelector{Pod: "web-1"})
	if err != nil || len(pods) != 1 {
		t.Fatalf("pods=%v err=%v", pods, err)
	}
	p := pods[0]
	if p.Name != "web-1" || p.Namespace != "app" || p.Node != "n1" || p.UID != "u1" || p.Phase != "Running" || p.PodIP != "10.1.0.2" || p.RestartCount != 2 || p.Ready || len(p.Containers) != 2 || len(p.Init) != 1 || p.Labels["app"] != "web" {
		t.Fatalf("pod = %+v", p)
	}
	byWorkload, err := c.ResolvePods(ctx, Target{}, PodSelector{Namespace: "app", WorkloadKind: "deployment", WorkloadName: "web"})
	if err != nil || len(byWorkload) != 1 {
		t.Fatalf("workload pods=%v err=%v", byWorkload, err)
	}
	byService, err := c.ResolvePods(ctx, Target{}, PodSelector{Namespace: "app", Service: "web"})
	if err != nil || len(byService) != 1 {
		t.Fatalf("service pods=%v err=%v", byService, err)
	}
	bySelector, err := c.ResolvePods(ctx, Target{}, PodSelector{Namespace: "app", Selector: "app=web"})
	if err != nil || len(bySelector) != 1 {
		t.Fatalf("selector pods=%v err=%v", bySelector, err)
	}
	if _, err := c.ResolvePods(ctx, Target{}, PodSelector{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.ResolvePods(ctx, Target{}, PodSelector{Namespace: "app", Service: "headless"}); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}

	if _, err := SinglePod(nil); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	if got, err := SinglePod([]PodRef{{Name: "a", Namespace: "ns"}}); err != nil || got.Name != "a" {
		t.Fatalf("single = %+v err=%v", got, err)
	}
	_, err = SinglePod([]PodRef{{Name: "a", Namespace: "ns"}, {Name: "b", Namespace: "ns"}})
	wantCode(t, err, errcode.CodeInvalidArgument)
}

func TestLogsExecAndLogsForPods(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "get pod web-1"):
			return []byte(podJSON), nil, 0, nil
		case strings.Contains(joined, "logs web-1") && strings.Contains(joined, "--previous"):
			return []byte("prev"), nil, 0, nil
		case strings.Contains(joined, "logs web-1") && strings.Contains(joined, "bad"):
			return nil, []byte("boom"), 1, nil
		case strings.Contains(joined, "logs web-1"):
			return []byte("0123456789"), nil, 0, nil
		case strings.Contains(joined, "logs other") && strings.Contains(joined, "bad"):
			return nil, []byte("boom"), 1, nil
		case strings.Contains(joined, "logs other"):
			return []byte("ok"), nil, 0, nil
		case strings.Contains(joined, "exec web-1"):
			return []byte("out"), []byte("err"), 2, nil
		case strings.Contains(joined, "exec shellless"):
			return nil, []byte("OCI runtime exec failed: executable file not found in $PATH"), 127, nil
		}
		return nil, []byte("unexpected"), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	if _, err := c.Logs(ctx, Target{}, "app", "", LogsOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Logs(ctx, Target{}, "app", "web-1", LogsOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	text, err := c.Logs(ctx, Target{Namespace: "app"}, "", "web-1", LogsOptions{Container: "app", Tail: 5, Since: "1m", Timestamps: true, Previous: true, MaxBytes: 4})
	if err != nil || text != "prev" {
		t.Fatalf("logs text=%q err=%v", text, err)
	}
	all, err := c.Logs(ctx, Target{}, "app", "web-1", LogsOptions{AllContainers: true, Container: "app", MaxBytes: 4})
	if err != nil || all != "6789" {
		t.Fatalf("all=%q err=%v", all, err)
	}
	wantCallContains(t, callsJoined(f), "logs web-1 -n app -c app --previous --tail 5 --timestamps --since 1m")
	wantCallContains(t, callsJoined(f), "--all-containers=true --prefix")
	if _, err := c.Logs(ctx, Target{}, "app", "bad", LogsOptions{Container: "app"}); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}

	results := c.LogsForPods(ctx, Target{}, []PodRef{{Name: "web-1", Namespace: "app", UID: "u", RestartCount: 1}, {Name: "bad", Namespace: "app"}}, LogsOptions{Container: "app", Previous: true})
	if len(results) != 2 || results[0].Text != "prev" || results[1].Error == "" || results[1].Pod != "bad" || results[0].Container != "app" || !results[0].Previous {
		t.Fatalf("results = %+v", results)
	}

	if _, err := c.Exec(ctx, Target{}, "app", "", []string{"id"}, ExecOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Exec(ctx, Target{}, "app", "web-1", []string{"id"}, ExecOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	res, err := c.Exec(ctx, Target{Namespace: "app"}, "", "web-1", []string{"sh", "-c", "id"}, ExecOptions{Container: "app", User: "root", Stdin: []byte("in"), Interactive: true, TTY: true})
	if err != nil || res.ExitCode != 2 || res.Stdout != "out" || res.Stderr != "err" {
		t.Fatalf("exec = %+v err=%v", res, err)
	}
	wantCallContains(t, callsJoined(f), "exec web-1 -n app -c app --as root -i -t -- sh -c id")
	shellless := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		if strings.Contains(strings.Join(argv, " "), "get pod shellless") {
			return []byte(`{"metadata":{"name":"shellless","namespace":"app"},"spec":{"containers":[{"name":"app"}]}}`), nil, 0, nil
		}
		return nil, []byte("executable file not found"), 127, nil
	}}
	if _, err := NewClient(shellless.runner()).Exec(ctx, Target{}, "app", "shellless", []string{"/bin/sh"}, ExecOptions{}); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}
}

func TestPodVolumeMountsAndErrors(t *testing.T) {
	pod := `{"items":[{"metadata":{"name":"web-1","namespace":"app"},"spec":{"containers":[{"name":"app","volumeMounts":[{"name":"ro","mountPath":"/var/ro","readOnly":true},{"name":"rw","mountPath":"/var/rw"}]},{"name":"side"}]}}]}`
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "get pod web-1"):
			return []byte(pod), nil, 0, nil
		case strings.Contains(joined, "get pod empty"):
			return []byte(`{"items":[]}`), nil, 0, nil
		}
		return nil, []byte("unexpected"), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	if _, err := c.PodVolumeMounts(ctx, Target{}, "app", "", "app"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	mounts, err := c.PodVolumeMounts(ctx, Target{}, "app", "web-1", "app")
	if err != nil || len(mounts) != 2 || !mounts[0].ReadOnly || mounts[0].MountPath != "/var/ro" || mounts[1].ReadOnly {
		t.Fatalf("mounts = %+v, err=%v", mounts, err)
	}
	if _, err := c.PodVolumeMounts(ctx, Target{}, "app", "web-1", "missing"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	} else {
		t.Fatal("missing container accepted")
	}
	if _, err := c.PodVolumeMounts(ctx, Target{}, "app", "empty", "app"); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	} else {
		t.Fatal("missing pod accepted")
	}
}

func TestApplyDiffPatchScaleRolloutDeleteWait(t *testing.T) {
	manifest := []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cfg\n")
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		if strings.Contains(joined, " diff ") {
			if strings.Contains(joined, "--dry-run=server") {
				return []byte("out"), []byte("bad server dry run"), 2, nil
			}
			return []byte("diff text"), nil, 1, nil
		}
		if strings.Contains(joined, " wait ") && strings.Contains(joined, "fail") {
			return []byte("waiting"), []byte("forbidden"), 1, nil
		}
		if strings.Contains(joined, " patch ") && strings.Contains(joined, "conflict") {
			return nil, []byte("invalid patch"), 1, nil
		}
		return []byte("ok"), nil, 0, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()

	res, err := c.Apply(ctx, Target{Context: "prod"}, manifest, ApplyOptions{ServerSide: true, Force: true, FieldManager: "mgr", DryRun: "server"})
	if err != nil || res.Output != "ok\n" && res.Output != "ok" || len(res.Resources) != 1 {
		t.Fatalf("apply res=%+v err=%v", res, err)
	}
	if string(f.calls[0].stdin) != string(manifest) {
		t.Fatalf("apply stdin = %q", f.calls[0].stdin)
	}
	wantCallContains(t, callsJoined(f), "apply -f - --server-side --force-conflicts --field-manager mgr --dry-run=server")
	if _, err := c.Apply(ctx, Target{}, []byte("not: [valid"), ApplyOptions{}); err == nil {
		t.Fatal("invalid manifest accepted")
	}

	out, changed, err := c.Diff(ctx, Target{}, manifest, ApplyOptions{})
	if err != nil || !changed || out != "diff text" {
		t.Fatalf("diff out=%q changed=%v err=%v", out, changed, err)
	}
	if _, _, err := c.Diff(ctx, Target{}, manifest, ApplyOptions{DryRun: "server"}); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}

	if _, err := c.Patch(ctx, Target{}, "app", "", "web", "", []byte(`{}`)); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Patch(ctx, Target{}, "app", "deployment", "web", "bogus", []byte(`{}`)); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if out, err := c.Patch(ctx, Target{}, "app", "deployment", "web", "", []byte(`{"spec":{"replicas":2}}`)); err != nil || out != "ok" {
		t.Fatalf("patch out=%q err=%v", out, err)
	}
	wantCallContains(t, callsJoined(f), `patch deployment web --type strategic -p {"spec":{"replicas":2}} -n app`)
	if _, err := c.Patch(ctx, Target{}, "app", "deployment", "conflict", "merge", []byte(`{}`)); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}

	if _, err := c.Scale(ctx, Target{}, "app", "deployment", "web", -1); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Scale(ctx, Target{}, "app", "", "web", 1); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if out, err := c.Scale(ctx, Target{}, "app", "deployment", "web", 3); err != nil || out != "ok" {
		t.Fatalf("scale out=%q err=%v", out, err)
	}
	wantCallContains(t, callsJoined(f), "scale deployment web --replicas=3 -n app")
	if _, err := c.Restart(ctx, Target{}, "app", "", "web"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Restart(ctx, Target{}, "app", "deployment", "web"); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "rollout restart deployment web -n app")
	if _, err := c.RolloutStatus(ctx, Target{}, "app", "deployment", "web", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "rollout status deployment web -n app --timeout=5s")
	if _, err := c.RolloutHistory(ctx, Target{}, "app", "deployment", "web", 2); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "rollout history deployment web --revision=2 -n app")
	if _, err := c.RolloutUndo(ctx, Target{}, "app", "deployment", "web", 3); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "rollout undo deployment web --to-revision=3 -n app")
	for _, call := range []func() error{
		func() error { _, err := c.RolloutHistory(ctx, Target{}, "", "", "", 0); return err },
		func() error { _, err := c.RolloutUndo(ctx, Target{}, "", "deployment", "", 0); return err },
		func() error { _, err := c.RolloutStatus(ctx, Target{}, "", "deployment", "", 0); return err },
	} {
		wantCode(t, call(), errcode.CodeInvalidArgument)
	}

	if _, err := c.Delete(ctx, Target{}, "app", "", "", DeleteOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Delete(ctx, Target{}, "app", "deployment", "", DeleteOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	grace := int64(30)
	if out, err := c.Delete(ctx, Target{}, "app", "deployment", "web", DeleteOptions{Force: true, GracePeriod: &grace, Cascade: "background", DryRun: "client"}); err != nil || out != "ok" {
		t.Fatalf("delete out=%q err=%v", out, err)
	}
	delCall := f.calls[len(f.calls)-1]
	wantCallContains(t, []string{strings.Join(delCall.argv, " ")}, "delete deployment web -n app --force --grace-period=30 --cascade=background --dry-run=client")
	if _, err := c.Delete(ctx, Target{Namespace: "ignored"}, "app", "node", "n1", DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(f.calls[len(f.calls)-1].argv, " "), "-n") {
		t.Fatalf("node delete carried namespace: %v", f.calls[len(f.calls)-1].argv)
	}
	if _, err := c.Delete(ctx, Target{}, "app", "pods", "", DeleteOptions{All: true}); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "delete pods -n app --all")

	if _, err := c.Wait(ctx, Target{}, "app", "", "web", "", 0); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.Wait(ctx, Target{}, "app", "deployment", "web", "", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "wait deployment/web --for=condition=Ready -n app --timeout=5s")
	if _, err := c.Wait(ctx, Target{}, "app", "deployment", "fail", "condition=Available", 0); err != nil {
		wantCode(t, err, errcode.CodePermissionDenied)
	}
}

func TestConfigMapsSecretsAndDiff(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "patch configmap") && strings.Contains(joined, "conflict"):
			return nil, []byte("Operation cannot be fulfilled on configmaps: conflict"), 1, nil
		case strings.Contains(joined, "patch configmap"):
			if !strings.Contains(joined, `"b":null`) || !strings.Contains(joined, `"c":"new"`) {
				return nil, []byte("bad patch"), 1, nil
			}
			return []byte("patched"), nil, 0, nil
		case strings.Contains(joined, "get configmaps old"):
			return []byte(`{"metadata":{"name":"old","namespace":"app","resourceVersion":"5","creationTimestamp":"2026-01-01T00:00:00Z"},"immutable":true,"data":{"a":"1","b":"2"},"binaryData":{"bin":"eA=="}}`), nil, 0, nil
		case strings.Contains(joined, "get configmaps conflict"):
			return []byte(`{"metadata":{"name":"conflict","namespace":"app","resourceVersion":"9"},"data":{"a":"1"}}`), nil, 0, nil
		case strings.Contains(joined, "get configmaps new"):
			return []byte(`{"metadata":{"name":"new","namespace":"app"},"data":{"a":"1","b":"3","c":"4"}}`), nil, 0, nil
		case strings.Contains(joined, "get configmaps empty"):
			return []byte(`{"items":[]}`), nil, 0, nil
		case strings.Contains(joined, "get secrets db"):
			return []byte(`{"metadata":{"name":"db","namespace":"app","creationTimestamp":"2026-01-01T00:00:00Z"},"type":"Opaque","data":{"z":"MQ==","a":"Mg=="}}`), nil, 0, nil
		}
		return nil, []byte("unexpected: " + joined), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	cms, err := c.ConfigMaps(ctx, Target{}, "app", "old")
	if err != nil || len(cms) != 1 {
		t.Fatalf("cms=%v err=%v", cms, err)
	}
	cm := cms[0]
	if cm.Name != "old" || !cm.Immutable || cm.ResourceVersion != "5" || cm.Data["a"] != "1" || len(cm.BinaryData) != 1 || cm.BinaryData[0] != "bin" {
		t.Fatalf("cm = %+v", cm)
	}
	if _, err := c.EditConfigMap(ctx, Target{}, "app", "", nil, ""); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	edited, err := c.EditConfigMap(ctx, Target{}, "app", "old", map[string]string{"a": "1", "c": "new"}, "5")
	if err != nil {
		t.Fatalf("edit: %v", err)
	}
	if edited.Name != "old" {
		t.Fatalf("edited = %+v", edited)
	}
	patchCall := ""
	for _, call := range f.calls {
		if joined := strings.Join(call.argv, " "); strings.Contains(joined, "patch configmap") {
			patchCall = joined
		}
	}
	if !strings.Contains(patchCall, `"resourceVersion":"5"`) {
		t.Fatalf("patch missing optimistic lock: %s", patchCall)
	}
	if _, err := c.EditConfigMap(ctx, Target{}, "app", "conflict", map[string]string{"a": "1"}, ""); err != nil {
		wantCode(t, err, errcode.CodeFileConflict)
	}
	if _, err := c.EditConfigMap(ctx, Target{}, "app", "empty", nil, ""); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	diff, err := c.CompareConfigMaps(ctx, Target{}, "app", "old", "new")
	if err != nil {
		t.Fatal(err)
	}
	if diff.Equal || len(diff.OnlyA) != 0 || len(diff.OnlyB) != 1 || diff.OnlyB[0] != "c" || len(diff.Changed) != 1 || diff.Changed[0].Key != "b" {
		t.Fatalf("diff = %+v", diff)
	}
	equal := diffConfigMaps(cm, cm)
	if !equal.Equal {
		t.Fatalf("self diff not equal: %+v", equal)
	}
	secrets, err := c.SecretMetadata(ctx, Target{}, "app", "db")
	if err != nil || len(secrets) != 1 || secrets[0].Name != "db" || len(secrets[0].Keys) != 2 || secrets[0].Keys[0] != "a" || secrets[0].Keys[1] != "z" {
		t.Fatalf("secrets=%+v err=%v", secrets, err)
	}
	wantCode(t, SecretValues(secrets[0]), errcode.CodePermissionDenied)
}

func TestHelmClientOperations(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, " list "):
			return []byte(`[{"name":"rel","namespace":"ns","revision":"2","updated":"today","status":"deployed","chart":"c-1.0","app_version":"1.2"}]`), nil, 0, nil
		case strings.Contains(joined, " badjson "):
			return []byte("not json"), nil, 0, nil
		case strings.Contains(joined, " deny "):
			return nil, []byte("forbidden by rbac"), 1, nil
		case strings.Contains(joined, " missing "):
			return nil, []byte("release: not found"), 1, nil
		case strings.Contains(joined, " invalid "):
			return nil, []byte("invalid chart"), 1, nil
		}
		return []byte("helm ok"), nil, 0, nil
	}}
	h := NewHelmClient(f.runner())
	tg := Target{Kubeconfig: "/k", Context: "prod", Namespace: "ns"}
	ctx := context.Background()
	opts := HelmOptions{Namespace: "ns", CreateNamespace: true, Wait: true, Atomic: true, DryRun: true, Values: []byte("x: 1\n"), ChartVersion: "1.2.3", Timeout: 2 * time.Minute, Description: "desc"}
	if got := strings.Join(opts.flags(true), " "); got != "-n ns --create-namespace --wait --atomic --dry-run --version 1.2.3 --timeout 2m0s --description desc" {
		t.Fatalf("flags = %q", got)
	}
	if got := strings.Join(opts.flags(false), " "); strings.Contains(got, "-n ns") || !strings.Contains(got, "--wait") {
		t.Fatalf("template flags = %q", got)
	}
	if err := validChartRef(""); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if err := validChartRef("-bad"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if err := offlineChart("https://example.com/chart.tgz"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if err := offlineChart("bitnami/nginx"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	for _, chart := range []string{"./chart", "/tmp/chart"} {
		if err := offlineChart(chart); err != nil {
			t.Fatalf("offline chart %q: %v", chart, err)
		}
	}

	releases, err := h.ListReleases(ctx, tg, true)
	if err != nil || len(releases) != 1 || releases[0].Name != "rel" || releases[0].AppVersion != "1.2" {
		t.Fatalf("releases=%+v err=%v", releases, err)
	}
	wantCallContains(t, callsJoined(f), "helm --kubeconfig /k --kube-context prod list -o json -A")
	if _, err := h.ListReleases(ctx, tg, false); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Status(ctx, tg, "rel"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Values(ctx, tg, "rel", true, 3); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "get values rel -o yaml -a --revision 3 -n ns")
	if out, err := h.Template(ctx, tg, "rel", "./chart", opts); err != nil || out != "helm ok" {
		t.Fatalf("template out=%q err=%v", out, err)
	}
	wantCallContains(t, callsJoined(f), "template rel ./chart --create-namespace --wait --atomic --dry-run --version 1.2.3 --timeout 2m0s --description desc -n ns -f -")
	if _, err := h.Install(ctx, tg, "rel", "./chart", opts); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Install(ctx, tg, "rel", "bitnami/nginx", HelmOptions{Offline: true}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := h.Upgrade(ctx, tg, "rel", "./chart", opts); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Uninstall(ctx, tg, "rel", true); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "uninstall rel -n ns --keep-history")
	if _, err := h.History(ctx, tg, "rel"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Rollback(ctx, tg, "rel", 2, true, true, 30*time.Second); err != nil {
		t.Fatal(err)
	}
	wantCallContains(t, callsJoined(f), "rollback rel 2 -n ns --wait --dry-run --timeout 30s")
	for _, call := range []func() error{
		func() error { _, err := h.Status(ctx, tg, ""); return err },
		func() error { _, err := h.Values(ctx, tg, "", false, 0); return err },
		func() error { _, err := h.Template(ctx, tg, "", "./chart", HelmOptions{}); return err },
		func() error { _, err := h.Install(ctx, tg, "rel", "", HelmOptions{}); return err },
		func() error { _, err := h.Upgrade(ctx, tg, "", "./chart", HelmOptions{}); return err },
		func() error { _, err := h.Uninstall(ctx, tg, "", false); return err },
		func() error { _, err := h.History(ctx, tg, ""); return err },
		func() error { _, err := h.Rollback(ctx, tg, "rel", 0, false, false, 0); return err },
		func() error { _, err := h.Rollback(ctx, tg, "", 1, false, false, 0); return err },
	} {
		wantCode(t, call(), errcode.CodeInvalidArgument)
	}
	_ = f
	if _, err := NewHelmClient(fail(1, "not found").runner()).Status(ctx, tg, "rel"); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	if _, err := NewHelmClient(fail(1, "forbidden").runner()).Status(ctx, tg, "rel"); err != nil {
		wantCode(t, err, errcode.CodePermissionDenied)
	}
	if _, err := NewHelmClient(fail(1, "invalid").runner()).Status(ctx, tg, "rel"); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := NewHelmClient(fail(1, "boom").runner()).Status(ctx, tg, "rel"); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}
	if _, err := NewHelmClient((&fakeExec{fn: func([]string, []byte) ([]byte, []byte, int, error) {
		return nil, nil, 0, errcode.New(errcode.CodeUnavailable, "missing")
	}}).runner()).Status(ctx, tg, "rel"); err != nil {
		wantCode(t, err, errcode.CodeUnavailable)
	}
	if _, err := NewHelmClient(output("not json").runner()).ListReleases(ctx, tg, false); err != nil {
		wantCode(t, err, errcode.CodeInternal)
	}
}

func TestKustomizeRenderingAndApply(t *testing.T) {
	yamlOut := "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: generated\n"
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, " kustomize "):
			if strings.Contains(joined, "missingdir") {
				return nil, []byte("not found"), 1, nil
			}
			return []byte(yamlOut), nil, 0, nil
		}
		return []byte("applied"), nil, 0, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	if _, err := c.KustomizeBuild(ctx, Target{}, "", KustomizeOptions{}); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	out, err := c.KustomizeBuild(ctx, Target{Context: "prod"}, "dir", KustomizeOptions{LoadRestrictorNone: true, EnableHelm: true})
	if err != nil || out != yamlOut {
		t.Fatalf("build out=%q err=%v", out, err)
	}
	wantCallContains(t, callsJoined(f), "kubectl --context prod kustomize dir --load-restrictor=LoadRestrictionsNone --enable-helm")
	if _, err := c.KustomizeBuild(ctx, Target{}, "missingdir", KustomizeOptions{}); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	docs, text, err := c.KustomizeManifests(ctx, Target{}, "dir", KustomizeOptions{})
	if err != nil || text != yamlOut || len(docs) != 1 {
		t.Fatalf("docs=%v text=%q err=%v", docs, text, err)
	}
	if _, _, err := c.KustomizeManifests(ctx, Target{}, "missingdir", KustomizeOptions{}); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	if _, err := c.KustomizeApply(ctx, Target{}, "dir", KustomizeOptions{}, ApplyOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := c.KustomizeDiff(ctx, Target{}, "dir", KustomizeOptions{}, ApplyOptions{}); err != nil || changed {
		t.Fatalf("diff changed=%v err=%v", changed, err)
	}
}

func TestWorkloadsReferencesAndCollectFailure(t *testing.T) {
	podHealthy := `{"metadata":{"name":"ok","namespace":"app"},"spec":{"containers":[{"name":"c"}]},"status":{"phase":"Running","containerStatuses":[{"name":"c","ready":true}]}}`
	podBad := `{"metadata":{"name":"bad","namespace":"app"},"spec":{"containers":[{"name":"c"}]},"status":{"phase":"Pending","containerStatuses":[{"name":"c","ready":false,"restartCount":3}]}}`
	workloadPod := `{"metadata":{"name":"pod1","namespace":"app"},"spec":{"containers":[{"name":"app","envFrom":[{"configMapRef":{"name":"cfg"},"prefix":"P_"}],"env":[{"name":"K","valueFrom":{"configMapKeyRef":{"name":"cfg","key":"k"}}},{"name":"OTHER","valueFrom":{"configMapKeyRef":{"name":"other","key":"k"}}}]}],"volumes":[{"name":"vol","configMap":{"name":"cfg"}},{"name":"proj","projected":{"sources":[{"configMap":{"name":"cfg"}}]}},{"name":"ignored","configMap":{"name":"other"}}]},"status":{"phase":"Running","containerStatuses":[{"name":"app","ready":true}]}}`
	deploy := `{"metadata":{"name":"web","namespace":"app"},"spec":{"template":{"spec":{"volumes":[{"name":"vol","configMap":{"name":"cfg"}}],"containers":[{"name":"app","envFrom":[{"configMapRef":{"name":"cfg"}}]}]}}}}`
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "get deployment web"):
			return []byte(`{"spec":{},"status":{"readyReplicas":1,"availableReplicas":1}}`), nil, 0, nil
		case strings.Contains(joined, "get deployment missing"):
			return []byte(`{"items":[]}`), nil, 0, nil
		case strings.Contains(joined, "get statefulset db"):
			return []byte(`{"spec":{"replicas":2},"status":{"readyReplicas":1}}`), nil, 0, nil
		case strings.Contains(joined, "get daemonset agent"):
			return []byte(`{"status":{"desiredNumberScheduled":3,"numberReady":3}}`), nil, 0, nil
		case strings.Contains(joined, "get pods -n app"):
			return []byte(`{"items":[` + podHealthy + `,` + podBad + `,` + workloadPod + `]}`), nil, 0, nil
		case strings.Contains(joined, "get deployments -n app"):
			return []byte(`{"items":[` + deploy + `]}`), nil, 0, nil
		case strings.Contains(joined, "get statefulsets -n app"):
			return []byte(`{"items":[]}`), nil, 0, nil
		case strings.Contains(joined, "get daemonsets -n app"):
			return []byte(`{"items":[]}`), nil, 0, nil
		case strings.Contains(joined, "get events -n app"):
			return []byte(`{"items":[{"reason":"Failed","message":"warning event"}]}`), nil, 0, nil
		}
		return nil, []byte("unexpected: " + joined), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	docs := []map[string]any{
		{"kind": "Deployment", "metadata": map[string]any{"name": "web", "namespace": "app"}},
		{"kind": "StatefulSet", "metadata": map[string]any{"name": "db", "namespace": "app"}},
		{"kind": "DaemonSet", "metadata": map[string]any{"name": "agent", "namespace": "app"}},
		{"kind": "Deployment", "metadata": map[string]any{"name": "missing", "namespace": "app"}},
		{"kind": "Service", "metadata": map[string]any{"name": "svc", "namespace": "app"}},
	}
	checks := c.CheckWorkloads(ctx, Target{}, docs)
	if len(checks) != 4 {
		t.Fatalf("checks = %+v", checks)
	}
	if !checks[0].Available || checks[0].Desired != 1 || checks[0].Ready != 1 || checks[0].Message != "" {
		t.Fatalf("deployment check = %+v", checks[0])
	}
	if checks[1].Available || checks[1].Desired != 2 || checks[1].Ready != 1 || !strings.Contains(checks[1].Message, "1/2") {
		t.Fatalf("statefulset check = %+v", checks[1])
	}
	if !checks[2].Available || checks[2].Desired != 3 || checks[2].Ready != 3 {
		t.Fatalf("daemonset check = %+v", checks[2])
	}
	if checks[3].Available || !strings.Contains(checks[3].Message, "not found") {
		t.Fatalf("missing check = %+v", checks[3])
	}

	unhealthy, events := c.CollectFailure(ctx, Target{}, "app")
	if len(unhealthy) != 1 || unhealthy[0].Name != "bad" || len(events) != 1 {
		t.Fatalf("unhealthy=%+v events=%v", unhealthy, events)
	}

	refs, err := c.ConfigMapReferences(ctx, Target{}, "app", "cfg")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, r := range refs {
		got[r.Reference]++
		if r.Reference == "volume" && r.ResourceName == "web" && r.Pod != "" {
			t.Fatalf("workload volume should not have pod: %+v", r)
		}
	}
	if got["volume"] != 3 || got["envFrom"] != 2 || got["env"] != 1 {
		t.Fatalf("refs counts = %v refs=%+v", got, refs)
	}
	// 1 deployment volume + 1 pod volume + 1 pod projected + pod envFrom + workload envFrom + pod env = 6? pod volume+projected two.
	_ = refs
	if err := func() error {
		bad := NewClient(fail(1, "forbidden").runner())
		_, err := bad.ConfigMapReferences(ctx, Target{}, "app", "cfg")
		return err
	}(); err == nil {
		t.Fatal("expected reference scan error")
	}
}

const diagnosePodJSON = `{"metadata":{"name":"web-1","namespace":"app","uid":"u1","labels":{"app":"web"},"creationTimestamp":"2026-01-01T00:00:00Z"},"spec":{"nodeName":"n1","containers":[{"name":"app","image":"img","envFrom":[{"configMapRef":{"name":"cfg"}}]}],"volumes":[{"name":"cfgvol","configMap":{"name":"cfg"}}]},"status":{"phase":"Running","podIP":"10.0.0.2","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"no nodes"}],"containerStatuses":[{"name":"app","ready":false,"restartCount":2,"state":{"waiting":{"reason":"CrashLoopBackOff","message":"back-off"}},"lastState":{"terminated":{"reason":"OOMKilled","exitCode":137,"signal":9}}}]}}`

func TestDiagnosePod(t *testing.T) {
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "get pod web-1"):
			return []byte(diagnosePodJSON), nil, 0, nil
		case strings.Contains(joined, "get pod empty"):
			return []byte(`{"items":[]}`), nil, 0, nil
		case strings.Contains(joined, "get events"):
			return []byte(`{"items":[{"reason":"FailedScheduling","message":"no nodes available"},{"reason":"Unhealthy","message":"readiness probe failed"}]}`), nil, 0, nil
		case strings.Contains(joined, "logs web-1") && strings.Contains(joined, "--previous"):
			return []byte("previous log"), nil, 0, nil
		case strings.Contains(joined, "logs web-1"):
			return []byte("current log"), nil, 0, nil
		case strings.Contains(joined, "get node n1"):
			return []byte(`{"status":{"conditions":[{"type":"Ready","status":"False","reason":"NodeNotReady","message":"kubelet down"}],"capacity":{"cpu":"4"},"allocatable":{"cpu":"3"}}}`), nil, 0, nil
		case strings.Contains(joined, "top pod web-1"):
			return nil, []byte("metrics not available"), 1, nil
		}
		return nil, []byte("unexpected: " + joined), 1, nil
	}}
	c := NewClient(f.runner())
	ctx := context.Background()
	if _, err := c.DiagnosePod(ctx, Target{}, "app", ""); err != nil {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
	if _, err := c.DiagnosePod(ctx, Target{}, "app", "empty"); err != nil {
		wantCode(t, err, errcode.CodeNotFound)
	}
	diag, err := c.DiagnosePod(ctx, Target{}, "app", "web-1")
	if err != nil {
		t.Fatal(err)
	}
	if diag.Pod != "web-1" || diag.Namespace != "app" || diag.UID != "u1" || diag.Node != "n1" || diag.Phase != "Running" {
		t.Fatalf("diag header = %+v", diag)
	}
	if len(diag.Containers) != 1 {
		t.Fatalf("containers = %+v", diag.Containers)
	}
	cs := diag.Containers[0]
	if cs.Name != "app" || cs.Image != "img" || cs.State != "waiting" || cs.Reason != "CrashLoopBackOff" || cs.LastReason != "OOMKilled" || cs.LastExitCode == nil || *cs.LastExitCode != 137 || cs.LastSignal == nil || *cs.LastSignal != 9 {
		t.Fatalf("container = %+v", cs)
	}
	if len(diag.Conditions) != 1 || len(diag.Mounts) != 1 || len(diag.Events) != 2 || len(diag.Logs) != 1 || diag.Logs[0].Text != "current log" || len(diag.Previous) != 1 || diag.Previous[0].Text != "previous log" {
		t.Fatalf("diag = %+v", diag)
	}
	if diag.NodeInfo == nil {
		t.Fatal("missing node info")
	}
	codes := map[string]bool{}
	for _, finding := range diag.Findings {
		codes[finding.Code] = true
	}
	for _, want := range []string{"CRASH_LOOP_BACK_OFF", "POD_UNSCHEDULABLE", "FAILED_SCHEDULING", "PROBE_FAILED", "NODE_NOT_READY"} {
		if !codes[want] {
			t.Fatalf("missing finding %s; got %+v", want, diag.Findings)
		}
	}
	foundMissingMetrics := false
	for _, m := range diag.Missing {
		if strings.Contains(m, "metrics") {
			foundMissingMetrics = true
		}
	}
	if !foundMissingMetrics {
		t.Fatalf("missing = %v", diag.Missing)
	}
}

func TestLogsInitContainersDoesNotUseInvalidFlag(t *testing.T) {
	const initPodJSON = `{"metadata":{"name":"init-pod","namespace":"app"},"spec":{"initContainers":[{"name":"init-a"},{"name":"init-b"}],"containers":[{"name":"app"}]}}`
	f := &fakeExec{fn: func(argv []string, _ []byte) ([]byte, []byte, int, error) {
		joined := strings.Join(argv, " ")
		if strings.Contains(joined, "--init-containers") {
			return nil, []byte("unknown flag: --init-containers"), 1, nil
		}
		switch {
		case strings.Contains(joined, "get pod init-pod"):
			return []byte(initPodJSON), nil, 0, nil
		case strings.Contains(joined, "logs init-pod") && strings.Contains(joined, "-c init-a"):
			return []byte("from-init-a\n"), nil, 0, nil
		case strings.Contains(joined, "logs init-pod") && strings.Contains(joined, "-c init-b"):
			return []byte("from-init-b\n"), nil, 0, nil
		}
		return nil, []byte("unexpected: " + joined), 1, nil
	}}
	c := NewClient(f.runner())
	text, err := c.Logs(context.Background(), Target{}, "app", "init-pod", LogsOptions{Init: true})
	if err != nil {
		t.Fatalf("Logs(Init=true) failed: %v", err)
	}
	if !strings.Contains(text, "from-init-a") || !strings.Contains(text, "from-init-b") {
		t.Fatalf("init logs = %q, want both init containers", text)
	}
	for _, call := range f.calls {
		if strings.Contains(strings.Join(call.argv, " "), "--init-containers") {
			t.Fatalf("must not invoke nonexistent --init-containers flag: %v", call.argv)
		}
	}
}
