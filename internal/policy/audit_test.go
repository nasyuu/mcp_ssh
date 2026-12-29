package policy_test

import (
	"testing"

	"mssh/internal/config"
	"mssh/internal/policy"
)

func TestAuditQueryPolicyBaseline(t *testing.T) {
	clients := []policy.ClientInfo{
		{Kind: "mcp", Name: "agent-a"},
		{Kind: "cli", Name: "tester", Human: true},
	}
	for _, mode := range []config.Mode{config.ModeReadonly, config.ModeDebug, config.ModeOperations, config.ModeAutomation} {
		e := engine(t, mode)
		for _, client := range clients {
			if d := e.Decide(policy.Request{Action: policy.ActionAuditQuery, Client: client}); d.Effect != policy.Allow {
				t.Errorf("%s %+v: audit.query effect = %s (%s), want allow", mode, client, d.Effect, d.Reason)
			}
		}
	}
	// Custom mode needs an explicit rule; a deny rule always wins.
	custom := engine(t, config.ModeCustom)
	if d := custom.Decide(agentRequest(policy.ActionAuditQuery)); d.Effect != policy.Deny {
		t.Errorf("custom without rule: effect = %s, want deny", d.Effect)
	}
	allowed := engine(t, config.ModeCustom, config.Policy{Name: "audit", Effect: "allow", Match: config.Match{Actions: []string{"audit.query"}}})
	if d := allowed.Decide(agentRequest(policy.ActionAuditQuery)); d.Effect != policy.Allow {
		t.Errorf("custom allow rule: effect = %s (%s), want allow", d.Effect, d.Reason)
	}
	denied := engine(t, config.ModeOperations,
		config.Policy{Name: "allow", Effect: "allow", Match: config.Match{Actions: []string{"audit.query"}}},
		config.Policy{Name: "deny-agent", Effect: "deny", Match: config.Match{Actions: []string{"audit.query"}}})
	if d := denied.Decide(agentRequest(policy.ActionAuditQuery)); d.Effect != policy.Deny {
		t.Errorf("deny rule: effect = %s, want deny", d.Effect)
	}
}
