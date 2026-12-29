package api_test

import (
	"context"
	"testing"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// TestCoverageContainerExecuteValidation covers every container.execute
// dispatch branch using an unresolvable host, so the service rejects the
// request locally without contacting any container runtime.
func TestCoverageContainerExecuteValidation(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	var invalid struct{}
	if err := call(t, h.cli, ctx, "container.execute", "not-an-object", &invalid); err == nil {
		t.Fatal("container.execute accepted non-object params")
	} else {
		wantCode(t, err, errcode.CodeInvalidArgument)
	}

	ghostCode := errcode.CodeHostNotFound
	hostActions := []wire.ContainerRequest{
		{Host: "ghost", Action: "probe"},
		{Host: "ghost", Action: "containers.list"},
		{Host: "ghost", Action: "container.list"},
		{Host: "ghost", Action: "container.inspect"},
		{Host: "ghost", Action: "container.stats"},
		{Host: "ghost", Action: "container.processes"},
		{Host: "ghost", Action: "container.samples", Count: 1, IntervalMS: 1000},
		{Host: "ghost", Action: "mounts.lookup"},
		{Host: "ghost", Action: "container.mounts"},
		{Host: "ghost", Action: "networks.list"},
		{Host: "ghost", Action: "network.list"},
		{Host: "ghost", Action: "container.logs"},
		{Host: "ghost", Action: "container.run", Run: &container.RunRequest{}},
		{Host: "ghost", Action: "container.create", Run: &container.RunRequest{}},
		{Host: "ghost", Action: "container.start"},
		{Host: "ghost", Action: "container.stop"},
		{Host: "ghost", Action: "container.kill"},
		{Host: "ghost", Action: "container.pause"},
		{Host: "ghost", Action: "container.unpause"},
		{Host: "ghost", Action: "container.restart"},
		{Host: "ghost", Action: "container.rename"},
		{Host: "ghost", Action: "container.remove"},
		{Host: "ghost", Action: "container.exec", Command: []string{"true"}},
		{Host: "ghost", Action: "images.list"},
		{Host: "ghost", Action: "image.list"},
		{Host: "ghost", Action: "image.inspect"},
		{Host: "ghost", Action: "image.history"},
		{Host: "ghost", Action: "image.pull"},
		{Host: "ghost", Action: "image.push"},
		{Host: "ghost", Action: "image.tag"},
		{Host: "ghost", Action: "image.remove"},
		{Host: "ghost", Action: "image.save"},
		{Host: "ghost", Action: "image.load"},
		{Host: "ghost", Action: "compose.list"},
		{Host: "ghost", Action: "compose.validate", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.config", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.up", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.down", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.restart", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.stop", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "compose.logs", Compose: &container.ComposeFile{}},
		{Host: "ghost", Action: "container.shell.open", ID: "web"},
	}
	for _, req := range hostActions {
		var out wire.ContainerResponse
		err := call(t, h.cli, ctx, "container.execute", req, &out)
		if err == nil {
			t.Fatalf("action %q with ghost host succeeded", req.Action)
		}
		wantCode(t, err, ghostCode)
	}

	// Container shell operations act on the in-memory shell registry and need
	// no host. An empty registry lists cleanly; unknown shell IDs are rejected.
	for _, action := range []string{"container.shell.list", "container.shells"} {
		var out wire.ContainerResponse
		mustCall(t, h.cli, ctx, "container.execute", wire.ContainerRequest{Action: action}, &out)
		if len(out.Shells) != 0 {
			t.Fatalf("%s returned %d shells", action, len(out.Shells))
		}
	}
	for _, action := range []string{
		"container.shell.info",
		"container.shell.input",
		"container.shell.handover",
		"container.shell.release",
		"container.shell.resize",
		"container.shell.close",
	} {
		var out wire.ContainerResponse
		err := call(t, h.cli, ctx, "container.execute", wire.ContainerRequest{Action: action, ShellID: "missing-shell"}, &out)
		wantCode(t, err, errcode.CodeNotFound)
	}

	// Validation branches that fail before any runtime is resolved.
	invalidCases := []wire.ContainerRequest{
		{Host: "local", Action: "probe", Transport: "bogus"},
		{Action: "bogus"},
		{Action: "container.run"},
		{Action: "container.create"},
		{Action: "container.exec"},
		{Action: "compose.validate"},
		{Action: "compose.config"},
		{Action: "compose.up"},
		{Action: "compose.down"},
		{Action: "compose.restart"},
		{Action: "compose.stop"},
		{Action: "compose.logs"},
		{Action: "container.shell.open"},
	}
	for _, req := range invalidCases {
		var out wire.ContainerResponse
		err := call(t, h.cli, ctx, "container.execute", req, &out)
		wantCode(t, err, errcode.CodeInvalidArgument)
	}
}

// TestCoverageContainerNativeExecute covers the native transport dispatch
// and its local validation branches.
func TestCoverageContainerNativeExecute(t *testing.T) {
	h := startHarness(t)
	ctx := context.Background()

	hostActions := []wire.ContainerRequest{
		{Transport: "native", Host: "ghost", Action: "probe"},
		{Transport: "native", Host: "ghost", Action: "containers.list"},
		{Transport: "native", Host: "ghost", Action: "container.list"},
		{Transport: "native", Host: "ghost", Action: "container.inspect"},
		{Transport: "native", Host: "ghost", Action: "container.logs"},
		{Transport: "native", Host: "ghost", Action: "networks.list"},
		{Transport: "native", Host: "ghost", Action: "network.list"},
		{Transport: "native", Host: "ghost", Action: "images.list"},
		{Transport: "native", Host: "ghost", Action: "image.list"},
		{Transport: "native", Host: "ghost", Action: "image.inspect"},
		{Transport: "native", Host: "ghost", Action: "image.history"},
		{Transport: "native", Host: "ghost", Action: "container.run", Run: &container.RunRequest{}},
		{Transport: "native", Host: "ghost", Action: "container.create", Run: &container.RunRequest{}},
		{Transport: "native", Host: "ghost", Action: "container.start"},
		{Transport: "native", Host: "ghost", Action: "container.stop"},
		{Transport: "native", Host: "ghost", Action: "container.kill"},
		{Transport: "native", Host: "ghost", Action: "container.pause"},
		{Transport: "native", Host: "ghost", Action: "container.unpause"},
		{Transport: "native", Host: "ghost", Action: "container.restart"},
		{Transport: "native", Host: "ghost", Action: "container.rename"},
		{Transport: "native", Host: "ghost", Action: "container.remove"},
	}
	for _, req := range hostActions {
		var out wire.ContainerResponse
		err := call(t, h.cli, ctx, "container.execute", req, &out)
		if err == nil {
			t.Fatalf("native action %q with ghost host succeeded", req.Action)
		}
		wantCode(t, err, errcode.CodeInvalidArgument)
	}

	for _, req := range []wire.ContainerRequest{
		{Transport: "native", Action: "container.run"},
		{Transport: "native", Action: "container.create"},
		{Transport: "native", Action: "bogus"},
	} {
		var out wire.ContainerResponse
		err := call(t, h.cli, ctx, "container.execute", req, &out)
		wantCode(t, err, errcode.CodeInvalidArgument)
	}

	// The invalid transport error must be reported as coded invalid argument.
	var out wire.ContainerResponse
	err := call(t, h.cli, ctx, "container.execute", wire.ContainerRequest{Transport: "bogus", Action: "probe"}, &out)
	wantCode(t, err, errcode.CodeInvalidArgument)
}
