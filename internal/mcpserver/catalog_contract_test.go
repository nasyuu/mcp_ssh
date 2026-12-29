package mcpserver_test

import (
	"encoding/json"
	"sort"
	"strings"
	"testing"
)

// TestDiscoverPublishesOnlyPresetTools verifies Q152 within the effective
// preset: overview, search and describe only advertise tools the client can
// actually call, and examples never point at unpublished tools.
func TestDiscoverPublishesOnlyPresetTools(t *testing.T) {
	h := start(t, "minimal")
	r, res := h.call("mssh_discover", map[string]any{"action": "search", "query": ""})
	if !r.OK || res.IsError {
		t.Fatalf("search: %+v", r)
	}
	var sr struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}
	decodeData(t, r, &sr)
	got := make([]string, 0, len(sr.Results))
	for _, item := range sr.Results {
		got = append(got, item.Name)
	}
	want := h.srv.Tools()
	sort.Strings(got)
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("search without query = %v, want published tools %v", got, want)
	}

	// A tool outside the preset is not discoverable through search or describe.
	r, _ = h.call("mssh_discover", map[string]any{"action": "search", "query": "workflow"})
	sr = struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}{}
	decodeData(t, r, &sr)
	if len(sr.Results) != 0 {
		t.Fatalf("search for unpublished workflow = %+v", sr.Results)
	}
	r, res = h.call("mssh_discover", map[string]any{"action": "describe", "query": "mssh_workflow"})
	if r.OK || !res.IsError || r.Error == nil || r.Error.Code != "NOT_FOUND" {
		t.Fatalf("describe unpublished workflow = %+v", r)
	}
	r, res = h.call("mssh_discover", map[string]any{"action": "describe", "query": "mssh_task"})
	if !r.OK || res.IsError {
		t.Fatalf("describe published mssh_task = %+v", r)
	}
	var described struct {
		Name        string         `json:"name"`
		InputSchema map[string]any `json:"input_schema"`
	}
	decodeData(t, r, &described)
	if described.Name != "mssh_task" || described.InputSchema["additionalProperties"] != false {
		t.Fatalf("describe mssh_task = %+v", described)
	}

	// Overview examples must reference only published tools.
	r, _ = h.call("mssh_discover", map[string]any{"action": "overview"})
	var overview struct {
		Tools    []string `json:"tools"`
		Examples []string `json:"examples"`
	}
	decodeData(t, r, &overview)
	if strings.Join(overview.Tools, ",") != strings.Join(h.srv.Tools(), ",") {
		t.Fatalf("overview tools = %v, want %v", overview.Tools, h.srv.Tools())
	}
	if len(overview.Examples) == 0 {
		t.Fatal("overview must keep giving examples")
	}
	for _, example := range overview.Examples {
		var call struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(example), &call); err != nil {
			t.Fatalf("example %q: %v", example, err)
		}
		if !contains(h.srv.Tools(), call.Name) {
			t.Fatalf("example %q references unpublished tool", example)
		}
	}

	// The full preset can discover the same tool.
	full := start(t, "full")
	r, _ = full.call("mssh_discover", map[string]any{"action": "search", "query": "workflow"})
	sr = struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}{}
	decodeData(t, r, &sr)
	found := false
	for _, item := range sr.Results {
		if item.Name == "mssh_workflow" {
			found = true
		}
	}
	if !found {
		t.Fatalf("full preset search should find mssh_workflow: %+v", sr.Results)
	}
	r, res = full.call("mssh_discover", map[string]any{"action": "describe", "query": "mssh_workflow"})
	if !r.OK || res.IsError {
		t.Fatalf("full preset describe mssh_workflow = %+v", r)
	}
}

// TestActionToolsRejectUnknownAction checks Q153 action-related validation:
// every action tool rejects an unknown action with INVALID_ARGUMENT before
// touching the backend.
func TestActionToolsRejectUnknownAction(t *testing.T) {
	h := start(t, "full")
	tools := []string{
		"mssh_discover", "mssh_session", "mssh_task", "mssh_terminal", "mssh_handover",
		"mssh_log", "mssh_capture", "mssh_file", "mssh_transfer", "mssh_container",
		"mssh_k8s", "mssh_tunnel", "mssh_host", "mssh_command", "mssh_service",
		"mssh_batch", "mssh_workflow",
	}
	for _, name := range tools {
		before := len(h.f.calls)
		r, res := h.callRaw(name, json.RawMessage(`{"action":"__unknown_action__"}`))
		if !res.IsError || r.OK || r.Error == nil {
			t.Fatalf("%s accepted unknown action: %+v", name, r)
		}
		if r.Error.Code != "INVALID_ARGUMENT" {
			t.Fatalf("%s unknown action code = %s (%s)", name, r.Error.Code, r.Error.Message)
		}
		if len(h.f.calls) != before {
			t.Fatalf("%s called the backend before rejecting unknown action: %v", name, h.f.calls[before:])
		}
	}
}
