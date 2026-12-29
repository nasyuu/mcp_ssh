package share

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/config"
)

func richShareConfig() *config.Config {
	cfg := sampleConfig()
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: "extra", Address: "10.0.0.11", Port: 22, User: "ops"})
	cfg.Groups = append(cfg.Groups, config.Group{Name: "staging"})
	cfg.LoginProfiles = []config.LoginProfile{{Name: "app", Steps: []config.LoginStep{{Action: "su", User: "appuser", Credential: "vault:app-pass"}}}}
	cfg.LogProfiles = []config.LogProfile{{Name: "nginx", Kind: "file", Path: "/var/log/nginx/access.log"}}
	cfg.Policies = []config.Policy{{Name: "allow-reads", Effect: "allow", Match: config.Match{Actions: []string{"host.read"}}}}
	cfg.Commands = []config.QuickCommand{{Name: "disk", Command: "df -h", Targets: []string{"node"}}}
	cfg.Services = []config.ServiceProfile{{Name: "web", Environments: map[string]config.ServiceEnvironment{"prod": {Kind: config.ServiceSystemd, Host: "node", Unit: "nginx.service"}}}}
	cfg.Workflows = []config.Workflow{{Name: "check", Steps: []config.WorkflowStep{{ID: "one", Action: &config.WorkflowAction{Kind: config.ActionKindExec, Host: "node", Command: "true"}}}}}
	return cfg
}

func TestShareApplyMergesKeepsLocalFieldsAndBackups(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(richShareConfig(), ExportOptions{Kind: KindDir, Out: dir}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	p, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	cfgPath := filepath.Join(t.TempDir(), "config", "config.yaml")
	local := config.Defaults()
	local.Mode = config.ModeOperations
	local.Language = "zh-CN"
	local.TrustedProjects = []string{"/local/project"}
	local.Clients = []config.Client{{Name: "local-cli", Kind: "cli", Human: true}}
	local.CredentialStore = config.CredentialStore{Backend: config.BackendFile}
	local.Hosts = []config.Host{
		{Name: "node", Address: "10.0.0.99", Port: 22, User: "ops", Credentials: config.CredentialRefs{Password: "vault:local-only"}, Groups: []string{"prod"}},
		{Name: "keepme", Address: "10.0.0.50", Port: 22, User: "ops"},
	}
	local.Groups = []config.Group{{Name: "prod"}}
	local.LoginProfiles = []config.LoginProfile{{Name: "app", Steps: []config.LoginStep{{Action: "su", User: "olduser", Credential: "vault:old-pass"}}, Init: []string{"echo old"}}}
	local.LogProfiles = []config.LogProfile{{Name: "nginx", Kind: "file", Path: "/var/log/nginx/old.log"}}
	local.Policies = []config.Policy{{Name: "allow-reads", Effect: "deny", Match: config.Match{Actions: []string{"host.read"}}}}
	local.Commands = []config.QuickCommand{{Name: "disk", Command: "df -i", Targets: []string{"node"}}}
	local.Services = []config.ServiceProfile{{Name: "web", Environments: map[string]config.ServiceEnvironment{"prod": {Kind: config.ServiceSystemd, Host: "node", Unit: "old.service"}}}}
	local.Workflows = []config.Workflow{{Name: "check", Steps: []config.WorkflowStep{{ID: "one", Action: &config.WorkflowAction{Kind: config.ActionKindExec, Host: "node", Command: "false"}}}}}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	oldDoc, err := config.ExportYAML(&local)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, oldDoc, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := p.Diff(cfgPath); err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if strings.Join(p.NewHosts, ",") != "extra" || strings.Join(p.ChangedHosts, ",") != "node" || strings.Join(p.NewGroups, ",") != "staging" {
		t.Fatalf("diff newHosts=%v changed=%v newGroups=%v", p.NewHosts, p.ChangedHosts, p.NewGroups)
	}
	report, err := p.Apply(cfgPath)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if report.Hosts.Added != 1 || report.Hosts.Updated != 1 || report.Groups.Added != 1 || report.Groups.Unchanged != 1 ||
		report.LoginProfiles.Updated != 1 || report.LogProfiles.Updated != 1 || report.Policies.Updated != 1 ||
		report.Commands.Updated != 1 || report.Services.Updated != 1 || report.Workflows.Updated != 1 {
		t.Fatalf("report = %+v", report)
	}
	backup, err := os.ReadFile(cfgPath + ".bak")
	if err != nil || string(backup) != string(oldDoc) {
		t.Fatalf("backup mismatch: %v", err)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := config.ParseImport(data)
	if err != nil {
		t.Fatalf("parse merged: %v", err)
	}
	cfg := merged.Config
	if len(cfg.Hosts) != 3 || cfg.Hosts[0].Name != "node" || cfg.Hosts[0].Credentials.Password != "vault:local-only" || cfg.Hosts[0].Address != "10.0.0.10" {
		t.Fatalf("merged hosts = %+v", cfg.Hosts)
	}
	if cfg.Language != "zh-CN" || len(cfg.TrustedProjects) != 1 || len(cfg.Clients) != 1 || cfg.CredentialStore.Backend != config.BackendFile {
		t.Fatalf("local-only fields lost: %+v", cfg)
	}
	if len(cfg.Hosts) != 3 || cfg.Hosts[1].Name != "keepme" {
		t.Fatalf("local host lost: %+v", cfg.Hosts)
	}
	if _, err := p.Apply(cfgPath); err != nil {
		t.Fatalf("second Apply: %v", err)
	}
	// A preview without configuration cannot be applied.
	if _, err := (&Preview{}).Apply(cfgPath); err == nil {
		t.Fatal("empty preview must fail")
	}
}

func TestShareApplyRejectsBadExistingConfiguration(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "bundle")
	if _, err := Export(sampleConfig(), ExportOptions{Kind: KindDir, Out: dir}); err != nil {
		t.Fatal(err)
	}
	p, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("version: 1\nhosts:\n  - name: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Apply(bad); err == nil {
		t.Fatal("invalid existing configuration must be rejected")
	}
	if err := p.Diff(bad); err == nil {
		t.Fatal("Diff against invalid existing configuration must fail")
	}
	// A directory where the file should be is a read error rather than a new file.
	if _, err := p.Apply(t.TempDir()); err == nil {
		t.Fatal("directory config path must fail")
	}
	invalid := &Preview{Config: &config.Config{Version: 1}}
	if _, err := invalid.Apply(filepath.Join(t.TempDir(), "config.yaml")); err == nil {
		t.Fatal("invalid preview configuration must fail validation")
	}
}
