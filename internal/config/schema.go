package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// SchemaID identifies the configuration schema document.
const SchemaID = "https://mssh.dev/schemas/config-v1.schema.json"

// JSONSchema returns the JSON Schema (draft 2020-12) for the exported JSON
// form of a configuration (Q178). Clients and editors can use it for
// validation and completion.
func JSONSchema() ([]byte, error) {
	gen := &schemaGen{defs: map[string]any{}}
	root := gen.schemaFor(reflect.TypeOf(Config{}))
	doc := map[string]any{
		"$schema":              "https://json-schema.org/draft/2020-12/schema",
		"$id":                  SchemaID,
		"title":                "MSSH configuration",
		"type":                 "object",
		"properties":           root["properties"],
		"required":             []string{"version"},
		"additionalProperties": false,
		"$defs":                gen.defs,
	}
	if v, ok := root["$ref"]; ok {
		doc["$ref"] = v
	}
	return json.MarshalIndent(doc, "", "  ")
}

type schemaGen struct {
	defs map[string]any
}

var durationType = reflect.TypeOf(Duration{})

func (g *schemaGen) schemaFor(t reflect.Type) map[string]any {
	if t == durationType {
		return map[string]any{"title": "duration", "anyOf": []any{
			map[string]any{"type": "string", "pattern": `^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`, "examples": []string{"30s", "1h30m"}},
			map[string]any{"type": "integer", "minimum": 0, "description": "seconds"},
		}}
	}
	switch t.Kind() {
	case reflect.Pointer:
		return g.schemaFor(t.Elem())
	case reflect.String:
		if t == reflect.TypeOf(Mode("")) {
			return map[string]any{"type": "string", "enum": modeEnums()}
		}
		if t == reflect.TypeOf(ShellLevel("")) {
			return map[string]any{"type": "string", "enum": []string{string(LevelL1), string(LevelL2), string(LevelL3)}}
		}
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": g.schemaFor(t.Elem())}
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return map[string]any{"type": "object"}
		}
		return map[string]any{"type": "object", "additionalProperties": g.schemaFor(t.Elem())}
	case reflect.Struct:
		return g.objectSchema(t)
	}
	return map[string]any{}
}

func modeEnums() []string {
	out := make([]string, 0, len(Modes))
	for _, m := range Modes {
		out = append(out, string(m))
	}
	return out
}

func (g *schemaGen) objectSchema(t reflect.Type) map[string]any {
	name := t.Name()
	if name == "" || name == "Config" {
		props := g.properties(t)
		s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if r := requiredFor(t); len(r) > 0 {
			s["required"] = r
		}
		return s
	}
	if _, done := g.defs[name]; !done {
		props := g.properties(t)
		def := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
		if r := requiredFor(t); len(r) > 0 {
			def["required"] = r
		}
		g.defs[name] = def
	}
	return map[string]any{"$ref": "#/$defs/" + name}
}

func (g *schemaGen) properties(t reflect.Type) map[string]any {
	props := map[string]any{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() || f.Anonymous {
			continue
		}
		name := jsonName(f)
		if name == "-" {
			continue
		}
		s := g.schemaFor(f.Type)
		if d := f.Tag.Get("description"); d != "" {
			s["description"] = d
		}
		if e := enumTag(f); e != nil {
			s["enum"] = e
		}
		props[name] = s
	}
	return props
}

// requiredFields lists the properties every object of a type must carry;
// everything else is optional because defaults fill it in.
var requiredFields = map[string][]string{
	"Config":        {"version"},
	"Host":          {"name", "address"},
	"Group":         {"name"},
	"Policy":        {"name", "effect"},
	"LoginProfile":  {"name"},
	"LogProfile":    {"name"},
	"Client":        {"name"},
	"LoginStep":     {"action"},
	"RedactionRule": {"pattern"},
}

func requiredFor(t reflect.Type) []string {
	r := requiredFields[t.Name()]
	out := append([]string(nil), r...)
	sort.Strings(out)
	return out
}

func jsonName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "" {
		return f.Name
	}
	name, _, _ := strings.Cut(tag, ",")
	return name
}

// enumTag reads the `enum:"a|b|c"` struct tag used by the JSON Schema
// generator for string fields with a fixed value set.
func enumTag(f reflect.StructField) []string {
	if v := f.Tag.Get("enum"); v != "" {
		return strings.Split(v, "|")
	}
	return nil
}

// ExportJSON serialises a configuration in its JSON interchange form.
func ExportJSON(cfg *Config) ([]byte, error) {
	return json.MarshalIndent(cfg, "", "  ")
}

// ExportYAML serialises a configuration as YAML (the authoritative form).
func ExportYAML(cfg *Config) ([]byte, error) {
	return yaml.Marshal(cfg)
}

// ImportResult reports what an import would write.
type ImportResult struct {
	Config       *Config
	Placeholders []string // credential references that still need a value
	Source       string
}

// ParseImport decodes a JSON or YAML configuration document (Q178/Q181).
// Inline secrets are rejected: shared bundles carry credential placeholders
// (references) that are resolved from the local vault at use time.
func ParseImport(data []byte) (*ImportResult, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("import: empty document")
	}
	var raw map[string]any
	var err error
	if trimmed[0] == '{' || trimmed[0] == '[' {
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		if err := dec.Decode(&raw); err != nil {
			return nil, fmt.Errorf("import: invalid JSON: %w", err)
		}
	} else {
		if err := yaml.Unmarshal(trimmed, &raw); err != nil {
			return nil, fmt.Errorf("import: invalid YAML: %w", err)
		}
	}
	if raw == nil {
		raw = map[string]any{}
	}
	// Normalise through YAML so the strict decoder and the Duration
	// unmarshaller apply to both input formats.
	norm, err := yaml.Marshal(raw)
	if err != nil {
		return nil, err
	}
	var cfg Config
	dec := yaml.NewDecoder(bytes.NewReader(norm))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return nil, fmt.Errorf("import: %w", err)
	}
	cfg = fillDefaults(cfg, flattenKeys(raw))
	if err := Validate(cfg, "import"); err != nil {
		return nil, err
	}
	res := &ImportResult{Config: &cfg}
	res.Placeholders = credentialPlaceholders(&cfg)
	return res, nil
}

// credentialPlaceholders collects every credential reference in the
// document. A reference is either a vault reference ("vault:…") or a
// placeholder ("${credential:…}"); both are reported so a preview can list
// what the operator still has to provide.
func credentialPlaceholders(cfg *Config) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ref string) {
		if ref == "" || seen[ref] {
			return
		}
		seen[ref] = true
		out = append(out, ref)
	}
	for _, h := range cfg.Hosts {
		add(h.Credentials.Password)
		add(h.Credentials.PrivateKey)
		add(h.Credentials.KeyPassphrase)
		add(h.Credentials.Agent)
		add(h.Credentials.Certificate)
		add(h.Credentials.Interactive)
		add(h.Credentials.MFA)
	}
	sort.Strings(out)
	return out
}

// UnmarshalJSON accepts "30s"-style strings or a number of seconds.
func (d *Duration) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "null" || s == `""` {
		d.Duration = 0
		return nil
	}
	if s[0] == '"' {
		var str string
		if err := json.Unmarshal(b, &str); err != nil {
			return err
		}
		v, err := time.ParseDuration(str)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", str, err)
		}
		d.Duration = v
		return nil
	}
	var secs float64
	if err := json.Unmarshal(b, &secs); err != nil {
		return fmt.Errorf("invalid duration %s: %w", s, err)
	}
	d.Duration = time.Duration(secs * float64(time.Second))
	return nil
}
