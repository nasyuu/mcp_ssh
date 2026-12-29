package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

func coverageShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

// remoteFakeBinaries installs a fake CLI inside the isolated SSH fixture root
// so that commands executed by the fake server resolve it through the server's
// own PATH. State paths are embedded because the server builds a fresh
// environment rather than inheriting the test process environment.
func remoteFakeBinaries(t *testing.T, bin, name, script, state, logFile string) {
	t.Helper()
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	prelude := "FAKE_LOG=" + coverageShellQuote(logFile) + "\nFAKE_STATE=" + coverageShellQuote(state) + "\nexport FAKE_LOG FAKE_STATE\n"
	if err := os.WriteFile(filepath.Join(bin, name), []byte(prelude+script), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestCoverageClusterRemoteActions(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	a.SetConfirmHuman(func(context.Context, policy.ClientInfo, app.Subject) (bool, error) { return true, nil })
	bin := filepath.Join(f.env.Root(), "bin")
	state := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "calls.log")
	remoteFakeBinaries(t, bin, "kubectl", coverageKubectlScript, state, logFile)
	remoteFakeBinaries(t, bin, "helm", fakeHelmScript, state, logFile)

	cl := a.Cluster()
	res, err := cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "probe", Host: "node"})
	if err != nil || res.Probe == nil || !res.Probe.Available || res.Probe.Server != "v1.30.0" || !res.Probe.Helm {
		t.Fatalf("remote probe = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "contexts", Host: "node"})
	if err != nil || len(res.Contexts) != 2 || res.Contexts[0] != "cluster-a" {
		t.Fatalf("remote contexts = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "get", Host: "node", Kind: "deployments", Namespace: "prod"})
	if err != nil || res.List == nil || len(res.List.Items) == 0 {
		t.Fatalf("remote get = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "logs", Host: "node", Namespace: "prod", Pod: "web"})
	if err != nil || !strings.Contains(res.Logs, "[REDACTED]") || strings.Contains(res.Logs, "ops-secret") {
		t.Fatalf("remote logs = %+v, %v", res, err)
	}
	res, err = cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "exec", Host: "node", Namespace: "prod", Pod: "web", Command: []string{"echo", "hi"}})
	if err != nil || res.Exec == nil || !strings.Contains(res.Exec.Stdout, "hi") || strings.Contains(res.Exec.Stdout, "ops-secret") {
		t.Fatalf("remote exec = %+v, %v", res, err)
	}
	// A failing remote command exercises the non-zero exit mapping.
	if _, err := cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "get", Host: "node", Kind: "deployment", Name: "broken", Namespace: "prod"}); err == nil {
		t.Fatal("remote failing command must return an error")
	}
	data, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read fake log: %v", err)
	}
	if !strings.Contains(string(data), "version -o json") || !strings.Contains(string(data), "helm version") {
		t.Fatalf("remote commands did not run through the fixture PATH: %q", string(data))
	}
}

// TestCoverageClusterActionsRejectUnknownHost ensures every facade action
// resolves the target before performing work; an unknown host must fail
// closed for reads and writes alike without invoking kubectl.
func TestCoverageClusterActionsRejectUnknownHost(t *testing.T) {
	f := newFixture(t, "")
	a := openApp(t, f)
	ctx := context.Background()
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	actions := []string{
		"probe", "contexts", "namespaces", "get", "describe", "events", "watch",
		"pods", "logs", "exec", "diagnose", "inspect", "trace",
		"configmap.list", "configmap.get", "configmap.edit", "configmap.compare",
		"configmap.references", "configmap.history", "configmap.rollback",
		"secret.metadata", "apply", "diff", "patch", "scale", "restart",
		"rollout.status", "rollout.history", "rollout.undo", "delete", "wait",
		"helm.list", "helm.status", "helm.values", "helm.template", "helm.install",
		"helm.upgrade", "helm.uninstall", "helm.history", "helm.rollback",
		"kustomize.build", "kustomize.apply", "kustomize.diff",
	}
	cl := a.Cluster()
	for _, action := range actions {
		t.Run(action, func(t *testing.T) {
			if _, err := cl.Execute(ctx, f.human, wire.ClusterRequest{Action: action, Host: "no-such-host"}); err == nil {
				t.Fatalf("action %q accepted an unknown host", action)
			}
		})
	}
	if _, err := cl.Execute(ctx, f.human, wire.ClusterRequest{Action: "no-such-action", Host: "node"}); err == nil {
		t.Fatal("unknown cluster action must be rejected")
	}
}
