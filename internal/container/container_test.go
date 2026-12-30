package container

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
)

type call struct {
	argv  []string
	stdin []byte
}

type fakeRunner struct {
	calls  []call
	handle func(argv []string) (stdout, stderr string, exit int)
}

func (f *fakeRunner) Run(_ context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, call{argv: append([]string(nil), argv...), stdin: stdin})
	if f.handle == nil {
		return nil, nil, 0, nil
	}
	out, errOut, exit := f.handle(argv)
	return []byte(out), []byte(errOut), exit, nil
}

func TestQuoteAndDetectWithCache(t *testing.T) {
	if got, want := Quote([]string{"a", "b c", "d'e"}), `'a' 'b c' 'd'\''e'`; got != want {
		t.Fatalf("Quote = %s, want %s", got, want)
	}
	r := &fakeRunner{}
	r.handle = func(argv []string) (string, string, int) {
		switch strings.Join(argv, " ") {
		case "docker version --format {{.Client.Version}}":
			return "24.0.7\n", "", 0
		case "docker context show":
			return "default\n", "", 0
		case "docker info --format {{.Host.Security.Rootless}}":
			return "false\n", "", 0
		case "docker compose version":
			return "v2.24.0\n", "", 0
		case "podman version --format {{.Client.Version}}", "podman --version":
			return "", "command not found", 127
		case "nerdctl version --format {{.Client.Version}}", "nerdctl --version":
			return "", "command not found", 127
		}
		return "", "unexpected " + strings.Join(argv, " "), 1
	}
	d := NewDetector(r)
	got := d.Detect(context.Background(), "node")
	if len(got) != 3 || got[0].Runtime != "docker" || !got[0].Available || got[0].Version != "24.0.7" || got[0].Context != "default" || !got[0].Compose {
		t.Fatalf("unexpected docker probe: %+v", got[0])
	}
	if got[1].Available || got[2].Available || got[1].Error == "" {
		t.Fatalf("podman/nerdctl should be unavailable: %+v", got[1:])
	}
	n := len(r.calls)
	_ = d.Detect(context.Background(), "node")
	if len(r.calls) != n {
		t.Fatalf("second Detect should use cache")
	}
	d.Invalidate("node")
	_ = d.Detect(context.Background(), "node")
	if len(r.calls) == n {
		t.Fatalf("Detect after invalidate should re-probe")
	}
}

func TestRunArgsAndSensitiveChecks(t *testing.T) {
	c := NewClient("docker", &fakeRunner{})
	req := RunRequest{
		Name: "web", Image: "nginx:1.25", Command: []string{"nginx", "-g", "daemon off;"},
		User: "1000", WorkDir: "/app", Env: []string{"A=1"}, Labels: []string{"app=web"},
		Mounts:        []MountSpec{{Source: "/data", Target: "/data", ReadOnly: true}, {Source: "cache", Target: "/cache"}},
		Ports:         []PortSpec{{HostPort: 8080, ContainerPort: 80}},
		RestartPolicy: "unless-stopped", Memory: 1 << 30, NanoCPUs: 2_000_000_000,
		ReadOnlyRoot: true,
	}
	argv, err := c.RunArgs(req)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(argv, " ")
	for _, want := range []string{"docker run -d --name web -u 1000 -w /app --restart unless-stopped --memory 1073741824 --cpus 2.00 --read-only -e A=1 --label app=web",
		"--mount type=bind,source=/data,target=/data,readonly", "--mount type=volume,source=cache,target=/cache", "-p 8080:80 nginx:1.25 nginx -g daemon off;"} {
		if !strings.Contains(joined, want) {
			t.Errorf("argv missing %q: %s", want, joined)
		}
	}
	createArgs, err := c.CreateArgs(RunRequest{Name: "c", Image: "alpine", AutoRemove: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range createArgs {
		if a == "-d" || a == "--rm" {
			t.Fatalf("create must not include %s", a)
		}
	}
	if _, err := c.RunArgs(RunRequest{Image: "alpine", Ports: []PortSpec{{ContainerPort: 70000}}}); err == nil {
		t.Fatalf("expected port validation error")
	}
	if _, err := c.RunArgs(RunRequest{Image: "alpine", Mounts: []MountSpec{{Type: "volume", Target: "/x"}}}); err == nil {
		t.Fatalf("expected mount source validation error")
	}
	if !SensitiveMount(MountSpec{Source: "/var/run/docker.sock", Target: "/var/run/docker.sock"}) {
		t.Fatalf("docker socket mount must be sensitive")
	}
	if !SensitiveMount(MountSpec{Source: "/host", Target: "/etc"}) {
		t.Fatalf("/etc mount must be sensitive")
	}
	if SensitiveMount(MountSpec{Source: "/data", Target: "/data"}) {
		t.Fatalf("regular data mount should not be sensitive")
	}
	if !SensitiveEnv([]string{"MYSQL_PASSWORD=x"}) || SensitiveEnv([]string{"APP_ENV=prod"}) {
		t.Fatalf("secret env detection wrong")
	}
}

func TestListInspectStatsExec(t *testing.T) {
	r := &fakeRunner{handle: func(argv []string) (string, string, int) {
		key := strings.Join(argv[1:], " ")
		switch {
		case key == "ps --no-trunc --format {{json .}} -a":
			return `{"ID":"abc123","Names":"web","Image":"nginx","Command":"nginx","State":"running","Status":"Up 5 minutes","CreatedAt":"2026-01-01 00:00:00 +0000 UTC","Ports":"0.0.0.0:8080->80/tcp","Labels":"app=web"}` + "\n", "", 0
		case key == "inspect web":
			return `[{"Id":"abc123","Name":"/web","Created":"2026-01-01T00:00:00Z","Image":"sha256:img","RestartCount":2,"State":{"Status":"running","Running":true,"OOMKilled":true,"Pid":42,"ExitCode":137,"StartedAt":"2026-01-01T00:00:01Z","Health":{"Status":"unhealthy","Log":[{"Output":"probe failed"}]}},"Config":{"Image":"nginx:1.25","User":"nginx","WorkingDir":"/app","Env":["PATH=/usr/bin","TOKEN=secret"],"Labels":{"app":"web"},"Cmd":["nginx"]},"HostConfig":{"Privileged":true,"CapAdd":["NET_ADMIN"],"ReadonlyRootfs":true,"Memory":1073741824,"NanoCpus":500000000,"RestartPolicy":{"Name":"always"}},"Mounts":[{"Type":"bind","Source":"/data","Destination":"/data","RW":true}],"NetworkSettings":{"Networks":{"bridge":{"IPAddress":"172.17.0.2","Gateway":"172.17.0.1","MacAddress":"aa:bb:cc:dd:ee:ff"}},"Ports":{"80/tcp":[{"HostIp":"0.0.0.0","HostPort":"8080"}]}}}]`, "", 0
		case key == "stats --no-stream --format {{json .}} web":
			return `{"Name":"web","CPUPerc":"1.50%","MemUsage":"12.5MiB / 100MiB","MemPerc":"12.50%","NetIO":"1.5kB / 2kB","BlockIO":"0B / 4KiB","PIDs":"7"}` + "\n", "", 0
		case strings.HasPrefix(key, "exec "):
			if strings.Contains(key, "false") {
				return "", "boom", 1
			}
			return "uid=0\n", "", 0
		}
		return "", "unexpected " + key, 1
	}}
	c := NewClient("docker", r)
	ctx := context.Background()
	list, err := c.ListContainers(ctx, true)
	if err != nil || len(list) != 1 || list[0].Name != "web" || list[0].State != "running" || list[0].Runtime != "docker" {
		t.Fatalf("list = %+v, err = %v", list, err)
	}
	info, err := c.InspectContainer(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	if info.Name != "web" || info.State != "running" || !info.OOMKilled || info.Health != "unhealthy" || !strings.Contains(info.HealthLog, "probe failed") ||
		info.RestartCount != 2 || info.ExitCode != 137 || info.User != "nginx" || !info.Privileged || !info.ReadOnlyRootfs ||
		info.MemoryLimit != 1<<30 || info.NanoCPUs != 500000000 || info.RestartPolicy != "always" ||
		len(info.Mounts) != 1 || len(info.Networks) != 1 || info.Networks[0].IP != "172.17.0.2" || len(info.Ports) != 1 || info.Ports[0].HostPort != "8080" {
		t.Fatalf("inspect = %+v", info)
	}
	st, err := c.ContainerStats(ctx, "web")
	if err != nil {
		t.Fatal(err)
	}
	if st.CPUPerc != "1.50%" || st.MemUsageBytes != 12.5*(1<<20) || st.MemLimitBytes != 100*(1<<20) || len(st.Missing) != 0 || st.PIDs != "7" {
		t.Fatalf("stats = %+v", st)
	}
	res, err := c.Exec(ctx, "web", []string{"id"}, ExecOptions{User: "app", WorkDir: "/app", Env: map[string]string{"B": "2", "A": "1"}, Input: []byte("ls\n")})
	if err != nil || res.ExitCode != 0 || res.Stdout != "uid=0\n" {
		t.Fatalf("exec = %+v, %v", res, err)
	}
	last := r.calls[len(r.calls)-1]
	want := []string{"docker", "exec", "-i", "-u", "app", "-w", "/app", "-e", "A=1", "-e", "B=2", "web", "id"}
	if !reflect.DeepEqual(last.argv, want) {
		t.Fatalf("exec argv = %v, want %v", last.argv, want)
	}
	if string(last.stdin) != "ls\n" {
		t.Fatalf("stdin not passed")
	}
	res, err = c.Exec(ctx, "web", []string{"false"}, ExecOptions{})
	if err != nil || res.ExitCode != 1 || res.Stderr != "boom" {
		t.Fatalf("exec failure result = %+v, %v", res, err)
	}
}

func TestStatsMissingFieldsAreReported(t *testing.T) {
	r := &fakeRunner{handle: func(_ []string) (string, string, int) {
		return `{"CPUPerc":"","MemUsage":"-- / --","MemPerc":"--","NetIO":"","BlockIO":"--","PIDs":""}` + "\n", "", 0
	}}
	c := NewClient("docker", r)
	st, err := c.ContainerStats(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Missing) < 5 {
		t.Fatalf("expected missing fields, got %+v", st.Missing)
	}
}

func TestLifecycleImageAndComposeArgs(t *testing.T) {
	r := &fakeRunner{}
	c := NewClient("docker", r)
	ctx := context.Background()
	var err error
	if err = c.Stop(ctx, "c1", 10); err != nil {
		t.Fatal(err)
	}
	if err = c.Restart(ctx, "c1", 5); err != nil {
		t.Fatal(err)
	}
	if err = c.Rename(ctx, "c1", "c2"); err != nil {
		t.Fatal(err)
	}
	if err = c.Remove(ctx, "c2", true, false); err != nil {
		t.Fatal(err)
	}
	if err = c.Pause(ctx, "c2"); err != nil {
		t.Fatal(err)
	}
	if err = c.Unpause(ctx, "c2"); err != nil {
		t.Fatal(err)
	}
	wantCalls := [][]string{
		{"docker", "stop", "--time", "10", "c1"},
		{"docker", "restart", "--time", "5", "c1"},
		{"docker", "rename", "c1", "c2"},
		{"docker", "rm", "--force", "c2"},
		{"docker", "pause", "c2"},
		{"docker", "unpause", "c2"},
	}
	if len(r.calls) != len(wantCalls) {
		t.Fatalf("calls = %v", r.calls)
	}
	for i := range wantCalls {
		if !reflect.DeepEqual(r.calls[i].argv, wantCalls[i]) {
			t.Errorf("call %d = %v, want %v", i, r.calls[i].argv, wantCalls[i])
		}
	}
	r.calls = nil
	r.handle = func(argv []string) (string, string, int) {
		key := strings.Join(argv[1:], " ")
		switch {
		case key == "images --format {{json .}}":
			return `{"ID":"sha256:a","Repository":"nginx","Tag":"latest","Size":"142MB","Digest":"<none>"}` + "\n", "", 0
		case key == "image inspect nginx:latest":
			return `[{"Id":"sha256:a","RepoTags":["nginx:latest"],"RepoDigests":["nginx@sha256:abc"],"Size":142,"Config":{"Env":["PATH=/bin"]}}]`, "", 0
		case key == "image history --no-trunc --format {{json .}} nginx:latest":
			return `{"ID":"sha256:a","CreatedBy":"CMD nginx","Size":"10MB"}` + "\n", "", 0
		case key == "image save nginx:latest":
			return "TAR-BYTES", "", 0
		case key == "image load -i -":
			return "Loaded image: nginx:latest\n", "", 0
		case key == "tag nginx:latest reg/nginx:v1", key == "pull alpine", key == "push reg/nginx:v1", key == "rmi --force old:1":
			return "", "", 0
		case key == "compose ls --all --format json":
			return `[{"Name":"app","Status":"running(1)","ConfigFiles":"/srv/app/compose.yaml","WorkingDir":"/srv/app"}]`, "", 0
		case key == "compose -f /srv/app/compose.yaml config --format json":
			return `{"name":"app","services":{"web":{"image":"nginx","depends_on":{"db":{"condition":"service_started"}},"ports":["8080:80"]},"db":{"image":"postgres","ports":[{"target":5432,"published":"5432"}]}}}`, "", 0
		case strings.Contains(key, "up -d"):
			return "", "", 0
		case strings.Contains(key, "down"), strings.Contains(key, "restart web"), strings.Contains(key, "logs --no-color"):
			return "log line\n", "", 0
		}
		return "", "unexpected " + key, 1
	}
	list, err := c.Images(ctx, false)
	if err != nil || len(list) != 1 || list[0].Repository != "nginx" || list[0].Size != "142MB" {
		t.Fatalf("images = %+v, %v", list, err)
	}
	insp, err := c.InspectImage(ctx, "nginx:latest")
	if err != nil || insp.DigestOf("nginx") != "sha256:abc" || insp.Size != 142 {
		t.Fatalf("inspect image = %+v, %v", insp, err)
	}
	if !CompareDigests(insp, insp) {
		t.Fatalf("same image should compare equal")
	}
	hist, err := c.ImageHistory(ctx, "nginx:latest")
	if err != nil || len(hist) != 1 || hist[0].CreatedBy != "CMD nginx" {
		t.Fatalf("history = %+v, %v", hist, err)
	}
	tar, err := c.SaveImage(ctx, "nginx:latest")
	if err != nil || string(tar) != "TAR-BYTES" {
		t.Fatalf("save = %q, %v", tar, err)
	}
	loaded, err := c.LoadImageData(ctx, []byte("tar"))
	if err != nil || !strings.Contains(loaded, "Loaded") {
		t.Fatalf("load = %q, %v", loaded, err)
	}
	for _, fn := range []func() error{
		func() error { return c.TagImage(ctx, "nginx:latest", "reg/nginx:v1") },
		func() error { return c.PullImage(ctx, "alpine") },
		func() error { return c.PushImage(ctx, "reg/nginx:v1") },
		func() error { return c.RemoveImage(ctx, "old:1", true) },
	} {
		if err := fn(); err != nil {
			t.Fatal(err)
		}
	}
	projects, err := c.ComposeList(ctx)
	if err != nil || len(projects) != 1 || projects[0].Name != "app" || projects[0].ConfigFiles[0] != "/srv/app/compose.yaml" {
		t.Fatalf("compose projects = %+v, %v", projects, err)
	}
	cf := ComposeFile{File: "/srv/app/compose.yaml"}
	cfg, err := c.ComposeConfig(ctx, cf)
	if err != nil || len(cfg.Services) != 2 {
		t.Fatalf("compose config = %+v, %v", cfg, err)
	}
	order := cfg.DependencyOrder()
	if !reflect.DeepEqual(order, []string{"db", "web"}) {
		t.Fatalf("dependency order = %v", order)
	}
	if err := c.ComposeUp(ctx, cf, []string{"web"}, false); err != nil {
		t.Fatal(err)
	}
	if err := c.ComposeRestart(ctx, cf, []string{"web"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ComposeDown(ctx, cf); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ComposeLogs(ctx, ComposeFile{Project: "app"}, []string{"web"}, 50, true); err != nil {
		t.Fatal(err)
	}
	for _, cl := range r.calls {
		joined := strings.Join(cl.argv, " ")
		if strings.HasPrefix(joined, "docker compose") && strings.Contains(joined, "down") && strings.Contains(joined, " -v") {
			t.Fatalf("compose down must never remove volumes: %s", joined)
		}
	}
}

func TestCommandErrorAndTransportError(t *testing.T) {
	c := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return nil, []byte("No such container: x"), 1, nil
	}))
	_, err := c.InspectContainer(context.Background(), "x")
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Exit != 1 || !strings.Contains(ce.Error(), "No such container") {
		t.Fatalf("expected CommandError, got %v", err)
	}
	c = NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return nil, nil, 0, errors.New("dial failed")
	}))
	if _, err := c.ListContainers(context.Background(), true); err == nil {
		t.Fatalf("expected transport error")
	}
}

func TestDetectorConcurrentDetectAndInvalidate(_ *testing.T) {
	runner := RunnerFunc(func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, int, error) {
		if len(argv) >= 2 && argv[1] == "version" {
			return []byte("27.0.0\n"), nil, 0, nil
		}
		return nil, nil, 1, nil
	})
	d := NewDetector(runner)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = d.Detect(context.Background(), "host-a")
				if (id+j)%5 == 0 {
					d.Invalidate("host-a")
				}
			}
		}(i)
	}
	wg.Wait()
}
