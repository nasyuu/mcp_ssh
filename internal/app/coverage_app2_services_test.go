package app_test

import (
	"context"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

const covApp2ServicesExtra = `
services:
  - name: worker
    description: local process service
    environments:
      local:
        kind: process
        process: "true"
      absent:
        kind: process
        process: "mssh-cov-app2-process-absent"
      unit:
        kind: systemd
        unit: demo
  - name: api
    description: container service
    environments:
      docker:
        kind: container
        runtime: docker
        container_name: api
  - name: web
    description: kubernetes service
    environments:
      prod:
        kind: kubernetes
        namespace: prod
        workload_kind: deployment
        workload_name: web
      pod:
        kind: kubernetes
        namespace: prod
        pod: web
`

// TestCovApp2ServicesListAndValidation covers ServiceList and the error paths
// of ServiceExecute that are resolved before any binding runs.
func TestCovApp2ServicesListAndValidation(t *testing.T) {
	a, _ := covApp2ContainerAppWithConfig(t, covApp2ServicesExtra)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	list, err := a.ServiceList(ctx)
	if err != nil {
		t.Fatalf("ServiceList: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("want 3 services, got %+v", list)
	}
	byName := map[string]wire.ServiceInfo{}
	for _, info := range list {
		byName[info.Name] = info
	}
	if byName["worker"].Description != "local process service" || len(byName["worker"].Environments) != 3 {
		t.Fatalf("worker info = %+v", byName["worker"])
	}
	if byName["worker"].Environments[0].Name != "absent" || byName["worker"].Environments[0].Kind != "process" {
		t.Fatalf("environments are not sorted: %+v", byName["worker"].Environments)
	}
	webEnvs := map[string]wire.ServiceEnvironmentInfo{}
	for _, env := range byName["web"].Environments {
		webEnvs[env.Name] = env
	}
	if webEnvs["prod"].Workload != "deployment/web" || webEnvs["prod"].Namespace != "prod" {
		t.Fatalf("web info = %+v", byName["web"])
	}
	if byName["api"].Environments[0].Container != "api" {
		t.Fatalf("api info = %+v", byName["api"])
	}

	for _, tc := range []struct {
		name string
		req  wire.ServiceRequest
		want string
	}{
		{"unsupported op", wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "explode"}, errcode.CodeInvalidArgument},
		{"missing service", wire.ServiceRequest{Service: "ghost", Environment: "local", Operation: "status"}, errcode.CodeNotFound},
		{"missing environment", wire.ServiceRequest{Service: "worker", Environment: "ghost", Operation: "status"}, errcode.CodeNotFound},
		{"process logs unsupported", wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "logs"}, errcode.CodeCapabilityUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := a.ServiceExecute(ctx, human, tc.req)
			if got := errcode.Code(err); got != tc.want {
				t.Fatalf("code = %q, want %q (err=%v)", got, tc.want, err)
			}
		})
	}
}

// TestCovApp2ServicesLocalProcess runs local process and systemd commands
// through ServiceExecute and checks the exit code mapping.
func TestCovApp2ServicesLocalProcess(t *testing.T) {
	a, _ := covApp2ContainerAppWithConfig(t, covApp2ServicesExtra)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	// "absent" matches no process: pgrep exits 1, which is reported as a
	// non-zero exit code instead of an error.
	resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "status"})
	if err != nil {
		t.Fatalf("status absent: %v", err)
	}
	if resp.ExitCode != 1 || resp.Kind != "process" || resp.Service != "worker" || resp.Environment != "absent" {
		t.Fatalf("status absent response = %+v", resp)
	}
	// Start with an always-exiting process returns success.
	resp, err = a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "local", Operation: "start"})
	if err != nil {
		t.Fatalf("start true: %v", err)
	}
	if resp.ExitCode != 0 || resp.Operation != "start" {
		t.Fatalf("start response = %+v", resp)
	}
	// Stop/restart of an absent process return the pkill exit status.
	if resp, err = a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "stop"}); err != nil {
		t.Fatalf("stop absent: %v", err)
	}
	if resp.ExitCode == 0 {
		t.Fatalf("stop absent should be non-zero: %+v", resp)
	}
	if _, err = a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "restart"}); err != nil {
		t.Fatalf("restart absent: %v", err)
	}

	// A local systemd status/logs command reports the shell's result. The
	// unit does not exist in the isolated environment; the request must not
	// fail with an internal error.
	if _, err = a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "unit", Operation: "status"}); err != nil {
		t.Fatalf("unit status: %v", err)
	}
	if _, err = a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "worker", Environment: "unit", Operation: "logs", Tail: 5}); err != nil {
		t.Fatalf("unit logs: %v", err)
	}
}

// TestCovApp2ServicesCommandCancellation covers the cancellation and timeout
// branches of local command execution, and the start failure branch.
func TestCovApp2ServicesCommandCancellation(t *testing.T) {
	a, _ := covApp2ContainerAppWithConfig(t, covApp2ServicesExtra)
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := a.ServiceExecute(cancelled, human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "status"})
	if errcode.Code(err) != errcode.CodeUnavailable || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("cancelled command error = %v", err)
	}

	expired, expire := context.WithTimeout(context.Background(), 0)
	defer expire()
	_, err = a.ServiceExecute(expired, human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "status"})
	if errcode.Code(err) != errcode.CodeCommandTimeout {
		t.Fatalf("timed out command error = %v", err)
	}

	t.Run("command cannot start", func(t *testing.T) {
		b, _ := covApp2ContainerAppWithConfig(t, covApp2ServicesExtra)
		// With no shell on PATH the local command fails to start and must be
		// reported as an unavailable capability.
		t.Setenv("PATH", t.TempDir())
		_, err := b.ServiceExecute(context.Background(), human, wire.ServiceRequest{Service: "worker", Environment: "absent", Operation: "status"})
		if errcode.Code(err) != errcode.CodeUnavailable || !strings.Contains(err.Error(), "could not start") {
			t.Fatalf("missing shell error = %v", err)
		}
	})
}

// TestCovApp2ServicesContainer covers every container binding operation.
func TestCovApp2ServicesContainer(t *testing.T) {
	a, _ := covApp2ContainerAppWithConfig(t, covApp2ServicesExtra)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	for _, op := range []string{"status", "logs", "start", "stop", "restart"} {
		t.Run(op, func(t *testing.T) {
			resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "api", Environment: "docker", Operation: op, Tail: 5})
			if err != nil {
				t.Fatalf("%s: %v", op, err)
			}
			if resp.Kind != "container" || resp.Service != "api" {
				t.Fatalf("%s response = %+v", op, resp)
			}
			switch op {
			case "status":
				if !strings.Contains(resp.Output, `"id":"abc"`) || !strings.Contains(resp.Output, "[REDACTED]") {
					t.Fatalf("inspect output = %q", resp.Output)
				}
			case "logs":
				if !strings.Contains(resp.Output, "hello line") {
					t.Fatalf("logs output = %q", resp.Output)
				}
			case "start", "stop", "restart":
				if resp.Output != op+" api ok" {
					t.Fatalf("%s output = %q", op, resp.Output)
				}
			}
		})
	}
}

// TestCovApp2ServicesKubernetes maps service operations onto cluster actions.
func TestCovApp2ServicesKubernetes(t *testing.T) {
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}

	t.Run("workload status", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "prod", Operation: "status"})
		if err != nil {
			t.Fatalf("k8s status: %v", err)
		}
		if resp.Kind != "kubernetes" || strings.TrimSpace(resp.Output) == "" {
			t.Fatalf("k8s status response = %+v", resp)
		}
	})

	t.Run("workload restart", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "prod", Operation: "restart"})
		if err != nil {
			t.Fatalf("k8s restart: %v", err)
		}
		if resp.Kind != "kubernetes" || strings.TrimSpace(resp.Output) == "" {
			t.Fatalf("k8s restart response = %+v", resp)
		}
	})

	t.Run("workload start scales up", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		if _, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "prod", Operation: "start"}); err != nil {
			t.Fatalf("k8s start: %v", err)
		}
	})

	t.Run("workload logs", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		if _, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "prod", Operation: "logs"}); err != nil {
			t.Fatalf("k8s workload logs: %v", err)
		}
	})

	t.Run("pod status", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "pod", Operation: "status"})
		if err != nil {
			t.Fatalf("k8s pod status: %v", err)
		}
		if resp.Kind != "kubernetes" || resp.Operation != "status" {
			t.Fatalf("k8s pod status response = %+v", resp)
		}
	})

	t.Run("logs", func(t *testing.T) {
		a := covApp2KubectlApp(t)
		if _, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "web", Environment: "pod", Operation: "logs"}); err != nil {
			t.Fatalf("k8s pod logs: %v", err)
		}
	})
}

// TestCovApp2ServicesRemoteHost runs a read-only process service over the
// isolated SSH fixture, covering the connect-and-exec branch.
func TestCovApp2ServicesRemoteHost(t *testing.T) {
	f := newFixture(t, `
services:
  - name: remote
    environments:
      prod:
        kind: process
        host: node
        process: "mssh-cov-app2-remote-absent"
`)
	a := openApp(t, f)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	if err := a.Unlock(ctx, []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	resp, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "remote", Environment: "prod", Operation: "status"})
	if err != nil {
		t.Fatalf("remote status: %v", err)
	}
	if resp.ExitCode == 0 {
		t.Fatalf("absent remote process should exit non-zero: %+v", resp)
	}
	if resp.Service != "remote" || resp.Kind != "process" {
		t.Fatalf("remote response = %+v", resp)
	}
	// A remote restart also returns a non-zero exit code and must not fail
	// with an internal error; the start command is harmless.
	if _, err := a.ServiceExecute(ctx, human, wire.ServiceRequest{Service: "remote", Environment: "prod", Operation: "restart"}); err != nil {
		t.Fatalf("remote restart: %v", err)
	}
}

var _ = app.Subject{}
