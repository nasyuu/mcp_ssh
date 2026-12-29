package config

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Layer is a configuration source precedence level (Q180).
type Layer string

// Configuration layers from lowest to highest precedence.
const (
	LayerBuiltin Layer = "builtin"
	LayerSystem  Layer = "system"
	LayerUser    Layer = "user"
	LayerProject Layer = "project"
	LayerEnv     Layer = "env"
	LayerCLI     Layer = "cli"
)

// Source records where a loaded document came from.
type Source struct {
	Layer   Layer
	Path    string // empty for builtin, env and cli layers
	SHA256  string
	Size    int64
	ModTime time.Time // file modification time (zero when not a file)
}

// Snapshot is an immutable, validated configuration with provenance.
type Snapshot struct {
	Config   *Config
	Sources  []Source
	Warnings []string
	LoadedAt time.Time
	Revision string // hash over all sources, changes when any input changes
}

// LoaderOptions describes where the layers come from. Tests inject every
// input explicitly; production code passes os.Environ().
type LoaderOptions struct {
	DataDir     string   // user layer: <DataDir>/config.yaml and <DataDir>/<section>/*.yaml
	SystemPaths []string // system layer files (platform default when empty)
	ProjectDir  string   // working directory whose .mssh/config.yaml is the project layer
	Env         []string // "KEY=VALUE" pairs; only MSSH_* keys are consulted
	Set         []string // CLI overrides "dotted.path=value"
}

// SystemPaths returns the platform default system configuration path.
func SystemPaths() []string {
	if p := os.Getenv("MSSH_SYSTEM_CONFIG"); p != "" {
		return []string{p}
	}
	return []string{defaultSystemConfig}
}

// DataDir returns the effective data directory: explicit flag, environment
// or the per-user default (~/.mssh).
func DataDir(explicit string) string {
	if explicit != "" {
		return explicit
	}
	if p := os.Getenv("MSSH_DATA_DIR"); p != "" {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ".mssh"
	}
	return filepath.Join(home, ".mssh")
}

// NewLoader builds a loader; missing optional layers are skipped silently.
func NewLoader(opt LoaderOptions) *Loader {
	if len(opt.SystemPaths) == 0 {
		opt.SystemPaths = SystemPaths()
	}
	return &Loader{opt: opt}
}

// Loader assembles the layered configuration.
type Loader struct{ opt LoaderOptions }

type document struct {
	layer Layer
	path  string
	doc   map[string]any
	src   Source
}

// source returns the provenance of the document. Synthetic layers (builtin,
// env, cli) have no file source but still identify their layer.
func (d document) source() Source {
	s := d.src
	if s.Layer == "" {
		s.Layer = d.layer
	}
	return s
}

// Load builds a snapshot from every available layer. Any parse or validation
// error in any layer aborts the load with a source-specific error.
func (l *Loader) Load(ctx context.Context) (*Snapshot, error) {
	docs, warnings, err := l.documents(ctx)
	if err != nil {
		return nil, err
	}
	merged := mergeDocuments(docs)
	cfg, err := decodeMerged(merged)
	if err != nil {
		return nil, err
	}
	// Validate before ceilings so an invalid value in any layer is reported
	// instead of being silently narrowed.
	if err := Validate(*cfg, "merged"); err != nil {
		return nil, attribute(err, docs)
	}
	applyCeilings(cfg, docs)
	snap := &Snapshot{Config: cfg, Warnings: warnings, LoadedAt: now()}
	for _, d := range docs {
		snap.Sources = append(snap.Sources, d.source())
	}
	snap.Revision = revision(snap.Sources, cfg)
	return snap, nil
}

// documents collects and parses every layer in precedence order.
func (l *Loader) documents(_ context.Context) ([]document, []string, error) {
	var docs []document
	var warnings []string

	// Built-in defaults are the base document.
	builtin, err := configToMap(Defaults())
	if err != nil {
		return nil, nil, err
	}
	docs = append(docs, document{layer: LayerBuiltin, doc: builtin})

	// System layer.
	for _, p := range l.opt.SystemPaths {
		if p == "" {
			continue
		}
		d, err := readDocument(LayerSystem, p)
		if err != nil {
			return nil, nil, err
		}
		if d != nil {
			docs = append(docs, *d)
		}
	}

	// User layer: single file plus modular section directories.
	dataDir := l.opt.DataDir
	if dataDir != "" {
		uds, err := readDirDocuments(dataDir)
		if err != nil {
			return nil, nil, err
		}
		docs = append(docs, uds...)
	}

	// Project layer only when trusted by the user layer.
	if proj := l.opt.ProjectDir; proj != "" && isTrusted(docs, proj) {
		p := filepath.Join(proj, ".mssh", "config.yaml")
		d, err := readDocument(LayerProject, p)
		if err != nil {
			return nil, nil, err
		}
		if d != nil {
			docs = append(docs, *d)
		}
	} else if proj != "" {
		if _, err := os.Stat(filepath.Join(proj, ".mssh", "config.yaml")); err == nil {
			warnings = append(warnings, fmt.Sprintf("project configuration in %s is not trusted and was ignored; add %q to trusted_projects to enable it", filepath.Join(proj, ".mssh"), proj))
		}
	}

	// Environment layer.
	envDoc, envWarn, err := envDocument(l.opt.Env)
	if err != nil {
		return nil, nil, err
	}
	warnings = append(warnings, envWarn...)
	if envDoc != nil {
		docs = append(docs, document{layer: LayerEnv, doc: envDoc})
	}

	// CLI layer.
	cliDoc, err := setDocument(l.opt.Set)
	if err != nil {
		return nil, nil, err
	}
	if cliDoc != nil {
		docs = append(docs, document{layer: LayerCLI, doc: cliDoc})
	}
	return docs, warnings, nil
}

// readDocument parses one YAML file; a missing file yields (nil, nil).
func readDocument(layer Layer, path string) (*document, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	doc, err := parseDocument(data, path)
	if err != nil {
		return nil, err
	}
	st, _ := os.Stat(path)
	return &document{layer: layer, path: path, doc: doc, src: fileSource(layer, path, data, st)}, nil
}

// readDirDocuments reads <dir>/config.yaml and the modular section
// directories (hosts/, profiles/, policies/, clients/, groups/, ...).
func readDirDocuments(dir string) ([]document, error) {
	var docs []document
	d, err := readDocument(LayerUser, filepath.Join(dir, "config.yaml"))
	if err != nil {
		return nil, err
	}
	if d != nil {
		docs = append(docs, *d)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return docs, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && isSectionDir(e.Name()) {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		files, err := filepath.Glob(filepath.Join(dir, name, "*.yaml"))
		if err != nil {
			return nil, err
		}
		yml, _ := filepath.Glob(filepath.Join(dir, name, "*.yml"))
		files = append(files, yml...)
		sort.Strings(files)
		for _, f := range files {
			d, err := readDocument(LayerUser, f)
			if err != nil {
				return nil, err
			}
			if d == nil {
				continue
			}
			for key := range d.doc {
				if key != singular(name) && !isSectionKey(name, key) {
					return nil, fmt.Errorf("config %s: directory %q may only contain the %q section, found %q", f, name, singular(name), key)
				}
			}
			docs = append(docs, *d)
		}
	}
	return docs, nil
}

// sectionDirs maps modular directory names to the top-level key they hold.
var sectionDirs = map[string]string{
	"hosts":          "hosts",
	"groups":         "groups",
	"profiles":       "login_profiles",
	"login_profiles": "login_profiles",
	"policies":       "policies",
	"clients":        "clients",
	"redaction":      "redaction",
	"services":       "services",
	"logsources":     "log_profiles",
	"commands":       "commands",
	"workflows":      "workflows",
	"clusters":       "clusters",
}

// ModularDirectories returns the supported user configuration directories.
func ModularDirectories() []string {
	names := make([]string, 0, len(sectionDirs))
	for name := range sectionDirs {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func isSectionDir(name string) bool { _, ok := sectionDirs[name]; return ok }

func singular(name string) string { return sectionDirs[name] }

func isSectionKey(dir, key string) bool { return sectionDirs[dir] == key }

// isTrusted reports whether the user layer lists the project directory.
func isTrusted(docs []document, proj string) bool {
	for _, d := range docs {
		if d.layer != LayerUser {
			continue
		}
		v, ok := d.doc["trusted_projects"]
		if !ok {
			continue
		}
		list, ok := v.([]any)
		if !ok {
			continue
		}
		for _, it := range list {
			if s, ok := it.(string); ok && samePath(s, proj) {
				return true
			}
		}
	}
	return false
}

func samePath(a, b string) bool {
	ua, _ := filepath.Abs(a)
	ub, _ := filepath.Abs(b)
	ea, err1 := filepath.EvalSymlinks(ua)
	eb, err2 := filepath.EvalSymlinks(ub)
	if err1 == nil && err2 == nil {
		return ea == eb
	}
	return filepath.Clean(ua) == filepath.Clean(ub)
}

// parseDocument decodes a YAML document into generic maps with unknown keys
// rejected at the struct level later; here it only checks YAML validity and
// that the root is a mapping.
func parseDocument(data []byte, path string) (map[string]any, error) {
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("config %s: %w", path, err)
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, nil
}

func fileSource(layer Layer, path string, data []byte, st os.FileInfo) Source {
	sum := sha256.Sum256(data)
	s := Source{Layer: layer, Path: path, SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data))}
	if st != nil {
		s.ModTime = st.ModTime()
	}
	return s
}

// envDocument maps MSSH_* variables onto configuration keys.
func envDocument(env []string) (map[string]any, []string, error) {
	keys := map[string]string{
		"MSSH_MODE":                      "mode",
		"MSSH_LANGUAGE":                  "language",
		"MSSH_TIMEZONE":                  "timezone",
		"MSSH_DAEMON_LOG_LEVEL":          "daemon.log_level",
		"MSSH_DAEMON_IDLE_TIMEOUT":       "daemon.idle_timeout",
		"MSSH_SECURITY_AGENT_FORWARDING": "security.agent_forwarding",
		"MSSH_SECURITY_ALLOW_SHELL":      "security.allow_shell",
		"MSSH_SECURITY_UNATTENDED":       "security.unattended",
		"MSSH_DAEMON_SOCKET_DIR":         "daemon.socket_dir",
	}
	var doc map[string]any
	var warnings []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, "MSSH_") {
			continue
		}
		k, v, _ := strings.Cut(kv, "=")
		path, ok := keys[k]
		if !ok {
			if k == "MSSH_DATA_DIR" || k == "MSSH_SYSTEM_CONFIG" {
				continue
			}
			warnings = append(warnings, fmt.Sprintf("ignoring unknown environment variable %s", k))
			continue
		}
		if doc == nil {
			doc = map[string]any{}
		}
		if err := setPath(doc, path, parseScalar(v)); err != nil {
			return nil, nil, fmt.Errorf("environment %s: %w", k, err)
		}
	}
	return doc, warnings, nil
}

// setDocument parses CLI overrides of the form dotted.path=value.
func setDocument(sets []string) (map[string]any, error) {
	var doc map[string]any
	for _, s := range sets {
		path, v, ok := strings.Cut(s, "=")
		if !ok || path == "" {
			return nil, fmt.Errorf("config override %q: want path=value", s)
		}
		if doc == nil {
			doc = map[string]any{}
		}
		if err := setPath(doc, path, parseScalar(v)); err != nil {
			return nil, fmt.Errorf("config override %q: %w", s, err)
		}
	}
	return doc, nil
}

// parseScalar turns a string into bool/int/string for YAML-like semantics.
func parseScalar(v string) any {
	switch strings.ToLower(v) {
	case "true":
		return true
	case "false":
		return false
	}
	if n, err := strconv.Atoi(v); err == nil {
		return n
	}
	return v
}

// setPath assigns value at a dotted path, creating intermediate maps.
func setPath(doc map[string]any, path string, value any) error {
	parts := strings.Split(path, ".")
	cur := doc
	for i, p := range parts {
		if p == "" {
			return fmt.Errorf("empty path element in %q", path)
		}
		if i == len(parts)-1 {
			cur[p] = value
			return nil
		}
		next, ok := cur[p].(map[string]any)
		if !ok {
			if cur[p] != nil {
				return fmt.Errorf("path %q: %q is not a mapping", path, p)
			}
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
	return nil
}

func configToMap(c Config) (map[string]any, error) {
	data, err := yaml.Marshal(c)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func decodeMerged(m map[string]any) (*Config, error) {
	data, err := yaml.Marshal(m)
	if err != nil {
		return nil, err
	}
	// The merged document is validated against the schema with unknown
	// fields rejected so that a typo in any layer surfaces.
	var raw Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("config merged: %w", err)
	}
	cfg := fillDefaults(raw, flattenKeys(m))
	return &cfg, nil
}

// mergeDocuments folds documents from lowest to highest precedence: maps
// merge recursively, lists of named objects merge by "name", other values
// are replaced.
func mergeDocuments(docs []document) map[string]any {
	out := map[string]any{}
	for _, d := range docs {
		mergeMap(out, d.doc)
	}
	return out
}

// mergeMap folds src into dst. Values are deep-copied so the merged result
// never aliases a layer document (ceilings must still see the original
// per-layer values afterwards).
func mergeMap(dst, src map[string]any) {
	for k, sv := range src {
		dv, ok := dst[k]
		if !ok {
			dst[k] = copyValue(sv)
			continue
		}
		switch s := sv.(type) {
		case map[string]any:
			if dm, ok := dv.(map[string]any); ok {
				mergeMap(dm, s)
			} else {
				dst[k] = copyValue(s)
			}
		case []any:
			if dl, ok := dv.([]any); ok && len(dl) > 0 && len(s) > 0 && namedList(dl) && namedList(s) {
				dst[k] = mergeNamedLists(dl, s)
			} else if len(s) > 0 {
				dst[k] = copyValue(s)
			}
		default:
			dst[k] = sv
		}
	}
}

func namedList(l []any) bool {
	for _, it := range l {
		m, ok := it.(map[string]any)
		if !ok {
			return false
		}
		if _, ok := m["name"]; !ok {
			return false
		}
	}
	return true
}

func mergeNamedLists(dst, src []any) []any {
	out := make([]any, 0, len(dst)+len(src))
	for _, it := range dst {
		out = append(out, copyValue(it))
	}
	index := map[string]int{}
	for i, it := range out {
		if m, ok := it.(map[string]any); ok {
			if n, ok := m["name"].(string); ok {
				index[n] = i
			}
		}
	}
	for _, it := range src {
		m := it.(map[string]any)
		name, _ := m["name"].(string)
		if i, ok := index[name]; ok {
			merged, _ := out[i].(map[string]any)
			mergedCopy := copyMap(merged)
			mergeMap(mergedCopy, m)
			out[i] = mergedCopy
			continue
		}
		out = append(out, copyValue(it))
		index[name] = len(out) - 1
	}
	return out
}

// copyValue deep-copies maps and lists; scalars are immutable.
func copyValue(v any) any {
	switch x := v.(type) {
	case map[string]any:
		return copyMap(x)
	case []any:
		out := make([]any, len(x))
		for i, it := range x {
			out[i] = copyValue(it)
		}
		return out
	}
	return v
}

func copyMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sub, ok := v.(map[string]any); ok {
			out[k] = copyMap(sub)
		} else {
			out[k] = v
		}
	}
	return out
}

// applyCeilings enforces "security restrictions only narrow": the effective
// value is the most restrictive among the layers that set it.
func applyCeilings(cfg *Config, docs []document) {
	// Builtin defaults are not restrictions; every explicit layer is.
	explicit := func(d document) bool { return d.layer != LayerBuiltin }
	// mode: the operating mode follows ordinary precedence (it is a usage
	// recommendation of what the policies allow, not a security ceiling,
	// see docs/architecture/security-model.md); only security restrictions
	// narrow.
	var modeSet []Mode
	for _, d := range docs {
		if !explicit(d) {
			continue
		}
		if v, ok := d.doc["mode"]; ok {
			if s, ok := v.(string); ok && Mode(s).valid() {
				modeSet = append(modeSet, Mode(s))
			}
		}
	}
	if len(modeSet) > 0 {
		cfg.Mode = modeSet[len(modeSet)-1]
	}
	// Booleans that must stay false if any layer says false.
	falseWins := func(path string, target *bool) {
		for _, d := range docs {
			if !explicit(d) {
				continue
			}
			v, ok := lookupPath(d.doc, path)
			if !ok {
				continue
			}
			b, ok := v.(bool)
			if !ok {
				continue
			}
			if !b {
				*target = false
			}
		}
	}
	falseWins("security.agent_forwarding", &cfg.Security.AgentForwarding)
	falseWins("security.unattended", &cfg.Security.Unattended)
	// shell level
	var levels []ShellLevel
	for _, d := range docs {
		if !explicit(d) {
			continue
		}
		if v, ok := lookupPath(d.doc, "security.allow_shell"); ok {
			if s, ok := v.(string); ok {
				levels = append(levels, ShellLevel(s))
			}
		}
	}
	if len(levels) > 0 {
		best := levels[0]
		for _, x := range levels[1:] {
			if shellRank(x) < shellRank(best) {
				best = x
			}
		}
		cfg.Security.AllowShell = best
	}
	// numeric ceilings
	minInt := func(path string, target *int) {
		var min int
		for _, d := range docs {
			// Builtin limits are ceilings too: a less trusted layer cannot
			// raise concurrency above the shipped default unless the user
			// or system layer raised it first.
			v, ok := lookupPath(d.doc, path)
			if !ok {
				continue
			}
			n, ok := v.(int)
			if !ok {
				f, ok := v.(float64)
				if !ok {
					continue
				}
				n = int(f)
			}
			if n > 0 && (min == 0 || n < min) {
				min = n
			}
		}
		if min > 0 {
			*target = min
		}
	}
	minInt("limits.max_concurrent_tasks", &cfg.Limits.MaxConcurrentTasks)
	minInt("limits.max_sessions_per_host", &cfg.Limits.MaxSessionsPerHost)
	minInt("limits.max_sessions_per_client", &cfg.Limits.MaxSessionsPerClient)
}

func shellRank(l ShellLevel) int {
	switch l {
	case LevelL1:
		return 0
	case LevelL2:
		return 1
	case LevelL3:
		return 2
	}
	return 3
}

func lookupPath(doc map[string]any, path string) (any, bool) {
	cur := doc
	parts := strings.Split(path, ".")
	for i, p := range parts {
		v, ok := cur[p]
		if !ok {
			return nil, false
		}
		if i == len(parts)-1 {
			return v, true
		}
		next, ok := v.(map[string]any)
		if !ok {
			return nil, false
		}
		cur = next
	}
	return nil, false
}

func revision(sources []Source, cfg *Config) string {
	h := sha256.New()
	for _, s := range sources {
		_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s\n", s.Layer, s.Path, s.SHA256)
	}
	data, _ := yaml.Marshal(cfg)
	h.Write(data)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// attribute names, for every validation issue, the highest-precedence layer
// that set the offending value so the error points at the right file.
func attribute(err error, docs []document) error {
	verr, ok := err.(*ValidationError)
	if !ok {
		return err
	}
	keys := make([]map[string]bool, len(docs))
	for i, d := range docs {
		keys[i] = flattenKeys(d.doc)
	}
	for i := range verr.Issues {
		is := &verr.Issues[i]
		if src, ok := sourceForPath(docs, keys, is.Path); ok {
			is.Source = src
			if verr.Source == "merged" {
				verr.Source = src
			}
		}
	}
	return verr
}

// sourceForPath finds the layer that last set the value at path. Paths of
// list items ("hosts[0].name") are matched by their list key ("hosts").
func sourceForPath(docs []document, keys []map[string]bool, path string) (string, bool) {
	prefix := path
	if i := strings.IndexAny(prefix, "[."); i >= 0 {
		prefix = prefix[:i]
	}
	for i := len(docs) - 1; i >= 0; i-- {
		d := docs[i]
		if d.layer == LayerBuiltin {
			continue
		}
		if keys[i][prefix] {
			if d.path != "" {
				return d.path, true
			}
			return string(d.layer), true
		}
	}
	return "", false
}

var now = time.Now
