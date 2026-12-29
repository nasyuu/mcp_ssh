package app_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

const covApp2WorkflowExtra = `
services:
  - name: wfproc
    environments:
      local:
        kind: process
        process: "true"
      absent:
        kind: process
        process: "mssh-cov-app2-wf-absent"
workflows:
  - name: wf-actions
    description: exercises every action kind
    params:
      - name: who
        type: string
        required: true
    steps:
      - id: service-ok
        action:
          kind: service
          service: wfproc
          environment: local
          operation: status
          timeout: 5s
      - id: service-exit
        action:
          kind: service
          service: wfproc
          environment: absent
          operation: status
        on_failure: continue
      - id: service-error
        action:
          kind: service
          service: wfproc
          environment: ghost
          operation: logs
        on_failure: continue
      - id: container-inspect
        action:
          kind: container
          operation: inspect
          request:
            container: web
            runtime: docker
        on_failure: continue
      - id: container-logs
        action:
          kind: container
          operation: logs
          request:
            id: web
            tail: 3
        on_failure: continue
      - id: container-action
        action:
          kind: container
          operation: restart
          request:
            container: web
        on_failure: continue
      - id: container-error
        action:
          kind: container
          operation: inspect
          request:
            container: broken
        on_failure: continue
      - id: container-missing
        action:
          kind: container
          operation: inspect
        on_failure: continue
      - id: cluster-text
        action:
          kind: cluster
          operation: describe
          request:
            kind: pod
            name: web
        on_failure: continue
      - id: cluster-exec
        action:
          kind: cluster
          operation: exec
          request:
            pod: web
            command: ["echo", "hi"]
        on_failure: continue
      - id: cluster-logs
        action:
          kind: cluster
          operation: logs
          request:
            pod: web
            tail: 3
        on_failure: continue
      - id: cluster-error
        action:
          kind: cluster
          operation: bogus
        on_failure: continue
      - id: cluster-bad-request
        action:
          kind: cluster
          operation: get
          request:
            tail: not-a-number
        on_failure: continue
`

// covApp2WorkflowApp opens an app with both fake docker and kubectl in PATH
// and no SSH hosts, for workflow actions that run locally.
func covApp2WorkflowApp(t *testing.T, extra string) (*app.App, string) {
	t.Helper()
	bin := t.TempDir()
	logFile := t.TempDir() + "/calls.log"
	for name, script := range map[string]string{"docker": covApp2DockerScript, "kubectl": covApp2KubectlScript} {
		if err := os.WriteFile(bin+"/"+name, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_LOG", logFile)
	t.Setenv("FAKE_FAIL", "broken")
	t.Setenv("FAKE_STDERR", "no such container")
	t.Setenv("FAKE_KUBECTL_BIN", bin+"/kubectl")
	dataDir := t.TempDir()
	writeFile(t, dataDir, "config.yaml", `
version: 1
mode: operations
credential_store:
  backend: file
hosts: []
`+extra)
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
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	t.Cleanup(func() { _ = a.Close() })
	return a, logFile
}

// TestCovApp2WorkflowActions exercises service, container and cluster actions
// through WorkflowRun, including their failure branches.
func TestCovApp2WorkflowActions(t *testing.T) {
	a, _ := covApp2WorkflowApp(t, covApp2WorkflowExtra)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	// Required workflow parameters are validated at plan time.
	if _, err := a.WorkflowPlan(ctx, human, wire.WorkflowPlanRequest{Workflow: "wf-actions"}); err == nil {
		t.Fatal("missing required workflow param should fail")
	}
	if _, err := a.WorkflowRun(ctx, human, wire.WorkflowRequest{Workflow: "wf-actions"}); err == nil {
		t.Fatal("running with missing required param should fail")
	}
	if _, err := a.WorkflowRun(ctx, human, wire.WorkflowRequest{Workflow: "ghost"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("unknown workflow run error = %v", err)
	}

	params := map[string]string{"who": "tester"}
	plan, err := a.WorkflowPlan(ctx, human, wire.WorkflowPlanRequest{Workflow: "wf-actions", Params: params})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	res, err := a.WorkflowRun(ctx, human, wire.WorkflowRequest{Workflow: "wf-actions", Params: params, PlanHash: plan.Digest})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Result == nil || len(res.Result.Steps) != 13 {
		t.Fatalf("unexpected result: %+v", res.Result)
	}
	byID := map[string]struct {
		status string
		output string
		err    string
	}{}
	for _, st := range res.Result.Steps {
		byID[st.ID] = struct {
			status string
			output string
			err    string
		}{st.Status, st.Output, st.Error}
	}
	expect := map[string]string{
		"service-ok":          "succeeded",
		"service-exit":        "failed",
		"service-error":       "failed",
		"container-inspect":   "succeeded",
		"container-logs":      "succeeded",
		"container-action":    "succeeded",
		"container-error":     "failed",
		"container-missing":   "failed",
		"cluster-text":        "succeeded",
		"cluster-exec":        "succeeded",
		"cluster-logs":        "succeeded",
		"cluster-error":       "failed",
		"cluster-bad-request": "failed",
	}
	for id, want := range expect {
		got := byID[id]
		if got.status != want {
			t.Errorf("step %s status = %q, want %q (err=%q)", id, got.status, want, got.err)
		}
	}
	if !strings.Contains(byID["container-inspect"].output, `"id":"abc"`) {
		t.Errorf("inspect output = %q", byID["container-inspect"].output)
	}
	if !strings.Contains(byID["container-logs"].output, "hello line") || strings.Contains(byID["container-logs"].output, "logsecret") {
		t.Errorf("logs output = %q", byID["container-logs"].output)
	}
	if byID["container-action"].output != "restart web ok" {
		t.Errorf("container action output = %q", byID["container-action"].output)
	}
	if !strings.Contains(byID["container-error"].err, "no such container") {
		t.Errorf("container error = %q", byID["container-error"].err)
	}
	if !strings.Contains(byID["container-missing"].err, "requires operation and container") {
		t.Errorf("container missing error = %q", byID["container-missing"].err)
	}
	if !strings.Contains(byID["service-exit"].err, "exited with code") {
		t.Errorf("service exit error = %q", byID["service-exit"].err)
	}
	if byID["cluster-text"].output == "" || byID["cluster-exec"].output == "" || byID["cluster-error"].err == "" || byID["cluster-bad-request"].err == "" {
		t.Errorf("cluster outputs: text=%q error=%q bad=%q", byID["cluster-text"].output, byID["cluster-error"].err, byID["cluster-bad-request"].err)
	}
}

// TestCovApp2WorkflowExecFailure covers failed exec tasks inside a workflow.
func TestCovApp2WorkflowExecFailure(t *testing.T) {
	f := newFixture(t, `
workflows:
  - name: exec-fail
    steps:
      - id: ghost
        action:
          kind: exec
          host: ghost
          command: "echo unreachable"
        on_failure: continue
      - id: nonzero
        action:
          kind: exec
          host: node
          command: "exit 3"
        on_failure: continue
`)
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	plan, err := a.WorkflowPlan(ctx, human, wire.WorkflowPlanRequest{Workflow: "exec-fail"})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	res, err := a.WorkflowRun(ctx, human, wire.WorkflowRequest{Workflow: "exec-fail", PlanHash: plan.Digest})
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Result == nil || len(res.Result.Steps) != 2 {
		t.Fatalf("unexpected result: %+v", res.Result)
	}
	for i, st := range res.Result.Steps {
		if st.Status != "failed" || st.Error == "" {
			t.Fatalf("step %d should fail with error: %+v", i, st)
		}
	}
	if res.Result.Steps[0].Error == "" || !strings.Contains(res.Result.Steps[0].Error, "host") {
		t.Fatalf("ghost host error = %q", res.Result.Steps[0].Error)
	}
}
