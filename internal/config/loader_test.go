package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var ctx = context.Background()

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestLayersOverrideInPrecedenceOrder(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	sys := filepath.Join(dir, "system.yaml")
	proj := filepath.Join(dir, "project")
	writeFile(t, sys, "version: 1\nlanguage: en\nmode: debug\ndaemon:\n  log_level: warn\n  idle_timeout: 1m\nlimits:\n  max_concurrent_tasks: 4\n")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nlanguage: zh-CN\ntrusted_projects: ["+proj+"]\ndaemon:\n  log_level: error\n  socket_dir: /tmp/mssh-user\nhosts:\n  - name: h1\n    address: 10.0.0.1\n")
	writeFile(t, filepath.Join(proj, ".mssh", "config.yaml"), "version: 1\ndaemon:\n  socket_dir: /tmp/mssh-project\nhosts:\n  - name: h2\n    address: 10.0.0.2\n  - name: h1\n    user: app\n")

	l := NewLoader(LoaderOptions{DataDir: data, SystemPaths: []string{sys}, ProjectDir: proj,
		Env: []string{"MSSH_TIMEZONE=Asia/Shanghai"}, Set: []string{"daemon.log_level=debug", "daemon.idle_timeout=2m"}})
	snap, err := l.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	c := snap.Config
	if c.Language != "zh-CN" {
		t.Errorf("user layer must override system: %q", c.Language)
	}
	if c.Daemon.SocketDir != "/tmp/mssh-project" {
		t.Errorf("project layer must override user: %q", c.Daemon.SocketDir)
	}
	if c.Daemon.LogLevel != "debug" {
		t.Errorf("cli layer must win: %q", c.Daemon.LogLevel)
	}
	if c.Timezone != "Asia/Shanghai" {
		t.Errorf("env layer: %q", c.Timezone)
	}
	if c.Daemon.IdleTimeout.Duration != 2*time.Minute {
		t.Errorf("cli layer: %q", c.Daemon.IdleTimeout)
	}
	if c.Limits.MaxConcurrentTasks != 4 {
		t.Errorf("concurrency limit is a ceiling: %d", c.Limits.MaxConcurrentTasks)
	}
	if len(c.Hosts) != 2 {
		t.Fatalf("named lists merge by name: %+v", c.Hosts)
	}
	if c.Hosts[0].Name != "h1" || c.Hosts[0].User != "app" || c.Hosts[0].Address != "10.0.0.1" {
		t.Errorf("h1 merged fields: %+v", c.Hosts[0])
	}
	var layers []Layer
	for _, s := range snap.Sources {
		layers = append(layers, s.Layer)
	}
	if strings.Join([]string{string(layers[1]), string(layers[2]), string(layers[3])}, ",") != "system,user,project" {
		t.Errorf("sources: %+v", snap.Sources)
	}
	for _, s := range snap.Sources {
		if s.Layer == LayerUser && s.Path != filepath.Join(data, "config.yaml") {
			t.Errorf("user source path: %+v", s)
		}
	}
}

func TestSecurityCeilingsOnlyNarrow(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	proj := filepath.Join(dir, "project")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: debug\nsecurity:\n  agent_forwarding: false\n  allow_shell: L2\ntrusted_projects: ["+proj+"]\n")
	writeFile(t, filepath.Join(proj, ".mssh", "config.yaml"), "version: 1\nmode: automation\nsecurity:\n  agent_forwarding: true\n  allow_shell: L3\n  unattended: false\nlimits:\n  max_sessions_per_client: 16\n")

	l := NewLoader(LoaderOptions{DataDir: data, ProjectDir: proj, Env: []string{},
		Set: []string{"mode=operations", "security.unattended=true"}})
	snap, err := l.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	c := snap.Config
	// The operating mode follows ordinary precedence (CLI wins here); it is
	// a usage recommendation, while the security.* limits below only narrow.
	if c.Mode != ModeOperations {
		t.Errorf("mode must follow precedence (CLI layer last): %q", c.Mode)
	}
	if c.Security.AgentForwarding {
		t.Error("agent forwarding cannot be enabled by a less trusted layer")
	}
	if c.Security.AllowShell != LevelL2 {
		t.Errorf("shell level must not widen past the user ceiling: %q", c.Security.AllowShell)
	}
	if c.Security.Unattended {
		t.Error("unattended cannot be enabled by a less trusted layer")
	}
	if c.Limits.MaxSessionsPerClient != DefaultMaxSessionsPerClient {
		t.Errorf("limits are ceilings: %d", c.Limits.MaxSessionsPerClient)
	}
}

func TestUntrustedProjectLayerIsIgnored(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	proj := filepath.Join(dir, "project")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\n")
	writeFile(t, filepath.Join(proj, ".mssh", "config.yaml"), "version: 1\nmode: automation\n")
	l := NewLoader(LoaderOptions{DataDir: data, ProjectDir: proj, Env: []string{}})
	snap, err := l.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if snap.Config.Mode != ModeReadonly {
		t.Errorf("untrusted project config must be ignored, got mode %q", snap.Config.Mode)
	}
	if len(snap.Warnings) == 0 || !strings.Contains(strings.Join(snap.Warnings, ";"), "not trusted") {
		t.Errorf("expected a warning about the ignored project layer: %v", snap.Warnings)
	}
}

func TestLayerErrorsNameTheSource(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\nmode: nope\n")
	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	_, err := l.Load(ctx)
	if err == nil || !strings.Contains(err.Error(), filepath.Join(data, "config.yaml")) {
		t.Fatalf("expected a source-specific error, got %v", err)
	}
}

func TestModularDirectoryLayer(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	writeFile(t, filepath.Join(data, "config.yaml"), "version: 1\n")
	writeFile(t, filepath.Join(data, "hosts", "web.yaml"), "hosts:\n  - name: web1\n    address: 10.0.0.10\n")
	writeFile(t, filepath.Join(data, "policies", "read.yaml"), "policies:\n  - name: read-all\n    effect: allow\n    match:\n      actions: [host.read]\n")
	l := NewLoader(LoaderOptions{DataDir: data, Env: []string{}})
	snap, err := l.Load(ctx)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(snap.Config.Hosts) != 1 || snap.Config.Hosts[0].Name != "web1" {
		t.Fatalf("modular hosts: %+v", snap.Config.Hosts)
	}
	if len(snap.Config.Policies) != 1 || snap.Config.Policies[0].Name != "read-all" {
		t.Fatalf("modular policies: %+v", snap.Config.Policies)
	}
}
