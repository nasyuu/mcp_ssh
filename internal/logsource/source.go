package logsource

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Source is one log endpoint: a file (possibly compressed or rotated), a
// system log, a container log, a pod log or a custom command (Q58).
type Source struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // file, rotated, system, container, pod, command
	Path       string `json:"path,omitempty"`
	Format     Format `json:"format,omitempty"`
	Timezone   string `json:"timezone,omitempty"`
	Command    string `json:"command,omitempty"`
	System     string `json:"system,omitempty"`
	Container  string `json:"container,omitempty"`
	Namespace  string `json:"namespace,omitempty"`
	Pod        string `json:"pod,omitempty"`
	Profile    string `json:"profile,omitempty"`
	Rotated    bool   `json:"rotated,omitempty"`
	Compressed bool   `json:"compressed,omitempty"`
}

// Profile is a reusable log source definition shared by global, group, host
// and product scopes (Q59).
type Profile struct {
	Name      string
	Kind      string
	Path      string
	Paths     []string
	Format    Format
	Timezone  string
	Command   string
	System    string
	Container string
	Namespace string
	Pod       string
	MaxDepth  int
}

// MergeProfiles overlays profiles by name; later layers win (product > host > group > global).
func MergeProfiles(layers ...[]Profile) []Profile {
	index := map[string]int{}
	var out []Profile
	for _, layer := range layers {
		for _, p := range layer {
			if i, ok := index[p.Name]; ok {
				out[i] = p
			} else {
				index[p.Name] = len(out)
				out = append(out, p)
			}
		}
	}
	return out
}

// SourcesFromProfile expands a profile into concrete sources. A temporary
// path overrides the profile's path/paths (Q59).
func SourcesFromProfile(p Profile, temporaryPath string) []Source {
	kind := p.Kind
	if kind == "" {
		kind = "file"
	}
	mk := func(path string) Source {
		s := Source{Name: p.Name, Kind: kind, Format: p.Format, Timezone: p.Timezone, Command: p.Command,
			System: p.System, Container: p.Container, Namespace: p.Namespace, Pod: p.Pod, Profile: p.Name}
		if path != "" {
			s.Path = path
			if kind == "file" || kind == "rotated" {
				s.Kind = "file"
			}
		}
		if kind == "file" || kind == "rotated" {
			if IsRotatedName(path) {
				s.Kind = "rotated"
				s.Rotated = true
			}
			if IsCompressedName(path) {
				s.Compressed = true
			}
		}
		return s
	}
	if temporaryPath != "" {
		if kind == "command" {
			return []Source{{Name: p.Name, Kind: "command", Command: temporaryPath, Format: p.Format, Timezone: p.Timezone, Profile: p.Name}}
		}
		return []Source{mk(temporaryPath)}
	}
	paths := p.Paths
	if p.Path != "" {
		paths = append([]string{p.Path}, paths...)
	}
	if len(paths) == 0 {
		return []Source{mk("")}
	}
	out := make([]Source, 0, len(paths))
	for _, sp := range paths {
		out = append(out, mk(sp))
	}
	return out
}

// DiscoverOptions bounds directory scanning (Q60).
type DiscoverOptions struct {
	MaxDepth       int           // default 3
	MaxFiles       int           // default 200
	MaxAge         time.Duration // 0 disables the age limit
	Now            time.Time
	IncludeRotated bool
	IncludeHidden  bool
	Patterns       []string // filepath.Match patterns matched against the base name
	Product        string
}

// Discover walks dir (without following symlinks) and returns log sources,
// bounded by directory depth, file count and age.
func Discover(dir string, opts DiscoverOptions) ([]Source, error) {
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 3
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = 200
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	patterns := opts.Patterns
	if len(patterns) == 0 {
		patterns = []string{"*"}
	}
	var out []Source
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir {
				return err
			}
			return nil // skip unreadable subtrees; callers see fewer sources
		}
		rel, rerr := filepath.Rel(dir, p)
		if rerr != nil {
			return nil
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		depth := strings.Count(rel, "/")
		if d.IsDir() {
			if depth >= opts.MaxDepth {
				return filepath.SkipDir
			}
			if !opts.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !opts.IncludeHidden && strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, ierr := d.Info()
		if ierr != nil || !info.Mode().IsRegular() {
			return nil
		}
		rotated := IsRotatedName(d.Name())
		if rotated && !opts.IncludeRotated {
			return nil
		}
		if !LooksLikeLog(d.Name()) && !rotated {
			return nil
		}
		matched := false
		for _, pat := range patterns {
			if ok, _ := filepath.Match(pat, d.Name()); ok {
				matched = true
				break
			}
		}
		if !matched {
			return nil
		}
		if opts.MaxAge > 0 && opts.Now.Sub(info.ModTime()) > opts.MaxAge {
			return nil
		}
		compressed := IsCompressedName(d.Name())
		kind := "file"
		if rotated || compressed {
			kind = "rotated"
		}
		src := Source{Name: rel, Kind: kind, Path: rel, Rotated: rotated || compressed, Compressed: compressed}
		if kind == "file" {
			src.Kind = "file"
		}
		if opts.Product != "" {
			src.Profile = opts.Product
		}
		out = append(out, src)
		if len(out) >= opts.MaxFiles {
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("logsource: discover %s: %w", dir, err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

var (
	rotatedRe = regexp.MustCompile(`(\.\d+|[._-]\d{8}(?:[._-]\d{6})?|\.\d{4}-\d{2}-\d{2}|-old|-bak)$`)
	dateRotRe = regexp.MustCompile(`\.\d{4}-\d{2}-\d{2}`)
)

// LooksLikeLog matches common log filename patterns.
func LooksLikeLog(name string) bool {
	low := strings.ToLower(name)
	for _, pat := range []string{".log", ".jsonl", ".out", ".err", "syslog", "messages", "log.txt", ".ndjson"} {
		if strings.Contains(low, pat) {
			return true
		}
	}
	return false
}

// IsCompressedName reports a compressed archive by suffix.
func IsCompressedName(name string) bool {
	low := strings.ToLower(name)
	for _, s := range []string{".gz", ".bz2", ".xz", ".zip"} {
		if strings.HasSuffix(low, s) {
			return true
		}
	}
	return false
}

// IsRotatedName reports a rotated/archived log name: numeric suffix, date
// suffix, compression suffix or -old/-bak (Q58).
func IsRotatedName(name string) bool {
	base := name
	for _, s := range []string{".gz", ".bz2", ".xz", ".zip"} {
		if strings.HasSuffix(strings.ToLower(base), s) {
			return true
		}
	}
	if rotatedRe.MatchString(base) || dateRotRe.MatchString(base) {
		return true
	}
	return false
}

// SplitArchiveName returns the base log path and rotation suffix of a
// rotated file name (e.g. "app.log.1.gz" → "app.log", ".1.gz").
func SplitArchiveName(name string) (base, suffix string) {
	for _, s := range []string{".gz", ".bz2", ".xz", ".zip"} {
		if strings.HasSuffix(strings.ToLower(name), s) {
			suffix = name[len(name)-len(s):] + suffix
			name = name[:len(name)-len(s)]
			break
		}
	}
	if loc := rotatedRe.FindStringIndex(name); loc != nil {
		base = name[:loc[0]]
		suffix = name[loc[0]:] + suffix
		return base, suffix
	}
	if loc := dateRotRe.FindStringIndex(name); loc != nil {
		base = name[:loc[0]]
		suffix = name[loc[0]:] + suffix
		return base, suffix
	}
	return name, suffix
}

// Opener opens a source for reading.
type Opener interface {
	Open(ctx context.Context, src Source) (io.ReadCloser, error)
}

// FileOpener opens local files beneath Root without escaping it (symlinks
// and .. are rejected by os.Root). Compressed files are decompressed
// transparently when gzip is used; other compressors report a capability
// error and should be opened through CommandOpener.
type FileOpener struct {
	Root string
}

// Open opens the log source file inside Root.
func (o FileOpener) Open(_ context.Context, src Source) (io.ReadCloser, error) {
	rootPath := o.Root
	if rootPath == "" {
		rootPath = "."
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, fmt.Errorf("logsource: open root: %w", err)
	}
	f, err := root.Open(filepath.FromSlash(src.Path))
	if err != nil {
		_ = root.Close()
		return nil, err
	}
	low := strings.ToLower(src.Path)
	if src.Compressed || strings.HasSuffix(low, ".gz") {
		gz, gerr := gzip.NewReader(f)
		if gerr != nil {
			_ = f.Close()
			_ = root.Close()
			return nil, fmt.Errorf("logsource: gzip %s: %w", src.Path, gerr)
		}
		return &compoundCloser{Reader: gz, closers: []io.Closer{gz, f, root}}, nil
	}
	return &compoundCloser{Reader: f, closers: []io.Closer{f, root}}, nil
}

type compoundCloser struct {
	io.Reader
	closers []io.Closer
}

func (c *compoundCloser) Close() error {
	var first error
	for _, cl := range c.closers {
		if err := cl.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// FileStat describes the current state of a file source.
type FileStat struct {
	Dev     uint64
	Ino     uint64
	Size    int64
	ModTime time.Time
}

// Stater reports the identity and size of a source without reading it.
type Stater interface {
	Stat(ctx context.Context, src Source) (FileStat, error)
}

// Stat reports the identity and size of a local file source beneath Root.
func (o FileOpener) Stat(_ context.Context, src Source) (FileStat, error) {
	rootPath := o.Root
	if rootPath == "" {
		rootPath = "."
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return FileStat{}, err
	}
	defer func() { _ = root.Close() }()
	fi, err := root.Stat(filepath.FromSlash(src.Path))
	if err != nil {
		return FileStat{}, err
	}
	dev, ino := fileIdentity(fi)
	return FileStat{Dev: dev, Ino: ino, Size: fi.Size(), ModTime: fi.ModTime()}, nil
}

// Runner executes a command on the remote host and returns stdout.
type Runner interface {
	Exec(ctx context.Context, command string) ([]byte, error)
}

// CommandOpener fetches system, container, pod and custom command log
// sources by running a command through Runner (Q58).
type CommandOpener struct {
	Runner Runner
}

// Open runs the source command through Runner.
func (o CommandOpener) Open(ctx context.Context, src Source) (io.ReadCloser, error) {
	if o.Runner == nil {
		return nil, fmt.Errorf("logsource: command source requires a runner")
	}
	cmd, err := CommandFor(src)
	if err != nil {
		return nil, err
	}
	b, err := o.Runner.Exec(ctx, cmd)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader(string(b))), nil
}

// ShellQuote quotes s with single quotes for a POSIX shell.
func ShellQuote(s string) string {
	if s == "" {
		return "''"
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// safeArg rejects values that cannot be safely interpolated even when quoted.
func safeArg(s string) error {
	if strings.ContainsAny(s, "\x00\n\r") {
		return fmt.Errorf("logsource: invalid control character in argument")
	}
	return nil
}

// CommandFor returns the shell command that reads src.
func CommandFor(src Source) (string, error) {
	switch src.Kind {
	case "command":
		if src.Command == "" {
			return "", fmt.Errorf("logsource: empty command")
		}
		return src.Command, nil
	case "system":
		if src.System != "" {
			if err := safeArg(src.System); err != nil {
				return "", err
			}
			return "journalctl -u " + ShellQuote(src.System) + " --no-pager --output=short-iso", nil
		}
		if src.Path == "" {
			return "", fmt.Errorf("logsource: system source requires a path or service")
		}
		if err := safeArg(src.Path); err != nil {
			return "", err
		}
		path := ShellQuote(src.Path)
		if src.Compressed {
			switch {
			case strings.HasSuffix(strings.ToLower(src.Path), ".gz"):
				return "gzip -dc -- " + path, nil
			case strings.HasSuffix(strings.ToLower(src.Path), ".bz2"):
				return "bzip2 -dc -- " + path, nil
			case strings.HasSuffix(strings.ToLower(src.Path), ".xz"):
				return "xz -dc -- " + path, nil
			default:
				return "", fmt.Errorf("logsource: unsupported compressor for %s", src.Path)
			}
		}
		return "cat -- " + path, nil
	case "container":
		if src.Container == "" {
			return "", fmt.Errorf("logsource: container source requires a container name")
		}
		if err := safeArg(src.Container); err != nil {
			return "", err
		}
		return "docker logs --timestamps " + ShellQuote(src.Container), nil
	case "pod":
		if src.Pod == "" {
			return "", fmt.Errorf("logsource: pod source requires a pod name")
		}
		if err := safeArg(src.Pod); err != nil {
			return "", err
		}
		ns := src.Namespace
		if ns == "" {
			ns = "default"
		}
		if err := safeArg(ns); err != nil {
			return "", err
		}
		cmd := "kubectl logs --timestamps -n " + ShellQuote(ns) + " " + ShellQuote(src.Pod)
		if src.Container != "" {
			if err := safeArg(src.Container); err != nil {
				return "", err
			}
			cmd += " -c " + ShellQuote(src.Container)
		}
		return cmd, nil
	case "file", "rotated", "":
		if src.Path == "" {
			return "", fmt.Errorf("logsource: file source requires a path")
		}
		if err := safeArg(src.Path); err != nil {
			return "", err
		}
		return "cat -- " + ShellQuote(src.Path), nil
	default:
		return "", fmt.Errorf("logsource: unknown source kind %q", src.Kind)
	}
}

// ParseOptions derives parser options from a source definition.
func (s Source) ParseOptions() ParseOptions {
	opts := ParseOptions{Source: s.Name, Format: s.Format}
	if s.Timezone != "" {
		if loc, err := time.LoadLocation(s.Timezone); err == nil {
			opts.Location = loc
		}
	}
	return opts
}

// --- process / service / config location (Q60) ---------------------------

// Located describes a process, service or configuration item that may point
// at a log location.
type Located struct {
	Kind   string `json:"kind"` // process, service, config
	Name   string `json:"name,omitempty"`
	User   string `json:"user,omitempty"`
	Detail string `json:"detail,omitempty"`
	Path   string `json:"path,omitempty"`
	Raw    string `json:"raw"`
}

var systemdRe = regexp.MustCompile(`^(\S+)\.service\s+loaded\s+(\S+)\s+(\S+)\s+(.*)$`)
var configPathRe = regexp.MustCompile(`(?i)(?:log_file|logfile|log_path|logpath|access_log|error_log)\s*[=:]?\s+["']?([^\s"';]+)|(?i)(?:log_file|logfile|log_path|logpath|access_log|error_log)\s*[=:]\s*["']?([^\s"';]+)`)
var argPathRe = regexp.MustCompile(`(?:--log-file|--logfile|-l|--log-path)[= ]([^\s]+)`)

var psAuxRe = regexp.MustCompile(`^\s*(\S+)\s+(\d+)\s+([\d.]+)\s+([\d.]+)\s+(?:\S+\s+){6}(.*)$`)

// LocateFromProcesses parses `ps aux` and `ps -eo pid,user,%cpu,%mem,command`
// (or the longer pid,user,%cpu,%mem,vsz,rss,tty,stat,start,time,args form).
func LocateFromProcesses(raw string) []Located {
	var out []Located
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		var user, cmd string
		switch {
		case isDigits(fields[0]):
			// pid first: fixed diagnostic columns before the command.
			if len(fields) >= 11 && isFloat(fields[2]) && isFloat(fields[3]) && isFloat(fields[4]) && isFloat(fields[5]) && !isDigits(fields[10]) && len(fields[10]) < 20 && cmdColumn(fields) {
				cmd = strings.Join(fields[10:], " ")
			} else {
				cmd = strings.Join(fields[4:], " ")
			}
			user = fields[1]
		case isDigits(fields[1]) && isFloat(fields[2]) && isFloat(fields[3]):
			joined := strings.Join(fields, " ")
			m := psAuxRe.FindStringSubmatch(joined)
			if m == nil {
				continue
			}
			user, cmd = m[1], m[5]
		default:
			continue
		}
		if cmd == "" {
			continue
		}
		loc := Located{Kind: "process", User: user, Name: firstField(cmd), Detail: cmd, Raw: strings.TrimSpace(line)}
		if pm := argPathRe.FindStringSubmatch(cmd); pm != nil {
			loc.Path = pm[1]
		}
		out = append(out, loc)
	}
	return out
}

// cmdColumn reports whether fields[10] looks like the command column of the
// long ps -eo format: fields[6] is a tty, fields[7] a state letter, fields[8]
// a start time and fields[9] a cumulative CPU time.
func cmdColumn(fields []string) bool {
	if len(fields) < 11 {
		return false
	}
	tty := fields[6]
	if tty != "?" && !strings.HasPrefix(tty, "pts") && !strings.HasPrefix(tty, "tty") {
		return false
	}
	state := strings.TrimRight(fields[7], "+<>slN")
	if state == "" || len(state) > 2 {
		return false
	}
	startOK := strings.Contains(fields[8], ":") || isDigits(fields[8]) || len(fields[8]) == 4 || len(fields[8]) == 5
	timeOK := strings.Contains(fields[9], ":")
	return startOK && timeOK
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isFloat(s string) bool {
	if s == "" {
		return false
	}
	dot := false
	for _, r := range s {
		if r == '.' {
			if dot {
				return false
			}
			dot = true
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// LocateFromServices parses `systemctl list-units --type=service --no-pager`
// output.
func LocateFromServices(raw string) []Located {
	var out []Located
	for _, line := range strings.Split(raw, "\n") {
		m := systemdRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		out = append(out, Located{Kind: "service", Name: m[1], Detail: m[4], Raw: strings.TrimSpace(line)})
	}
	return out
}

// LocateFromConfig extracts log path settings from configuration text.
func LocateFromConfig(raw string) []Located {
	var out []Located
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		for _, m := range configPathRe.FindAllStringSubmatch(line, -1) {
			val := m[1]
			if val == "" {
				val = m[2]
			}
			if val == "" || strings.HasPrefix(val, "#") || seen[val] {
				continue
			}
			seen[val] = true
			out = append(out, Located{Kind: "config", Path: val, Raw: strings.TrimSpace(line)})
		}
	}
	return out
}

func firstField(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

// ResolveSourcePath joins dir and a source-relative path for local reading.
func ResolveSourcePath(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, filepath.FromSlash(path.Clean(p)))
}

// itoa is shared with parse.go; keep strconv imported for command building
// helpers that format ports or pids.
var _ = strconv.Itoa

// ReadRange reads a byte range from an uncompressed file inside Root.
func (o FileOpener) ReadRange(ctx context.Context, src Source, off int64, size int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if off < 0 || size < 0 || size > 4<<20 || src.Compressed || strings.HasSuffix(strings.ToLower(src.Path), ".gz") {
		return nil, fmt.Errorf("logsource: invalid file range")
	}
	rootPath := o.Root
	if rootPath == "" {
		rootPath = "."
	}
	f, err := os.OpenInRoot(rootPath, filepath.FromSlash(src.Path))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data := make([]byte, size)
	_, err = f.ReadAt(data, off)
	return data, err
}
