package config

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLoadStrictYAMLAndDefaults(t *testing.T) {
	src := `version: 1
mode: debug
language: en
daemon:
  idle_timeout: 30s
hosts:
  - name: app1
    address: 10.0.0.1
    user: ops
    groups: [prod]
groups:
  - name: prod
    tags: {env: prod}
`
	cfg, err := LoadBytes([]byte(src), "user")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Version != 1 || cfg.Mode != ModeDebug || cfg.Language != "en" {
		t.Fatalf("top-level fields: %+v", cfg)
	}
	if cfg.Daemon.IdleTimeout.Duration != 30*time.Second {
		t.Fatalf("idle timeout: %v", cfg.Daemon.IdleTimeout)
	}
	if len(cfg.Hosts) != 1 || cfg.Hosts[0].Name != "app1" || cfg.Hosts[0].Address != "10.0.0.1" || cfg.Hosts[0].Port != 22 {
		t.Fatalf("hosts: %+v", cfg.Hosts)
	}
	if cfg.Hosts[0].Groups[0] != "prod" || cfg.Groups[0].Tags["env"] != "prod" {
		t.Fatalf("groups: %+v", cfg.Groups)
	}
	// Built-in defaults.
	if cfg.Security.AgentForwarding {
		t.Fatal("agent forwarding must default to off")
	}
	if cfg.Security.Lock.Idle.Duration != DefaultLockIdle {
		t.Fatalf("lock idle default: %v", cfg.Security.Lock.Idle)
	}
	if cfg.Audit.MaxSize != DefaultAuditMaxSize || cfg.Limits.MaxConcurrentTasks != DefaultMaxConcurrentTasks {
		t.Fatalf("defaults not applied: %+v %+v", cfg.Audit, cfg.Limits)
	}
}

func TestLoadRejectsUnknownFieldsAndBadTypes(t *testing.T) {
	cases := map[string]string{
		"unknown top-level": "version: 1\nmodes: debug\n",
		"unknown nested":    "version: 1\nsecurity:\n  agent_forwardings: true\n",
		"bad enum":          "version: 1\nmode: yolo\n",
		"bad duration":      "version: 1\ndaemon:\n  idle_timeout: soon\n",
		"bad type":          "version: 1\nhosts: app1\n",
		"missing version":   "mode: debug\n",
		"bad yaml":          "version: [1\n",
	}
	for name, src := range cases {
		_, err := LoadBytes([]byte(src), "user")
		if err == nil {
			t.Errorf("%s: expected error", name)
			continue
		}
		if !strings.Contains(err.Error(), "user") {
			t.Errorf("%s: error should name the source: %v", name, err)
		}
	}
}

func TestLoadRejectsUnsupportedVersion(t *testing.T) {
	_, err := LoadBytes([]byte("version: 99\n"), "user")
	if err == nil || !strings.Contains(err.Error(), "version") {
		t.Fatalf("expected version error, got %v", err)
	}
}

func TestValidateReferencesAndCycles(t *testing.T) {
	src := `version: 1
hosts:
  - name: bastion
    address: 10.0.0.254
  - name: app1
    address: 10.0.0.1
    groups: [prod, missing]
    jump: [bastion]
    login_profile: ghost-login
  - name: app2
    address: 10.0.0.2
    jump: [app1, nowhere]
  - name: dup
    address: 10.0.0.3
  - name: dup
    address: 10.0.0.4
groups:
  - name: prod
    parents: [inner]
  - name: inner
    parents: [prod]
login_profiles:
  - name: app-login
    steps:
      - action: su
        user: app
`
	_, err := LoadBytes([]byte(src), "user")
	if err == nil {
		t.Fatal("expected validation error")
	}
	msg := err.Error()
	for _, want := range []string{"missing", "group cycle", `duplicate host "dup"`, "ghost-login", `unknown jump host "nowhere"`} {
		if !strings.Contains(msg, want) {
			t.Errorf("expected %q in: %v", want, err)
		}
	}
	if strings.Contains(msg, "bastion") || strings.Contains(msg, "app-login") {
		t.Errorf("references that exist must not be reported: %v", err)
	}
}

func TestValidatePolicyReferences(t *testing.T) {
	src := `version: 1
policies:
  - name: p1
    effect: allow
    match:
      clients: [ghost]
      actions: [host.read, bogus]
`
	_, err := LoadBytes([]byte(src), "user")
	if err == nil {
		t.Fatal("expected validation error")
	}
	for _, want := range []string{"clients", "ghost", "actions", "bogus"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("expected %q in: %v", want, err)
		}
	}
}

func TestValidateCredentialsAreReferencesOnly(t *testing.T) {
	src := `version: 1
hosts:
  - name: app1
    address: 10.0.0.1
    credentials:
      password: my-secret-password
`
	cfg, err := LoadBytes([]byte(src), "user")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Hosts[0].Credentials.Password != "my-secret-password" {
		t.Fatalf("credential ref: %q", cfg.Hosts[0].Credentials.Password)
	}
	// A credential reference never embeds a secret: the config only stores
	// names that the vault resolves. A value that looks like a literal
	// password (contains whitespace or "BEGIN") is rejected so that secrets
	// never end up in YAML.
	bad := `version: 1
hosts:
  - name: app1
    address: 10.0.0.1
    credentials:
      key: "-----BEGIN OPENSSH PRIVATE KEY-----"
`
	if _, err := LoadBytes([]byte(bad), "user"); err == nil {
		t.Fatal("literal private key material must be rejected")
	}
}

func TestCredentialStoreBackend(t *testing.T) {
	cfg, err := LoadBytes([]byte("version: 1\n"), "user")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.CredentialStore.BackendOrDefault(); got != BackendAuto {
		t.Fatalf("default backend = %q", got)
	}
	for _, backend := range []string{"system", "file"} {
		cfg, err := LoadBytes([]byte("version: 1\ncredential_store:\n  backend: "+backend+"\n"), "user")
		if err != nil {
			t.Fatalf("backend %s: %v", backend, err)
		}
		if cfg.CredentialStore.Backend != backend {
			t.Fatalf("backend = %q, want %q", cfg.CredentialStore.Backend, backend)
		}
	}
	var verr *ValidationError
	if _, err := LoadBytes([]byte("version: 1\ncredential_store:\n  backend: plaintext\n"), "user"); !errors.As(err, &verr) {
		t.Fatalf("unknown backend must be a validation error, got %v", err)
	}
	if issues := verr.Issues; len(issues) != 1 || issues[0].Path != "credential_store.backend" {
		t.Fatalf("issues = %+v", issues)
	}
}
