package container

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"mssh/internal/errcode"
)

// ComposeProject is a discovered Compose project (Q107).
type ComposeProject struct {
	Name        string   `json:"name"`
	Status      string   `json:"status,omitempty"`
	ConfigFiles []string `json:"config_files,omitempty"`
	WorkingDir  string   `json:"working_dir,omitempty"`
	Runtime     string   `json:"runtime,omitempty"`
}

// ComposeFile identifies a Compose file on the target host. Project may be
// empty, in which case Compose derives it from the file or directory.
type ComposeFile struct {
	Project string `json:"project,omitempty"`
	File    string `json:"file,omitempty"`
}

// ComposeService describes one service in a Compose configuration.
type ComposeService struct {
	Name      string            `json:"name"`
	Image     string            `json:"image,omitempty"`
	DependsOn []string          `json:"depends_on,omitempty"`
	Ports     []string          `json:"ports,omitempty"`
	Profiles  []string          `json:"profiles,omitempty"`
	Labels    map[string]string `json:"labels,omitempty"`
}

// ComposeConfig is a parsed Compose configuration.
type ComposeConfig struct {
	Name     string           `json:"name,omitempty"`
	Services []ComposeService `json:"services"`
}

func (c *Client) composePrefix(cf ComposeFile) []string {
	args := []string{"compose"}
	if cf.Project != "" {
		args = append(args, "-p", cf.Project)
	}
	if cf.File != "" {
		args = append(args, "-f", cf.File)
	}
	return args
}

// ComposeList discovers Compose projects known to the runtime.
func (c *Client) ComposeList(ctx context.Context) ([]ComposeProject, error) {
	out, err := c.run(ctx, nil, "compose", "ls", "--all", "--format", "json")
	if err != nil {
		return nil, err
	}
	var raw []struct {
		Name        string `json:"Name"`
		Status      string `json:"Status"`
		ConfigFiles string `json:"ConfigFiles"`
		WorkingDir  string `json:"WorkingDir"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return nil, err
	}
	outList := make([]ComposeProject, 0, len(raw))
	for _, r := range raw {
		files := []string{}
		for _, f := range strings.Split(r.ConfigFiles, ",") {
			if f = strings.TrimSpace(f); f != "" {
				files = append(files, f)
			}
		}
		outList = append(outList, ComposeProject{Name: r.Name, Status: r.Status, ConfigFiles: files, WorkingDir: r.WorkingDir, Runtime: c.Runtime})
	}
	return outList, nil
}

// ComposeValidate checks a Compose configuration with `config --quiet`.
func (c *Client) ComposeValidate(ctx context.Context, cf ComposeFile) error {
	args := append(c.composePrefix(cf), "config", "--quiet")
	_, stderr, exit, err := c.Runner.Run(ctx, append([]string{c.Runtime}, args...), nil)
	if err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return &CommandError{Runtime: c.Runtime, Op: "compose config", Exit: exit, Stderr: string(stderr)}
	}
	return nil
}

// ComposeConfig loads and parses a Compose configuration including service
// dependencies.
func (c *Client) ComposeConfig(ctx context.Context, cf ComposeFile) (ComposeConfig, error) {
	args := append(c.composePrefix(cf), "config", "--format", "json")
	out, err := c.run(ctx, nil, args...)
	if err != nil {
		return ComposeConfig{}, err
	}
	var raw struct {
		Name     string `json:"name"`
		Services map[string]struct {
			Image     string          `json:"image"`
			Ports     []any           `json:"ports"`
			Profiles  []string        `json:"profiles"`
			Labels    map[string]any  `json:"labels"`
			DependsOn json.RawMessage `json:"depends_on"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &raw); err != nil {
		return ComposeConfig{}, err
	}
	cfg := ComposeConfig{Name: raw.Name}
	for name, svc := range raw.Services {
		cs := ComposeService{Name: name, Image: svc.Image, Profiles: svc.Profiles}
		for _, p := range svc.Ports {
			cs.Ports = append(cs.Ports, composePortString(p))
		}
		if len(svc.Labels) > 0 {
			cs.Labels = map[string]string{}
			for k, v := range svc.Labels {
				cs.Labels[k] = composeScalar(v)
			}
		}
		cs.DependsOn = parseDependsOn(svc.DependsOn)
		cfg.Services = append(cfg.Services, cs)
	}
	return cfg, nil
}

func composePortString(v any) string {
	switch p := v.(type) {
	case string:
		return p
	case float64:
		return strconv.Itoa(int(p))
	case map[string]any:
		// long syntax: target, published, protocol, host_ip
		parts := []string{}
		if v, ok := p["published"]; ok {
			parts = append(parts, composeScalar(v))
		}
		if v, ok := p["target"]; ok {
			parts = append(parts, composeScalar(v))
		}
		s := strings.Join(parts, ":")
		if proto, ok := p["protocol"].(string); ok && proto != "" {
			s += "/" + proto
		}
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func composeScalar(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(x)
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func parseDependsOn(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		return list
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err == nil {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		return out
	}
	return nil
}

// ComposeUp starts services (all when services is empty) in the background.
// Volumes are never removed by any compose operation here.
func (c *Client) ComposeUp(ctx context.Context, cf ComposeFile, services []string, wait bool) error {
	args := append(c.composePrefix(cf), "up", "-d")
	if wait {
		args = append(args, "--wait")
	}
	args = append(args, services...)
	return c.composeRun(ctx, args...)
}

// ComposeDown stops and removes project containers and networks while
// keeping named volumes.
func (c *Client) ComposeDown(ctx context.Context, cf ComposeFile) error {
	args := append(c.composePrefix(cf), "down")
	return c.composeRun(ctx, args...)
}

// ComposeRestart restarts the named services (or all) without touching
// volumes or other services' containers.
func (c *Client) ComposeRestart(ctx context.Context, cf ComposeFile, services []string) error {
	args := append(c.composePrefix(cf), "restart")
	args = append(args, services...)
	return c.composeRun(ctx, args...)
}

// ComposeStop stops services without removing containers or volumes.
func (c *Client) ComposeStop(ctx context.Context, cf ComposeFile, services []string) error {
	args := append(c.composePrefix(cf), "stop")
	args = append(args, services...)
	return c.composeRun(ctx, args...)
}

// ComposeLogs returns aggregated logs for the selected services.
func (c *Client) ComposeLogs(ctx context.Context, cf ComposeFile, services []string, tail int, timestamps bool) (string, error) {
	args := append(c.composePrefix(cf), "logs", "--no-color")
	if tail > 0 {
		args = append(args, "--tail", strconv.Itoa(tail))
	}
	if timestamps {
		args = append(args, "--timestamps")
	}
	args = append(args, services...)
	out, err := c.run(ctx, nil, args...)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func (c *Client) composeRun(ctx context.Context, args ...string) error {
	_, stderr, exit, err := c.Runner.Run(ctx, append([]string{c.Runtime}, args...), nil)
	if err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "container runtime unavailable", err)
	}
	if exit != 0 {
		return &CommandError{Runtime: c.Runtime, Op: strings.Join(args[:min(2, len(args))], " "), Exit: exit, Stderr: string(stderr)}
	}
	return nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// DependencyOrder returns service names with dependencies before dependents
// (stable order, cycle-tolerant by ignoring unsatisfiable edges).
func (cfg ComposeConfig) DependencyOrder() []string {
	byName := map[string]ComposeService{}
	for _, s := range cfg.Services {
		byName[s.Name] = s
	}
	visited := map[string]bool{}
	var out []string
	visiting := map[string]bool{}
	var visit func(string)
	visit = func(n string) {
		if visited[n] || visiting[n] {
			return
		}
		visiting[n] = true
		svc, ok := byName[n]
		if ok {
			deps := append([]string(nil), svc.DependsOn...)
			sortStrings(deps)
			for _, d := range deps {
				visit(d)
			}
		}
		visiting[n] = false
		visited[n] = true
		out = append(out, n)
	}
	names := make([]string, 0, len(cfg.Services))
	for _, s := range cfg.Services {
		names = append(names, s.Name)
	}
	sortStrings(names)
	for _, n := range names {
		visit(n)
	}
	return out
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}
