package mcpserver

import (
	"reflect"
	"sort"
	"testing"
)

// catalogEntry records one entry of the first-version catalog
// (docs/protocol/mcp-tools.md): 12 core entries and 16 extension entries.
// Several low-frequency entries share one aggregate tool; actions lists the
// actions that implement the entry. pending marks entries whose tool is
// delivered by another work package and has not been integrated yet: they
// must not be published before they exist, and are verified automatically
// once they appear in the catalog.
type catalogEntry struct {
	entry   string
	tool    string
	actions []string
	pending bool
}

var v1CatalogEntries = []catalogEntry{
	// 12 core entries.
	{entry: "mssh_discover", tool: ToolDiscover, actions: []string{"overview", "describe", "search"}},
	{entry: "mssh_connect", tool: ToolConnect},
	{entry: "mssh_session", tool: ToolSession, actions: []string{"list", "get", "context", "enter", "exit", "release", "close"}},
	{entry: "mssh_exec", tool: ToolExec},
	{entry: "mssh_task", tool: ToolTask, actions: []string{"status", "output", "follow", "input", "cancel", "wait", "list"}},
	{entry: "mssh_terminal", tool: ToolTerminal, actions: []string{"screen", "input", "key", "resize"}},
	{entry: "mssh_log", tool: ToolLog, actions: []string{"query", "watch", "events", "stats", "stop", "pause", "resume", "list", "save_checkpoint", "load_checkpoint", "checkpoints", "wait_trigger"}},
	{entry: "mssh_capture", tool: ToolCapture, actions: []string{"start", "mark", "stop", "summary", "get", "list", "export", "compare", "add_events"}},
	{entry: "mssh_file_read", tool: ToolFile, actions: []string{"list", "stat", "read", "search"}},
	{entry: "mssh_file_edit", tool: ToolFile, actions: []string{"edit", "structured_edit", "delete", "mkdir", "move", "history", "restore"}},
	{entry: "mssh_service", tool: ToolService, actions: []string{"list", "status", "logs", "start", "stop", "restart"}},
	{entry: "mssh_handover", tool: ToolHandover, actions: []string{"request", "status", "cancel"}},

	// 16 extension entries.
	{entry: "mssh_host", tool: ToolHost, actions: []string{"list", "group"}},
	{entry: "mssh_credential_list", tool: ToolCredentialList},
	{entry: "mssh_transfer", tool: ToolTransfer, actions: []string{"copy", "copy_batch"}},
	{entry: "mssh_archive", tool: ToolTransfer, actions: []string{"pack", "extract"}},
	{entry: "mssh_sync", tool: ToolTransfer, actions: []string{"sync", "sync_preview", "sync_execute"}},
	{entry: "mssh_batch", tool: ToolBatch, actions: []string{"plan", "run"}},
	{entry: "mssh_workflow", tool: ToolWorkflow, actions: []string{"list", "plan", "run"}},
	{entry: "mssh_container", tool: ToolContainer, actions: []string{"probe", "containers.list", "container.inspect", "mounts.lookup", "networks.list", "container.stats", "container.samples", "container.processes", "container.logs", "container.run", "container.create", "container.start", "container.stop", "container.kill", "container.pause", "container.unpause", "container.restart", "container.rename", "container.remove", "container.exec", "container.shell.open", "container.shell.list", "container.shell.info", "container.shell.input", "container.shell.handover", "container.shell.release", "container.shell.resize", "container.shell.close", "images.list", "image.inspect", "image.history", "image.pull", "image.push", "image.tag", "image.remove", "image.save", "image.load"}},
	{entry: "mssh_compose", tool: ToolContainer, actions: []string{"compose.list", "compose.validate", "compose.config", "compose.up", "compose.down", "compose.restart", "compose.stop", "compose.logs"}},
	{entry: "mssh_k8s", tool: ToolCluster, actions: []string{"contexts", "namespaces", "get", "describe", "events", "watch", "pods", "logs", "exec", "diagnose", "inspect", "trace", "configmap.list", "configmap.get", "configmap.edit", "configmap.compare", "configmap.references", "configmap.history", "configmap.rollback", "secret.metadata", "apply", "diff", "patch", "scale", "restart", "rollout.status", "rollout.history", "rollout.undo", "delete", "wait", "kustomize.build", "kustomize.apply", "kustomize.diff"}},
	{entry: "mssh_helm", tool: ToolCluster, actions: []string{"helm.list", "helm.status", "helm.values", "helm.template", "helm.install", "helm.upgrade", "helm.uninstall", "helm.history", "helm.rollback"}},
	{entry: "mssh_diagnose", tool: ToolDiagnose},
	{entry: "mssh_tunnel", tool: ToolTunnel, actions: []string{"open", "status", "close"}},
	{entry: "mssh_plan", tool: ToolPlan, actions: []string{"create", "get", "list", "apply", "cancel"}},
	{entry: "mssh_approval_status", tool: ToolApprovalStatus},
	{entry: "mssh_audit", tool: ToolAudit},
}

// TestV1CatalogEntriesMapToRegisteredTools checks every first-version catalog
// entry against the real registry. Entries that share an aggregate tool must
// not be registered as duplicate names, and every catalogued action must be
// present in that tool's action enum (Q148-Q151).
func TestV1CatalogEntriesMapToRegisteredTools(t *testing.T) {
	c := catalog()
	core, extensions := 0, 0
	independent := map[string]map[string]bool{}
	for i, e := range v1CatalogEntries {
		if i < 12 {
			core++
		} else {
			extensions++
		}
		def, ok := c[e.tool]
		if !ok {
			if e.pending {
				for preset, names := range presets {
					if containsToolName(names, e.tool) {
						t.Errorf("pending tool %s is published by preset %s before it exists", e.tool, preset)
					}
				}
				continue
			}
			t.Errorf("catalog entry %s: tool %s is not registered", e.entry, e.tool)
			continue
		}
		if independent[e.tool] == nil {
			independent[e.tool] = map[string]bool{}
		}
		for _, action := range e.actions {
			independent[e.tool][action] = true
		}
		if def.name != e.tool {
			t.Errorf("catalog entry %s: toolDef name %q does not match key %q", e.entry, def.name, e.tool)
		}
		if len(e.actions) == 0 {
			continue
		}
		actions := schemaActions(t, def)
		if actions == nil {
			t.Errorf("catalog entry %s: tool %s has no action enum", e.entry, e.tool)
			continue
		}
		for _, action := range e.actions {
			if !actions[action] {
				t.Errorf("catalog entry %s: tool %s does not declare action %q", e.entry, e.tool, action)
			}
		}
	}
	if core != 12 || extensions != 16 {
		t.Fatalf("first-version catalog must stay 12 core + 16 extension entries, got %d + %d", core, extensions)
	}

	// Aggregated tools must not also exist under a second, duplicate name.
	for _, dup := range []string{"mssh_file_read", "mssh_file_edit", "mssh_archive", "mssh_sync", "mssh_compose", "mssh_helm"} {
		if _, ok := c[dup]; ok {
			t.Errorf("aggregate entry %s must not be registered as a separate tool", dup)
		}
	}

	// The 28 entries collapse to 23 independent tools; the repository also
	// publishes mssh_command (quick commands, Q44/Q53) outside this catalog.
	required := map[string]bool{}
	pendingAbsent := 0
	for _, e := range v1CatalogEntries {
		if _, ok := c[e.tool]; ok {
			required[e.tool] = true
		} else if e.pending {
			pendingAbsent++
		}
	}
	if want := 23 - pendingAbsent; len(required) != want {
		t.Errorf("catalog mapping must yield %d independent tools (%d pending), got %d: %v", want, pendingAbsent, len(required), inventorySortedKeys(required))
	}
	for name := range c {
		if !required[name] && name != ToolCommand {
			t.Errorf("tool %s is neither catalogued nor a documented extra", name)
		}
	}
}

// TestCatalogSchemasAreStrict checks Q153 invariants on every registered tool.
func TestCatalogSchemasAreStrict(t *testing.T) {
	c := catalog()
	for name, def := range c {
		if def.name != name || def.desc == "" || def.handler == nil {
			t.Errorf("tool %s: incomplete definition", name)
			continue
		}
		schema := def.schema
		if schema == nil {
			t.Errorf("tool %s: schema is nil", name)
			continue
		}
		if schema["type"] != "object" || schema["additionalProperties"] != false {
			t.Errorf("tool %s: schema must be a strict object", name)
		}
		props, ok := schema["properties"].(map[string]any)
		if !ok || len(props) == 0 {
			t.Errorf("tool %s: schema has no properties", name)
			continue
		}
		required, ok := schema["required"].([]string)
		if !ok {
			t.Errorf("tool %s: required must be a []string, got %T", name, schema["required"])
		}
		for _, r := range required {
			if _, ok := props[r]; !ok {
				t.Errorf("tool %s: required field %q is not declared", name, r)
			}
		}
		seen := map[string]bool{}
		for _, r := range required {
			if seen[r] {
				t.Errorf("tool %s: required field %q is duplicated", name, r)
			}
			seen[r] = true
		}
		hasAction := false
		for pname, raw := range props {
			prop, ok := raw.(map[string]any)
			if !ok {
				t.Errorf("tool %s: property %s is %T", name, pname, raw)
				continue
			}
			if pname == "action" {
				hasAction = true
			}
			desc, _ := prop["description"].(string)
			if desc == "" {
				t.Errorf("tool %s: property %s has no description", name, pname)
			}
			typ, _ := prop["type"].(string)
			if typ == "" {
				// value is structured_edit's arbitrary JSON replacement value.
				if name == ToolFile && pname == "value" {
					continue
				}
				t.Errorf("tool %s: property %s has no type", name, pname)
				continue
			}
			if typ == "array" {
				items, _ := prop["items"].(map[string]any)
				if items == nil {
					t.Errorf("tool %s: array property %s has no items", name, pname)
				}
			}
			if rawEnum, ok := prop["enum"]; ok {
				enum, ok := rawEnum.([]string)
				if !ok || len(enum) == 0 {
					t.Errorf("tool %s: property %s has invalid enum %v", name, pname, rawEnum)
					continue
				}
				values := map[string]bool{}
				for _, v := range enum {
					if v == "" {
						t.Errorf("tool %s: property %s has an empty enum value", name, pname)
					}
					if values[v] {
						t.Errorf("tool %s: property %s has duplicate enum value %q", name, pname, v)
					}
					values[v] = true
				}
				if pname == "action" && !containsString(required, "action") {
					t.Errorf("tool %s: action enum must be required", name)
				}
			}
		}
		// mssh_audit uses "action" as a free-text audit action code filter
		// (e.g. "task.exec"), not as a dispatch selector, so it has no enum.
		if hasAction && name != ToolAudit {
			if actions := schemaActions(t, def); actions == nil {
				t.Errorf("tool %s: action property must have an enum", name)
			}
		}
	}
}

// TestPresetsPublishExactBaseline pins the published presets (Q151).
func TestPresetsPublishExactBaseline(t *testing.T) {
	want := map[string][]string{
		PresetMinimal:    {ToolDiscover, ToolSession, ToolTask, ToolApprovalStatus},
		PresetDebug:      {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer},
		PresetDiagnosis:  {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolDiagnose, ToolFile, ToolTransfer},
		PresetDeployment: {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolPlan, ToolAudit, ToolContainer, ToolCluster, ToolTunnel, ToolCommand, ToolService, ToolBatch, ToolWorkflow},
		PresetContainer:  {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolContainer},
		PresetKubernetes: {ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolFile, ToolTransfer, ToolCluster, ToolTunnel},
		PresetFull:       {ToolHost, ToolCredentialList, ToolDiscover, ToolConnect, ToolSession, ToolExec, ToolTask, ToolTerminal, ToolHandover, ToolApprovalStatus, ToolLog, ToolCapture, ToolDiagnose, ToolFile, ToolTransfer, ToolPlan, ToolAudit, ToolContainer, ToolCluster, ToolTunnel, ToolCommand, ToolService, ToolBatch, ToolWorkflow},
	}
	c := catalog()
	if got := Presets(); !reflect.DeepEqual(got, []string{"container", "custom", "debug", "deployment", "diagnosis", "full", "kubernetes", "minimal"}) {
		t.Errorf("Presets() = %v", got)
	}
	if len(presets) != len(want) {
		t.Errorf("preset count = %d, want %d", len(presets), len(want))
	}
	for preset, names := range want {
		got := append([]string(nil), presets[preset]...)
		if !sameSet(got, names) {
			t.Errorf("preset %s = %v, want %v", preset, got, names)
		}
	}
	for preset, names := range presets {
		seen := map[string]bool{}
		for _, n := range names {
			if _, ok := c[n]; !ok {
				t.Errorf("preset %s publishes unknown tool %s", preset, n)
			}
			if seen[n] {
				t.Errorf("preset %s publishes %s twice", preset, n)
			}
			seen[n] = true
			if err := ValidateToolSelection(PresetCustom, []string{n}); err != nil {
				t.Errorf("custom selection must accept catalogued tool %s: %v", n, err)
			}
		}
	}
	if !sameSet(presets[PresetFull], inventorySortedKeys(c)) {
		t.Errorf("full preset = %v, want every catalogued tool %v", presets[PresetFull], inventorySortedKeys(c))
	}
	if !subsetOf(presets[PresetDebug], presets[PresetDiagnosis], presets[PresetDeployment], presets[PresetContainer], presets[PresetKubernetes], presets[PresetFull]) {
		t.Error("debug preset must be contained in diagnosis/deployment/container/kubernetes/full")
	}
	if !subsetOf(presets[PresetMinimal], presets[PresetDebug]) {
		t.Error("minimal preset must be contained in debug")
	}

	// Custom selection (Q151): reject empty, duplicates and unknown names;
	// non-custom presets must not accept a tool list.
	for _, tc := range []struct {
		preset string
		names  []string
		ok     bool
	}{
		{PresetCustom, []string{ToolDiscover}, true},
		{PresetCustom, []string{ToolDiscover, ToolTask}, true},
		{PresetCustom, []string{ToolDiscover, ToolDiscover}, false},
		{PresetCustom, []string{"mssh_nope"}, false},
		{PresetCustom, nil, false},
		{PresetDebug, nil, true},
		{PresetDebug, []string{ToolDiscover}, false},
		{PresetFull, []string{ToolDiscover}, false},
	} {
		err := ValidateToolSelection(tc.preset, tc.names)
		if (err == nil) != tc.ok {
			t.Errorf("ValidateToolSelection(%q, %v) = %v, want ok=%v", tc.preset, tc.names, err, tc.ok)
		}
	}
}

func schemaActions(t *testing.T, def toolDef) map[string]bool {
	t.Helper()
	schema := def.schema
	if schema == nil {
		return nil
	}
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		return nil
	}
	prop, ok := props["action"].(map[string]any)
	if !ok {
		return nil
	}
	enum, ok := prop["enum"].([]string)
	if !ok || len(enum) == 0 {
		return nil
	}
	out := make(map[string]bool, len(enum))
	for _, v := range enum {
		out[v] = true
	}
	return out
}

func containsToolName(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func containsString(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func inventorySortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sameSet(got, want []string) bool {
	a := append([]string(nil), got...)
	b := append([]string(nil), want...)
	sort.Strings(a)
	sort.Strings(b)
	return reflect.DeepEqual(a, b)
}

func subsetOf(sub []string, supers ...[]string) bool {
	in := map[string]bool{}
	for _, s := range supers {
		for _, n := range s {
			in[n] = true
		}
	}
	for _, n := range sub {
		if !in[n] {
			return false
		}
	}
	return true
}
