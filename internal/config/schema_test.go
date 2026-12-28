package config

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
)

func decode(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	return v
}

func TestJSONSchemaDescribesExportedConfig(t *testing.T) {
	schemaBytes, err := JSONSchema()
	if err != nil {
		t.Fatal(err)
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		t.Fatalf("schema is not valid JSON: %v", err)
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	cfg := sampleConfig()
	exported, err := ExportJSON(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := resolved.Validate(decode(t, exported)); err != nil {
		t.Fatalf("exported config does not validate against the schema: %v", err)
	}

	// Unknown fields and bad enums are rejected by the schema itself.
	bad := strings.Replace(string(exported), `"mode": "debug"`, `"mode": "yolo"`, 1)
	if err := resolved.Validate(decode(t, []byte(bad))); err == nil {
		t.Error("schema accepted an unknown mode")
	}
	bad = strings.Replace(string(exported), `"version": 1`, `"version": 1, "surprise": true`, 1)
	if err := resolved.Validate(decode(t, []byte(bad))); err == nil {
		t.Error("schema accepted an unknown property")
	}
	// Duration accepts a string or a number of seconds.
	for _, d := range []string{`"daemon": {"idle_timeout": "90s"}`, `"daemon": {"idle_timeout": 90}`} {
		doc := `{"version": 1, ` + d + `}`
		if err := resolved.Validate(decode(t, []byte(doc))); err != nil {
			t.Errorf("duration form rejected: %s: %v", d, err)
		}
	}
	if err := resolved.Validate(decode(t, []byte(`{"version": 1, "daemon": {"idle_timeout": "soon"}}`))); err == nil {
		t.Error("schema accepted an invalid duration string")
	}
	if !strings.Contains(string(schemaBytes), SchemaID) {
		t.Error("schema must carry its $id")
	}
}

func sampleConfig() *Config {
	cfg := Defaults()
	cfg.Mode = ModeDebug
	cfg.Daemon.IdleTimeout = Duration{Duration: 90 * 1e9}
	cfg.Hosts = []Host{{
		Name: "web1", Address: "10.0.0.10", Port: 22, User: "ops", Groups: []string{"web"},
		Credentials: CredentialRefs{Password: "vault:servers/web1/ops"},
	}}
	cfg.Groups = []Group{{Name: "web", Tags: map[string]string{"env": "prod"}}}
	cfg.Policies = []Policy{{Name: "read-only", Effect: "allow", Match: Match{Actions: []string{"host.read"}}, Shell: LevelL1}}
	cfg.LoginProfiles = []LoginProfile{{Name: "jump", Steps: []LoginStep{{Action: "ssh", Host: "web1"}}}}
	return &cfg
}

func TestExportImportRoundTripJSONAndYAML(t *testing.T) {
	cfg := sampleConfig()
	for name, export := range map[string]func(*Config) ([]byte, error){"json": ExportJSON, "yaml": ExportYAML} {
		data, err := export(cfg)
		if err != nil {
			t.Fatalf("%s export: %v", name, err)
		}
		res, err := ParseImport(data)
		if err != nil {
			t.Fatalf("%s import: %v", name, err)
		}
		// Compare canonical YAML forms: nil and empty slices are the same
		// configuration.
		wantYAML, _ := ExportYAML(cfg)
		gotYAML, _ := ExportYAML(res.Config)
		if string(gotYAML) != string(wantYAML) {
			t.Errorf("%s round trip mismatch:\n got %s\nwant %s", name, gotYAML, wantYAML)
		}
		want := []string{"vault:servers/web1/ops"}
		if !reflect.DeepEqual(res.Placeholders, want) {
			t.Errorf("%s placeholders: %v", name, res.Placeholders)
		}
	}
}

func TestImportRejectsInlineSecretsAndUnknownKeys(t *testing.T) {
	doc := `{"version": 1, "hosts": [{"name": "h", "address": "10.0.0.1",
	  "credentials": {"private_key": "-----BEGIN OPENSSH PRIVATE KEY-----"}}]}`
	_, err := ParseImport([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("expected the inline private key to be rejected, got %v", err)
	}
	doc = `{"version": 1, "host": []}`
	_, err = ParseImport([]byte(doc))
	if err == nil || !strings.Contains(err.Error(), "host") {
		t.Fatalf("expected the unknown key to be reported, got %v", err)
	}
	// Placeholder references are accepted and listed for the preview.
	doc = `{"version": 1, "hosts": [{"name": "h", "address": "10.0.0.1",
	  "credentials": {"password": "${credential:prod-db}"}}]}`
	res, err := ParseImport([]byte(doc))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Placeholders) != 1 || res.Placeholders[0] != "${credential:prod-db}" {
		t.Errorf("placeholders: %v", res.Placeholders)
	}
}

func TestImportAcceptsSecondsOrStringsForDurations(t *testing.T) {
	for _, doc := range []string{
		`{"version": 1, "daemon": {"idle_timeout": 90}}`,
		`{"version": 1, "daemon": {"idle_timeout": "90s"}}`,
		"version: 1\ndaemon:\n  idle_timeout: 90\n",
	} {
		res, err := ParseImport([]byte(doc))
		if err != nil {
			t.Fatalf("%s: %v", doc, err)
		}
		if res.Config.Daemon.IdleTimeout.Seconds() != 90 {
			t.Errorf("%s: parsed %s", doc, res.Config.Daemon.IdleTimeout)
		}
	}
}
