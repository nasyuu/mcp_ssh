package policy_test

import (
	"testing"
	"time"

	"mssh/internal/config"
	"mssh/internal/policy"
)

func engine(t *testing.T, mode config.Mode, rules ...config.Policy) *policy.Engine {
	t.Helper()
	cfg := config.Defaults()
	cfg.Mode = mode
	cfg.Policies = rules
	e, err := policy.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func agentRequest(action string) policy.Request {
	return policy.Request{
		Action:   action,
		Client:   policy.ClientInfo{Kind: "mcp", Name: "claude-code", Human: false},
		Host:     policy.HostInfo{Name: "web1", Groups: []string{"web", "prod"}},
		Identity: "ops",
	}
}

func TestModeBaselines(t *testing.T) {
	cases := []struct {
		mode   config.Mode
		action string
		want   policy.Effect
	}{
		{config.ModeReadonly, "host.read", policy.Allow},
		{config.ModeReadonly, "file.read", policy.Allow},
		{config.ModeReadonly, "session.observe", policy.Allow},
		{config.ModeReadonly, "task.exec", policy.Allow}, // structured, L1
		{config.ModeReadonly, "file.write", policy.Deny},
		{config.ModeReadonly, "service.restart", policy.Deny},
		{config.ModeReadonly, "privilege.sudo", policy.Deny},
		{config.ModeReadonly, "shell.l3", policy.Deny},

		{config.ModeDebug, "file.write", policy.Allow},    // authorised upload
		{config.ModeDebug, "service.restart", policy.Ask}, // application change
		{config.ModeDebug, "deploy.run", policy.Ask},
		{config.ModeDebug, "privilege.sudo", policy.Ask},
		{config.ModeDebug, "system.change", policy.Deny}, // system changes refused
		{config.ModeDebug, "file.delete", policy.Ask},

		{config.ModeOperations, "service.restart", policy.Allow},
		{config.ModeOperations, "file.write", policy.Allow},
		{config.ModeOperations, "deploy.run", policy.Ask},
		{config.ModeOperations, "privilege.sudo", policy.Ask},
		{config.ModeOperations, "system.change", policy.Ask},
		{config.ModeOperations, "file.delete", policy.Deny}, // important deletions need approval → deny unless rule
		{config.ModeOperations, "host.delete", policy.Deny},

		{config.ModeAutomation, "file.read", policy.Allow},
		{config.ModeAutomation, "file.write", policy.Deny}, // only pre-authorised actions
		{config.ModeAutomation, "service.restart", policy.Deny},
		{config.ModeAutomation, "deploy.run", policy.Deny},

		{config.ModeCustom, "host.read", policy.Deny}, // nothing unless defined
	}
	for _, c := range cases {
		d := engine(t, c.mode).Decide(agentRequest(c.action))
		if d.Effect != c.want {
			t.Errorf("%s %s: %s, want %s (%s)", c.mode, c.action, d.Effect, c.want, d.Reason)
		}
	}
}

func TestDenyWinsOverAllowAndAsk(t *testing.T) {
	e := engine(t, config.ModeOperations,
		config.Policy{Name: "allow-web", Effect: "allow", Match: config.Match{Hosts: []string{"web*"}, Actions: []string{"service.*"}}},
		config.Policy{Name: "no-prod", Effect: "deny", Match: config.Match{Groups: []string{"prod"}}},
	)
	d := e.Decide(agentRequest("service.restart"))
	if d.Effect != policy.Deny || d.Policy != "no-prod" {
		t.Errorf("deny must win: %+v", d)
	}
	r := agentRequest("service.restart")
	r.Host.Groups = []string{"web"}
	if d := e.Decide(r); d.Effect != policy.Allow {
		t.Errorf("matching allow rule: %+v", d)
	}
}

func TestAskConvertsAllowAndUnmatchedIsDenied(t *testing.T) {
	e := engine(t, config.ModeOperations,
		config.Policy{Name: "ask-restarts", Effect: "ask", Match: config.Match{Actions: []string{"service.restart"}}},
	)
	if d := e.Decide(agentRequest("service.restart")); d.Effect != policy.Ask || !d.Approvable {
		t.Errorf("ask rule must convert the baseline allow: %+v", d)
	}
	// Outside the rules, the mode baseline decides: host management is
	// refused in operations mode unless a human adds a rule.
	d := e.Decide(agentRequest("host.delete"))
	if d.Effect != policy.Deny || d.Policy != "" {
		t.Errorf("unmatched action must fall back to the baseline with no rule: %+v", d)
	}
}

func TestRulesNarrowByClientIdentityCredentialAndTime(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	rules := []config.Policy{
		{Name: "ci-only", Effect: "allow", Match: config.Match{Kinds: []string{"mcp"}, Actions: []string{"file.write"}}},
		{Name: "ops-only", Effect: "allow", Match: config.Match{Identities: []string{"ops"}, Actions: []string{"service.restart"}}},
		{Name: "night", Effect: "deny", Match: config.Match{Actions: []string{"file.write"}, Time: &config.TimeWindow{From: "22:00", To: "06:00", Timezone: "UTC"}}},
	}
	e := engine(t, config.ModeAutomation, rules...)
	e.SetClock(func() time.Time { return now })

	// file.write: allowed for mcp clients outside the night window.
	if d := e.Decide(agentRequest("file.write")); d.Effect != policy.Allow {
		t.Errorf("mcp file.write: %+v", d)
	}
	r := agentRequest("file.write")
	r.Client.Kind = "cli"
	if d := e.Decide(r); d.Effect != policy.Deny {
		t.Errorf("cli file.write must be unmatched: %+v", d)
	}
	// Inside the window the deny rule wins.
	e.SetClock(func() time.Time { return time.Date(2026, 12, 29, 23, 0, 0, 0, time.UTC) })
	if d := e.Decide(agentRequest("file.write")); d.Effect != policy.Deny || d.Policy != "night" {
		t.Errorf("night deny: %+v", d)
	}
	// Identity match.
	r = agentRequest("service.restart")
	if d := e.Decide(r); d.Effect != policy.Allow {
		t.Errorf("ops restart: %+v", d)
	}
	r.Identity = "appuser"
	if d := e.Decide(r); d.Effect != policy.Deny {
		t.Errorf("appuser restart must be unmatched: %+v", d)
	}
}

func TestHumanOnlyManagementActions(t *testing.T) {
	e := engine(t, config.ModeOperations)
	for _, a := range []string{"approval.decide", "trust.manage", "client.manage", "policy.manage", "audit.export"} {
		if d := e.Decide(agentRequest(a)); d.Effect != policy.Deny {
			t.Errorf("agent %s: %+v, want deny", a, d)
		}
		r := agentRequest(a)
		r.Client.Human = true
		r.Client.Kind = "cli"
		if d := e.Decide(r); d.Effect != policy.Ask {
			t.Errorf("human %s: %+v, want ask (single approval default)", a, d)
		}
	}
}

func TestShellLevelsAndPrivilege(t *testing.T) {
	e := engine(t, config.ModeDebug)
	for lvl, want := range map[policy.ShellLevel]policy.Effect{
		policy.L1: policy.Allow, policy.L2: policy.Allow, policy.L3: policy.Ask,
	} {
		r := agentRequest("task.exec")
		r.Shell = lvl
		if d := e.Decide(r); d.Effect != want {
			t.Errorf("shell %s: %+v", lvl, d)
		}
	}
	// readonly never issues a general shell.
	e = engine(t, config.ModeReadonly)
	r := agentRequest("task.exec")
	r.Shell = policy.L3
	if d := e.Decide(r); d.Effect != policy.Deny {
		t.Errorf("readonly L3: %+v", d)
	}
	// Privilege escalation is a separate authorisation (Q128).
	e = engine(t, config.ModeOperations)
	r = agentRequest("task.exec")
	r.Privilege = policy.PrivilegeSudo
	if d := e.Decide(r); d.Effect != policy.Ask || !d.Approvable {
		t.Errorf("sudo: %+v", d)
	}
	r.Privilege = policy.PrivilegeRoot
	if d := e.Decide(r); d.Effect != policy.Ask {
		t.Errorf("root shell: %+v", d)
	}
}

func TestUntrustedRemoteInputCannotEscalate(t *testing.T) {
	e := engine(t, config.ModeOperations)
	r := agentRequest("approval.decide")
	r.Client.Human = true
	r.UntrustedInput = true // the "approve" came from remote text, not a person
	if d := e.Decide(r); d.Effect != policy.Deny {
		t.Errorf("untrusted input must not approve: %+v", d)
	}
}

func TestHighRiskCommandsAreNeverAllowedUnconditionally(t *testing.T) {
	for _, mode := range []config.Mode{config.ModeDebug, config.ModeOperations, config.ModeAutomation} {
		e := engine(t, mode)
		r := agentRequest(policy.ActionTaskExec)
		r.Shell = policy.L2 // the level itself is allowed; the risk is not
		r.HighRisk = true
		d := e.Decide(r)
		switch mode {
		case config.ModeDebug, config.ModeOperations:
			if d.Effect != policy.Ask || !d.Approvable {
				t.Errorf("%s: high risk must be approvable ask, got %+v", mode, d)
			}
		case config.ModeAutomation:
			// Unattended mode has nobody to approve: the baseline already
			// denies writes, and a critical risk never becomes an allow.
			if d.Effect == policy.Allow {
				t.Errorf("automation: high risk must not be allowed, got %+v", d)
			}
		}
	}
	// An explicit allow rule still cannot skip approval for critical risk.
	cfg := config.Defaults()
	cfg.Mode = config.ModeOperations
	cfg.Policies = []config.Policy{{Name: "allow-all-exec", Effect: "allow", Match: config.Match{Actions: []string{policy.ActionTaskExec}}}}
	e, err := policy.NewEngine(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r := agentRequest(policy.ActionTaskExec)
	r.HighRisk = true
	if d := e.Decide(r); d.Effect != policy.Ask || !d.Approvable {
		t.Errorf("rule allow must be downgraded for high risk, got %+v", d)
	}
}

func TestInvalidRulesAreRejected(t *testing.T) {
	cfg := config.Defaults()
	cfg.Policies = []config.Policy{{Name: "bad", Effect: "allow", Match: config.Match{Actions: []string{"no-such-action"}}}}
	if _, err := policy.NewEngine(cfg); err == nil {
		t.Fatal("unknown action must be rejected at load")
	}
}

func TestRuleMatchesAllNarrowingFields(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC) // Tuesday
	rule := config.Policy{Name: "narrow", Effect: "allow", Match: config.Match{
		Clients:     []string{"claude-*"},
		Kinds:       []string{"mcp"},
		Identities:  []string{"ops"},
		Hosts:       []string{"web*"},
		Groups:      []string{"prod"},
		Actions:     []string{"file.*"},
		Resources:   []string{"/etc/*"},
		Credentials: []string{"prod-*"},
		Time:        &config.TimeWindow{From: "09:00", To: "17:00", Days: []string{"tue"}, Timezone: "UTC"},
	}}
	e := engine(t, config.ModeAutomation, rule)
	e.SetClock(func() time.Time { return now })
	req := agentRequest("file.write")
	req.Resource = "/etc/nginx.conf"
	req.Credential = "prod-key"
	if d := e.Decide(req); d.Effect != policy.Allow || d.Policy != "narrow" {
		t.Fatalf("matching rule should allow: %+v", d)
	}
	mismatches := []struct {
		name string
		edit func(*policy.Request)
	}{
		{"client", func(r *policy.Request) { r.Client.Name = "other" }},
		{"kind", func(r *policy.Request) { r.Client.Kind = "cli" }},
		{"identity", func(r *policy.Request) { r.Identity = "app" }},
		{"host", func(r *policy.Request) { r.Host.Name = "db1" }},
		{"group", func(r *policy.Request) { r.Host.Groups = []string{"dev"} }},
		{"action", func(r *policy.Request) { r.Action = "host.write" }},
		{"resource", func(r *policy.Request) { r.Resource = "/var/log/x" }},
		{"credential", func(r *policy.Request) { r.Credential = "dev-key" }},
	}
	for _, tc := range mismatches {
		r := req
		tc.edit(&r)
		if d := e.Decide(r); d.Effect != policy.Deny {
			t.Errorf("%s mismatch must not match the rule: %+v", tc.name, d)
		}
	}
	e.SetClock(func() time.Time { return time.Date(2026, 12, 29, 18, 0, 0, 0, time.UTC) })
	if d := e.Decide(req); d.Effect != policy.Deny {
		t.Errorf("outside time window must not match: %+v", d)
	}
	e.SetClock(func() time.Time { return time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC) })
	if d := e.Decide(req); d.Effect != policy.Deny {
		t.Errorf("wrong weekday must not match: %+v", d)
	}
}

func TestTimeWindowBranches(t *testing.T) {
	now := func(s string) time.Time {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	cases := []struct {
		name string
		win  config.TimeWindow
		at   time.Time
		want policy.Effect
	}{
		{"empty bounds match", config.TimeWindow{Timezone: "UTC"}, now("2026-12-29T03:00:00Z"), policy.Allow},
		{"same-day inside", config.TimeWindow{From: "09:00", To: "17:00", Timezone: "UTC"}, now("2026-12-29T10:00:00Z"), policy.Allow},
		{"same-day before", config.TimeWindow{From: "09:00", To: "17:00", Timezone: "UTC"}, now("2026-12-29T08:59:00Z"), policy.Deny},
		{"wraps midnight late", config.TimeWindow{From: "22:00", To: "06:00", Timezone: "UTC"}, now("2026-12-29T23:00:00Z"), policy.Allow},
		{"wraps midnight early", config.TimeWindow{From: "22:00", To: "06:00", Timezone: "UTC"}, now("2026-12-29T05:59:00Z"), policy.Allow},
		{"wraps midnight outside", config.TimeWindow{From: "22:00", To: "06:00", Timezone: "UTC"}, now("2026-12-29T12:00:00Z"), policy.Deny},
		{"invalid timezone", config.TimeWindow{From: "09:00", To: "17:00", Timezone: "No/Such"}, now("2026-12-29T10:00:00Z"), policy.Deny},
		{"invalid from", config.TimeWindow{From: "25:00", To: "17:00", Timezone: "UTC"}, now("2026-12-29T10:00:00Z"), policy.Deny},
		{"invalid to text", config.TimeWindow{From: "09:00", To: "bad", Timezone: "UTC"}, now("2026-12-29T10:00:00Z"), policy.Deny},
		{"days match", config.TimeWindow{From: "09:00", To: "17:00", Days: []string{"tue"}, Timezone: "UTC"}, now("2026-12-29T10:00:00Z"), policy.Allow},
		{"days mismatch", config.TimeWindow{From: "09:00", To: "17:00", Days: []string{"mon"}, Timezone: "UTC"}, now("2026-12-29T10:00:00Z"), policy.Deny},
	}
	for _, tc := range cases {
		win := tc.win
		e := engine(t, config.ModeAutomation, config.Policy{Name: "window", Effect: "allow", Match: config.Match{Actions: []string{"file.write"}, Time: &win}})
		at := tc.at
		e.SetClock(func() time.Time { return at })
		if d := e.Decide(agentRequest("file.write")); d.Effect != tc.want {
			t.Errorf("%s: got %+v want %s", tc.name, d, tc.want)
		}
	}
}

func TestRuleShellLevelDoesNotBroadenAccess(t *testing.T) {
	e := engine(t, config.ModeOperations, config.Policy{
		Name: "deny-l2", Effect: "deny", Match: config.Match{Actions: []string{"file.write"}}, Shell: config.ShellLevel(policy.L2),
	})
	for _, tc := range []struct {
		shell policy.ShellLevel
		want  policy.Effect
	}{
		{policy.L1, policy.Deny},
		{policy.L2, policy.Deny},
		{policy.L3, policy.Allow},
		{"", policy.Deny},
		{policy.ShellLevel("unknown"), policy.Deny},
	} {
		r := agentRequest("file.write")
		r.Shell = tc.shell
		if d := e.Decide(r); d.Effect != tc.want {
			t.Errorf("shell %q: got %s want %s", tc.shell, d.Effect, tc.want)
		}
	}
}

func TestPolicyCompilationAndPrivilegeDenials(t *testing.T) {
	cfg := config.Defaults()
	cfg.Policies = []config.Policy{{Name: "bad", Effect: "maybe"}}
	if _, err := policy.NewEngine(cfg); err == nil {
		t.Fatal("unknown effect must be rejected")
	}
	r := agentRequest("file.write")
	r.Privilege = policy.PrivilegeSudo
	if d := engine(t, config.ModeReadonly).Decide(r); d.Effect != policy.Deny {
		t.Errorf("sudo in readonly must be denied: %+v", d)
	}
	for _, mode := range []config.Mode{config.ModeAutomation, config.ModeReadonly} {
		r = agentRequest("file.write")
		r.Privilege = policy.PrivilegeRoot
		if d := engine(t, mode).Decide(r); d.Effect != policy.Deny {
			t.Errorf("root in %s must be denied: %+v", mode, d)
		}
	}
	// An explicit allow rule satisfies an approval-requiring baseline.
	e := engine(t, config.ModeDebug, config.Policy{Name: "allow-restart", Effect: "allow", Match: config.Match{Actions: []string{"service.restart"}}})
	d := e.Decide(agentRequest("service.restart"))
	if d.Effect != policy.Allow || d.Approvable {
		t.Errorf("explicit allow must not stay approvable: %+v", d)
	}
	// An ask rule on a baseline allow makes the decision approvable.
	e = engine(t, config.ModeOperations, config.Policy{Name: "ask-restart", Effect: "ask", Match: config.Match{Actions: []string{"service.restart"}}})
	d = e.Decide(agentRequest("service.restart"))
	if d.Effect != policy.Ask || !d.Approvable {
		t.Errorf("ask rule must be approvable: %+v", d)
	}
}

func TestRegistrationPrincipal(t *testing.T) {
	if (policy.ClientInfo{ID: "reg", Name: "label"}).Principal() != "reg" || (policy.ClientInfo{Name: "local"}).Principal() != "local" {
		t.Fatal("requester must identify the registration")
	}
}

func TestAllowRuleDoesNotBypassPrivilegeEscalationAsk(t *testing.T) {
	e := engine(t, config.ModeDebug, config.Policy{
		Name:   "allow-exec",
		Effect: "allow",
		Match:  config.Match{Actions: []string{policy.ActionTaskExec}},
	})
	for _, priv := range []policy.Privilege{policy.PrivilegeSu, policy.PrivilegeSudo, policy.PrivilegeRoot} {
		r := agentRequest(policy.ActionTaskExec)
		r.Privilege = priv
		d := e.Decide(r)
		if d.Effect != policy.Ask || !d.Approvable {
			t.Fatalf("generic allow must not bypass %s escalation ask, got %+v", priv, d)
		}
	}
}
