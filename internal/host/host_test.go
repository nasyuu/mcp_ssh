package host_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/host"
)

// sampleConfig models a small estate: a bastion, two app hosts in a group
// with parent groups, a host registered by CIDR and one by alias.
func sampleConfig() config.Config {
	cfg := config.Defaults()
	cfg.Hosts = []config.Host{
		{Name: "bastion", Address: "203.0.113.10", Port: 22, User: "ops"},
		{Name: "app1", Address: "10.1.0.11", Port: 2222, User: "ops", Groups: []string{"apps", "prod"}, Tags: map[string]string{"role": "web"}, Permissions: &config.Permissions{Shell: true}},
		{Name: "app2", Address: "10.1.0.12", User: "ops", Groups: []string{"apps"}, Tags: map[string]string{"role": "db"}, AllowedUsers: []string{"deploy"}},
		{Name: "legacy", Address: "10.2.0.0/24", User: "admin"},
		{Name: "mirror", Address: "10.1.0.11", User: "ops"},
		{Name: "edge", Address: "198.51.100.7", User: "ops", Aliases: []string{"gateway", "gw"}},
	}
	cfg.Groups = []config.Group{
		{Name: "prod", Parents: []string{"core"}, Defaults: map[string]string{"login_profile": "hardened", "sudo": "false"}},
		{Name: "core", Defaults: map[string]string{"encoding": "utf-8", "timeout": "45s"}},
		{Name: "apps", Parents: []string{"prod"}, Defaults: map[string]string{"port": "2200", "user": "app", "jump": "bastion", "shell": "true"}},
	}
	return cfg
}

func mustRegistry(t *testing.T, cfg config.Config) *host.Registry {
	t.Helper()
	r, err := host.New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return r
}

func TestResolveRegisteredHostByNameAndAlias(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	for _, name := range []string{"app1", "edge", "gateway", "gw"} {
		tg, err := r.Resolve(name, host.Call{})
		if err != nil {
			t.Fatalf("Resolve(%q): %v", name, err)
		}
		if tg.Host == nil || tg.Host.Name == "" || tg.Temporary {
			t.Errorf("%s: expected a registered host", name)
		}
	}
	tg, _ := r.Resolve("gw", host.Call{})
	if tg.Host.Name != "edge" {
		t.Errorf("alias resolved to %q", tg.Host.Name)
	}
}

func TestResolveIPPrefersExactOverCIDRAndRefusesAmbiguity(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	// 10.2.0.5 matches only the CIDR host.
	tg, err := r.Resolve("10.2.0.5", host.Call{})
	if err != nil || tg.Host == nil || tg.Host.Name != "legacy" {
		t.Fatalf("CIDR match: %v %+v", err, tg)
	}
	// 10.1.0.11 is the address of app1 and mirror: ambiguous.
	if _, err := r.Resolve("10.1.0.11", host.Call{}); !errors.Is(err, host.ErrAmbiguous) {
		t.Fatalf("expected ErrAmbiguous, got %v", err)
	}
	// A host inside the CIDR that is also registered exactly wins.
	cfg := sampleConfig()
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: "db1", Address: "10.2.0.5", User: "dba"})
	r = mustRegistry(t, cfg)
	tg, err = r.Resolve("10.2.0.5", host.Call{})
	if err != nil || tg.Host.Name != "db1" {
		t.Fatalf("exact IP must beat CIDR: %v %+v", err, tg)
	}
	// Two CIDR hosts with the same prefix length are ambiguous.
	cfg = sampleConfig()
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: "legacy2", Address: "10.2.0.0/24", User: "admin"})
	r = mustRegistry(t, cfg)
	if _, err := r.Resolve("10.2.0.9", host.Call{}); !errors.Is(err, host.ErrAmbiguous) {
		t.Fatalf("equal CIDR must be ambiguous, got %v", err)
	}
	// The more specific CIDR wins over the broader one.
	cfg = sampleConfig()
	cfg.Hosts = append(cfg.Hosts, config.Host{Name: "legacy-dmz", Address: "10.2.0.128/25", User: "dmz"})
	r = mustRegistry(t, cfg)
	tg, err = r.Resolve("10.2.0.200", host.Call{})
	if err != nil || tg.Host.Name != "legacy-dmz" {
		t.Fatalf("longest prefix must win: %v %+v", err, tg)
	}
}

func TestTemporaryIPNeedsExplicitUserAndCredentialAndIsNotRegistered(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	// Unregistered IP without anything: a credential reference is mandatory.
	_, err := r.Resolve("192.0.2.55", host.Call{})
	if !errors.Is(err, host.ErrCredentialRequired) {
		t.Fatalf("expected ErrCredentialRequired, got %v", err)
	}
	// Credential given but no user: the call must say who to log in as.
	_, err = r.Resolve("192.0.2.55", host.Call{Credential: config.CredentialRefs{Password: "tmp/pw"}})
	if !errors.Is(err, host.ErrUserRequired) {
		t.Fatalf("expected ErrUserRequired, got %v", err)
	}
	// Complete temporary target.
	tg, err := r.Resolve("root@192.0.2.55", host.Call{Credential: config.CredentialRefs{Password: "tmp/pw"}, Port: 2222})
	if err != nil {
		t.Fatalf("temporary target: %v", err)
	}
	if !tg.Temporary || tg.Host != nil || tg.Address != "192.0.2.55" || tg.Params.User != "root" || tg.Params.Port != 2222 {
		t.Errorf("unexpected temporary target %+v", tg)
	}
	if tg.Name != "root@192.0.2.55" {
		t.Errorf("temporary target name = %q", tg.Name)
	}
	// Not registered: resolving again is the same, and the registry's host
	// list is unchanged.
	if n := len(r.List()); n != 6 {
		t.Errorf("temporary target leaked into the registry: %d hosts", n)
	}
	if _, err := r.Resolve("192.0.2.55", host.Call{Credential: config.CredentialRefs{Password: "tmp/pw"}}); !errors.Is(err, host.ErrUserRequired) {
		t.Errorf("temporary target must not be remembered: %v", err)
	}
}

func TestParamsPrecedenceCallHostGroupGlobal(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	// app1: host port 2222, host user ops, host perms Shell; group apps gives
	// jump bastion; prod gives login_profile hardened and sudo false; core
	// gives encoding utf-8 and timeout 45s.
	tg, err := r.Resolve("app1", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	p := tg.Params
	if p.Port != 2222 || p.User != "ops" || strings.Join(p.Jump, ",") != "bastion" || p.LoginProfile != "hardened" || p.Encoding != "utf-8" || p.Timeout != 45*time.Second {
		t.Errorf("inherited params wrong: %+v", p)
	}
	if !p.Permissions.Shell || p.Permissions.Sudo || p.Permissions.Root {
		t.Errorf("permissions wrong: %+v", p.Permissions)
	}
	// Call-level values win over host and group.
	tg, err = r.Resolve("app1", host.Call{Port: 2299, LoginProfile: "quick", Jump: []string{"edge"}})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.Port != 2299 || tg.Params.LoginProfile != "quick" || strings.Join(tg.Params.Jump, ",") != "edge" {
		t.Errorf("call overrides not applied: %+v", tg.Params)
	}
	// app2 inherits port 2200 and user app from the apps group.
	tg, err = r.Resolve("app2", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.Port != 2200 || tg.Params.User != "ops" || strings.Join(tg.Params.Jump, ",") != "bastion" {
		t.Errorf("group defaults not applied (host user wins over group user): %+v", tg.Params)
	}
	if tg.Params.LoginProfile != "hardened" || tg.Params.Timeout != 45*time.Second {
		t.Errorf("parent group defaults not applied: %+v", tg.Params)
	}
}

func TestGroupUserFillsOnlyWhenHostLeavesItEmpty(t *testing.T) {
	cfg := sampleConfig()
	cfg.Hosts[2].User = ""
	r := mustRegistry(t, cfg)
	tg, err := r.Resolve("app2", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.User != "app" {
		t.Errorf("group user not applied to empty host user: %q", tg.Params.User)
	}
}

func TestParamsNeverExpandPermissions(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	// The apps group says shell=true, but app2 has no host permission for a
	// shell: inheritance must not grant it.
	tg, _ := r.Resolve("app2", host.Call{})
	if tg.Params.Permissions.Shell {
		t.Fatalf("group default expanded host permissions: %+v", tg.Params.Permissions)
	}
	// A call cannot switch to a user the host does not allow.
	if _, err := r.Resolve("app2", host.Call{User: "root"}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed for root, got %v", err)
	}
	if _, err := r.Resolve("app2", host.Call{User: "deploy"}); err != nil {
		t.Fatalf("allowed user rejected: %v", err)
	}
	// A call cannot grant permissions the host lacks.
	if _, err := r.Resolve("app2", host.Call{Permissions: &config.Permissions{Sudo: true}}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed for sudo escalation, got %v", err)
	}
	// A host that grants a permission may have it narrowed by the group or
	// the call, never widened.
	cfg := sampleConfig()
	cfg.Hosts[1].Permissions = &config.Permissions{Shell: true, Sudo: true, Su: true}
	r = mustRegistry(t, cfg)
	tg, err := r.Resolve("app1", host.Call{})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.Permissions.Sudo || !tg.Params.Permissions.Su {
		t.Errorf("group sudo=false must narrow host sudo: %+v", tg.Params.Permissions)
	}
	tg, err = r.Resolve("app1", host.Call{Permissions: &config.Permissions{Su: false}})
	if err != nil {
		t.Fatal(err)
	}
	if tg.Params.Permissions.Su {
		t.Errorf("call must be able to narrow: %+v", tg.Params.Permissions)
	}
	// Credentials named at call level must be one of the host's references.
	if _, err := r.Resolve("app1", host.Call{Credential: config.CredentialRefs{Password: "someone-elses/pw"}}); !errors.Is(err, host.ErrNotAllowed) {
		t.Fatalf("expected ErrNotAllowed for foreign credential, got %v", err)
	}
}

func TestFindCombinesGroupsTagsAndAttributes(t *testing.T) {
	cfg := sampleConfig()
	cfg.Hosts[1].Attributes = map[string]string{"env": "prod", "tier": "2"}
	r := mustRegistry(t, cfg)
	// Group membership is inherited from parent groups: "prod" contains app1
	// through "apps", and "core" contains both app hosts through prod/apps.
	names := func(q host.Query) []string {
		var out []string
		for _, h := range r.Find(q) {
			out = append(out, h.Name)
		}
		return out
	}
	// Membership is inherited upward: app2 is in apps, whose parent is prod.
	if got := names(host.Query{Groups: []string{"prod"}}); strings.Join(got, ",") != "app1,app2" {
		t.Errorf("prod = %v", got)
	}
	if got := names(host.Query{Groups: []string{"core"}}); len(got) != 2 {
		t.Errorf("core = %v", got)
	}
	if got := names(host.Query{Tags: map[string]string{"role": "web"}}); strings.Join(got, ",") != "app1" {
		t.Errorf("role=web = %v", got)
	}
	if got := names(host.Query{Groups: []string{"apps"}, Tags: map[string]string{"role": "db"}}); strings.Join(got, ",") != "app2" {
		t.Errorf("apps+role=db = %v", got)
	}
	if got := names(host.Query{Attributes: map[string]string{"env": "prod", "tier": "2"}}); strings.Join(got, ",") != "app1" {
		t.Errorf("attrs = %v", got)
	}
	if got := names(host.Query{Names: []string{"app2"}, Tags: map[string]string{"role": "web"}}); len(got) != 0 {
		t.Errorf("contradictory query must be empty: %v", got)
	}
	// Group tags are inherited for searching too.
	if got := names(host.Query{Groups: []string{"nonexistent"}}); len(got) != 0 {
		t.Errorf("unknown group = %v", got)
	}
}

func TestAncestorsDetectCycles(t *testing.T) {
	cfg := sampleConfig()
	cfg.Groups = append(cfg.Groups, config.Group{Name: "a", Parents: []string{"b"}}, config.Group{Name: "b", Parents: []string{"a"}})
	if _, err := host.New(cfg); err == nil {
		t.Fatal("group cycle was accepted")
	}
	r := mustRegistry(t, sampleConfig())
	got := strings.Join(r.Ancestors("apps"), ",")
	if got != "prod,core" {
		t.Errorf("Ancestors(apps) = %q", got)
	}
}

func TestMutationsRequireApprovalForTargetChangeEscalationAndBulkDelete(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	h, _ := r.Get("app1")
	changed := h
	changed.Address = "10.9.9.9"
	if risk := r.Risk(host.Mutation{Kind: host.MutationUpdate, Before: &h, After: &changed}); !risk.RequiresApproval || len(risk.Reasons) == 0 {
		t.Errorf("address change must require approval: %+v", risk)
	}
	esc := h
	esc.AllowedUsers = append(append([]string(nil), h.AllowedUsers...), "root")
	esc.Permissions = &config.Permissions{Shell: true, Sudo: true}
	if risk := r.Risk(host.Mutation{Kind: host.MutationUpdate, Before: &h, After: &esc}); !risk.RequiresApproval {
		t.Errorf("privilege expansion must require approval: %+v", risk)
	}
	same := h
	same.Tags = map[string]string{"owner": "team-a"}
	if risk := r.Risk(host.Mutation{Kind: host.MutationUpdate, Before: &h, After: &same}); risk.RequiresApproval {
		t.Errorf("tag change must not require approval: %+v", risk)
	}
	add := config.Host{Name: "new", Address: "10.3.3.3", User: "ops"}
	if risk := r.Risk(host.Mutation{Kind: host.MutationAdd, After: &add}); risk.RequiresApproval {
		t.Errorf("plain add must not require approval: %+v", risk)
	}
	addRoot := config.Host{Name: "rootbox", Address: "10.3.3.4", User: "root", Permissions: &config.Permissions{Sudo: true, Root: true}}
	if risk := r.Risk(host.Mutation{Kind: host.MutationAdd, After: &addRoot}); !risk.RequiresApproval {
		t.Errorf("adding a root host must require approval: %+v", risk)
	}
	if risk := r.Risk(host.Mutation{Kind: host.MutationDelete, Before: &h}); risk.RequiresApproval {
		t.Errorf("single delete by an authorised manager needs no approval per se: %+v", risk)
	}
	if risk := r.Risk(host.Mutation{Kind: host.MutationDeleteMany, Count: 3}); !risk.RequiresApproval {
		t.Errorf("bulk delete must require approval: %+v", risk)
	}
}

func TestGroupsForIncludesAncestors(t *testing.T) {
	r := mustRegistry(t, sampleConfig())
	if got := r.GroupsFor("app2"); strings.Join(got, ",") != "apps,prod,core" {
		t.Fatalf("memberships: %v", got)
	}
	if got := r.GroupsFor("missing"); len(got) > 0 {
		t.Fatalf("unregistered: %v", got)
	}
}
