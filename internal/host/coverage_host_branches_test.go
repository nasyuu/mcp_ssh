package host_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/host"
)

func TestCovMid1NewValidationAndAccessors(t *testing.T) {
	base := config.Defaults()
	cfg := base
	cfg.Hosts = []config.Host{{Name: ""}}
	if _, err := host.New(cfg); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("empty host name = %v, want ErrInvalid", err)
	}
	cfg = base
	cfg.Hosts = []config.Host{
		{Name: "a", Address: "192.0.2.1", User: "u"},
		{Name: "a", Address: "192.0.2.2", User: "u"},
	}
	if _, err := host.New(cfg); !errors.Is(err, host.ErrInvalid) || !strings.Contains(err.Error(), "duplicate host") {
		t.Fatalf("duplicate host = %v", err)
	}
	cfg = base
	cfg.Hosts = []config.Host{
		{Name: "a", Address: "192.0.2.1", User: "u", Aliases: []string{"shared"}},
		{Name: "b", Address: "192.0.2.2", User: "u", Aliases: []string{"shared"}},
	}
	if _, err := host.New(cfg); !errors.Is(err, host.ErrInvalid) || !strings.Contains(err.Error(), "alias") {
		t.Fatalf("alias conflict = %v", err)
	}
	cfg = base
	cfg.Groups = []config.Group{{Name: "g", Parents: []string{"missing"}}}
	if _, err := host.New(cfg); !errors.Is(err, host.ErrInvalid) || !strings.Contains(err.Error(), "unknown group") {
		t.Fatalf("unknown parent group = %v", err)
	}

	r := mustRegistry(t, sampleConfig())
	if len(r.Config().Hosts) == 0 {
		t.Fatal("Config() returned no hosts")
	}
	if _, ok := r.Get("missing"); ok {
		t.Fatal("Get(missing) should be false")
	}
	if h, ok := r.Get("app1"); !ok || h.Name != "app1" {
		t.Fatalf("Get(app1) = %+v, %v", h, ok)
	}
}

func cm1ResolveConfig() config.Config {
	cfg := sampleConfig()
	cfg.Hosts = append(cfg.Hosts,
		config.Host{Name: "byname", Address: "host.example.test", User: "ops"},
		config.Host{Name: "nouser", Address: "198.51.100.9"},
		config.Host{Name: "credhost", Address: "198.51.100.10", User: "ops", Credentials: config.CredentialRefs{Password: "host/pw"}},
		config.Host{Name: "numhost", Address: "198.51.100.11", User: "ops", Groups: []string{"numtimeout"}},
		config.Host{Name: "ghostgroup", Address: "198.51.100.12", User: "ops", Groups: []string{"absent"}},
		config.Host{Name: "jumpbad", Address: "198.51.100.13"},
		config.Host{Name: "targetbad", Address: "198.51.100.14", User: "ops", Jump: []string{"jumpbad"}},
		config.Host{Name: "cyc1", Address: "198.51.100.15", User: "ops", Jump: []string{"cyc2"}},
		config.Host{Name: "cyc2", Address: "198.51.100.16", User: "ops", Jump: []string{"cyc1"}},
		config.Host{Name: "targetcyc", Address: "198.51.100.17", User: "ops", Jump: []string{"cyc1"}},
		config.Host{Name: "targetdeep", Address: "198.51.100.40", User: "ops", Jump: []string{"j1"}},
	)
	for i := 1; i <= 9; i++ {
		var jump []string
		if i < 9 {
			jump = []string{fmt.Sprintf("j%d", i+1)}
		}
		cfg.Hosts = append(cfg.Hosts, config.Host{
			Name:    fmt.Sprintf("j%d", i),
			Address: fmt.Sprintf("198.51.100.%d", 20+i),
			User:    "ops",
			Jump:    jump,
		})
	}
	cfg.Groups = append(cfg.Groups, config.Group{Name: "numtimeout", Defaults: map[string]string{"timeout": "30"}})
	return cfg
}

func TestCovMid1ResolveBranches(t *testing.T) {
	r := mustRegistry(t, cm1ResolveConfig())

	if _, err := r.Resolve("ops@app2", host.Call{User: "other"}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("conflicting user = %v, want ErrNotAllowed", err)
	}
	tg, err := r.Resolve("host.example.test", host.Call{})
	if err != nil || tg.Host == nil || tg.Host.Name != "byname" {
		t.Fatalf("resolve by address = %+v, %v", tg, err)
	}
	if _, err := r.Resolve("nouser", host.Call{}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("host without user = %v, want ErrNotAllowed", err)
	}
	if _, err := r.Resolve("no-such-host", host.Call{}); !errors.Is(err, host.ErrNotFound) {
		t.Fatalf("unknown host name = %v, want ErrNotFound", err)
	}
	tg, err = r.Resolve("credhost", host.Call{Credential: config.CredentialRefs{Password: "host/pw"}})
	if err != nil || tg.CredentialRefs.Password != "host/pw" {
		t.Fatalf("credential override = %+v, %v", tg, err)
	}
	if _, err := r.Resolve("credhost", host.Call{Credential: config.CredentialRefs{Password: "other"}}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("foreign credential = %v, want ErrNotAllowed", err)
	}
	tg, err = r.Resolve("numhost", host.Call{})
	if err != nil || tg.Params.Timeout != 30*time.Second {
		t.Fatalf("numeric timeout default = %+v, %v", tg, err)
	}
	tg, err = r.Resolve("app2", host.Call{User: "ops", Encoding: "gbk", Shell: "/bin/sh", Timeout: 9 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.Encoding != "gbk" || tg.Params.Shell != "/bin/sh" || tg.Params.Timeout != 9*time.Second || tg.Params.User != "ops" {
		t.Fatalf("call overrides = %+v", tg.Params)
	}
	// Temporary target without an explicit port defaults to 22.
	tg, err = r.Resolve("root@192.0.2.55", host.Call{Credential: config.CredentialRefs{Password: "tmp/pw"}})
	if err != nil || tg.Params.Port != 22 {
		t.Fatalf("temporary default port = %+v, %v", tg, err)
	}
	// Unknown group membership is ignored.
	tg, err = r.Resolve("ghostgroup", host.Call{})
	if err != nil || len(tg.Groups) != 0 {
		t.Fatalf("ghost group resolution = %+v, %v", tg, err)
	}
}

func TestCovMid1JumpChainBranches(t *testing.T) {
	r := mustRegistry(t, cm1ResolveConfig())
	// Unknown jump host.
	cfg := cm1ResolveConfig()
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: "tghost", Address: "198.51.100.41", User: "ops", Jump: []string{"no-such-jump"}})
	rGhost := mustRegistry(t, cfg)
	if _, err := rGhost.Resolve("tghost", host.Call{}); !errors.Is(err, host.ErrNotFound) {
		t.Fatalf("unknown jump host = %v, want ErrNotFound", err)
	}
	// Cycle in jump chain.
	if _, err := r.Resolve("targetcyc", host.Call{}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("jump cycle = %v, want ErrInvalid", err)
	}
	// A jump host that cannot resolve its own parameters.
	if _, err := r.Resolve("targetbad", host.Call{}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("unusable jump host = %v, want ErrNotAllowed", err)
	}
	// Chain longer than MaxJumpDepth.
	if _, err := r.Resolve("targetdeep", host.Call{}); !errors.Is(err, host.ErrInvalid) || !strings.Contains(err.Error(), "longer than") {
		t.Fatalf("deep jump chain = %v, want ErrInvalid", err)
	}
	// A valid nested jump chain includes inner hops before the outer host.
	cfg2 := cm1ResolveConfig()
	cfg2.Hosts = append(cfg2.Hosts, config.Host{Name: "innerjump", Address: "198.51.100.50", User: "ops"})
	cfg2.Hosts = append(cfg2.Hosts, config.Host{Name: "outerjump", Address: "198.51.100.51", User: "ops", Jump: []string{"innerjump"}})
	cfg2.Hosts = append(cfg2.Hosts, config.Host{Name: "tgt", Address: "198.51.100.52", User: "ops", Jump: []string{"outerjump"}})
	r2 := mustRegistry(t, cfg2)
	tg, err := r2.Resolve("tgt", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tg.Hops) != 2 || tg.Hops[0].Name != "innerjump" || tg.Hops[1].Name != "outerjump" {
		t.Fatalf("hops = %+v", tg.Hops)
	}
}

func TestCovMid1FindTagsInheritance(t *testing.T) {
	cfg := sampleConfig()
	for i := range cfg.Groups {
		if cfg.Groups[i].Name == "apps" {
			cfg.Groups[i].Tags = map[string]string{"role": "group-role", "env": "prod"}
		}
	}
	r := mustRegistry(t, cfg)
	// Host tag role=web wins over the group tag; env is inherited.
	got := r.Find(host.Query{Tags: map[string]string{"role": "web", "env": "prod"}})
	if len(got) != 1 || got[0].Name != "app1" {
		t.Fatalf("Find by role/env = %+v", got)
	}
	got = r.Find(host.Query{Tags: map[string]string{"role": "db", "env": "prod"}})
	if len(got) != 1 || got[0].Name != "app2" {
		t.Fatalf("Find inherited role = %+v", got)
	}
}

func TestCovMid1RiskInspections(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	// Update with a missing side.
	risk := r.Risk(host.Mutation{Kind: host.MutationUpdate})
	if !risk.RequiresApproval || len(risk.Reasons) == 0 {
		t.Fatalf("update without definitions risk = %+v", risk)
	}
	// Rename, alias change and jump change are all reported.
	before := &config.Host{Name: "a", Address: "192.0.2.1", User: "u", Jump: []string{"j1"}, Aliases: []string{"x"}}
	after := &config.Host{Name: "b", Address: "192.0.2.1", User: "u", Jump: []string{"j2"}, Aliases: []string{"y"}}
	risk = r.Risk(host.Mutation{Kind: host.MutationUpdate, Before: before, After: after})
	joined := strings.Join(risk.Reasons, "; ")
	for _, want := range []string{"renamed", "target address changed", "access path changed"} {
		if !strings.Contains(joined, want) {
			t.Errorf("update risk reasons %q missing %q", joined, want)
		}
	}
	// Add without a definition.
	risk = r.Risk(host.Mutation{Kind: host.MutationAdd})
	if !risk.RequiresApproval || len(risk.Reasons) == 0 {
		t.Fatalf("add without definition risk = %+v", risk)
	}
	// Add with a definition and no privilege is not risky.
	if risk := r.Risk(host.Mutation{Kind: host.MutationAdd, After: &config.Host{Name: "plain", User: "u"}}); risk.RequiresApproval {
		t.Fatalf("plain add flagged risky: %+v", risk)
	}
}

func TestCovMid1ApplyBranches(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	before := &config.Host{Name: "app1"}
	after := &config.Host{Name: "app1", User: "ops", Address: "10.1.0.11"}
	// Risky update without approval.
	if err := r.Apply(host.Mutation{Kind: host.MutationUpdate, Before: before, After: after}); !errors.Is(err, host.ErrApprovalRequired) {
		t.Fatalf("unapproved update = %v, want ErrApprovalRequired", err)
	}
	// Add validations.
	if err := r.Apply(host.Mutation{Kind: host.MutationAdd, Approved: true}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("add nil After = %v", err)
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationAdd, After: &config.Host{Name: ""}}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("add empty name = %v", err)
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationAdd, After: &config.Host{Name: "app1", User: "ops"}}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("add duplicate = %v", err)
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationAdd, After: &config.Host{Name: "newhost", Address: "192.0.2.99", User: "ops"}}); err != nil {
		t.Fatalf("add new host: %v", err)
	}
	if _, ok := r.Get("newhost"); !ok {
		t.Fatal("newhost not present after add")
	}
	// Update definitions.
	if err := r.Apply(host.Mutation{Kind: host.MutationUpdate, Approved: true}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("update nil definitions = %v", err)
	}
	updBefore := &config.Host{Name: "newhost", Address: "192.0.2.99", User: "ops"}
	updAfter := &config.Host{Name: "newhost", Address: "192.0.2.100", User: "ops"}
	if err := r.Apply(host.Mutation{Kind: host.MutationUpdate, Before: updBefore, After: updAfter, Approved: true}); err != nil {
		t.Fatalf("approved update: %v", err)
	}
	if h, _ := r.Get("newhost"); h.Address != "192.0.2.100" {
		t.Fatalf("updated host address = %q", h.Address)
	}
	// Delete validations and success.
	if err := r.Apply(host.Mutation{Kind: host.MutationDelete}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("delete nil Before = %v", err)
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationDelete, Before: updAfter}); err != nil {
		t.Fatalf("delete newhost: %v", err)
	}
	if _, ok := r.Get("newhost"); ok {
		t.Fatal("newhost still present after delete")
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationDeleteMany, Approved: true, Count: 2}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("delete_many = %v", err)
	}
	if err := r.Apply(host.Mutation{Kind: host.MutationKind("bogus"), Approved: true}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("unknown kind = %v", err)
	}
	// A mutation that breaks registry validation returns the New error.
	if err := r.Apply(host.Mutation{Kind: host.MutationAdd, After: &config.Host{Name: "badalias", Address: "192.0.2.3", User: "ops", Aliases: []string{"app1"}}}); !errors.Is(err, host.ErrInvalid) {
		t.Fatalf("alias-conflicting add = %v, want ErrInvalid", err)
	}
}
