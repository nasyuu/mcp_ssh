package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"

	"mssh/internal/skills"
)

// Validate every documented JSONL call against the real published catalog,
// without dialing a host or executing the example's operation.
func TestBundledAgentSkillExamplesMatchToolSchema(t *testing.T) {
	catalog := catalog()
	count := 0
	for _, name := range skills.Names() {
		text, err := skills.Read(name)
		if err != nil {
			t.Fatal(err)
		}
		inExamples := false
		for i, line := range strings.Split(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "```jsonl" {
				inExamples = true
				continue
			}
			if inExamples && line == "```" {
				inExamples = false
				continue
			}
			if !inExamples || line == "" {
				continue
			}
			count++
			var call struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			}
			if err := json.Unmarshal([]byte(line), &call); err != nil {
				t.Fatalf("%s:%d: invalid call: %v", name, i+1, err)
			}
			def, ok := catalog[call.Name]
			if !ok || call.Arguments == nil {
				t.Fatalf("%s:%d: unknown tool or missing arguments: %q", name, i+1, call.Name)
			}
			raw, err := json.Marshal(def.schema)
			if err != nil {
				t.Fatal(err)
			}
			var schema jsonschema.Schema
			if err := json.Unmarshal(raw, &schema); err != nil {
				t.Fatal(err)
			}
			resolved, err := schema.Resolve(nil)
			if err != nil {
				t.Fatalf("%s: schema: %v", call.Name, err)
			}
			if err := resolved.Validate(call.Arguments); err != nil {
				t.Errorf("%s:%d %s: %v", name, i+1, call.Name, err)
			}
		}
		if inExamples {
			t.Fatalf("%s: unclosed example block", name)
		}
	}
	if count == 0 {
		t.Fatal("no bundled examples validated")
	}
	t.Logf("validated %d bundled MCP call examples", count)
}
