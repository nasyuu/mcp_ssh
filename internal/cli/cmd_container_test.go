package cli_test

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"mssh/internal/cli"
	"mssh/internal/container"
	"mssh/internal/wire"
)

type containerShellFake struct {
	wire.Backend
	last wire.ContainerRequest
}

func (f *containerShellFake) ContainerExecute(_ context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	f.last = req
	switch req.Action {
	case "container.shell.open", "container.shell.info":
		return &wire.ContainerResponse{Shell: &container.ShellInfo{ID: "csh-1", Container: "web", Owner: "me"}}, nil
	case "container.shell.list":
		return &wire.ContainerResponse{Shells: []container.ShellInfo{{ID: "csh-1", Container: "web"}}}, nil
	default:
		return &wire.ContainerResponse{}, nil
	}
}

func runContainerCLI(t *testing.T, f *containerShellFake, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	root := cli.NewRootWithBackend(strings.NewReader(""), &out, &errOut, f)
	root.SetArgs(args)
	if err := root.Execute(); err != nil {
		t.Fatalf("%v: %v\nstderr: %s", args, err, errOut.String())
	}
	return out.String()
}

func TestContainerShellCLI(t *testing.T) {
	f := &containerShellFake{}
	_ = runContainerCLI(t, f, "container", "shell", "open", "web", "--shell", "/bin/bash", "--user", "app", "--workdir", "/srv", "--env", "A=1", "--rows", "30", "--cols", "100", "--no-tty")
	if f.last.Action != "container.shell.open" || f.last.Shell == nil {
		t.Fatalf("open request = %+v", f.last)
	}
	if sh := f.last.Shell; sh.Container != "web" || sh.Shell != "/bin/bash" || sh.User != "app" || sh.WorkDir != "/srv" || sh.Env["A"] != "1" || sh.Rows != 30 || sh.Cols != 100 || !sh.NoTTY {
		t.Fatalf("shell options = %+v", sh)
	}
	_ = runContainerCLI(t, f, "container", "shell", "input", "csh-1", "--text", "hello\n")
	if f.last.Action != "container.shell.input" || f.last.ShellID != "csh-1" || string(f.last.Input) != "hello\n" {
		t.Fatalf("input request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "shell", "input", "csh-1", "--base64", "aGkK")
	if string(f.last.Input) != "hi\n" {
		t.Fatalf("base64 input = %q", f.last.Input)
	}
	_ = runContainerCLI(t, f, "container", "shell", "handover", "csh-1", "bob", "--force")
	if f.last.Action != "container.shell.handover" || f.last.To != "bob" || !f.last.Force {
		t.Fatalf("handover request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "shell", "resize", "csh-1", "40", "120")
	if f.last.Action != "container.shell.resize" || f.last.Rows != 40 || f.last.Cols != 120 {
		t.Fatalf("resize request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "shell", "release", "csh-1")
	if f.last.Action != "container.shell.release" || f.last.ShellID != "csh-1" {
		t.Fatalf("release request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "shell", "close", "csh-1")
	if f.last.Action != "container.shell.close" || f.last.ShellID != "csh-1" {
		t.Fatalf("close request = %+v", f.last)
	}
	_ = runContainerCLI(t, f, "container", "shell", "list")
	if f.last.Action != "container.shell.list" {
		t.Fatalf("list request = %+v", f.last)
	}
}
