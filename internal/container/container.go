// Package container adapts Docker-compatible container CLIs (docker,
// podman, nerdctl) running on a target host (Q98–Q107). Commands are always
// built as argument vectors and executed without a local shell; on a remote
// host each argument is quoted before it reaches the login shell.
package container

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mssh/internal/errcode"
)

// Runner executes a CLI command on the target machine. ExitCode is the
// process exit status when the command ran; err is reserved for transport or
// spawn failures.
type Runner interface {
	Run(ctx context.Context, argv []string, stdin []byte) (stdout, stderr []byte, exitCode int, err error)
}

// RunnerFunc adapts a function to Runner.
type RunnerFunc func(ctx context.Context, argv []string, stdin []byte) (stdout, stderr []byte, exitCode int, err error)

// Run implements Runner.
func (f RunnerFunc) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, []byte, int, error) {
	return f(ctx, argv, stdin)
}

// Quote renders argv as one POSIX shell command line. Every argument is
// single-quoted so no value is ever interpreted by the remote shell.
func Quote(argv []string) string {
	parts := make([]string, len(argv))
	for i, a := range argv {
		parts[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
	}
	return strings.Join(parts, " ")
}

// CommandError reports a non-zero exit from a container CLI command.
type CommandError struct {
	Runtime string
	Op      string
	Exit    int
	Stderr  string
}

func (e *CommandError) Error() string {
	msg := strings.TrimSpace(e.Stderr)
	if msg == "" {
		msg = "command failed"
	}
	return fmt.Sprintf("%s %s exited with code %d: %s", e.Runtime, e.Op, e.Exit, msg)
}

// Client drives one detected runtime on one host.
type Client struct {
	Runtime string
	Runner  Runner
}

// NewClient creates a client for the given runtime binary name.
func NewClient(runtime string, runner Runner) *Client {
	return &Client{Runtime: runtime, Runner: runner}
}

func (c *Client) run(ctx context.Context, args ...string) ([]byte, error) {
	argv := append([]string{c.Runtime}, args...)
	stdout, stderr, exit, err := c.Runner.Run(ctx, argv, nil)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return nil, &CommandError{Runtime: c.Runtime, Op: strings.Join(args, " "), Exit: exit, Stderr: string(stderr)}
	}
	return stdout, nil
}

// Probe is a short summary returned by Detect.
type Probe struct {
	Runtime    string `json:"runtime"`
	Available  bool   `json:"available"`
	Version    string `json:"version,omitempty"`
	Context    string `json:"context,omitempty"`
	Rootless   bool   `json:"rootless,omitempty"`
	Compose    bool   `json:"compose,omitempty"`
	Error      string `json:"error,omitempty"`
	DetectedAt string `json:"detected_at,omitempty"`
}

// Candidates are the container runtimes probed in order. nerdctl exposes a
// Docker-compatible CLI for containerd.
var Candidates = []string{"docker", "podman", "nerdctl"}

// Detector probes runtimes and caches results per host.
type Detector struct {
	mu     sync.Mutex
	Runner Runner
	TTL    time.Duration
	cache  map[string]cachedDetection
}

type cachedDetection struct {
	at     time.Time
	result []Probe
}

// NewDetector creates a detector with a 5 minute cache TTL.
func NewDetector(runner Runner) *Detector {
	return &Detector{Runner: runner, TTL: 5 * time.Minute, cache: map[string]cachedDetection{}}
}

// Detect probes every candidate runtime on host, reusing the cached result
// while it is fresh (Q99).
func (d *Detector) Detect(ctx context.Context, host string) []Probe {
	now := time.Now()
	d.mu.Lock()
	if c, ok := d.cache[host]; ok && d.TTL > 0 && now.Sub(c.at) < d.TTL {
		res := append([]Probe(nil), c.result...)
		d.mu.Unlock()
		return res
	}
	runner := d.Runner
	d.mu.Unlock()
	out := make([]Probe, 0, len(Candidates))
	for _, name := range Candidates {
		out = append(out, d.probeWith(ctx, runner, name, now))
	}
	if len(out) > 0 && out[0].Available {
		// Compose is part of the Docker CLI family; check once.
		probe := &out[0]
		probe.Compose = d.composeAvailableWith(ctx, runner, probe.Runtime)
	}
	d.mu.Lock()
	if d.cache == nil {
		d.cache = map[string]cachedDetection{}
	}
	d.cache[host] = cachedDetection{at: now, result: out}
	d.mu.Unlock()
	return append([]Probe(nil), out...)
}

// Invalidate drops the cached detection for host.
func (d *Detector) Invalidate(host string) {
	d.mu.Lock()
	delete(d.cache, host)
	d.mu.Unlock()
}

func (d *Detector) probeWith(ctx context.Context, runner Runner, name string, now time.Time) Probe {
	p := Probe{Runtime: name, DetectedAt: now.UTC().Format(time.RFC3339)}
	c := NewClient(name, runner)
	out, err := c.run(ctx, "version", "--format", "{{.Client.Version}}")
	if err != nil {
		alt, err2 := c.run(ctx, "--version")
		if err2 != nil {
			p.Error = err.Error()
			if ce, ok := err.(*CommandError); ok {
				p.Error = ce.Stderr
			}
			return p
		}
		p.Version = parseVersionLine(string(alt))
	} else {
		p.Version = strings.TrimSpace(string(out))
	}
	p.Available = true
	if out, err := c.run(ctx, "context", "show"); err == nil {
		p.Context = strings.TrimSpace(string(out))
	}
	if out, err := c.run(ctx, "info", "--format", "{{.Host.Security.Rootless}}"); err == nil {
		v := strings.TrimSpace(string(out))
		p.Rootless = v == "true"
	}
	if p.Context == "" && p.Rootless {
		p.Context = "rootless"
	}
	return p
}

func (d *Detector) composeAvailableWith(ctx context.Context, runner Runner, runtime string) bool {
	c := NewClient(runtime, runner)
	if _, err := c.run(ctx, "compose", "version"); err == nil {
		return true
	}
	_, _, exit, err := runner.Run(ctx, []string{"docker-compose", "version"}, nil)
	return err == nil && exit == 0
}

func parseVersionLine(s string) string {
	s = strings.TrimSpace(s)
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	// "Docker version 24.0.7, build ..." / "podman version 4.9.3"
	for _, f := range fields {
		if f != "" && f[0] >= '0' && f[0] <= '9' {
			return strings.TrimSuffix(f, ",")
		}
	}
	return s
}

// Summary is one row from `ps`.
type Summary struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Image     string `json:"image"`
	Command   string `json:"command,omitempty"`
	State     string `json:"state"`
	Status    string `json:"status,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
	Ports     string `json:"ports,omitempty"`
	Labels    string `json:"labels,omitempty"`
	Runtime   string `json:"runtime"`
	Host      string `json:"host,omitempty"`
}

// ListContainers lists containers. all includes stopped ones.
func (c *Client) ListContainers(ctx context.Context, all bool) ([]Summary, error) {
	args := []string{"ps", "--no-trunc", "--format", "{{json .}}"}
	if all {
		args = append(args, "-a")
	}
	out, err := c.run(ctx, args...)
	if err != nil {
		return nil, err
	}
	var list []Summary
	for _, line := range splitLines(out) {
		var row map[string]string
		if err := json.Unmarshal([]byte(line), &row); err != nil {
			return nil, fmt.Errorf("parse container list row: %w", err)
		}
		list = append(list, Summary{
			ID: row["ID"], Name: row["Names"], Image: row["Image"], Command: row["Command"],
			State: row["State"], Status: row["Status"], CreatedAt: row["CreatedAt"],
			Ports: row["Ports"], Labels: row["Labels"], Runtime: c.Runtime,
		})
	}
	return list, nil
}

// Mount describes one container mount (Q105).
type Mount struct {
	Type        string `json:"type,omitempty"`
	Source      string `json:"source,omitempty"`
	Destination string `json:"destination,omitempty"`
	Mode        string `json:"mode,omitempty"`
	RW          bool   `json:"rw"`
	Propagation string `json:"propagation,omitempty"`
	Driver      string `json:"driver,omitempty"`
	Name        string `json:"name,omitempty"`
}

// Network describes one attached network.
type Network struct {
	Name      string   `json:"name"`
	NetworkID string   `json:"network_id,omitempty"`
	IP        string   `json:"ip,omitempty"`
	Gateway   string   `json:"gateway,omitempty"`
	MAC       string   `json:"mac,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
}

// PortBinding is one published port.
type PortBinding struct {
	ContainerPort string `json:"container_port"`
	HostIP        string `json:"host_ip,omitempty"`
	HostPort      string `json:"host_port,omitempty"`
}

// Inspect is the parsed container snapshot (Q104, Q105).
type Inspect struct {
	ID             string            `json:"id"`
	Name           string            `json:"name"`
	Runtime        string            `json:"runtime"`
	Host           string            `json:"host,omitempty"`
	Image          string            `json:"image,omitempty"`
	ImageID        string            `json:"image_id,omitempty"`
	State          string            `json:"state,omitempty"`
	Status         string            `json:"status,omitempty"`
	Health         string            `json:"health,omitempty"`
	HealthLog      string            `json:"health_log,omitempty"`
	CreatedAt      string            `json:"created_at,omitempty"`
	StartedAt      string            `json:"started_at,omitempty"`
	FinishedAt     string            `json:"finished_at,omitempty"`
	ExitCode       int               `json:"exit_code"`
	OOMKilled      bool              `json:"oom_killed"`
	RestartCount   int               `json:"restart_count"`
	RestartPolicy  string            `json:"restart_policy,omitempty"`
	Pid            int               `json:"pid,omitempty"`
	User           string            `json:"user,omitempty"`
	WorkingDir     string            `json:"working_dir,omitempty"`
	Entrypoint     []string          `json:"entrypoint,omitempty"`
	Cmd            []string          `json:"cmd,omitempty"`
	Env            []string          `json:"env,omitempty"`
	Labels         map[string]string `json:"labels,omitempty"`
	Mounts         []Mount           `json:"mounts,omitempty"`
	Networks       []Network         `json:"networks,omitempty"`
	Ports          []PortBinding     `json:"ports,omitempty"`
	Privileged     bool              `json:"privileged"`
	CapAdd         []string          `json:"cap_add,omitempty"`
	CapDrop        []string          `json:"cap_drop,omitempty"`
	SecurityOpt    []string          `json:"security_opt,omitempty"`
	ReadOnlyRootfs bool              `json:"readonly_rootfs"`
	NetworkMode    string            `json:"network_mode,omitempty"`
	Restarting     bool              `json:"restarting"`
	Paused         bool              `json:"paused"`
	Running        bool              `json:"running"`
	MemoryLimit    int64             `json:"memory_limit,omitempty"`
	NanoCPUs       int64             `json:"nano_cpus,omitempty"`
	CPUQuota       int64             `json:"cpu_quota,omitempty"`
	CPUPeriod      int64             `json:"cpu_period,omitempty"`
	Missing        []string          `json:"missing,omitempty"`
}

type rawInspect struct {
	ID              string             `json:"Id"`
	Name            string             `json:"Name"`
	Created         string             `json:"Created"`
	Image           string             `json:"Image"`
	RestartCount    int                `json:"RestartCount"`
	State           rawState           `json:"State"`
	Config          rawConfig          `json:"Config"`
	HostConfig      rawHostConfig      `json:"HostConfig"`
	Mounts          []Mount            `json:"Mounts"`
	NetworkSettings rawNetworkSettings `json:"NetworkSettings"`
}

type rawState struct {
	Status     string `json:"Status"`
	Running    bool   `json:"Running"`
	Paused     bool   `json:"Paused"`
	Restarting bool   `json:"Restarting"`
	OOMKilled  bool   `json:"OOMKilled"`
	Dead       bool   `json:"Dead"`
	Pid        int    `json:"Pid"`
	ExitCode   int    `json:"ExitCode"`
	Error      string `json:"Error"`
	StartedAt  string `json:"StartedAt"`
	FinishedAt string `json:"FinishedAt"`
	Health     *struct {
		Status string `json:"Status"`
		Log    []struct {
			Output string `json:"Output"`
		} `json:"Log"`
	} `json:"Health"`
}

type rawConfig struct {
	Hostname    string            `json:"Hostname"`
	User        string            `json:"User"`
	Env         []string          `json:"Env"`
	Cmd         []string          `json:"Cmd"`
	Entrypoint  []string          `json:"Entrypoint"`
	Image       string            `json:"Image"`
	WorkingDir  string            `json:"WorkingDir"`
	Labels      map[string]string `json:"Labels"`
	Healthcheck any               `json:"Healthcheck"`
}

type rawHostConfig struct {
	Privileged     bool     `json:"Privileged"`
	CapAdd         []string `json:"CapAdd"`
	CapDrop        []string `json:"CapDrop"`
	SecurityOpt    []string `json:"SecurityOpt"`
	ReadonlyRootfs bool     `json:"ReadonlyRootfs"`
	NetworkMode    string   `json:"NetworkMode"`
	RestartPolicy  struct {
		Name string `json:"Name"`
	} `json:"RestartPolicy"`
	Memory    int64 `json:"Memory"`
	NanoCpus  int64 `json:"NanoCpus"`
	CPUQuota  int64 `json:"CpuQuota"`
	CPUPeriod int64 `json:"CpuPeriod"`
}

type rawNetworkSettings struct {
	Networks map[string]struct {
		IPAddress  string   `json:"IPAddress"`
		Gateway    string   `json:"Gateway"`
		MACAddress string   `json:"MacAddress"`
		NetworkID  string   `json:"NetworkID"`
		Aliases    []string `json:"Aliases"`
	} `json:"Networks"`
	Ports map[string][]struct {
		HostIP   string `json:"HostIp"`
		HostPort string `json:"HostPort"`
	} `json:"Ports"`
}

// InspectContainer returns a parsed snapshot for id.
func (c *Client) InspectContainer(ctx context.Context, id string) (Inspect, error) {
	out, err := c.run(ctx, "inspect", id)
	if err != nil {
		return Inspect{}, err
	}
	var raws []rawInspect
	if err := json.Unmarshal(out, &raws); err != nil {
		return Inspect{}, fmt.Errorf("parse container inspect: %w", err)
	}
	if len(raws) == 0 {
		return Inspect{}, errcode.New(errcode.CodeNotFound, "container not found")
	}
	return buildInspect(raws[0], c.Runtime), nil
}

// buildInspect maps the engine's inspect payload into the shared snapshot.
func buildInspect(r rawInspect, runtime string) Inspect {
	info := Inspect{
		ID: r.ID, Name: strings.TrimPrefix(r.Name, "/"), Runtime: runtime, Image: r.Config.Image,
		ImageID: r.Image, State: r.State.Status, Running: r.State.Running, Paused: r.State.Paused,
		Restarting: r.State.Restarting, OOMKilled: r.State.OOMKilled, Pid: r.State.Pid,
		ExitCode: r.State.ExitCode, StartedAt: r.State.StartedAt, FinishedAt: r.State.FinishedAt,
		CreatedAt: r.Created, RestartCount: r.RestartCount, RestartPolicy: r.HostConfig.RestartPolicy.Name,
		User: r.Config.User, WorkingDir: r.Config.WorkingDir, Entrypoint: r.Config.Entrypoint,
		Cmd: r.Config.Cmd, Env: r.Config.Env, Labels: r.Config.Labels, Mounts: r.Mounts,
		Privileged: r.HostConfig.Privileged, CapAdd: r.HostConfig.CapAdd, CapDrop: r.HostConfig.CapDrop,
		SecurityOpt: r.HostConfig.SecurityOpt, ReadOnlyRootfs: r.HostConfig.ReadonlyRootfs,
		NetworkMode: r.HostConfig.NetworkMode, MemoryLimit: r.HostConfig.Memory,
		NanoCPUs: r.HostConfig.NanoCpus, CPUQuota: r.HostConfig.CPUQuota, CPUPeriod: r.HostConfig.CPUPeriod,
	}
	if info.Image == "" {
		info.Image = r.Image
	}
	if r.State.Status == "" {
		info.Missing = append(info.Missing, "state")
	}
	if r.State.Health != nil {
		info.Health = r.State.Health.Status
		for _, l := range r.State.Health.Log {
			if strings.TrimSpace(l.Output) != "" {
				info.HealthLog = strings.TrimSpace(l.Output)
			}
		}
	}
	if r.State.Error != "" {
		info.HealthLog = strings.TrimSpace(info.HealthLog + " " + r.State.Error)
	}
	for name, n := range r.NetworkSettings.Networks {
		info.Networks = append(info.Networks, Network{Name: name, NetworkID: n.NetworkID, IP: n.IPAddress, Gateway: n.Gateway, MAC: n.MACAddress, Aliases: n.Aliases})
	}
	for cport, binds := range r.NetworkSettings.Ports {
		if len(binds) == 0 {
			info.Ports = append(info.Ports, PortBinding{ContainerPort: cport})
			continue
		}
		for _, b := range binds {
			info.Ports = append(info.Ports, PortBinding{ContainerPort: cport, HostIP: b.HostIP, HostPort: b.HostPort})
		}
	}
	sortNetworks(info.Networks)
	sortPorts(info.Ports)
	return info
}

// Logs returns container logs bounded by tail lines (0 = runtime default),
// optionally with timestamps.
func (c *Client) Logs(ctx context.Context, id string, tail int, timestamps bool) (string, error) {
	args := []string{"logs"}
	if tail > 0 {
		args = append(args, "--tail", strconv.Itoa(tail))
	}
	if timestamps {
		args = append(args, "--timestamps")
	}
	args = append(args, id)
	out, err := c.run(ctx, args...)
	if err != nil {
		// `docker logs` writes container stderr to the CLI's stderr; a
		// non-zero exit is still a failure (e.g. container not found).
		return "", err
	}
	return string(out), nil
}

// ExecResult is the outcome of a non-interactive exec (Q103).
type ExecResult struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}

// ExecOptions configure a non-interactive container exec.
type ExecOptions struct {
	User    string            `json:"user,omitempty"`
	WorkDir string            `json:"working_dir,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Input   []byte            `json:"input,omitempty"`
}

// ExecCommand builds the argv for a container exec. Interactive shells use
// the same builder with Tty/Interactive set.
func (c *Client) ExecCommand(id string, cmd []string, opt ExecOptions, tty, interactive bool) []string {
	args := []string{"exec"}
	if tty {
		args = append(args, "-t")
	}
	if interactive || len(opt.Input) > 0 {
		args = append(args, "-i")
	}
	if opt.User != "" {
		args = append(args, "-u", opt.User)
	}
	if opt.WorkDir != "" {
		args = append(args, "-w", opt.WorkDir)
	}
	for _, kv := range sortedPairs(opt.Env) {
		args = append(args, "-e", kv)
	}
	args = append(args, id)
	args = append(args, cmd...)
	return append([]string{c.Runtime}, args...)
}

// Exec runs a command inside container id and collects its output.
func (c *Client) Exec(ctx context.Context, id string, cmd []string, opt ExecOptions) (ExecResult, error) {
	if len(cmd) == 0 {
		return ExecResult{}, errcode.New(errcode.CodeInvalidArgument, "container exec requires a command")
	}
	argv := c.ExecCommand(id, cmd, opt, false, len(opt.Input) > 0)
	stdout, stderr, exit, err := c.Runner.Run(ctx, argv, opt.Input)
	if err != nil {
		return ExecResult{}, errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	return ExecResult{Stdout: string(stdout), Stderr: string(stderr), ExitCode: exit}, nil
}

func sortNetworks(ns []Network) {
	sort.Slice(ns, func(i, j int) bool { return ns[i].Name < ns[j].Name })
}

func sortPorts(ps []PortBinding) {
	sort.Slice(ps, func(i, j int) bool {
		if ps[i].ContainerPort != ps[j].ContainerPort {
			return ps[i].ContainerPort < ps[j].ContainerPort
		}
		if ps[i].HostIP != ps[j].HostIP {
			return ps[i].HostIP < ps[j].HostIP
		}
		return ps[i].HostPort < ps[j].HostPort
	})
}

func splitLines(b []byte) []string {
	var out []string
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

// SanitizedArgs returns a printable form for audit logs (no secrets rule is
// applied higher up; this only joins argv without shell quoting hazards).
func SanitizedArgs(argv []string) []string {
	out := make([]string, len(argv))
	copy(out, argv)
	return out
}
