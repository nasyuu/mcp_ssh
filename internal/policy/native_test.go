package policy_test

import (
	"testing"

	"mssh/internal/config"
	"mssh/internal/policy"
)

// TestContainerNativeReadDefaultDeny verifies that the native container API
// read action is known to the engine but has no baseline allow in any mode:
// it is independent and requires an explicit policy rule (Q100, Q140).
func TestContainerNativeReadDefaultDeny(t *testing.T) {
	for _, mode := range []config.Mode{config.ModeReadonly, config.ModeOperations, config.ModeAutomation, config.ModeDebug} {
		e := engine(t, mode)
		dec := e.Decide(agentRequest(policy.ActionContainerNativeRead))
		if dec.Effect != policy.Deny {
			t.Fatalf("mode %s: native read should be denied by default, got %+v", mode, dec)
		}
	}

	// An explicit allow rule is the only way to grant it.
	e := engine(t, config.ModeReadonly, config.Policy{
		Name: "native-read", Effect: "allow",
		Match: config.Match{Actions: []string{policy.ActionContainerNativeRead}},
	})
	dec := e.Decide(agentRequest(policy.ActionContainerNativeRead))
	if dec.Effect != policy.Allow || dec.Policy != "native-read" {
		t.Fatalf("explicit native read rule = %+v", dec)
	}

	// The allow must not leak to other container actions.
	if dec := e.Decide(agentRequest(policy.ActionContainerRead)); dec.Effect != policy.Allow {
		t.Fatalf("ordinary container.read should keep its baseline, got %+v", dec)
	}

	// A deny rule always wins over an allow.
	e = engine(t, config.ModeOperations,
		config.Policy{Name: "allow", Effect: "allow", Match: config.Match{Actions: []string{policy.ActionContainerNativeRead}}},
		config.Policy{Name: "deny", Effect: "deny", Match: config.Match{Actions: []string{policy.ActionContainerNativeRead}}},
	)
	if dec := e.Decide(agentRequest(policy.ActionContainerNativeRead)); dec.Effect != policy.Deny || dec.Policy != "deny" {
		t.Fatalf("deny should win, got %+v", dec)
	}
}

// TestContainerNativeActionsKnown verifies that the native actions are part of
// the known action set so a policy rule naming them validates.
func TestContainerNativeActionsKnown(t *testing.T) {
	known := map[string]bool{}
	for _, a := range policy.Actions {
		known[a] = true
	}
	if !known[policy.ActionContainerNativeRead] {
		t.Fatalf("Actions missing %q", policy.ActionContainerNativeRead)
	}
	// A policy that names the action must compile.
	cfg := config.Defaults()
	cfg.Policies = []config.Policy{{
		Name: "native", Effect: "ask",
		Match: config.Match{Actions: []string{policy.ActionContainerNativeRead}},
	}}
	if _, err := policy.NewEngine(cfg); err != nil {
		t.Fatalf("engine with native rule: %v", err)
	}
}
