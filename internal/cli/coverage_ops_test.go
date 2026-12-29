package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/batch"
	"mssh/internal/cluster"
	"mssh/internal/errcode"
	"mssh/internal/forward"
	"mssh/internal/wire"
	"mssh/internal/workflow"
)

// opsCoverageBackend is a pure in-memory wire.Backend double. Every method
// records its request and returns deterministic data; nothing touches a
// daemon, a host or the network.
type opsCoverageBackend struct {
	wire.Backend
	err error

	clusterReqs  []wire.ClusterRequest
	forwardReqs  []wire.ForwardRequest
	commandRuns  []wire.CommandRunRequest
	serviceReqs  []wire.ServiceRequest
	batchReqs    []wire.BatchRequest
	batchExecs   []wire.BatchRequest
	workflowPlan []wire.WorkflowPlanRequest
	workflowRuns []wire.WorkflowRequest
}

func (b *opsCoverageBackend) ClusterExecute(_ context.Context, req wire.ClusterRequest) (*wire.ClusterResponse, error) {
	b.clusterReqs = append(b.clusterReqs, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.ClusterResponse{
		Text:       "  cluster text  \n",
		Logs:       "pod log line\n",
		Exec:       &cluster.ExecResult{Stdout: "exec out", Stderr: "exec err"},
		List:       &cluster.ListResult{Items: []map[string]any{{"metadata": map[string]any{"name": "item-x"}}}},
		Contexts:   []string{"ctx-a"},
		Namespaces: []string{"ns-a"},
		Events:     []cluster.WatchEvent{{Type: "ADDED", Object: json.RawMessage(`{"metadata":{"name":"p1"}}`)}},
	}, nil
}

func (b *opsCoverageBackend) ForwardExecute(_ context.Context, req wire.ForwardRequest) (*wire.ForwardResponse, error) {
	b.forwardReqs = append(b.forwardReqs, req)
	if b.err != nil {
		return nil, b.err
	}
	info := forward.Info{ID: "fwd-1", Mode: "local", Listen: "127.0.0.1:8080"}
	return &wire.ForwardResponse{Tunnel: &info, Tunnels: []forward.Info{info}}, nil
}

func (b *opsCoverageBackend) CommandList(_ context.Context) ([]wire.CommandInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return []wire.CommandInfo{{Name: "deploy", Description: "deploy app", Command: "systemctl restart app"}}, nil
}

func (b *opsCoverageBackend) CommandRun(_ context.Context, req wire.CommandRunRequest) (*wire.CommandRunResponse, error) {
	b.commandRuns = append(b.commandRuns, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.CommandRunResponse{Name: req.Name, Host: req.Host, Output: "command output"}, nil
}

func (b *opsCoverageBackend) ServiceList(_ context.Context) ([]wire.ServiceInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return []wire.ServiceInfo{{Name: "web", Description: "web app"}}, nil
}

func (b *opsCoverageBackend) ServiceExecute(_ context.Context, req wire.ServiceRequest) (*wire.ServiceResponse, error) {
	b.serviceReqs = append(b.serviceReqs, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.ServiceResponse{Service: req.Service, Output: "service output"}, nil
}

func (b *opsCoverageBackend) BatchPlan(_ context.Context, req wire.BatchRequest) (*wire.BatchPlan, error) {
	b.batchReqs = append(b.batchReqs, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.BatchPlan{Digest: "sha256:batchplan", Plan: &batch.Plan{Digest: "sha256:batchplan"}}, nil
}

func (b *opsCoverageBackend) BatchExecute(_ context.Context, req wire.BatchRequest) (*batch.Result, error) {
	b.batchExecs = append(b.batchExecs, req)
	if b.err != nil {
		return nil, b.err
	}
	return &batch.Result{Status: "succeeded", Targets: []batch.Outcome{{Target: "h1", Status: "ok", ExitCode: 0}}}, nil
}

func (b *opsCoverageBackend) WorkflowList(_ context.Context) ([]wire.WorkflowInfo, error) {
	if b.err != nil {
		return nil, b.err
	}
	return []wire.WorkflowInfo{{Name: "release", Description: "release flow"}}, nil
}

func (b *opsCoverageBackend) WorkflowPlan(_ context.Context, req wire.WorkflowPlanRequest) (*wire.WorkflowPlan, error) {
	b.workflowPlan = append(b.workflowPlan, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.WorkflowPlan{Workflow: req.Workflow, Digest: "sha256:wfplan"}, nil
}

func (b *opsCoverageBackend) WorkflowRun(_ context.Context, req wire.WorkflowRequest) (*wire.WorkflowResult, error) {
	b.workflowRuns = append(b.workflowRuns, req)
	if b.err != nil {
		return nil, b.err
	}
	return &wire.WorkflowResult{Result: &workflow.RunResult{Workflow: req.Workflow, Status: "succeeded"}}, nil
}

func runCLICommandWith(t *testing.T, format string, be wire.Backend, build func(*env) *cobra.Command, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	e := newEnv(&globalFlags{output: format}, strings.NewReader(""), &out, &errOut, be)
	cmd := build(e)
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), errOut.String(), err
}

func TestCoverageK8sResources(t *testing.T) {
	be := &opsCoverageBackend{}
	commands := [][]string{
		{"probe", "--host", "node1", "--kubeconfig", "/tmp/kc", "--context", "prod", "--namespace", "app", "--approval", "ap-1"},
		{"contexts"},
		{"namespaces"},
		{"get", "pods", "p1", "--selector", "app=web", "--field-selector", "status.phase=Running", "--all-namespaces"},
		{"describe", "pod", "p1"},
		{"events", "--field-selector", "type=Warning", "--all-namespaces"},
		{"logs", "p1", "--container", "app", "--previous", "--since", "5m", "--tail", "10", "--timestamps", "--max-bytes", "100"},
		{"exec", "p1", "--container", "app", "--no-shell", "--user", "root", "--", "ls", "-la"},
		{"apply", "-f", "manifest.yaml", "--dry-run", "client", "--server-side", "--force", "--field-manager", "fm"},
		{"delete", "pod", "p1", "--force", "--cascade", "orphan", "--grace-period", "5"},
		{"scale", "deployment", "web", "--replicas", "3"},
		{"patch", "deployment", "web", "--patch", `{"spec":{}}`, "--type", "merge"},
		{"rollout", "status", "deployment", "web"},
		{"rollout", "history", "deployment", "web", "--to-revision", "2"},
		{"rollout", "undo", "deployment", "web"},
		{"rollout", "restart", "deployment", "web"},
		{"diagnose", "p1"},
		{"inspect", "p1"},
		{"trace", "api", "--ingress", "web"},
		{"configmap", "get", "cm"},
		{"configmap", "list"},
		{"configmap", "compare", "cm", "--compare-to", "other"},
		{"secret-metadata"},
	}
	for _, args := range commands {
		out, _, err := runCLICommandWith(t, "json", be, (*env).newK8sCmd, args...)
		if err != nil {
			t.Fatalf("k8s %v: %v", args, err)
		}
		if strings.TrimSpace(out) == "" {
			t.Errorf("k8s %v produced no output", args)
		}
	}
	if len(be.clusterReqs) != len(commands) {
		t.Fatalf("cluster requests = %d, want %d", len(be.clusterReqs), len(commands))
	}
	probe := be.clusterReqs[0]
	if probe.Action != "probe" || probe.Host != "node1" || probe.Kubeconfig != "/tmp/kc" || probe.Context != "prod" || probe.Namespace != "app" || probe.ApprovalID != "ap-1" {
		t.Fatalf("probe target flags lost: %+v", probe)
	}
	get := be.clusterReqs[3]
	if get.Action != "get" || get.ResourceKind != "pods" || get.ResourceName != "p1" || get.Selector != "app=web" || get.FieldSelector != "status.phase=Running" || !get.AllNamespaces {
		t.Fatalf("get flags: %+v", get)
	}
	logs := be.clusterReqs[6]
	if logs.Action != "logs" || logs.Pod != "p1" || logs.Container != "app" || !logs.Previous || logs.Since != "5m" || logs.Tail != 10 || !logs.Timestamps || logs.MaxBytes != 100 {
		t.Fatalf("logs flags: %+v", logs)
	}
	exec := be.clusterReqs[7]
	if exec.Action != "exec" || exec.Pod != "p1" || exec.Container != "app" || !exec.NoShell || exec.ExecUser != "root" || strings.Join(exec.Command, " ") != "ls -la" {
		t.Fatalf("exec flags: %+v", exec)
	}
	apply := be.clusterReqs[8]
	if apply.Action != "apply" || apply.Manifests != "manifest.yaml" || apply.DryRun != "client" || !apply.ServerSide || !apply.Force || apply.FieldManager != "fm" {
		t.Fatalf("apply flags: %+v", apply)
	}
	del := be.clusterReqs[9]
	if del.Action != "delete" || del.Cascade != "orphan" || del.GracePeriod == nil || *del.GracePeriod != 5 || !del.Force {
		t.Fatalf("delete flags: %+v", del)
	}
	scale := be.clusterReqs[10]
	if scale.Action != "scale" || scale.Replicas == nil || *scale.Replicas != 3 {
		t.Fatalf("scale flags: %+v", scale)
	}
	rollback := be.clusterReqs[13]
	if rollback.Action != "rollout.history" || rollback.Revision != 2 {
		t.Fatalf("rollout flags: %+v", rollback)
	}
	trace := be.clusterReqs[18]
	if trace.Action != "trace" || trace.Service != "api" || trace.Ingress != "web" {
		t.Fatalf("trace flags: %+v", trace)
	}
	cmCmp := be.clusterReqs[21]
	if cmCmp.Action != "configmap.compare" || cmCmp.CompareTo != "other" {
		t.Fatalf("configmap compare flags: %+v", cmCmp)
	}

	// Invalid input is rejected before the backend is called.
	before := len(be.clusterReqs)
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newK8sCmd, "scale", "deployment", "web"); err == nil {
		t.Fatal("scale without --replicas accepted")
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newK8sCmd, "rollout", "bogus", "deployment", "web"); err == nil {
		t.Fatal("unsupported rollout action accepted")
	}
	if len(be.clusterReqs) != before {
		t.Fatalf("backend called for invalid input")
	}
	// Backend errors surface unchanged.
	failing := &opsCoverageBackend{err: errcode.New(errcode.CodeUnavailable, "daemon down")}
	if _, _, err := runCLICommandWith(t, "json", failing, (*env).newK8sCmd, "probe"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("backend error code = %v", err)
	}
}

func TestCoverageK8sTextOutput(t *testing.T) {
	be := &opsCoverageBackend{}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newK8sCmd, "logs", "p1"); err != nil || out != "pod log line\n" {
		t.Fatalf("logs text = %q, %v", out, err)
	}
	out, errOut, err := runCLICommandWith(t, "text", be, (*env).newK8sCmd, "exec", "p1", "--", "date")
	if err != nil || out != "exec out" || errOut != "exec err" {
		t.Fatalf("exec text stdout=%q stderr=%q err=%v", out, errOut, err)
	}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newK8sCmd, "get", "pods"); err != nil || !strings.Contains(out, "item-x") {
		t.Fatalf("get text = %q, %v", out, err)
	}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newK8sCmd, "get", "pods"); err != nil || strings.TrimSpace(out) == "" {
		t.Fatalf("get list text = %q, %v", out, err)
	}
	if out, _, err := runCLICommandWith(t, "json", be, (*env).newK8sCmd, "logs", "p1"); err != nil || !strings.Contains(out, "pod log line") {
		t.Fatalf("logs json = %q, %v", out, err)
	}
}

func TestCoverageHelmKustomizeTunnel(t *testing.T) {
	be := &opsCoverageBackend{}
	helmCmds := [][]string{
		{"list"},
		{"status", "rel-1"},
		{"history", "rel-1"},
		{"values", "rel-1", "--all"},
		{"install", "rel-1", "chart-1", "--values", "v.yaml", "--version", "1.2.3", "--create-namespace", "--wait", "--atomic", "--keep-history"},
		{"upgrade", "rel-1", "chart-2"},
		{"template", "rel-1", "chart-3"},
		{"rollback", "rel-1", "--to-revision", "4"},
		{"uninstall", "rel-1"},
	}
	for _, args := range helmCmds {
		if out, _, err := runCLICommandWith(t, "json", be, (*env).newHelmCmd, args...); err != nil || strings.TrimSpace(out) == "" {
			t.Fatalf("helm %v: out=%q err=%v", args, out, err)
		}
	}
	if len(be.clusterReqs) != len(helmCmds) {
		t.Fatalf("helm requests = %d", len(be.clusterReqs))
	}
	if req := be.clusterReqs[1]; req.Action != "helm.status" || req.Release != "rel-1" {
		t.Fatalf("helm status: %+v", req)
	}
	install := be.clusterReqs[4]
	if install.Action != "helm.install" || install.Release != "rel-1" || install.Chart != "chart-1" || install.Values != "v.yaml" || install.ChartVersion != "1.2.3" || !install.CreateNamespace || !install.Wait || !install.Atomic || !install.KeepHistory {
		t.Fatalf("helm install: %+v", install)
	}
	values := be.clusterReqs[3]
	if values.Action != "helm.values" || !values.AllValues {
		t.Fatalf("helm values: %+v", values)
	}
	rollback := be.clusterReqs[7]
	if rollback.Action != "helm.rollback" || rollback.Revision != 4 {
		t.Fatalf("helm rollback: %+v", rollback)
	}
	// Text mode prints the cluster text for helm install/template.
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newHelmCmd, "install", "rel-1", "chart-1"); err != nil || out != "  cluster text  \n" {
		t.Fatalf("helm text = %q, %v", out, err)
	}

	for _, action := range []string{"build", "diff", "apply"} {
		out, _, err := runCLICommandWith(t, "json", be, (*env).newKustomizeCmd, action, "/tmp/overlay", "--host", "node1", "--namespace", "app")
		if err != nil || strings.TrimSpace(out) == "" {
			t.Fatalf("kustomize %s: %q %v", action, out, err)
		}
		if req := be.clusterReqs[len(be.clusterReqs)-1]; req.Action != "kustomize."+action || req.Dir != "/tmp/overlay" || req.Host != "node1" || req.Namespace != "app" {
			t.Fatalf("kustomize %s request: %+v", action, req)
		}
	}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newKustomizeCmd, "build", "/tmp/overlay"); err != nil || out != "  cluster text  \n" {
		t.Fatalf("kustomize text = %q, %v", out, err)
	}

	// Tunnel list/open/close through ForwardExecute.
	if out, _, err := runCLICommandWith(t, "json", be, (*env).newTunnelCmd, "list"); err != nil || !strings.Contains(out, "fwd-1") {
		t.Fatalf("tunnel list = %q, %v", out, err)
	}
	out, _, err := runCLICommandWith(t, "json", be, (*env).newTunnelCmd, "open",
		"--mode", "remote", "--host", "node1", "--namespace", "app", "--kubeconfig", "/kc", "--context", "ctx",
		"--pod", "p1", "--service", "svc", "--target", "localhost:5432", "--listen", "127.0.0.1:15432",
		"--local-target", "localhost:80", "--remote-listen", "127.0.0.1:9000", "--port", "5432", "--ttl", "60", "--approval", "ap-1")
	if err != nil || !strings.Contains(out, "fwd-1") {
		t.Fatalf("tunnel open = %q, %v", out, err)
	}
	for _, req := range be.forwardReqs {
		if req.Action == "open" {
			if req.Mode != "remote" || req.Host != "node1" || req.Namespace != "app" || req.Kubeconfig != "/kc" || req.Context != "ctx" ||
				req.Pod != "p1" || req.Service != "svc" || req.Target != "localhost:5432" || req.Listen != "127.0.0.1:15432" ||
				req.LocalTarget != "localhost:80" || req.RemoteListen != "127.0.0.1:9000" || req.Port != 5432 || req.TTLSeconds != 60 || req.ApprovalID != "ap-1" {
				t.Fatalf("tunnel open request: %+v", req)
			}
		}
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newTunnelCmd, "close", "tun-9"); err != nil {
		t.Fatal(err)
	}
	foundClose := false
	for _, req := range be.forwardReqs {
		if req.Action == "close" && req.ID == "tun-9" {
			foundClose = true
		}
	}
	if !foundClose {
		t.Fatalf("tunnel close request missing: %+v", be.forwardReqs)
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newTunnelCmd, "close"); err == nil {
		t.Fatal("tunnel close without id accepted")
	}
}

func TestCoverageCommandAndServiceCLI(t *testing.T) {
	be := &opsCoverageBackend{}
	out, _, err := runCLICommandWith(t, "json", be, (*env).newCommandCmd, "list")
	if err != nil || !strings.Contains(out, "deploy") {
		t.Fatalf("command list = %q, %v", out, err)
	}
	out, _, err = runCLICommandWith(t, "text", be, (*env).newCommandCmd, "run", "deploy", "--host", "node1", "--param", "env=prod", "--param", "x=a=b", "--approval", "ap-1")
	if err != nil || out != "command output" {
		t.Fatalf("command run text = %q, %v", out, err)
	}
	if len(be.commandRuns) != 1 {
		t.Fatalf("command runs = %d", len(be.commandRuns))
	}
	run := be.commandRuns[0]
	if run.Name != "deploy" || run.Host != "node1" || run.ApprovalID != "ap-1" || run.Params["env"] != "prod" || run.Params["x"] != "a=b" {
		t.Fatalf("command run request: %+v", run)
	}
	// JSON mode renders the structured response.
	if out, _, err := runCLICommandWith(t, "json", be, (*env).newCommandCmd, "run", "deploy"); err != nil || !strings.Contains(out, "command output") {
		t.Fatalf("command run json = %q, %v", out, err)
	}
	before := len(be.commandRuns)
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newCommandCmd, "run", "deploy", "--param", "noequals"); err == nil {
		t.Fatal("invalid --param accepted")
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newCommandCmd, "run", "deploy", "--param", "=v"); err == nil {
		t.Fatal("empty param key accepted")
	}
	if len(be.commandRuns) != before {
		t.Fatal("backend called for invalid --param")
	}
	// Backend errors propagate for list.
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newCommandCmd, "list"); err == nil {
		t.Fatal("command list error swallowed")
	}
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newCommandCmd, "run", "deploy"); err == nil {
		t.Fatal("command run error swallowed")
	}

	out, _, err = runCLICommandWith(t, "json", be, (*env).newServiceCmd, "list")
	if err != nil || !strings.Contains(out, "web") {
		t.Fatalf("service list = %q, %v", out, err)
	}
	for _, op := range []string{"status", "logs", "start", "stop", "restart", "deploy"} {
		args := []string{op, "web", "--env", "prod", "--approval", "ap-1"}
		if op == "logs" {
			args = append(args, "--tail", "25")
		}
		if out, _, err := runCLICommandWith(t, "json", be, (*env).newServiceCmd, args...); err != nil || !strings.Contains(out, "service output") {
			t.Fatalf("service %s = %q, %v", op, out, err)
		}
	}
	if len(be.serviceReqs) != 6 {
		t.Fatalf("service requests = %d", len(be.serviceReqs))
	}
	logsReq := be.serviceReqs[1]
	if logsReq.Service != "web" || logsReq.Environment != "prod" || logsReq.Operation != "logs" || logsReq.Tail != 25 || logsReq.ApprovalID != "ap-1" {
		t.Fatalf("service logs request: %+v", logsReq)
	}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newServiceCmd, "status", "web"); err != nil || out != "service output" {
		t.Fatalf("service text = %q, %v", out, err)
	}
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newServiceCmd, "list"); err == nil {
		t.Fatal("service list error swallowed")
	}
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newServiceCmd, "status", "web"); err == nil {
		t.Fatal("service execute error swallowed")
	}
}

func TestCoverageBatchAndWorkflowCLI(t *testing.T) {
	be := &opsCoverageBackend{}
	common := []string{"echo", "hello", "world",
		"--host", "node1,node2", "--group", "web", "--tag", "env=prod", "--attr", "zone=a",
		"--strategy", "parallel", "--concurrency", "2", "--batch-size", "1", "--canary", "1",
		"--interval", "2s", "--failure-threshold", "1", "--failure-ratio", "0.5", "--on-policy", "deny", "--approval", "ap-1"}
	out, _, err := runCLICommandWith(t, "json", be, (*env).newBatchCmd, append([]string{"plan"}, common...)...)
	if err != nil || !strings.Contains(out, "sha256:batchplan") {
		t.Fatalf("batch plan = %q, %v", out, err)
	}
	if len(be.batchReqs) != 1 {
		t.Fatalf("batch plan calls = %d", len(be.batchReqs))
	}
	req := be.batchReqs[0]
	if req.Command != "echo hello world" || strings.Join(req.Names, ",") != "node1,node2" || strings.Join(req.Groups, ",") != "web" ||
		req.Tags["env"] != "prod" || req.Attributes["zone"] != "a" || req.Strategy != "parallel" || req.Concurrency != 2 ||
		req.BatchSize != 1 || req.Canary != 1 || req.Interval != 2*time.Second || req.FailureThreshold != 1 ||
		req.FailureRatio != 0.5 || req.OnPolicy != "deny" || req.ApprovalID != "ap-1" || req.PlanHash != "" {
		t.Fatalf("batch plan request: %+v", req)
	}
	// Text mode prints only the digest for a plan.
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newBatchCmd, "plan", "uptime"); err != nil || !strings.Contains(out, "sha256:batchplan") || strings.Contains(out, "{") {
		t.Fatalf("batch plan text = %q, %v", out, err)
	}
	// Run executes with the frozen plan hash.
	out, _, err = runCLICommandWith(t, "json", be, (*env).newBatchCmd, append([]string{"run"}, common...)...)
	if err != nil || !strings.Contains(out, "succeeded") {
		t.Fatalf("batch run json = %q, %v", out, err)
	}
	if len(be.batchExecs) != 1 || be.batchExecs[0].PlanHash != "sha256:batchplan" {
		t.Fatalf("batch execute requests: %+v", be.batchExecs)
	}
	if out, _, err := runCLICommandWith(t, "text", be, (*env).newBatchCmd, "run", "uptime"); err != nil || out != "h1\tok\n" {
		t.Fatalf("batch run text = %q, %v", out, err)
	}
	// Bad tag and attr selectors never reach the backend.
	before := len(be.batchReqs) + len(be.batchExecs)
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newBatchCmd, "plan", "uptime", "--tag", "bad"); err == nil {
		t.Fatal("invalid --tag accepted")
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newBatchCmd, "run", "uptime", "--attr", "bad"); err == nil {
		t.Fatal("invalid --attr accepted")
	}
	if len(be.batchReqs)+len(be.batchExecs) != before {
		t.Fatal("backend called for invalid batch selectors")
	}
	// Backend failures surface for plan and execute.
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newBatchCmd, "plan", "uptime"); err == nil {
		t.Fatal("batch plan error swallowed")
	}
	if _, _, err := runCLICommandWith(t, "json", &opsCoverageBackend{err: errors.New("boom")}, (*env).newBatchCmd, "run", "uptime"); err == nil {
		t.Fatal("batch run error swallowed")
	}

	out, _, err = runCLICommandWith(t, "json", be, (*env).newWorkflowCmd, "list")
	if err != nil || !strings.Contains(out, "release") {
		t.Fatalf("workflow list = %q, %v", out, err)
	}
	out, _, err = runCLICommandWith(t, "json", be, (*env).newWorkflowCmd, "plan", "release", "--param", "version=1.2.3")
	if err != nil || !strings.Contains(out, "sha256:wfplan") {
		t.Fatalf("workflow plan = %q, %v", out, err)
	}
	if len(be.workflowPlan) != 1 || be.workflowPlan[0].Workflow != "release" || be.workflowPlan[0].Params["version"] != "1.2.3" {
		t.Fatalf("workflow plan requests: %+v", be.workflowPlan)
	}
	out, _, err = runCLICommandWith(t, "json", be, (*env).newWorkflowCmd, "run", "release", "--param", "version=1.2.3", "--approval", "ap-1")
	if err != nil || !strings.Contains(out, "succeeded") {
		t.Fatalf("workflow run = %q, %v", out, err)
	}
	if len(be.workflowRuns) != 1 {
		t.Fatalf("workflow runs = %d", len(be.workflowRuns))
	}
	wfRun := be.workflowRuns[0]
	if wfRun.Workflow != "release" || wfRun.Params["version"] != "1.2.3" || wfRun.ApprovalID != "ap-1" || wfRun.PlanHash != "sha256:wfplan" {
		t.Fatalf("workflow run request: %+v", wfRun)
	}
	// Invalid parameters are rejected for plan and run.
	before = len(be.workflowPlan) + len(be.workflowRuns)
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newWorkflowCmd, "plan", "release", "--param", "oops"); err == nil {
		t.Fatal("workflow plan invalid param accepted")
	}
	if _, _, err := runCLICommandWith(t, "json", be, (*env).newWorkflowCmd, "run", "release", "--param", "oops"); err == nil {
		t.Fatal("workflow run invalid param accepted")
	}
	if len(be.workflowPlan)+len(be.workflowRuns) != before {
		t.Fatal("backend called for invalid workflow params")
	}
	// Backend failure on plan aborts run before WorkflowRun is called.
	failing := &opsCoverageBackend{err: errors.New("boom")}
	if _, _, err := runCLICommandWith(t, "json", failing, (*env).newWorkflowCmd, "list"); err == nil {
		t.Fatal("workflow list error swallowed")
	}
	if _, _, err := runCLICommandWith(t, "json", failing, (*env).newWorkflowCmd, "plan", "release"); err == nil {
		t.Fatal("workflow plan error swallowed")
	}
	if _, _, err := runCLICommandWith(t, "json", failing, (*env).newWorkflowCmd, "run", "release"); err == nil {
		t.Fatal("workflow run error swallowed")
	}
	if len(failing.workflowRuns) != 0 {
		t.Fatal("workflow run reached backend after plan failure")
	}
}
