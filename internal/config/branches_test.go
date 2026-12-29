package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func TestLoaderPathsAndHelpers(t *testing.T) {
	dir := t.TempDir()
	sys := filepath.Join(dir, "system.yaml")
	t.Setenv("MSSH_SYSTEM_CONFIG", sys)
	if got := SystemPaths(); len(got) != 1 || got[0] != sys {
		t.Fatalf("SystemPaths() = %v, want [%s]", got, sys)
	}

	explicit := filepath.Join(dir, "explicit")
	if got := DataDir(explicit); got != explicit {
		t.Fatalf("DataDir(explicit) = %q, want %q", got, explicit)
	}
	envDir := filepath.Join(dir, "env")
	t.Setenv("MSSH_DATA_DIR", envDir)
	if got := DataDir(""); got != envDir {
		t.Fatalf("DataDir(env) = %q, want %q", got, envDir)
	}

	doc, err := parseDocument(nil, "empty.yaml")
	if err != nil || doc == nil || len(doc) != 0 {
		t.Fatalf("parseDocument(empty) = %v, %v; want empty non-nil map", doc, err)
	}
	if _, err := parseDocument([]byte("a: [1"), "broken.yaml"); err == nil || !strings.Contains(err.Error(), "broken.yaml") {
		t.Fatalf("parseDocument invalid error = %v", err)
	}
	if d, err := readDocument(LayerUser, filepath.Join(dir, "missing.yaml")); err != nil || d != nil {
		t.Fatalf("readDocument missing = %v, %v", d, err)
	}
	file := filepath.Join(dir, "user.yaml")
	writeFile(t, file, "mode: debug\n")
	d, err := readDocument(LayerUser, file)
	if err != nil || d == nil || d.layer != LayerUser || d.src.Path != file || d.src.SHA256 == "" || d.src.Size == 0 {
		t.Fatalf("readDocument = %+v, %v", d, err)
	}

	if docs, err := readDirDocuments(filepath.Join(dir, "nope")); err != nil || len(docs) != 0 {
		t.Fatalf("readDirDocuments missing = %d, %v", len(docs), err)
	}
	modular := filepath.Join(dir, "modular")
	writeFile(t, filepath.Join(modular, "config.yaml"), "mode: debug\n")
	writeFile(t, filepath.Join(modular, "hosts", "a.yaml"), "hosts:\n  - name: a\n    address: 10.0.0.1\n")
	writeFile(t, filepath.Join(modular, "profiles", "p.yml"), "login_profiles:\n  - name: p\n")
	docs, err := readDirDocuments(modular)
	if err != nil || len(docs) != 3 {
		t.Fatalf("readDirDocuments modular = %d, %v", len(docs), err)
	}
	if !isSectionKey("profiles", "login_profiles") || isSectionKey("hosts", "groups") {
		t.Fatal("isSectionKey mismatch")
	}
	bad := filepath.Join(dir, "bad")
	writeFile(t, filepath.Join(bad, "hosts", "bad.yaml"), "policies: []\n")
	if _, err := readDirDocuments(bad); err == nil || !strings.Contains(err.Error(), "may only contain the \"hosts\" section") {
		t.Fatalf("readDirDocuments bad key error = %v", err)
	}
}

func TestEnvDocumentAndOverrides(t *testing.T) {
	doc, warnings, err := envDocument([]string{
		"PATH=/bin",
		"MSSH_MODE=operations",
		"MSSH_DAEMON_IDLE_TIMEOUT=30",
		"MSSH_SECURITY_ALLOW_SHELL=TRUE",
		"MSSH_DATA_DIR=/ignored",
		"MSSH_SYSTEM_CONFIG=/ignored",
		"MSSH_SURPRISE=1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if doc["mode"] != "operations" {
		t.Fatalf("mode = %#v", doc["mode"])
	}
	if idle := doc["daemon"].(map[string]any)["idle_timeout"]; idle != 30 {
		t.Fatalf("idle_timeout = %#v, want 30", idle)
	}
	if allow := doc["security"].(map[string]any)["allow_shell"]; allow != true {
		t.Fatalf("allow_shell = %#v, want true", allow)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "MSSH_SURPRISE") {
		t.Fatalf("warnings = %v", warnings)
	}
	if doc, warnings, err := envDocument([]string{"PATH=/bin", "MSSH_DATA_DIR=/x"}); err != nil || doc != nil || len(warnings) != 0 {
		t.Fatalf("envDocument ignored = %v, %v, %v", doc, warnings, err)
	}

	setDoc, err := setDocument([]string{
		"mode=operations",
		"daemon.log_level=debug",
		"daemon.idle_timeout=15",
		"security.agent_forwarding=true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if setDoc["mode"] != "operations" {
		t.Fatalf("set mode = %#v", setDoc["mode"])
	}
	daemon := setDoc["daemon"].(map[string]any)
	if daemon["log_level"] != "debug" || daemon["idle_timeout"] != 15 {
		t.Fatalf("set daemon = %#v", daemon)
	}
	if setDoc["security"].(map[string]any)["agent_forwarding"] != true {
		t.Fatalf("set security = %#v", setDoc["security"])
	}
	for _, bad := range [][]string{{"mode"}, {"=x"}, {"mode=debug", "mode.x=1"}, {"daemon..x=1"}} {
		if _, err := setDocument(bad); err == nil || !strings.Contains(err.Error(), "config override") {
			t.Fatalf("setDocument(%v) error = %v", bad, err)
		}
	}

	for _, tc := range []struct {
		in   string
		want any
	}{
		{"true", true}, {"FALSE", false}, {"-42", -42}, {"1.5", "1.5"}, {" 12", " 12"},
	} {
		if got := parseScalar(tc.in); got != tc.want {
			t.Fatalf("parseScalar(%q) = %#v, want %#v", tc.in, got, tc.want)
		}
	}

	pathDoc := map[string]any{}
	if err := setPath(pathDoc, "a.b", 1); err != nil || lookupPathMust(t, pathDoc, "a.b") != 1 {
		t.Fatalf("setPath a.b = %v", err)
	}
	if err := setPath(pathDoc, "a.b.c", 2); err == nil || !strings.Contains(err.Error(), "not a mapping") {
		t.Fatalf("setPath through scalar error = %v", err)
	}
	if err := setPath(pathDoc, "a..b", 3); err == nil || !strings.Contains(err.Error(), "empty path element") {
		t.Fatalf("setPath empty element error = %v", err)
	}
	if _, ok := lookupPath(pathDoc, "missing"); ok {
		t.Fatal("lookupPath missing should be false")
	}
	if _, ok := lookupPath(pathDoc, "a.b.c"); ok {
		t.Fatal("lookupPath through scalar should be false")
	}
	if got, ok := lookupPath(pathDoc, "a"); !ok || got == nil {
		t.Fatalf("lookupPath(a) = %#v, %v", got, ok)
	}

	if namedList(nil) != true || namedList([]any{}) != true {
		t.Fatal("empty named list should be true")
	}
	if !namedList([]any{map[string]any{"name": "a"}}) {
		t.Fatal("named list with name should be true")
	}
	if namedList([]any{"x"}) || namedList([]any{map[string]any{"other": 1}}) {
		t.Fatal("list without named maps should be false")
	}
	for l, want := range map[ShellLevel]int{LevelL1: 0, LevelL2: 1, LevelL3: 2, "": 3} {
		if got := shellRank(l); got != want {
			t.Fatalf("shellRank(%q) = %d, want %d", l, got, want)
		}
	}

	if _, err := configToMap(Defaults()); err != nil {
		t.Fatalf("configToMap(Defaults) error = %v", err)
	}
	if _, err := decodeMerged(map[string]any{"version": Version, "unknown": true}); err == nil {
		t.Fatal("decodeMerged with unknown field should fail")
	}
}

func lookupPathMust(t *testing.T, doc map[string]any, path string) any {
	t.Helper()
	v, ok := lookupPath(doc, path)
	if !ok {
		t.Fatalf("lookupPath(%q) missing", path)
	}
	return v
}

func TestDurationYAMLAndModeOrdering(t *testing.T) {
	var doc struct {
		Number Duration  `yaml:"number"`
		Text   Duration  `yaml:"text"`
		Empty  Duration  `yaml:"empty"`
		Null   *Duration `yaml:"null"`
	}
	if err := yaml.Unmarshal([]byte("number: 30\ntext: 1m30s\n"), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Number.Duration != 30*time.Second || doc.Text.Duration != 90*time.Second || doc.Empty.Duration != 0 {
		t.Fatalf("duration decode = %+v", doc)
	}
	if err := yaml.Unmarshal([]byte("number: [1]\n"), &doc); err == nil || !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("duration bad tag error = %v", err)
	}

	modes := []Mode{ModeReadonly, ModeDebug, ModeOperations, ModeAutomation, ModeCustom}
	for i, m := range modes {
		if !m.Valid() || m.Rank() != i {
			t.Fatalf("mode %q rank = %d, want %d", m, m.Rank(), i)
		}
		if i < len(modes)-1 && !m.Less(modes[i+1]) {
			t.Fatalf("%q should be less than %q", m, modes[i+1])
		}
		if m.Less(m) {
			t.Fatalf("%q should not be less than itself", m)
		}
	}
	if Mode("bogus").Valid() || Mode("bogus").Rank() != -1 || ModeReadonly.Less("bogus") {
		t.Fatal("unknown mode ordering mismatch")
	}
	if (CredentialStore{}).BackendOrDefault() != BackendAuto || (CredentialStore{Backend: BackendFile}).BackendOrDefault() != BackendFile {
		t.Fatal("BackendOrDefault mismatch")
	}
}

func TestValidateTopLevelAndSessionBranches(t *testing.T) {
	if err := Validate(Defaults(), "test"); err != nil {
		t.Fatalf("Defaults should validate: %v", err)
	}
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"bad backend", func(c *Config) { c.CredentialStore.Backend = "bogus" }, "unknown credential store backend"},
		{"bad mode", func(c *Config) { c.Mode = "chaos" }, `unknown mode "chaos"`},
		{"empty language", func(c *Config) { c.Language = "" }, "language: must not be empty"},
		{"bad shell level", func(c *Config) { c.Security.AllowShell = "L9" }, `unknown shell level "L9"`},
		{"negative lock idle", func(c *Config) { c.Security.Lock.Idle = Duration{-time.Second} }, "security.lock.idle: must not be negative"},
		{"negative idle timeout", func(c *Config) { c.Daemon.IdleTimeout = Duration{-time.Second} }, "daemon.idle_timeout: must not be negative"},
		{"audit max size", func(c *Config) { c.Audit.MaxSize = 0 }, "audit.max_size: must be positive"},
		{"audit min free", func(c *Config) { c.Audit.MinFree = -1 }, "audit.min_free: must not be negative"},
		{"audit unknown retention", func(c *Config) {
			c.Audit.Retention = map[string]Duration{"weird": {time.Minute}}
		}, `unknown retention class "weird"`},
		{"audit zero retention", func(c *Config) {
			c.Audit.Retention = map[string]Duration{"ops": {}}
		}, "audit.retention.ops: must be positive"},
		{"zero limits", func(c *Config) { c.Limits.MaxConcurrentTasks = 0 }, "concurrency limits must be positive"},
		{"redaction missing fields", func(c *Config) {
			c.Redaction.Rules = []RedactionRule{{Name: "", Pattern: ""}}
		}, "name and pattern are required"},
		{"redaction bad regex", func(c *Config) {
			c.Redaction.Rules = []RedactionRule{{Name: "x", Pattern: "["}}
		}, "invalid regular expression"},
		{"bad tmux", func(c *Config) { c.Sessions.Tmux = "maybe" }, "sessions.tmux: must be off, auto or required"},
		{"negative keepalive", func(c *Config) { c.Sessions.Keepalive = Duration{-time.Second} }, "sessions: durations must not be negative"},
		{"zero keepalive failures", func(c *Config) { c.Sessions.KeepaliveFailures = 0 }, "sessions.keepalive_failures: must be at least 1"},
		{"history not after", func(c *Config) { c.Sessions.RecordRetention = Duration{time.Second} }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			tc.mutate(&cfg)
			err := Validate(cfg, "test")
			if tc.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestValidateHostGroupAndLoginBranches(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
		want   string
	}{
		{"bad host tmux", func(c *Config) {
			c.Hosts = []Host{{Name: "web", Address: "10.0.0.1", Tmux: "weird"}}
		}, "hosts[0].tmux: must be off, auto or required"},
		{"bad host fail_on", func(c *Config) {
			c.Hosts = []Host{{Name: "web", Address: "10.0.0.1", FailOn: []string{"["}}}
		}, "hosts[0].fail_on[0]: invalid pattern"},
		{"bad group fail_on", func(c *Config) {
			c.Groups = []Group{{Name: "g", FailOn: []string{"["}}}
		}, "groups[0].fail_on[0]: invalid pattern"},
		{"unknown client", func(c *Config) {
			c.Policies = []Policy{{Name: "p", Effect: "allow", Match: Match{Clients: []string{"ghost"}}}}
		}, `unknown client "ghost"`},
		{"bad policy effect", func(c *Config) {
			c.Policies = []Policy{{Name: "p", Effect: "maybe"}}
		}, "effect must be allow, ask or deny"},
		{"bad policy action", func(c *Config) {
			c.Policies = []Policy{{Name: "p", Effect: "allow", Match: Match{Actions: []string{"Bad.Action"}}}}
		}, `invalid action "Bad.Action"`},
		{"bad policy shell", func(c *Config) {
			c.Policies = []Policy{{Name: "p", Effect: "allow", Shell: "L9"}}
		}, `unknown shell level "L9"`},
		{"login without steps", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p"}}
		}, "login profile needs at least one step"},
		{"login unknown action", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "teleport"}}}}
		}, `unknown login step action "teleport"`},
		{"login su without user", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "su"}}}}
		}, "required for su steps"},
		{"login ssh without host", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "ssh"}}}}
		}, "required for ssh steps"},
		{"login negative timeout", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "manual", Timeout: Duration{-time.Second}}}}}
		}, "must not be negative"},
		{"login bad on_timeout", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "wait", Expect: "ok", OnTimeout: "panic"}}}}
		}, "must be fail, manual or continue"},
		{"login expect without pattern", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "expect"}}}}
		}, "required for expect steps without branches"},
		{"login branch missing match", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "expect", Branches: []ExpectBranch{{Match: "", Send: "x"}}}}}}
		}, "branches[0].match: required"},
		{"login branch bad regex", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "expect", Branches: []ExpectBranch{{Match: "[", Send: "x"}}}}}}
		}, "invalid pattern"},
		{"login branch multiple outcomes", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "expect", Branches: []ExpectBranch{{Match: "ok", Send: "x", Fail: "bad"}}}}}}
		}, "exactly one of send, fail or manual is required"},
		{"login bad fail_on", func(c *Config) {
			c.LoginProfiles = []LoginProfile{{Name: "p", Steps: []LoginStep{{Action: "manual"}}, FailOn: []string{"["}}}
		}, "login_profiles[0].fail_on[0]: invalid pattern"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			tc.mutate(&cfg)
			err := Validate(cfg, "test")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestValidActionPatternAndItoa(t *testing.T) {
	for _, good := range []string{"*", "session.open", "file.*", "a_b.c-d", "domain.verb2"} {
		if !validActionPattern(good) {
			t.Fatalf("validActionPattern(%q) = false", good)
		}
	}
	for _, bad := range []string{"", "sed", "session.", ".open", "Session.open", "session.Open", "session..open", "session.op en"} {
		if validActionPattern(bad) {
			t.Fatalf("validActionPattern(%q) = true", bad)
		}
	}
	for in, want := range map[int]string{0: "0", 7: "7", -12: "-12", 123456789: "123456789"} {
		if got := itoa(in); got != want {
			t.Fatalf("itoa(%d) = %q, want %q", in, got, want)
		}
	}
}

func TestManagerLifecycleBranches(t *testing.T) {
	if _, err := NewManager(ManagerOptions{}); err == nil || !strings.Contains(err.Error(), "needs a loader") {
		t.Fatalf("NewManager(nil loader) error = %v", err)
	}
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.yaml"), "mode: readonly\n")
	m, err := NewManager(ManagerOptions{Loader: NewLoader(LoaderOptions{
		DataDir:     dir,
		SystemPaths: []string{""},
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ch, cancel := m.Subscribe()
	if got := <-ch; got == nil {
		t.Fatal("Subscribe did not deliver current snapshot")
	}
	cancel()
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("cancelled subscription should be closed")
	}

	closedCtx, cancelCtx := contextWithCancel()
	cancelCtx()
	if err := m.Reload(closedCtx); err == nil || err != context.Canceled {
		t.Fatalf("Reload with cancelled context = %v", err)
	}
	m.Close()
	m.Close()
	if ch, _ := m.Subscribe(); ch != nil {
		if _, ok := <-ch; ok {
			t.Fatal("subscription on closed manager should be closed")
		}
	}
	if err := m.Reload(context.Background()); err != ErrClosed {
		t.Fatalf("Reload on closed manager = %v", err)
	}
}

func contextWithCancel() (context.Context, func()) {
	return context.WithCancel(context.Background())
}

func TestChangedSinceDetectsRemovalAndErrors(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config.yaml"), "mode: readonly\n")
	loader := NewLoader(LoaderOptions{DataDir: dir, SystemPaths: []string{""}})
	snap, err := loader.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := loader.ChangedSince(snap); err != nil || changed {
		t.Fatalf("ChangedSince unchanged = %v, %v", changed, err)
	}
	if err := os.Remove(filepath.Join(dir, "config.yaml")); err != nil {
		t.Fatal(err)
	}
	if changed, err := loader.ChangedSince(snap); err != nil || !changed {
		t.Fatalf("ChangedSince removed = %v, %v", changed, err)
	}
	writeFile(t, filepath.Join(dir, "config.yaml"), "mode: [broken\n")
	if _, err := loader.ChangedSince(snap); err == nil {
		t.Fatal("ChangedSince invalid YAML should report an error")
	}
}

func TestLoadCombineWarningsAndSet(t *testing.T) {
	dir := t.TempDir()
	snap, err := NewLoader(LoaderOptions{
		DataDir:     dir,
		SystemPaths: []string{""},
		Env:         []string{"MSSH_UNKNOWN_FLAG=1"},
		Set:         []string{"mode=operations"},
	}).Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Config.Mode != ModeOperations {
		t.Fatalf("mode = %q", snap.Config.Mode)
	}
	if len(snap.Warnings) != 1 || !strings.Contains(snap.Warnings[0], "MSSH_UNKNOWN_FLAG") {
		t.Fatalf("warnings = %v", snap.Warnings)
	}
	foundCLI := false
	for _, s := range snap.Sources {
		if s.Layer == LayerCLI {
			foundCLI = true
		}
	}
	if !foundCLI {
		t.Fatal("CLI layer not recorded in sources")
	}
}
