package cli

import "testing"

func TestApprovalWithdrawCommands(t *testing.T) {
	for _, verb := range []string{"revoke", "cancel"} {
		be := &covCli2CoreBackend{}
		args := []string{"--output", "json", "approval", verb, "ap1"}
		if verb == "revoke" {
			args = append(args, "--reason", "reconsidered")
		}
		if _, _, err := covCli2CoreCLI(t, be, "", args...); err != nil {
			t.Errorf("%s: %v", verb, err)
			continue
		}
		if len(be.calls) != 1 {
			t.Errorf("%s: calls=%v", verb, be.calls)
			continue
		}
		call := be.calls[0]
		params, _ := call.params.(map[string]any)
		if call.method != "approval."+verb || params["id"] != "ap1" || verb == "revoke" && params["reason"] != "reconsidered" || verb == "cancel" && len(params) != 1 {
			t.Errorf("call = %+v", call)
		}
	}
}
