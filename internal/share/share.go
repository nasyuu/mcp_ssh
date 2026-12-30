// Package share implements portable shared configuration bundles (Q181).
//
// A bundle is a directory (optionally zipped or initialised as a local Git
// repository) holding a sanitised configuration document and a manifest. It
// never contains secrets: credential references are replaced with placeholders
// that the receiving device binds to its own vault. Import always produces a
// preview; nothing is written to the local configuration until it is applied.
package share

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"mssh/internal/config"
)

const (
	// FormatVersion identifies the bundle layout.
	FormatVersion = "mssh-share/v1"
	// ManifestFile and ConfigFile are the two files every bundle carries.
	ManifestFile = "manifest.json"
	// ConfigFile is the name of the configuration file inside a bundle.
	ConfigFile = "config.yaml"

	defaultDirPerm  = 0o700
	defaultFilePerm = 0o600
)

// Kinds accepted by Export.
const (
	KindDir = "dir"
	KindZip = "zip"
	KindGit = "git"
)

// Manifest describes one bundle.
type Manifest struct {
	Format       string         `json:"format"`
	CreatedAt    time.Time      `json:"created_at"`
	ToolVersion  string         `json:"tool_version,omitempty"`
	ConfigFile   string         `json:"config_file"`
	ConfigSHA256 string         `json:"config_sha256"`
	Counts       map[string]int `json:"counts"`
	Placeholders []string       `json:"placeholders,omitempty"`
}

// ExportOptions controls Export.
type ExportOptions struct {
	Kind        string
	Out         string
	ToolVersion string
	Now         func() time.Time
}

// ExportResult is the outcome of Export.
type ExportResult struct {
	Path     string   `json:"path"`
	Kind     string   `json:"kind"`
	Manifest Manifest `json:"manifest"`
	Files    []string `json:"files"`
}

// Export writes a sanitised bundle. The source configuration is never
// modified.
func Export(cfg *config.Config, opt ExportOptions) (*ExportResult, error) {
	if cfg == nil {
		return nil, errors.New("share: configuration is required")
	}
	kind := opt.Kind
	if kind == "" {
		kind = KindDir
	}
	switch kind {
	case KindDir, KindZip, KindGit:
	default:
		return nil, fmt.Errorf("share: unsupported bundle kind %q (want dir, zip or git)", kind)
	}
	if strings.TrimSpace(opt.Out) == "" {
		return nil, errors.New("share: output path is required")
	}
	now := time.Now
	if opt.Now != nil {
		now = opt.Now
	}
	sanitised, placeholders, err := Sanitize(cfg)
	if err != nil {
		return nil, err
	}
	doc, err := config.ExportYAML(sanitised)
	if err != nil {
		return nil, fmt.Errorf("share: encode configuration: %w", err)
	}
	sum := sha256.Sum256(doc)
	manifest := Manifest{
		Format:       FormatVersion,
		CreatedAt:    now().UTC(),
		ToolVersion:  opt.ToolVersion,
		ConfigFile:   ConfigFile,
		ConfigSHA256: hex.EncodeToString(sum[:]),
		Counts: map[string]int{
			"hosts": fixedCount(len(sanitised.Hosts)), "groups": len(sanitised.Groups),
			"login_profiles": len(sanitised.LoginProfiles), "log_profiles": len(sanitised.LogProfiles),
			"policies": len(sanitised.Policies), "commands": len(sanitised.Commands),
			"services": len(sanitised.Services), "workflows": len(sanitised.Workflows),
		},
		Placeholders: placeholders,
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	manifestBytes = append(manifestBytes, '\n')

	res := &ExportResult{Path: opt.Out, Kind: kind, Manifest: manifest}
	switch kind {
	case KindDir, KindGit:
		if err := os.MkdirAll(opt.Out, defaultDirPerm); err != nil {
			return nil, fmt.Errorf("share: create bundle directory: %w", err)
		}
		if err := writeFile(filepath.Join(opt.Out, ConfigFile), doc); err != nil {
			return nil, err
		}
		if err := writeFile(filepath.Join(opt.Out, ManifestFile), manifestBytes); err != nil {
			return nil, err
		}
		res.Files = []string{ManifestFile, ConfigFile}
		if kind == KindGit {
			readme := []byte("# MSSH shared configuration\n\n" +
				"This bundle contains no credentials. Credential references are placeholders\n" +
				"and must be bound to the local vault on each device before use.\n\n" +
				"Import with `mssh share import <path>` to preview, then `--apply` to merge.\n")
			if err := writeFile(filepath.Join(opt.Out, "README.md"), readme); err != nil {
				return nil, err
			}
			gitignore := []byte("# never commit local secrets or runtime state\n*.key\n*.pem\n*.pass\nclients/\ncredentials/\nrun/\nlogs/\n")
			if err := writeFile(filepath.Join(opt.Out, ".gitignore"), gitignore); err != nil {
				return nil, err
			}
			if err := initGit(opt.Out, now()); err != nil {
				return nil, err
			}
			res.Files = append(res.Files, "README.md", ".gitignore")
		}
	case KindZip:
		if err := writeZip(opt.Out, map[string][]byte{ManifestFile: manifestBytes, ConfigFile: doc},
			map[string][]byte{"README.md": []byte(README)}, now()); err != nil {
			return nil, err
		}
		res.Files = []string{ManifestFile, ConfigFile, "README.md"}
	}
	return res, nil
}

// README is placed in zip bundles.
const README = "# MSSH shared configuration\n\nThis bundle contains no credentials. Credential references are placeholders\nand must be bound to the local vault on each device before use.\n\nImport with `mssh share import <path>` to preview, then `--apply` to merge.\n"

func fixedCount(n int) int { return n }

func writeFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, defaultFilePerm); err != nil {
		return fmt.Errorf("share: write %s: %w", filepath.Base(path), err)
	}
	return nil
}

func writeZip(out string, files map[string][]byte, extra map[string][]byte, now time.Time) error {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files)+len(extra))
	for n := range files {
		names = append(names, n)
	}
	for n := range extra {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		data := files[n]
		if data == nil {
			data = extra[n]
		}
		hdr := &zip.FileHeader{Name: n, Method: zip.Deflate, Modified: now.UTC()}
		hdr.SetMode(defaultFilePerm)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if dir := filepath.Dir(out); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, defaultDirPerm); err != nil {
			return err
		}
	}
	return writeFile(out, buf.Bytes())
}

func initGit(dir string, now time.Time) error {
	date := now.UTC().Format(time.RFC3339)
	run := func(args ...string) error {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_DATE="+date, "GIT_COMMITTER_DATE="+date,
			"GIT_AUTHOR_NAME=MSSH", "GIT_AUTHOR_EMAIL=mssh@localhost",
			"GIT_COMMITTER_NAME=MSSH", "GIT_COMMITTER_EMAIL=mssh@localhost")
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("share: git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := run("init", "-q"); err != nil {
		return err
	}
	if err := run("add", "-A"); err != nil {
		return err
	}
	return run("commit", "-q", "-m", "chore: export shared mssh configuration")
}

// Sanitize returns a deep copy of cfg with every secret and local-only datum
// removed. Credential references become ${credential:...} placeholders.
func Sanitize(cfg *config.Config) (*config.Config, []string, error) {
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return nil, nil, err
	}
	var out config.Config
	if err := yaml.Unmarshal(raw, &out); err != nil {
		return nil, nil, err
	}
	out.CredentialStore = config.CredentialStore{}
	out.Clients = nil
	out.TrustedProjects = nil
	out.Daemon = config.Daemon{}
	seen := map[string]bool{}
	var placeholders []string
	placeholder := func(owner, field, ref string) string {
		if strings.TrimSpace(ref) == "" {
			return ""
		}
		if strings.HasPrefix(ref, "${credential:") {
			addPlaceholder(seen, &placeholders, ref)
			return ref
		}
		name := fmt.Sprintf("${credential:%s.%s}", owner, field)
		addPlaceholder(seen, &placeholders, name)
		return name
	}
	for i := range out.Hosts {
		h := &out.Hosts[i]
		c := &h.Credentials
		c.Password = placeholder(h.Name, "password", c.Password)
		c.PrivateKey = placeholder(h.Name, "private_key", c.PrivateKey)
		c.KeyPassphrase = placeholder(h.Name, "key_passphrase", c.KeyPassphrase)
		c.Agent = placeholder(h.Name, "agent", c.Agent)
		c.Certificate = placeholder(h.Name, "certificate", c.Certificate)
		c.Interactive = placeholder(h.Name, "interactive", c.Interactive)
		c.MFA = placeholder(h.Name, "mfa", c.MFA)
	}
	for i := range out.LoginProfiles {
		p := &out.LoginProfiles[i]
		for j := range p.Steps {
			step := &p.Steps[j]
			if ref := strings.TrimSpace(step.Credential); ref != "" {
				step.Credential = placeholder(p.Name, fmt.Sprintf("step%d", j), ref)
			}
			for k := range step.Branches {
				br := &step.Branches[k]
				if ref := strings.TrimSpace(br.Credential); ref != "" {
					br.Credential = placeholder(p.Name, fmt.Sprintf("step%d.branch%d", j, k), ref)
				}
			}
		}
	}
	sort.Strings(placeholders)
	return &out, placeholders, nil
}

func addPlaceholder(seen map[string]bool, list *[]string, ref string) {
	if ref == "" || seen[ref] {
		return
	}
	seen[ref] = true
	*list = append(*list, ref)
}

// CategoryDiff summarises additions, modifications and unchanged items for
// one configuration category in a share preview (Q181).
type CategoryDiff struct {
	Added   []string `json:"added,omitempty"`
	Changed []string `json:"changed,omitempty"`
	Same    []string `json:"same,omitempty"`
}

// Preview compares a bundle with an existing configuration without writing
// anything.
type Preview struct {
	Path         string                  `json:"path"`
	Format       string                  `json:"format"`
	Manifest     Manifest                `json:"manifest"`
	NewHosts     []string                `json:"new_hosts,omitempty"`
	ChangedHosts []string                `json:"changed_hosts,omitempty"`
	SameHosts    []string                `json:"same_hosts,omitempty"`
	NewGroups    []string                `json:"new_groups,omitempty"`
	Categories   map[string]CategoryDiff `json:"categories,omitempty"`
	Placeholders []string                `json:"placeholders,omitempty"`
	Counts       map[string]int          `json:"counts"`
	Config       *config.Config          `json:"-"`
	configBytes  []byte
}

// Read loads and validates a bundle from a directory, Git working tree or zip
// archive, verifying the manifest checksum and rejecting inline secrets.
func Read(bundlePath string) (*Preview, error) {
	files, format, err := readBundle(bundlePath)
	if err != nil {
		return nil, err
	}
	manifestBytes, ok := files[ManifestFile]
	if !ok {
		return nil, fmt.Errorf("share: bundle is missing %s", ManifestFile)
	}
	var manifest Manifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return nil, fmt.Errorf("share: invalid manifest: %w", err)
	}
	if manifest.Format != FormatVersion {
		return nil, fmt.Errorf("share: unsupported bundle format %q", manifest.Format)
	}
	configBytes, ok := files[ConfigFile]
	if !ok {
		return nil, fmt.Errorf("share: bundle is missing %s", ConfigFile)
	}
	sum := sha256.Sum256(configBytes)
	if manifest.ConfigSHA256 == "" {
		return nil, errors.New("share: manifest is missing config_sha256")
	}
	if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, manifest.ConfigSHA256) {
		return nil, fmt.Errorf("share: configuration checksum mismatch (manifest %s, got %s)", manifest.ConfigSHA256, got)
	}
	imported, err := config.ParseImport(configBytes)
	if err != nil {
		return nil, fmt.Errorf("share: invalid shared configuration: %w", err)
	}
	counts := map[string]int{
		"hosts": len(imported.Config.Hosts), "groups": len(imported.Config.Groups),
		"login_profiles": len(imported.Config.LoginProfiles), "log_profiles": len(imported.Config.LogProfiles),
		"policies": len(imported.Config.Policies), "commands": len(imported.Config.Commands),
		"services": len(imported.Config.Services), "workflows": len(imported.Config.Workflows),
	}
	p := &Preview{
		Path: bundlePath, Format: format, Manifest: manifest, Placeholders: imported.Placeholders,
		Counts: counts, Config: imported.Config, configBytes: configBytes,
	}
	return p, nil
}

func readBundle(p string) (map[string][]byte, string, error) {
	info, err := os.Stat(p)
	if err != nil {
		return nil, "", fmt.Errorf("share: open bundle: %w", err)
	}
	if info.IsDir() {
		files := map[string][]byte{}
		for _, name := range []string{ManifestFile, ConfigFile} {
			data, err := os.ReadFile(filepath.Join(p, name))
			if err != nil {
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				return nil, "", err
			}
			files[name] = data
		}
		format := KindDir
		if _, err := os.Stat(filepath.Join(p, ".git")); err == nil {
			format = KindGit
		}
		return files, format, nil
	}
	zr, err := zip.OpenReader(p)
	if err != nil {
		return nil, "", fmt.Errorf("share: bundle must be a directory or zip archive: %w", err)
	}
	defer func() { _ = zr.Close() }()
	files := map[string][]byte{}
	for _, f := range zr.File {
		name := path.Clean(strings.TrimPrefix(f.Name, "./"))
		if name != ManifestFile && name != ConfigFile {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, "", err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 8<<20))
		_ = rc.Close()
		if err != nil {
			return nil, "", err
		}
		files[name] = data
	}
	return files, KindZip, nil
}

// Diff compares a previewed bundle with the configuration at cfgPath (which
// may not exist yet) and fills the change lists.
func (p *Preview) Diff(cfgPath string) error {
	existing, err := readExistingConfig(cfgPath)
	if err != nil {
		return err
	}
	var existingHosts, existingGroups map[string]string
	if existing != nil {
		existingHosts = hostFingerprints(existing.Hosts)
		existingGroups = groupFingerprints(existing.Groups)
	}
	importedHosts := hostFingerprints(p.Config.Hosts)
	p.NewHosts, p.ChangedHosts, p.SameHosts = nil, nil, nil
	p.NewGroups = nil
	for _, h := range p.Config.Hosts {
		old, ok := existingHosts[h.Name]
		cur := importedHosts[h.Name]
		switch {
		case !ok:
			p.NewHosts = append(p.NewHosts, h.Name)
		case old != cur:
			p.ChangedHosts = append(p.ChangedHosts, h.Name)
		default:
			p.SameHosts = append(p.SameHosts, h.Name)
		}
	}
	for _, g := range p.Config.Groups {
		if _, ok := existingGroups[g.Name]; !ok {
			p.NewGroups = append(p.NewGroups, g.Name)
		}
	}
	sort.Strings(p.NewHosts)
	sort.Strings(p.ChangedHosts)
	sort.Strings(p.SameHosts)
	sort.Strings(p.NewGroups)
	p.Categories = map[string]CategoryDiff{
		"hosts":          {Added: append([]string(nil), p.NewHosts...), Changed: append([]string(nil), p.ChangedHosts...), Same: append([]string(nil), p.SameHosts...)},
		"groups":         diffCategory(nilIfNil(existing, func(c *config.Config) []config.Group { return c.Groups }), p.Config.Groups, func(g config.Group) string { return g.Name }),
		"login_profiles": diffCategory(nilIfNil(existing, func(c *config.Config) []config.LoginProfile { return c.LoginProfiles }), p.Config.LoginProfiles, func(x config.LoginProfile) string { return x.Name }),
		"log_profiles":   diffCategory(nilIfNil(existing, func(c *config.Config) []config.LogProfile { return c.LogProfiles }), p.Config.LogProfiles, func(x config.LogProfile) string { return x.Name }),
		"policies":       diffCategory(nilIfNil(existing, func(c *config.Config) []config.Policy { return c.Policies }), p.Config.Policies, func(x config.Policy) string { return x.Name }),
		"commands":       diffCategory(nilIfNil(existing, func(c *config.Config) []config.QuickCommand { return c.Commands }), p.Config.Commands, func(x config.QuickCommand) string { return x.Name }),
		"services":       diffCategory(nilIfNil(existing, func(c *config.Config) []config.ServiceProfile { return c.Services }), p.Config.Services, func(x config.ServiceProfile) string { return x.Name }),
		"workflows":      diffCategory(nilIfNil(existing, func(c *config.Config) []config.Workflow { return c.Workflows }), p.Config.Workflows, func(x config.Workflow) string { return x.Name }),
	}
	return nil
}

func nilIfNil[T any](cfg *config.Config, fn func(*config.Config) []T) []T {
	if cfg == nil {
		return nil
	}
	return fn(cfg)
}

func diffCategory[T any](existing, incoming []T, name func(T) string) CategoryDiff {
	var d CategoryDiff
	old := make(map[string]string, len(existing))
	for _, item := range existing {
		b, _ := yaml.Marshal(item)
		old[name(item)] = string(b)
	}
	for _, item := range incoming {
		k := name(item)
		b, _ := yaml.Marshal(item)
		prev, ok := old[k]
		switch {
		case !ok:
			d.Added = append(d.Added, k)
		case prev != string(b):
			d.Changed = append(d.Changed, k)
		default:
			d.Same = append(d.Same, k)
		}
	}
	sort.Strings(d.Added)
	sort.Strings(d.Changed)
	sort.Strings(d.Same)
	return d
}

func hostFingerprints(hosts []config.Host) map[string]string {
	out := map[string]string{}
	for _, h := range hosts {
		b, _ := yaml.Marshal(h)
		out[h.Name] = string(b)
	}
	return out
}

func groupFingerprints(groups []config.Group) map[string]string {
	out := map[string]string{}
	for _, g := range groups {
		b, _ := yaml.Marshal(g)
		out[g.Name] = string(b)
	}
	return out
}

func readExistingConfig(cfgPath string) (*config.Config, error) {
	data, err := os.ReadFile(cfgPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("share: read local configuration: %w", err)
	}
	res, err := config.ParseImport(data)
	if err != nil {
		return nil, fmt.Errorf("share: parse local configuration: %w", err)
	}
	return res.Config, nil
}

// Apply merges the previewed bundle into cfgPath, keeping local-only fields
// and adding or replacing shared items by name. A backup of the previous file
// is written next to it. The caller must have run Read (and usually Diff)
// first; Apply never writes secrets.
func (p *Preview) Apply(cfgPath string) (*MergeReport, error) {
	if p.Config == nil {
		return nil, errors.New("share: preview has no configuration")
	}
	existing, err := readExistingConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	report := &MergeReport{}
	var merged config.Config
	if existing == nil {
		merged = *p.Config
		report.Hosts.Added = len(p.Config.Hosts)
		report.Groups.Added = len(p.Config.Groups)
		report.LoginProfiles.Added = len(p.Config.LoginProfiles)
		report.LogProfiles.Added = len(p.Config.LogProfiles)
		report.Policies.Added = len(p.Config.Policies)
		report.Commands.Added = len(p.Config.Commands)
		report.Services.Added = len(p.Config.Services)
		report.Workflows.Added = len(p.Config.Workflows)
	} else {
		merged = *existing
		merged.Hosts = mergeByName(merged.Hosts, p.Config.Hosts, func(h config.Host) string { return h.Name },
			func(a, b config.Host) config.Host {
				// Keep the receiver's local credential references (placeholders
				// are bound per device).
				mergedHost := b
				mergedHost.Credentials = a.Credentials
				return mergedHost
			}, &report.Hosts)
		merged.Groups = mergeByName(merged.Groups, p.Config.Groups, func(g config.Group) string { return g.Name }, nil, &report.Groups)
		merged.LoginProfiles = mergeByName(merged.LoginProfiles, p.Config.LoginProfiles, func(l config.LoginProfile) string { return l.Name }, nil, &report.LoginProfiles)
		merged.LogProfiles = mergeByName(merged.LogProfiles, p.Config.LogProfiles, func(l config.LogProfile) string { return l.Name }, nil, &report.LogProfiles)
		merged.Policies = mergeByName(merged.Policies, p.Config.Policies, func(x config.Policy) string { return x.Name }, nil, &report.Policies)
		merged.Commands = mergeByName(merged.Commands, p.Config.Commands, func(x config.QuickCommand) string { return x.Name }, nil, &report.Commands)
		merged.Services = mergeByName(merged.Services, p.Config.Services, func(x config.ServiceProfile) string { return x.Name }, nil, &report.Services)
		merged.Workflows = mergeByName(merged.Workflows, p.Config.Workflows, func(x config.Workflow) string { return x.Name }, nil, &report.Workflows)
	}
	if err := config.Validate(merged, "share-import"); err != nil {
		return nil, fmt.Errorf("share: merged configuration is invalid: %w", err)
	}
	doc, err := config.ExportYAML(&merged)
	if err != nil {
		return nil, err
	}
	if dir := filepath.Dir(cfgPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, defaultDirPerm); err != nil {
			return nil, err
		}
	}
	if old, err := os.ReadFile(cfgPath); err == nil {
		if err := writeFile(cfgPath+".bak", old); err != nil {
			return nil, fmt.Errorf("share: backup local configuration: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := writeFile(cfgPath, doc); err != nil {
		return nil, err
	}
	return report, nil
}

// MergeReport counts what an Apply changed.
type MergeReport struct {
	Hosts         ChangeCount `json:"hosts"`
	Groups        ChangeCount `json:"groups"`
	LoginProfiles ChangeCount `json:"login_profiles"`
	LogProfiles   ChangeCount `json:"log_profiles"`
	Policies      ChangeCount `json:"policies"`
	Commands      ChangeCount `json:"commands"`
	Services      ChangeCount `json:"services"`
	Workflows     ChangeCount `json:"workflows"`
}

// ChangeCount counts added, updated and unchanged entries.
type ChangeCount struct {
	Added     int `json:"added"`
	Updated   int `json:"updated"`
	Unchanged int `json:"unchanged"`
}

func mergeByName[T any](local, incoming []T, name func(T) string, merge func(local, incoming T) T, report *ChangeCount) []T {
	index := make(map[string]int, len(local))
	out := append([]T(nil), local...)
	for i, v := range out {
		index[name(v)] = i
	}
	for _, inc := range incoming {
		n := name(inc)
		i, ok := index[n]
		if !ok {
			out = append(out, inc)
			index[n] = len(out) - 1
			report.Added++
			continue
		}
		cur := out[i]
		next := inc
		if merge != nil {
			next = merge(cur, inc)
		}
		if equalYAML(cur, next) {
			report.Unchanged++
			continue
		}
		out[i] = next
		report.Updated++
	}
	return out
}

func equalYAML(a, b any) bool {
	x, err1 := yaml.Marshal(a)
	y, err2 := yaml.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}
