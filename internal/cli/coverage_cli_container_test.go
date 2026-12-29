package cli

import (
	"context"
	"errors"
	"strings"
	"testing"

	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

type containerCoverageBackend struct {
	wire.Backend
	err  error
	reqs []wire.ContainerRequest
}

func (b *containerCoverageBackend) ContainerExecute(_ context.Context, req wire.ContainerRequest) (*wire.ContainerResponse, error) {
	b.reqs = append(b.reqs, req)
	if b.err != nil {
		return nil, b.err
	}
	res := &wire.ContainerResponse{}
	switch req.Action {
	case "images.list":
		res.Images = []container.Image{{ID: "sha256:x", Repository: "nginx", Tag: "latest", Runtime: "docker"}}
	case "image.inspect":
		res.Image = &container.ImageInspect{ID: "sha256:x", RepoTags: []string{"nginx:latest"}, Runtime: "docker"}
	case "image.history":
		res.History = []container.ImageHistoryEntry{{ID: "sha256:x", CreatedBy: "cmd"}}
	case "image.save":
		res.Saved = []byte("tar-bytes")
	case "image.load":
		res.Loaded = "sha256:x"
	case "compose.list":
		res.Projects = []container.ComposeProject{{Name: "proj", Status: "running"}}
	case "compose.validate", "compose.config", "compose.up", "compose.down", "compose.restart", "compose.stop", "compose.logs":
		res.Compose = &container.ComposeConfig{Name: "proj"}
		if req.Action == "compose.logs" {
			res.Logs = "compose-log-line\n"
		}
	}
	return res, nil
}

func runContainerCmd(t *testing.T, format string, backend wire.Backend, args ...string) (string, error) {
	t.Helper()
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: format}, strings.NewReader(""), &out, &errOut, backend)
	cmd := e.newContainerCmd()
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(""))
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	err := cmd.Execute()
	return out.String(), err
}

func TestCoverageCLIContainerSpec(t *testing.T) {
	if _, err := containerSpec(nil, &containerRunOptions{}); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("containerSpec without image error = %v", err)
	}
	if _, err := containerSpec([]string{"nginx"}, &containerRunOptions{mounts: []string{"only-source"}}); err == nil || !strings.Contains(err.Error(), "invalid mount") {
		t.Fatalf("containerSpec bad mount error = %v", err)
	}
	if _, err := containerSpec([]string{"nginx"}, &containerRunOptions{ports: []string{"bad-port"}}); err == nil || errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("containerSpec bad port error = %v", err)
	}
	o := &containerRunOptions{
		name: "n", user: "u", workdir: "/w", network: "none", hostname: "h", restart: "always",
		entrypoint: "ep", envs: []string{"A=1"}, labels: []string{"l=1"}, memory: 65536, privileged: true,
		readOnlyRoot: true, tty: true, interactive: true, autoRemove: true,
		mounts: []string{"/data:/data:ro", "/cache:/cache", "/a:/b:rw"},
		ports:  []string{"8080", "127.0.0.1:9090:90", "9000:90/tcp"},
	}
	req, err := containerSpec([]string{"nginx", "run", "-it"}, o)
	if err != nil {
		t.Fatalf("containerSpec: %v", err)
	}
	if req.Image != "nginx" || len(req.Command) != 2 || req.Name != "n" || req.User != "u" || req.WorkDir != "/w" {
		t.Fatalf("containerSpec fields = %+v", req)
	}
	if req.Network != "none" || req.Hostname != "h" || req.RestartPolicy != "always" || req.Entrypoint != "ep" {
		t.Fatalf("containerSpec runtime fields = %+v", req)
	}
	if len(req.Env) != 1 || len(req.Labels) != 1 || req.Memory != 65536 || !req.Privileged || !req.ReadOnlyRoot || !req.Tty || !req.Interactive || !req.AutoRemove {
		t.Fatalf("containerSpec flags = %+v", req)
	}
	if req.Detach == nil || *req.Detach {
		t.Fatalf("containerSpec detach = %v", req.Detach)
	}
	if len(req.Mounts) != 3 || !req.Mounts[0].ReadOnly || req.Mounts[1].ReadOnly || req.Mounts[2].ReadOnly {
		t.Fatalf("containerSpec mounts = %+v", req.Mounts)
	}
	if req.Mounts[0].Source != "/data" || req.Mounts[0].Target != "/data" || req.Mounts[1].Target != "/cache" {
		t.Fatalf("containerSpec mount fields = %+v", req.Mounts)
	}
	if len(req.Ports) != 3 {
		t.Fatalf("containerSpec ports = %+v", req.Ports)
	}
	if req.Ports[0].ContainerPort != 8080 || req.Ports[1].HostIP != "127.0.0.1" || req.Ports[1].HostPort != 9090 || req.Ports[1].ContainerPort != 90 || req.Ports[2].Protocol != "tcp" {
		t.Fatalf("containerSpec port fields = %+v", req.Ports)
	}
}

func TestCoverageCLIContainerImagesCommands(t *testing.T) {
	b := &containerCoverageBackend{}
	cases := [][]string{
		{"images", "list"},
		{"images", "list", "--all"},
		{"images", "inspect", "nginx:latest"},
		{"images", "history", "nginx:latest"},
		{"images", "pull", "nginx:latest"},
		{"images", "push", "nginx:latest"},
		{"images", "remove", "nginx:latest"},
		{"images", "tag", "nginx:latest", "local:dev"},
		{"images", "save", "nginx:latest"},
		{"images", "load", "/tmp/image.tar"},
	}
	for _, args := range cases {
		for _, format := range []string{"text", "json"} {
			out, err := runContainerCmd(t, format, b, args...)
			if err != nil {
				t.Fatalf("%v %s: %v", args, format, err)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v %s produced no output", args, format)
			}
		}
	}
	if len(b.reqs) == 0 {
		t.Fatal("no backend requests recorded")
	}
	found := map[string]bool{}
	for _, req := range b.reqs {
		found[req.Action] = true
	}
	for _, action := range []string{"images.list", "image.inspect", "image.history", "image.pull", "image.push", "image.remove", "image.tag", "image.save", "image.load"} {
		if !found[action] {
			t.Fatalf("action %s was not requested", action)
		}
	}
	if _, err := runContainerCmd(t, "text", &containerCoverageBackend{err: errors.New("boom")}, "images", "list"); err == nil {
		t.Fatal("images list backend error should propagate")
	}
}

func TestCoverageCLIContainerComposeCommands(t *testing.T) {
	b := &containerCoverageBackend{}
	cases := [][]string{
		{"compose", "list"},
		{"compose", "validate", "compose.yaml"},
		{"compose", "config", "compose.yaml"},
		{"compose", "up", "compose.yaml"},
		{"compose", "down", "compose.yaml"},
		{"compose", "restart", "compose.yaml"},
		{"compose", "stop", "compose.yaml"},
		{"compose", "logs", "compose.yaml"},
	}
	for _, args := range cases {
		for _, format := range []string{"text", "json"} {
			out, err := runContainerCmd(t, format, b, args...)
			if err != nil {
				t.Fatalf("%v %s: %v", args, format, err)
			}
			if strings.TrimSpace(out) == "" {
				t.Fatalf("%v %s produced no output", args, format)
			}
		}
	}
	// Text logs print the logs verbatim.
	out, err := runContainerCmd(t, "text", b, "compose", "logs", "compose.yaml")
	if err != nil || out != "compose-log-line\n" {
		t.Fatalf("compose logs output = %q err=%v", out, err)
	}
	// Compose flags are forwarded.
	if _, err := runContainerCmd(t, "text", b, "compose", "logs", "--file", "c.yaml", "--project", "p", "--service", "web", "--tail", "10", "--timestamps"); err != nil {
		t.Fatalf("compose logs flags: %v", err)
	}
	last := b.reqs[len(b.reqs)-1]
	if last.Compose == nil || last.Compose.File != "c.yaml" || last.Compose.Project != "p" || len(last.Services) != 1 || last.Services[0] != "web" || last.Tail != 10 || !last.Timestamps {
		t.Fatalf("compose logs request = %+v", last)
	}
	if _, err := runContainerCmd(t, "text", &containerCoverageBackend{err: errors.New("boom")}, "compose", "list"); err == nil {
		t.Fatal("compose list backend error should propagate")
	}
}

func TestCoverageCLIContainerHostFlagsForwarded(t *testing.T) {
	b := &containerCoverageBackend{}
	var out, errOut strings.Builder
	e := newEnv(&globalFlags{output: "text"}, strings.NewReader(""), &out, &errOut, b)
	cmd := e.newContainerCmd()
	cmd.SetArgs([]string{"images", "list", "--host", "web-1", "--runtime", "podman", "--transport", "native", "--approval", "ap-1"})
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	if err := cmd.Execute(); err != nil {
		t.Fatalf("images list with flags: %v", err)
	}
	req := b.reqs[len(b.reqs)-1]
	if req.Action != "images.list" || req.Host != "web-1" || req.Runtime != "podman" || req.Transport != "native" || req.ApprovalID != "ap-1" {
		t.Fatalf("forwarded request = %+v", req)
	}
}

func TestCoverageCLIContainerSpecInvalidPorts(t *testing.T) {
	for _, port := range []string{"a:b:c:d", "a:80", "80:a", "127.0.0.1:a:80"} {
		if _, err := parsePortSpec(port); err == nil {
			t.Fatalf("parsePortSpec(%q) should fail", port)
		}
	}
	spec, err := parsePortSpec("127.0.0.1:8080:80/udp")
	if err != nil || spec.Protocol != "udp" || spec.HostIP != "127.0.0.1" || spec.HostPort != 8080 || spec.ContainerPort != 80 {
		t.Fatalf("parsePortSpec = %+v, %v", spec, err)
	}
}
