package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"mssh/internal/container"
	"mssh/internal/wire"
)

type covCli2ContainerBackend struct {
	wire.Backend
	reqs []wire.ContainerRequest
	res  *wire.ContainerResponse
	err  error
}

func (b *covCli2ContainerBackend) ContainerExecute(_ context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	b.reqs = append(b.reqs, req)
	if b.err != nil {
		return nil, b.err
	}
	if b.res != nil {
		return b.res, nil
	}
	return &wire.ContainerResponse{}, nil
}

func covCli2ContainerCLI(t *testing.T, be *covCli2ContainerBackend, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var out, errOut bytes.Buffer
	root := NewRootWithBackend(strings.NewReader(stdin), &out, &errOut, be)
	root.SetArgs(args)
	err := root.Execute()
	return out.String(), errOut.String(), err
}

func covCli2LastReq(t *testing.T, be *covCli2ContainerBackend) wire.ContainerRequest {
	t.Helper()
	if len(be.reqs) == 0 {
		t.Fatal("no container request recorded")
	}
	return be.reqs[len(be.reqs)-1]
}

func TestCovCli2ContainerSpec(t *testing.T) {
	if _, err := containerSpec(nil, &containerRunOptions{}); err == nil || !strings.Contains(err.Error(), "an image is required") {
		t.Fatalf("empty image error = %v", err)
	}

	opts := containerRunOptions{
		name: "web", user: "1000", workdir: "/app", network: "host", hostname: "box",
		restart: "always", entrypoint: "/bin/sh", envs: []string{"A=B"}, labels: []string{"k=v"},
		mounts: []string{"/src:/dst:ro", "vol:/data", "/src:/rw:rw"}, ports: []string{"8080:80", "127.0.0.1:53:53/udp"},
		memory: 1024, privileged: true, readOnlyRoot: true, tty: true, interactive: true,
		autoRemove: true, detach: false,
	}
	req, err := containerSpec([]string{"alpine", "echo", "hi"}, &opts)
	if err != nil {
		t.Fatalf("containerSpec: %v", err)
	}
	if req.Image != "alpine" || len(req.Command) != 2 || req.Name != "web" || req.User != "1000" ||
		req.WorkDir != "/app" || req.Network != "host" || req.Hostname != "box" || req.RestartPolicy != "always" ||
		req.Entrypoint != "/bin/sh" || len(req.Env) != 1 || len(req.Labels) != 1 || req.Memory != 1024 ||
		!req.Privileged || !req.ReadOnlyRoot || !req.Tty || !req.Interactive || !req.AutoRemove {
		t.Fatalf("spec = %+v", req)
	}
	if req.Detach == nil || *req.Detach {
		t.Fatalf("detach = %v", req.Detach)
	}
	if len(req.Mounts) != 3 || !req.Mounts[0].ReadOnly || req.Mounts[1].ReadOnly || req.Mounts[2].ReadOnly {
		t.Fatalf("mounts = %+v", req.Mounts)
	}
	if len(req.Ports) != 2 || req.Ports[0].ContainerPort != 80 || req.Ports[0].HostPort != 8080 {
		t.Fatalf("ports = %+v", req.Ports)
	}

	if _, err := containerSpec([]string{"alpine"}, &containerRunOptions{mounts: []string{"onlyone"}}); err == nil || !strings.Contains(err.Error(), "invalid mount onlyone") {
		t.Fatalf("invalid mount error = %v", err)
	}
	if _, err := containerSpec([]string{"alpine"}, &containerRunOptions{ports: []string{"bad"}}); err == nil || !strings.Contains(err.Error(), "invalid port mapping") {
		t.Fatalf("invalid port error = %v", err)
	}
}

func TestCovCli2ContainerRunCreateExec(t *testing.T) {
	be := &covCli2ContainerBackend{}
	containerRunFlags = containerRunOptions{}
	_, _, err := covCli2ContainerCLI(t, be, "",
		"--output", "json", "container", "run",
		"--name", "web", "--user", "u", "--workdir", "/w", "--network", "bridge", "--hostname", "h",
		"--restart", "no", "--entrypoint", "/bin/sh", "--env", "A=1", "--label", "l=v",
		"--mount", "/src:/dst:ro", "--mount", "vol:/data", "--port", "8080:80/tcp", "--memory", "2048",
		"--privileged", "--read-only", "--tty", "--interactive", "--rm", "--detach=false",
		"alpine", "sleep", "1")
	if err != nil {
		t.Fatalf("container run: %v", err)
	}
	req := covCli2LastReq(t, be)
	if req.Action != "container.run" || req.Run == nil || req.Run.Image != "alpine" || len(req.Run.Command) != 2 ||
		req.Run.Detach == nil || *req.Run.Detach || req.Run.Privileged != true || req.Run.ReadOnlyRoot != true ||
		len(req.Run.Mounts) != 2 || len(req.Run.Ports) != 1 || req.Run.Memory != 2048 {
		t.Fatalf("run request = %+v (spec %+v)", req, req.Run)
	}

	// create shares the spec builder and requires a valid mount.
	containerRunFlags = containerRunOptions{}
	_, _, err = covCli2ContainerCLI(t, be, "", "--output", "json", "container", "create", "alpine")
	if err != nil {
		t.Fatalf("container create: %v", err)
	}
	req = covCli2LastReq(t, be)
	if req.Action != "container.create" || req.Run == nil || req.Run.Image != "alpine" || req.Run.Detach == nil || !*req.Run.Detach {
		t.Fatalf("create request = %+v", req)
	}
	containerRunFlags = containerRunOptions{}
	_, _, err = covCli2ContainerCLI(t, be, "", "container", "run", "--mount", "bad", "alpine")
	if err == nil || !strings.Contains(err.Error(), "invalid mount") {
		t.Fatalf("run with bad mount error = %v", err)
	}
	if len(be.reqs) != 2 {
		t.Fatalf("invalid run should not reach backend, got %d requests", len(be.reqs))
	}

	// exec with literal text and a response renders stdout/stderr in text mode.
	be.res = &wire.ContainerResponse{Exec: &container.ExecResult{Stdout: "out-text", Stderr: "err-text", ExitCode: 0}}
	out, errOut, err := covCli2ContainerCLI(t, be, "",
		"container", "exec", "--user", "bob", "--workdir", "/tmp", "--env", "A=1", "--env", "INVALID", "--text", "hello",
		"c1", "--", "sh", "-c", "cat")
	if err != nil {
		t.Fatalf("container exec: %v", err)
	}
	if out != "out-text" || errOut != "err-text" {
		t.Fatalf("exec output = %q / %q", out, errOut)
	}
	req = covCli2LastReq(t, be)
	if req.Action != "container.exec" || req.ID != "c1" || len(req.Command) != 3 || req.Exec == nil ||
		req.Exec.User != "bob" || req.Exec.WorkDir != "/tmp" || req.Exec.Env["A"] != "1" ||
		string(req.Exec.Input) != "hello" {
		t.Fatalf("exec request = %+v (exec %+v)", req, req.Exec)
	}

	// exec base64 input.
	_, _, err = covCli2ContainerCLI(t, be, "", "--output", "json", "container", "exec", "--base64", "aGk=", "c1", "cat")
	if err != nil {
		t.Fatalf("exec base64: %v", err)
	}
	if got := string(covCli2LastReq(t, be).Exec.Input); got != "hi" {
		t.Fatalf("base64 input = %q", got)
	}
	// invalid base64.
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "exec", "--base64", "!!!", "c1", "cat"); err == nil || !strings.Contains(err.Error(), "base64 input is invalid") {
		t.Fatalf("exec invalid base64 error = %v", err)
	}
	// exec reads stdin when --stdin is passed.
	_, _, err = covCli2ContainerCLI(t, be, "piped-stdin", "--output", "json", "container", "exec", "--stdin", "c1", "cat")
	if err != nil {
		t.Fatalf("exec stdin: %v", err)
	}
	if got := string(covCli2LastReq(t, be).Exec.Input); got != "piped-stdin" {
		t.Fatalf("stdin input = %q", got)
	}

	// exec in json mode renders the result object.
	out, _, err = covCli2ContainerCLI(t, be, "", "--output", "json", "container", "exec", "--text", "x", "c1", "cat")
	if err != nil || !strings.Contains(out, `"stdout": "out-text"`) {
		t.Fatalf("exec json = %q, %v", out, err)
	}

	// Backend errors propagate.
	be.err = errors.New("daemon exploded")
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "probe"); err == nil || !strings.Contains(err.Error(), "daemon exploded") {
		t.Fatalf("probe error = %v", err)
	}
	be.err = nil
}

func TestCovCli2ContainerLifecycleActions(t *testing.T) {
	be := &covCli2ContainerBackend{}
	cases := []struct {
		args    []string
		action  string
		checkID string
		check   func(t *testing.T, req wire.ContainerRequest)
	}{
		{args: []string{"probe"}, action: "probe"},
		{args: []string{"list", "--all", "--host", "h1", "--runtime", "podman", "--transport", "native", "--approval", "ap1"}, action: "containers.list",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if !req.All || req.Host != "h1" || req.Runtime != "podman" || req.Transport != "native" || req.ApprovalID != "ap1" {
					t.Fatalf("list request = %+v", req)
				}
			}},
		{args: []string{"inspect", "c1"}, action: "container.inspect", checkID: "c1"},
		{args: []string{"logs", "c1", "--tail", "10", "--timestamps"}, action: "container.logs", checkID: "c1",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if req.Tail != 10 || !req.Timestamps {
					t.Fatalf("logs request = %+v", req)
				}
			}},
		{args: []string{"stats", "c1"}, action: "container.stats", checkID: "c1"},
		{args: []string{"stats", "c1", "--samples", "3", "--interval-ms", "250"}, action: "container.samples", checkID: "c1",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if req.Count != 3 || req.IntervalMS != 250 {
					t.Fatalf("samples request = %+v", req)
				}
			}},
		{args: []string{"processes", "c1"}, action: "container.processes", checkID: "c1"},
		{args: []string{"mounts", "/src", "--all"}, action: "mounts.lookup",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if req.Source != "/src" || !req.All {
					t.Fatalf("mounts request = %+v", req)
				}
			}},
		{args: []string{"networks"}, action: "networks.list"},
		{args: []string{"start", "c1"}, action: "container.start", checkID: "c1"},
		{args: []string{"stop", "c1"}, action: "container.stop", checkID: "c1"},
		{args: []string{"kill", "c1"}, action: "container.kill", checkID: "c1"},
		{args: []string{"pause", "c1"}, action: "container.pause", checkID: "c1"},
		{args: []string{"unpause", "c1"}, action: "container.unpause", checkID: "c1"},
		{args: []string{"restart", "c1"}, action: "container.restart", checkID: "c1"},
		{args: []string{"remove", "c1"}, action: "container.remove", checkID: "c1"},
		{args: []string{"rename", "c1", "c2"}, action: "container.rename", checkID: "c1",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if req.Args["name"] != "c2" {
					t.Fatalf("rename args = %+v", req.Args)
				}
			}},
	}
	for _, tc := range cases {
		be.res = nil
		args := append([]string{"--output", "json", "container"}, tc.args...)
		if _, _, err := covCli2ContainerCLI(t, be, "", args...); err != nil {
			t.Fatalf("container %v: %v", tc.args, err)
		}
		req := covCli2LastReq(t, be)
		if req.Action != tc.action {
			t.Fatalf("%v action = %q, want %q", tc.args, req.Action, tc.action)
		}
		if tc.checkID != "" && req.ID != tc.checkID {
			t.Fatalf("%v id = %q, want %q", tc.args, req.ID, tc.checkID)
		}
		if tc.check != nil {
			tc.check(t, req)
		}
	}

	// Text logs are printed verbatim.
	be.res = &wire.ContainerResponse{Logs: "container-log-line\n"}
	out, _, err := covCli2ContainerCLI(t, be, "", "container", "logs", "c1")
	if err != nil || out != "container-log-line\n" {
		t.Fatalf("text logs = %q, %v", out, err)
	}
	// Without logs the response object is rendered.
	be.res = &wire.ContainerResponse{}
	out, _, err = covCli2ContainerCLI(t, be, "", "--output", "json", "container", "logs", "c1")
	if err != nil || !strings.Contains(out, `"action"`) && out == "" {
		t.Fatalf("json logs = %q, %v", out, err)
	}
	// Text logs with empty response falls through to renderer.
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "logs", "c1"); err != nil {
		t.Fatalf("logs empty text: %v", err)
	}
}

func TestCovCli2ContainerShellCommands(t *testing.T) {
	be := &covCli2ContainerBackend{}

	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "open", "c1",
		"--shell", "/bin/bash", "--user", "u", "--workdir", "/w", "--env", "A=B", "--env", "C=D",
		"--no-tty", "--rows", "24", "--cols", "80"); err != nil {
		t.Fatalf("shell open: %v", err)
	}
	req := covCli2LastReq(t, be)
	sh := req.Shell
	if req.Action != "container.shell.open" || sh == nil || sh.Container != "c1" || sh.Shell != "/bin/bash" ||
		sh.User != "u" || sh.WorkDir != "/w" || sh.Env["A"] != "B" || sh.Env["C"] != "D" ||
		!sh.NoTTY || sh.Rows != 24 || sh.Cols != 80 {
		t.Fatalf("shell open request = %+v (shell %+v)", req, sh)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "shell", "open", "c1", "--env", "NOEQ"); err == nil || !strings.Contains(err.Error(), "must be KEY=VALUE") {
		t.Fatalf("shell open invalid env error = %v", err)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "list"); err != nil {
		t.Fatalf("shell list: %v", err)
	}
	if covCli2LastReq(t, be).Action != "container.shell.list" {
		t.Fatalf("shell list action = %q", covCli2LastReq(t, be).Action)
	}

	be.res = &wire.ContainerResponse{Shell: &container.ShellInfo{ID: "sh1", Screen: "screen-bytes"}}
	out, _, err := covCli2ContainerCLI(t, be, "", "container", "shell", "info", "sh1")
	if err != nil || out != "screen-bytes" {
		t.Fatalf("shell info text = %q, %v", out, err)
	}
	be.res = nil
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "info", "sh1"); err != nil {
		t.Fatalf("shell info json: %v", err)
	}
	if req := covCli2LastReq(t, be); req.Action != "container.shell.info" || req.ShellID != "sh1" {
		t.Fatalf("shell info request = %+v", req)
	}

	// input: text and base64; invalid base64.
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "input", "sh1", "--text", "typed"); err != nil {
		t.Fatalf("shell input text: %v", err)
	}
	if req := covCli2LastReq(t, be); req.Action != "container.shell.input" || req.ShellID != "sh1" || string(req.Input) != "typed" {
		t.Fatalf("shell input text request = %+v", req)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "input", "sh1", "--base64", "eA=="); err != nil {
		t.Fatalf("shell input base64: %v", err)
	}
	if got := string(covCli2LastReq(t, be).Input); got != "x" {
		t.Fatalf("shell input base64 = %q", got)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "shell", "input", "sh1", "--base64", "!!"); err == nil || !strings.Contains(err.Error(), "base64 input is invalid") {
		t.Fatalf("shell input bad base64 error = %v", err)
	}

	// handover with optional target and force.
	for _, tc := range []struct {
		args  []string
		wantT string
	}{
		{args: []string{"sh1"}, wantT: ""},
		{args: []string{"sh1", "bob", "--force"}, wantT: "bob"},
	} {
		full := append([]string{"--output", "json", "container", "shell", "handover"}, tc.args...)
		if _, _, err := covCli2ContainerCLI(t, be, "", full...); err != nil {
			t.Fatalf("shell handover %v: %v", tc.args, err)
		}
		req := covCli2LastReq(t, be)
		if req.Action != "container.shell.handover" || req.ShellID != "sh1" || req.To != tc.wantT || req.Force != (tc.wantT != "") {
			t.Fatalf("handover %v request = %+v", tc.args, req)
		}
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "release", "sh1"); err != nil {
		t.Fatalf("shell release: %v", err)
	}
	if req := covCli2LastReq(t, be); req.Action != "container.shell.release" || req.ShellID != "sh1" {
		t.Fatalf("shell release request = %+v", req)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "resize", "sh1", "30", "100"); err != nil {
		t.Fatalf("shell resize: %v", err)
	}
	if req := covCli2LastReq(t, be); req.Action != "container.shell.resize" || req.Rows != 30 || req.Cols != 100 {
		t.Fatalf("shell resize request = %+v", req)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "shell", "resize", "sh1", "x", "100"); err == nil || !strings.Contains(err.Error(), "rows must be an integer") {
		t.Fatalf("shell resize rows error = %v", err)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "shell", "resize", "sh1", "30", "y"); err == nil || !strings.Contains(err.Error(), "cols must be an integer") {
		t.Fatalf("shell resize cols error = %v", err)
	}
	if _, _, err := covCli2ContainerCLI(t, be, "", "--output", "json", "container", "shell", "close", "sh1"); err != nil {
		t.Fatalf("shell close: %v", err)
	}
	if req := covCli2LastReq(t, be); req.Action != "container.shell.close" || req.ShellID != "sh1" {
		t.Fatalf("shell close request = %+v", req)
	}
}

func TestCovCli2ContainerImagesAndCompose(t *testing.T) {
	be := &covCli2ContainerBackend{}
	cases := []struct {
		args   []string
		action string
		check  func(t *testing.T, req wire.ContainerRequest)
	}{
		{args: []string{"images", "list", "--all", "--host", "h", "--runtime", "podman", "--transport", "native", "--approval", "ap"},
			action: "images.list",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if !req.All || req.Host != "h" || req.Runtime != "podman" || req.Transport != "native" || req.ApprovalID != "ap" {
					t.Fatalf("images list request = %+v", req)
				}
			}},
		{args: []string{"images", "inspect", "img:1"}, action: "image.inspect", check: func(t *testing.T, req wire.ContainerRequest) {
			if req.Ref != "img:1" {
				t.Fatalf("inspect ref = %q", req.Ref)
			}
		}},
		{args: []string{"images", "history", "img:1"}, action: "image.history"},
		{args: []string{"images", "pull", "img:1"}, action: "image.pull"},
		{args: []string{"images", "push", "img:1"}, action: "image.push"},
		{args: []string{"images", "remove", "img:1"}, action: "image.remove"},
		{args: []string{"images", "tag", "img:1", "img:2"}, action: "image.tag", check: func(t *testing.T, req wire.ContainerRequest) {
			if req.Args["target"] != "img:2" {
				t.Fatalf("tag args = %+v", req.Args)
			}
		}},
		{args: []string{"images", "save", "img:1"}, action: "image.save"},
		{args: []string{"images", "load", "/tmp/img.tar"}, action: "image.load", check: func(t *testing.T, req wire.ContainerRequest) {
			if req.Path != "/tmp/img.tar" {
				t.Fatalf("load path = %q", req.Path)
			}
		}},
		{args: []string{"compose", "list"}, action: "compose.list"},
		{args: []string{"compose", "validate", "compose.yml", "-p", "proj", "--service", "a", "--service", "b"}, action: "compose.validate",
			check: func(t *testing.T, req wire.ContainerRequest) {
				if req.Compose == nil || req.Compose.File != "compose.yml" || req.Compose.Project != "proj" ||
					len(req.Services) != 2 || req.Services[0] != "a" || req.Services[1] != "b" {
					t.Fatalf("compose validate request = %+v", req)
				}
			}},
		{args: []string{"compose", "config", "-f", "other.yml"}, action: "compose.config", check: func(t *testing.T, req wire.ContainerRequest) {
			if req.Compose == nil || req.Compose.File != "other.yml" {
				t.Fatalf("compose config request = %+v", req)
			}
		}},
		{args: []string{"compose", "up", "compose.yml"}, action: "compose.up"},
		{args: []string{"compose", "down", "compose.yml"}, action: "compose.down"},
		{args: []string{"compose", "restart", "compose.yml"}, action: "compose.restart"},
		{args: []string{"compose", "stop", "compose.yml"}, action: "compose.stop"},
		{args: []string{"compose", "logs", "compose.yml", "--tail", "5", "--timestamps"}, action: "compose.logs", check: func(t *testing.T, req wire.ContainerRequest) {
			if req.Tail != 5 || !req.Timestamps {
				t.Fatalf("compose logs request = %+v", req)
			}
		}},
	}
	for _, tc := range cases {
		be.res = nil
		args := append([]string{"--output", "json", "container"}, tc.args...)
		if _, _, err := covCli2ContainerCLI(t, be, "", args...); err != nil {
			t.Fatalf("container %v: %v", tc.args, err)
		}
		req := covCli2LastReq(t, be)
		if req.Action != tc.action {
			t.Fatalf("%v action = %q, want %q", tc.args, req.Action, tc.action)
		}
		if tc.check != nil {
			tc.check(t, req)
		}
	}

	// compose logs text output.
	be.res = &wire.ContainerResponse{Logs: "compose-log\n"}
	out, _, err := covCli2ContainerCLI(t, be, "", "container", "compose", "logs", "compose.yml")
	if err != nil || out != "compose-log\n" {
		t.Fatalf("compose text logs = %q, %v", out, err)
	}
	// compose logs without logs falls through to JSON rendering.
	be.res = &wire.ContainerResponse{}
	out, _, err = covCli2ContainerCLI(t, be, "", "--output", "json", "container", "compose", "logs", "compose.yml")
	if err != nil || out == "" {
		t.Fatalf("compose json logs = %q, %v", out, err)
	}
	// image load text rendering path.
	be.res = nil
	if _, _, err := covCli2ContainerCLI(t, be, "", "container", "images", "load", "/tmp/img.tar"); err != nil {
		t.Fatalf("image load text: %v", err)
	}
}
