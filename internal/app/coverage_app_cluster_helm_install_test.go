package app_test

import (
	"context"
	"os"
	"strings"
	"testing"

	"mssh/internal/wire"
)

func TestCoverageClusterHelmInstallUsesInstall(t *testing.T) {
	a, _ := openClusterCoverageApp(t)
	ctx := context.Background()
	human := coverageHuman()
	if _, err := a.Cluster().Execute(ctx, human, wire.ClusterRequest{Action: "helm.install", Namespace: "prod", Release: "web", Chart: "./chart"}); err != nil {
		t.Fatalf("helm.install: %v", err)
	}
	logData, err := os.ReadFile(os.Getenv("FAKE_LOG"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logData), "helm --kubeconfig") && !strings.Contains(string(logData), "helm ") {
		t.Fatalf("no helm call recorded: %s", logData)
	}
	if strings.Contains(string(logData), "helm --kubeconfig "+""+" upgrade") {
		t.Fatalf("unexpected upgrade call: %s", logData)
	}
	// The install action must execute the helm install subcommand, not upgrade
	// (upgrade without --install fails for a release that does not exist yet).
	lines := strings.Split(strings.TrimSpace(string(logData)), "\n")
	found := false
	for _, line := range lines {
		if strings.HasPrefix(line, "helm ") && strings.Contains(line, " install web ./chart") {
			found = true
		}
	}
	if !found {
		t.Fatalf("helm.install did not run install, log:\n%s", logData)
	}
}
