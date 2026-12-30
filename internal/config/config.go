// Package config loads, validates, layers and hot-reloads MSSH YAML
// configuration.
//
// The configuration is the single authority for hosts, login profiles,
// policies, clients and operational limits (ADR 0008). It never contains
// secrets: credential entries are references resolved by the credential
// store at use time.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Version is the configuration schema version understood by this build.
const Version = 1

// Mode is an authorisation mode (Q123). Modes are ordered by how much they
// permit; a less trusted layer may only narrow the mode, never widen it.
type Mode string

// Operating modes, ordered from most to least restrictive.
const (
	ModeReadonly    Mode = "readonly"
	ModeDebug       Mode = "debug"
	ModeOperations  Mode = "operations"
	ModeAutomation  Mode = "automation"
	ModeCustom      Mode = "custom"
	DefaultLanguage      = "zh-CN"
)

// Modes lists every mode in ascending order of permissiveness. Custom is
// ordered after automation because it is defined entirely by human rules.
var Modes = []Mode{ModeReadonly, ModeDebug, ModeOperations, ModeAutomation, ModeCustom}

// Rank returns the position of the mode in Modes; unknown modes rank -1.
func (m Mode) Rank() int {
	for i, x := range Modes {
		if x == m {
			return i
		}
	}
	return -1
}

// Less reports whether m permits strictly less than other.
func (m Mode) Less(other Mode) bool { return m.Rank() < other.Rank() }

// Valid reports whether m is one of the defined modes.
func (m Mode) Valid() bool { return m.Rank() >= 0 }

func (m Mode) valid() bool { return m.Valid() }

// ShellLevel is the highest command form an agent may use (Q126).
type ShellLevel string

// Shell access levels.
const (
	LevelL1 ShellLevel = "L1" // structured commands only
	LevelL2 ShellLevel = "L2" // parameterised templates
	LevelL3 ShellLevel = "L3" // arbitrary shell
)

// Duration is a YAML-friendly duration: "30s", "15m", "24h", or a plain
// number of seconds.
type Duration struct{ time.Duration }

// UnmarshalYAML accepts a duration string or a number of seconds.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	if n.Tag == "!!int" {
		secs, err := strconv.Atoi(n.Value)
		if err != nil {
			return fmt.Errorf("invalid duration %q: %w", n.Value, err)
		}
		d.Duration = time.Duration(secs) * time.Second
		return nil
	}
	if n.Tag != "!!str" {
		return fmt.Errorf("invalid duration %q: want a string such as 30s or a number of seconds", n.Value)
	}
	v, err := time.ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", n.Value, err)
	}
	d.Duration = v
	return nil
}

// MarshalYAML renders the duration in Go notation.
func (d Duration) MarshalYAML() (any, error) { return d.Duration.String(), nil }

// String renders the duration in Go notation ("1h30m").
func (d Duration) String() string { return d.Duration.String() }

// MarshalJSON renders the duration as the same Go notation; numbers are
// accepted on input as seconds.
func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

// Defaults.
const (
	DefaultLockIdle               = 15 * time.Minute
	DefaultAuditMaxSize           = 16 << 20
	DefaultAuditMinFree           = 64 << 20
	DefaultMaxConcurrentTasks     = 8
	DefaultMaxSessionsPerHost     = 4
	DefaultMaxFileReadBytes       = int64(64 * 1024)
	DefaultMaxFileSearchResults   = 100
	DefaultMaxFileDepth           = 4
	DefaultFileHistoryKeep        = 50
	DefaultMaxConcurrentTransfers = 4
	DefaultMaxSessionsPerClient   = 4
	DefaultPollInterval           = 5 * time.Second
)

// LockPolicy controls when the credential store locks (Q136).
type LockPolicy struct {
	Idle         Duration `yaml:"idle" json:"idle"`
	OnLockScreen bool     `yaml:"on_lock_screen" json:"on_lock_screen"`
	OnSuspend    bool     `yaml:"on_suspend" json:"on_suspend"`
}

// Security holds the security ceilings (Q128, Q137). Ceilings only narrow:
// the effective value across layers is the most restrictive one.
type Security struct {
	AgentForwarding bool       `yaml:"agent_forwarding" json:"agent_forwarding"`
	AllowShell      ShellLevel `yaml:"allow_shell" json:"allow_shell"`
	Lock            LockPolicy `yaml:"lock" json:"lock"`
	Unattended      bool       `yaml:"unattended" json:"unattended"`
}

// SessionSettings holds keepalive, idle reclamation and tmux defaults
// (Q25, Q27). A pinned or running session is exempt from idle reclamation
// but never from its authorisation deadline.
type SessionSettings struct {
	Keepalive         Duration `yaml:"keepalive" json:"keepalive"`
	IdleConnection    Duration `yaml:"idle_connection" json:"idle_connection"`
	IdleShell         Duration `yaml:"idle_shell" json:"idle_shell"`
	RecordRetention   Duration `yaml:"record_retention" json:"record_retention"`
	Tmux              string   `yaml:"tmux" json:"tmux" enum:"off|auto|required"`
	KeepaliveFailures int      `yaml:"keepalive_failures" json:"keepalive_failures,omitempty"`
}

// Defaults for SessionSettings.
const (
	DefaultKeepalive         = 30 * time.Second
	DefaultIdleConnection    = 10 * time.Minute
	DefaultIdleShell         = 8 * time.Hour
	DefaultRecordRetention   = 7 * 24 * time.Hour
	DefaultKeepaliveFailures = 3
)

// Tmux modes.
const (
	TmuxOff      = "off"
	TmuxAuto     = "auto"
	TmuxRequired = "required"
)

// Daemon holds daemon-level settings.
type Daemon struct {
	SocketDir   string   `yaml:"socket_dir" json:"socket_dir"`
	IdleTimeout Duration `yaml:"idle_timeout" json:"idle_timeout"`
	LogLevel    string   `yaml:"log_level" json:"log_level"`
}

// RedactionRule is an additional redaction rule (Q138).
type RedactionRule struct {
	Name        string `yaml:"name" json:"name"`
	Pattern     string `yaml:"pattern" json:"pattern"`
	Placeholder string `yaml:"placeholder" json:"placeholder"`
}

// Redaction configures additional redaction rules. Built-in rules cannot be
// disabled: redaction is always on.
type Redaction struct {
	Rules []RedactionRule `yaml:"rules" json:"rules,omitempty"`
}

// Audit configures the audit trail (Q146).
type Audit struct {
	Dir       string              `yaml:"dir" json:"dir"`
	MaxSize   int64               `yaml:"max_size" json:"max_size"`
	MinFree   int64               `yaml:"min_free" json:"min_free"`
	Retention map[string]Duration `yaml:"retention" json:"retention,omitempty"`
}

// CredentialRefs names credential references per authentication method.
// Values are reference names in the credential store, never secrets.
type CredentialRefs struct {
	Password      string `yaml:"password" json:"password"`
	PrivateKey    string `yaml:"private_key" json:"private_key"`
	KeyPassphrase string `yaml:"key_passphrase" json:"key_passphrase"`
	Agent         string `yaml:"agent" json:"agent"`
	Certificate   string `yaml:"certificate" json:"certificate"`
	Interactive   string `yaml:"interactive" json:"interactive"`
	MFA           string `yaml:"mfa" json:"mfa"`
}

// Permissions are the security-relevant capabilities of a host. They only
// narrow through inheritance: a group or per-call value can never grant a
// capability the host itself does not have (Q9).
type Permissions struct {
	Su           bool `yaml:"su" json:"su"`
	Sudo         bool `yaml:"sudo" json:"sudo"`
	Root         bool `yaml:"root" json:"root"`
	Shell        bool `yaml:"shell" json:"shell"`
	AgentForward bool `yaml:"agent_forward" json:"agent_forward"`
}

// Host is a registered target (Q7–Q9).
type Host struct {
	Name    string   `yaml:"name" json:"name"`
	Address string   `yaml:"address" json:"address"` // IP, CIDR or hostname
	Aliases []string `yaml:"aliases" json:"aliases,omitempty"`
	Port    int      `yaml:"port" json:"port"`
	User    string   `yaml:"user" json:"user"`
	// AllowedUsers lists further login names the host accepts; a per-call
	// user must be the primary user or one of these (Q9).
	AllowedUsers []string          `yaml:"allowed_users" json:"allowed_users,omitempty"`
	Permissions  *Permissions      `yaml:"permissions" json:"permissions,omitempty"`
	Tmux         string            `yaml:"tmux" json:"tmux,omitempty"` // off | auto | required
	Init         []string          `yaml:"init" json:"init,omitempty"`
	FailOn       []string          `yaml:"fail_on" json:"fail_on,omitempty"`
	Groups       []string          `yaml:"groups" json:"groups,omitempty"`
	Tags         map[string]string `yaml:"tags" json:"tags,omitempty"`
	Attributes   map[string]string `yaml:"attributes" json:"attributes,omitempty"`
	Jump         []string          `yaml:"jump" json:"jump,omitempty"`
	LoginProfile string            `yaml:"login_profile" json:"login_profile"`
	LogProfiles  []string          `yaml:"log_profiles" json:"log_profiles,omitempty"`
	Credentials  CredentialRefs    `yaml:"credentials" json:"credentials"`
	Shell        string            `yaml:"shell" json:"shell"`
	Encoding     string            `yaml:"encoding" json:"encoding"`
	Login        string            `yaml:"login" json:"login"`
}

// Group bundles hosts and supplies inherited defaults (Q8).
type Group struct {
	Name        string            `yaml:"name" json:"name"`
	Parents     []string          `yaml:"parents" json:"parents,omitempty"`
	Tags        map[string]string `yaml:"tags" json:"tags,omitempty"`
	Defaults    map[string]string `yaml:"defaults" json:"defaults,omitempty"`
	Init        []string          `yaml:"init" json:"init,omitempty"`
	FailOn      []string          `yaml:"fail_on" json:"fail_on,omitempty"`
	LogProfiles []string          `yaml:"log_profiles" json:"log_profiles,omitempty"`
}

// LoginStep is one step of a login profile (Q15–Q19). The step vocabulary is
// interpreted by the login orchestrator; config only validates structure.
type LoginStep struct {
	Action     string         `yaml:"action" json:"action"` // ssh | su | sudo | expect | wait | manual
	User       string         `yaml:"user" json:"user"`
	Host       string         `yaml:"host" json:"host"`
	Port       int            `yaml:"port" json:"port,omitempty"`
	Expect     string         `yaml:"expect" json:"expect"`
	Branches   []ExpectBranch `yaml:"branches" json:"branches,omitempty"`
	Send       string         `yaml:"send" json:"send"` // may reference credentials as "${credential:name}"
	Credential string         `yaml:"credential" json:"credential,omitempty"`
	OnTimeout  string         `yaml:"on_timeout" json:"on_timeout,omitempty"` // fail | manual | continue
	Timeout    Duration       `yaml:"timeout" json:"timeout"`
	SkipVerify bool           `yaml:"skip_verify" json:"skip_verify,omitempty"`
	Profile    string         `yaml:"profile" json:"profile"`
}

// ExpectBranch is one branch of an expect step (Q17): the first pattern
// seen on the terminal selects the branch. A branch sends text, fails with
// a message, or hands the session to a human.
type ExpectBranch struct {
	Match      string `yaml:"match" json:"match"`
	Send       string `yaml:"send" json:"send,omitempty"`
	Credential string `yaml:"credential" json:"credential,omitempty"`
	Fail       string `yaml:"fail" json:"fail,omitempty"`
	Manual     bool   `yaml:"manual" json:"manual,omitempty"`
}

// LoginProfile is a parameterised login flow. Init commands run after the
// last step; FailOn patterns abort the login when seen (Q18).
type LoginProfile struct {
	Name   string      `yaml:"name" json:"name"`
	Steps  []LoginStep `yaml:"steps" json:"steps,omitempty"`
	Init   []string    `yaml:"init" json:"init,omitempty"`
	FailOn []string    `yaml:"fail_on" json:"fail_on,omitempty"`
}

// LogProfile is a reusable log source definition (Q59). Global profiles live
// in Config.LogProfiles; hosts and groups reference them by name so product,
// host and group layers share the same definition.
type LogProfile struct {
	Name      string   `yaml:"name" json:"name"`
	Kind      string   `yaml:"kind" json:"kind,omitempty"` // file | rotated | system | container | pod | command
	Path      string   `yaml:"path" json:"path,omitempty"`
	Paths     []string `yaml:"paths" json:"paths,omitempty"`
	Format    string   `yaml:"format" json:"format,omitempty"`
	Timezone  string   `yaml:"timezone" json:"timezone,omitempty"`
	Command   string   `yaml:"command" json:"command,omitempty"`
	System    string   `yaml:"system" json:"system,omitempty"`
	Container string   `yaml:"container" json:"container,omitempty"`
	Namespace string   `yaml:"namespace" json:"namespace,omitempty"`
	Pod       string   `yaml:"pod" json:"pod,omitempty"`
	MaxDepth  int      `yaml:"max_depth" json:"max_depth,omitempty"`
}

// Client is a registered client (Q142).
type Client struct {
	Name  string `yaml:"name" json:"name"`
	Kind  string `yaml:"kind" json:"kind"`   // cli | mcp | tui | repl | daemon
	Human bool   `yaml:"human" json:"human"` // trusted human client (may approve)
}

// TimeWindow restricts a rule to a time range (Q124).
type TimeWindow struct {
	From     string   `yaml:"from" json:"from"`           // "HH:MM"
	To       string   `yaml:"to" json:"to"`               // "HH:MM"
	Days     []string `yaml:"days" json:"days,omitempty"` // mon..sun
	Timezone string   `yaml:"timezone" json:"timezone"`
}

// Match selects the requests a policy rule applies to. Every field that is
// set narrows the match; an empty field matches everything.
type Match struct {
	Clients     []string    `yaml:"clients" json:"clients,omitempty"`
	Kinds       []string    `yaml:"kinds" json:"kinds,omitempty"`
	Identities  []string    `yaml:"identities" json:"identities,omitempty"`
	Hosts       []string    `yaml:"hosts" json:"hosts,omitempty"`
	Groups      []string    `yaml:"groups" json:"groups,omitempty"` // host groups
	Actions     []string    `yaml:"actions" json:"actions,omitempty"`
	Resources   []string    `yaml:"resources" json:"resources,omitempty"`
	Credentials []string    `yaml:"credentials" json:"credentials,omitempty"`
	Time        *TimeWindow `yaml:"time" json:"time,omitempty"`
}

// Policy is an ALLOW/ASK/DENY rule (Q125).
type Policy struct {
	Name   string     `yaml:"name" json:"name"`
	Effect string     `yaml:"effect" json:"effect" enum:"allow|ask|deny"` // allow | ask | deny
	Match  Match      `yaml:"match" json:"match"`
	Shell  ShellLevel `yaml:"shell_level" json:"shell_level"`
}

// Limits bounds concurrency (Q52, Q56). Zero values keep engine defaults.
type Limits struct {
	MaxConcurrentTasks   int            `yaml:"max_concurrent_tasks" json:"max_concurrent_tasks"`
	MaxTasksPerHost      int            `yaml:"max_tasks_per_host,omitempty" json:"max_tasks_per_host,omitempty"`
	MaxTasksPerClient    int            `yaml:"max_tasks_per_client,omitempty" json:"max_tasks_per_client,omitempty"`
	MaxTasksPerBackend   map[string]int `yaml:"max_tasks_per_backend,omitempty" json:"max_tasks_per_backend,omitempty"`
	MaxTaskQueue         int            `yaml:"max_task_queue,omitempty" json:"max_task_queue,omitempty"`
	MaxSessionsPerHost   int            `yaml:"max_sessions_per_host" json:"max_sessions_per_host"`
	MaxSessionsPerClient int            `yaml:"max_sessions_per_client" json:"max_sessions_per_client"`
}

// FileSettings bounds file management, transfers and synchronisation
// (Q76–Q98). Roots are absolute directories local and remote operations may
// touch; an empty list means the filesystem root.
type FileSettings struct {
	LocalRoots             []string `yaml:"local_roots" json:"local_roots,omitempty"`
	RemoteRoots            []string `yaml:"remote_roots" json:"remote_roots,omitempty"`
	MaxReadBytes           int64    `yaml:"max_read_bytes" json:"max_read_bytes"`
	MaxWriteBytes          int64    `yaml:"max_write_bytes" json:"max_write_bytes"`
	MaxSearchResults       int      `yaml:"max_search_results" json:"max_search_results"`
	MaxDepth               int      `yaml:"max_depth" json:"max_depth"`
	MaxTransferBytes       int64    `yaml:"max_transfer_bytes" json:"max_transfer_bytes"`
	RateLimit              int64    `yaml:"rate_limit" json:"rate_limit"`
	HistoryKeep            int      `yaml:"history_keep" json:"history_keep"`
	MaxConcurrentTransfers int      `yaml:"max_concurrent_transfers" json:"max_concurrent_transfers"`
}

// ForwardSettings bounds port forwarding (Q118, Q119). Remote listeners and
// SOCKS5 are disabled unless explicitly enabled; the local listener binds a
// loopback address unless ListenHost names another interface.
type ForwardSettings struct {
	Enabled      bool     `yaml:"enabled" json:"enabled"`
	AllowRemote  bool     `yaml:"allow_remote" json:"allow_remote"`
	AllowSOCKS5  bool     `yaml:"allow_socks5" json:"allow_socks5"`
	AllowedHosts []string `yaml:"allowed_hosts" json:"allowed_hosts,omitempty"`
	AllowedPorts []int    `yaml:"allowed_ports" json:"allowed_ports,omitempty"`
	DefaultTTL   Duration `yaml:"default_ttl" json:"default_ttl"`
	MaxTTL       Duration `yaml:"max_ttl" json:"max_ttl"`
}

// Defaults for ForwardSettings.
const (
	DefaultForwardTTL    = 5 * time.Minute
	DefaultForwardMaxTTL = time.Hour
)

// ContainerSettings configures the opt-in local container native API adapter
// (Q100, Q140). An empty NativeSocket disables the adapter; it is never
// guessed from the environment or from CLI configuration.
type ContainerSettings struct {
	NativeSocket string `yaml:"native_socket" json:"native_socket,omitempty"`
}

// Config is the complete configuration document.
type Config struct {
	Version         int               `yaml:"version" json:"version"`
	Mode            Mode              `yaml:"mode" json:"mode"`
	Language        string            `yaml:"language" json:"language"`
	Timezone        string            `yaml:"timezone" json:"timezone"`
	TrustedProjects []string          `yaml:"trusted_projects" json:"trusted_projects,omitempty"`
	CredentialStore CredentialStore   `yaml:"credential_store" json:"credential_store"`
	Daemon          Daemon            `yaml:"daemon" json:"daemon"`
	Sessions        SessionSettings   `yaml:"sessions" json:"sessions"`
	Security        Security          `yaml:"security" json:"security"`
	Redaction       Redaction         `yaml:"redaction" json:"redaction"`
	Audit           Audit             `yaml:"audit" json:"audit"`
	Hosts           []Host            `yaml:"hosts" json:"hosts,omitempty"`
	Groups          []Group           `yaml:"groups" json:"groups,omitempty"`
	LoginProfiles   []LoginProfile    `yaml:"login_profiles" json:"login_profiles,omitempty"`
	LogProfiles     []LogProfile      `yaml:"log_profiles" json:"log_profiles,omitempty"`
	Clients         []Client          `yaml:"clients" json:"clients,omitempty"`
	Policies        []Policy          `yaml:"policies" json:"policies,omitempty"`
	Limits          Limits            `yaml:"limits" json:"limits"`
	Files           FileSettings      `yaml:"files" json:"files"`
	Forward         ForwardSettings   `yaml:"forward" json:"forward"`
	Container       ContainerSettings `yaml:"container" json:"container"`
	// Phase 11 automation declarations (Q44, Q53, Q54, Q122, Q236).
	Commands  []QuickCommand   `yaml:"commands" json:"commands,omitempty"`
	Services  []ServiceProfile `yaml:"services" json:"services,omitempty"`
	Workflows []Workflow       `yaml:"workflows" json:"workflows,omitempty"`
}

// CredentialStore selects where secrets are kept (Q13).
type CredentialStore struct {
	// Backend is "auto" (native secure storage when available, otherwise the
	// encrypted file store), "system" (native only) or "file" (encrypted file
	// only).
	Backend string `yaml:"backend" json:"backend" enum:"auto|system|file"`
}

// Credential store backends.
const (
	BackendAuto   = "auto"
	BackendSystem = "system"
	BackendFile   = "file"
)

// BackendOrDefault returns the configured backend or "auto".
func (c CredentialStore) BackendOrDefault() string {
	if c.Backend == "" {
		return BackendAuto
	}
	return c.Backend
}

// Issue is one configuration problem.
type Issue struct {
	Path    string // dotted path, e.g. "hosts[0].groups[1]"
	Message string
	Source  string // layer file (or layer name) that set the offending value
}

// ValidationError aggregates every problem found in a document.
type ValidationError struct {
	Source string
	Issues []Issue
}

func (e *ValidationError) Error() string {
	parts := make([]string, 0, len(e.Issues))
	for _, is := range e.Issues {
		source := is.Source
		if source == "" {
			source = e.Source
		}
		parts = append(parts, fmt.Sprintf("%s: %s: %s", source, is.Path, is.Message))
	}
	return "config invalid: " + strings.Join(parts, "; ")
}

// IsValidationError reports whether err is a validation error of this package.
func IsValidationError(err error) bool {
	var ve *ValidationError
	return errors.As(err, &ve)
}

// Defaults returns the built-in configuration every layer starts from.
func Defaults() Config {
	return Config{
		Version:         Version,
		Mode:            ModeReadonly,
		Language:        DefaultLanguage,
		Timezone:        "local",
		CredentialStore: CredentialStore{Backend: BackendAuto},
		Daemon:          Daemon{LogLevel: "info"},
		Sessions: SessionSettings{
			Keepalive:         Duration{DefaultKeepalive},
			IdleConnection:    Duration{DefaultIdleConnection},
			IdleShell:         Duration{DefaultIdleShell},
			RecordRetention:   Duration{DefaultRecordRetention},
			Tmux:              TmuxOff,
			KeepaliveFailures: DefaultKeepaliveFailures,
		},
		Security: Security{
			AgentForwarding: false,
			AllowShell:      LevelL3,
			Lock:            LockPolicy{Idle: Duration{DefaultLockIdle}, OnLockScreen: true, OnSuspend: true},
		},
		Audit: Audit{
			MaxSize:   DefaultAuditMaxSize,
			MinFree:   DefaultAuditMinFree,
			Retention: map[string]Duration{"ops": {90 * 24 * time.Hour}, "security": {180 * 24 * time.Hour}},
		},
		Limits: Limits{
			MaxConcurrentTasks:   DefaultMaxConcurrentTasks,
			MaxSessionsPerHost:   DefaultMaxSessionsPerHost,
			MaxSessionsPerClient: DefaultMaxSessionsPerClient,
		},
		Files: FileSettings{
			LocalRoots:             []string{"/"},
			RemoteRoots:            []string{"/"},
			MaxReadBytes:           DefaultMaxFileReadBytes,
			MaxWriteBytes:          4 * 1024 * 1024,
			MaxSearchResults:       DefaultMaxFileSearchResults,
			MaxDepth:               DefaultMaxFileDepth,
			HistoryKeep:            DefaultFileHistoryKeep,
			MaxConcurrentTransfers: DefaultMaxConcurrentTransfers,
		},
		Forward: ForwardSettings{
			Enabled:    true,
			DefaultTTL: Duration{DefaultForwardTTL},
			MaxTTL:     Duration{DefaultForwardMaxTTL},
		},
	}
}

// LoadBytes parses one YAML document and validates it in isolation. The
// source name is used in error messages.
func LoadBytes(data []byte, source string) (*Config, error) {
	// Decode into an empty value so that missing keys stay distinguishable
	// from keys set to a default; defaults are applied afterwards.
	var raw Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	err := dec.Decode(&raw)
	switch {
	case errors.Is(err, io.EOF):
		return nil, &ValidationError{Source: source, Issues: []Issue{{Path: "version", Message: "document is empty"}}}
	case err != nil:
		return nil, fmt.Errorf("config %s: %w", source, err)
	}
	if raw.Version == 0 {
		return nil, &ValidationError{Source: source, Issues: []Issue{{Path: "version", Message: "version is required"}}}
	}
	var doc map[string]any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("config %s: %w", source, err)
	}
	cfg := fillDefaults(raw, flattenKeys(doc))
	if err := Validate(cfg, source); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// fillDefaults copies defaults for values the document did not set. Booleans
// whose default is true need the key set to tell "unset" from "false".
func fillDefaults(raw Config, present map[string]bool) Config {
	d := Defaults()
	cfg := raw
	set := func(path string) bool { return present[path] }
	if cfg.Mode == "" {
		cfg.Mode = d.Mode
	}
	if cfg.Language == "" {
		cfg.Language = d.Language
	}
	if cfg.Timezone == "" {
		cfg.Timezone = d.Timezone
	}
	if cfg.CredentialStore.Backend == "" {
		cfg.CredentialStore = d.CredentialStore
	}
	if cfg.Daemon.LogLevel == "" {
		cfg.Daemon.LogLevel = d.Daemon.LogLevel
	}
	if cfg.Security.AllowShell == "" {
		cfg.Security.AllowShell = d.Security.AllowShell
	}
	if !set("security.lock.on_lock_screen") {
		cfg.Security.Lock.OnLockScreen = d.Security.Lock.OnLockScreen
	}
	if !set("security.lock.on_suspend") {
		cfg.Security.Lock.OnSuspend = d.Security.Lock.OnSuspend
	}
	if cfg.Security.Lock.Idle.Duration == 0 && !set("security.lock.idle") {
		cfg.Security.Lock.Idle = d.Security.Lock.Idle
	}
	if !set("audit.max_size") {
		cfg.Audit.MaxSize = d.Audit.MaxSize
	}
	if !set("audit.min_free") {
		cfg.Audit.MinFree = d.Audit.MinFree
	}
	if cfg.Audit.Retention == nil {
		cfg.Audit.Retention = d.Audit.Retention
	} else {
		for k, v := range d.Audit.Retention {
			if _, ok := cfg.Audit.Retention[k]; !ok {
				cfg.Audit.Retention[k] = v
			}
		}
	}
	if !set("sessions.keepalive") {
		cfg.Sessions.Keepalive = d.Sessions.Keepalive
	}
	if !set("sessions.idle_connection") {
		cfg.Sessions.IdleConnection = d.Sessions.IdleConnection
	}
	if !set("sessions.idle_shell") {
		cfg.Sessions.IdleShell = d.Sessions.IdleShell
	}
	if !set("sessions.record_retention") {
		cfg.Sessions.RecordRetention = d.Sessions.RecordRetention
	}
	if !set("sessions.tmux") {
		cfg.Sessions.Tmux = d.Sessions.Tmux
	}
	if !set("sessions.keepalive_failures") {
		cfg.Sessions.KeepaliveFailures = d.Sessions.KeepaliveFailures
	}
	if !set("limits.max_concurrent_tasks") {
		cfg.Limits.MaxConcurrentTasks = d.Limits.MaxConcurrentTasks
	}
	if !set("limits.max_sessions_per_host") {
		cfg.Limits.MaxSessionsPerHost = d.Limits.MaxSessionsPerHost
	}
	if !set("limits.max_sessions_per_client") {
		cfg.Limits.MaxSessionsPerClient = d.Limits.MaxSessionsPerClient
	}
	for i := range cfg.Hosts {
		if cfg.Hosts[i].Port == 0 {
			cfg.Hosts[i].Port = 22
		}
	}
	return cfg
}

// flattenKeys maps dotted paths of a decoded YAML document to true. Only
// mapping keys are flattened; list items are not needed for defaulting.
func flattenKeys(doc map[string]any) map[string]bool {
	out := map[string]bool{}
	var walk func(prefix string, m map[string]any)
	walk = func(prefix string, m map[string]any) {
		for k, v := range m {
			path := k
			if prefix != "" {
				path = prefix + "." + k
			}
			out[path] = true
			if sub, ok := v.(map[string]any); ok {
				walk(path, sub)
			}
		}
	}
	walk("", doc)
	return out
}

// Validate checks a decoded document: types were already enforced by the
// strict decoder; this step checks semantics, references and cycles.
func Validate(cfg Config, source string) (err error) {
	v := &validator{source: source}
	v.top(cfg)
	if len(v.issues) == 0 {
		return nil
	}
	return &ValidationError{Source: source, Issues: v.issues}
}

type validator struct {
	source string
	issues []Issue
}

func (v *validator) addf(path, format string, args ...any) {
	v.issues = append(v.issues, Issue{Path: path, Message: fmt.Sprintf(format, args...)})
}

func (v *validator) top(cfg Config) {
	if cfg.Version != Version {
		v.addf("version", "unsupported version %d (this build understands %d)", cfg.Version, Version)
	}
	switch cfg.CredentialStore.Backend {
	case "", BackendAuto, BackendSystem, BackendFile:
	default:
		v.addf("credential_store.backend", "unknown credential store backend %q (want auto, system or file)", cfg.CredentialStore.Backend)
	}
	if !cfg.Mode.valid() {
		v.addf("mode", "unknown mode %q", cfg.Mode)
	}
	if cfg.Language == "" {
		v.addf("language", "must not be empty")
	}
	if lv := cfg.Security.AllowShell; lv != LevelL1 && lv != LevelL2 && lv != LevelL3 {
		v.addf("security.allow_shell", "unknown shell level %q (want L1, L2 or L3)", lv)
	}
	if cfg.Security.Lock.Idle.Duration < 0 {
		v.addf("security.lock.idle", "must not be negative")
	}
	if cfg.Daemon.IdleTimeout.Duration < 0 {
		v.addf("daemon.idle_timeout", "must not be negative")
	}
	if cfg.Container.NativeSocket != "" && !filepath.IsAbs(cfg.Container.NativeSocket) {
		v.addf("container.native_socket", "must be an absolute path")
	}
	if cfg.Audit.MaxSize <= 0 {
		v.addf("audit.max_size", "must be positive")
	}
	if cfg.Audit.MinFree < 0 {
		v.addf("audit.min_free", "must not be negative")
	}
	for k, d := range cfg.Audit.Retention {
		if k != "ops" && k != "security" {
			v.addf("audit.retention", "unknown retention class %q (want ops or security)", k)
		}
		if d.Duration <= 0 {
			v.addf("audit.retention."+k, "must be positive")
		}
	}
	if cfg.Limits.MaxConcurrentTasks <= 0 || cfg.Limits.MaxSessionsPerHost <= 0 || cfg.Limits.MaxSessionsPerClient <= 0 {
		v.addf("limits", "concurrency limits must be positive")
	}
	for i, r := range cfg.Redaction.Rules {
		p := fmt.Sprintf("redaction.rules[%d]", i)
		if r.Name == "" || r.Pattern == "" {
			v.addf(p, "name and pattern are required")
			continue
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			v.addf(p+".pattern", "invalid regular expression: %v", err)
		}
	}
	hosts, groups, profiles, clients := v.indexes(cfg)
	v.hosts(cfg, hosts, groups, profiles)
	v.groups(cfg, groups)
	v.sessionAndHostSettings(cfg)
	v.loginProfiles(cfg, profiles)
	v.logProfiles(cfg)
	v.policies(cfg, clients)
	v.commands(cfg, hosts, groups, profiles)
	svcNames := map[string]bool{}
	for _, sv := range cfg.Services {
		svcNames[sv.Name] = true
	}
	v.services(cfg, hosts)
	v.workflows(cfg, svcNames)
}

// logProfiles validates the reusable log profiles and the references from
// hosts and groups (Q58/Q59).
func (v *validator) logProfiles(cfg Config) {
	known := map[string]bool{}
	for i, lp := range cfg.LogProfiles {
		p := fmt.Sprintf("log_profiles[%d]", i)
		if lp.Name == "" {
			v.addf(p+".name", "log profile name is required")
		} else if known[lp.Name] {
			v.addf(p+".name", "duplicate log profile %q", lp.Name)
		}
		known[lp.Name] = true
		switch lp.Kind {
		case "", "file", "rotated", "command", "journald", "docker", "podman", "containerd", "kubernetes", "k8s":
		default:
			v.addf(p+".kind", "unknown log source kind %q", lp.Kind)
		}
		switch lp.Format {
		case "", "auto", "text", "plain", "json", "jsonl", "logfmt", "regex", "nginx", "syslog", "java", "go", "kv":
		default:
			v.addf(p+".format", "unknown log format %q", lp.Format)
		}
		if lp.Kind == "command" && lp.Command == "" {
			v.addf(p+".command", "command log profiles require a command")
		}
		if lp.Timezone != "" {
			if _, err := time.LoadLocation(lp.Timezone); err != nil {
				v.addf(p+".timezone", "unknown timezone %q", lp.Timezone)
			}
		}
		for j, path := range lp.Paths {
			if path == "" {
				v.addf(fmt.Sprintf("%s.paths[%d]", p, j), "log path must not be empty")
			}
		}
		if lp.MaxDepth < 0 {
			v.addf(p+".max_depth", "must not be negative")
		}
	}
	for i, h := range cfg.Hosts {
		for j, name := range h.LogProfiles {
			if !known[name] {
				v.addf(fmt.Sprintf("hosts[%d].log_profiles[%d]", i, j), "unknown log profile %q", name)
			}
		}
	}
	for i, g := range cfg.Groups {
		for j, name := range g.LogProfiles {
			if !known[name] {
				v.addf(fmt.Sprintf("groups[%d].log_profiles[%d]", i, j), "unknown log profile %q", name)
			}
		}
	}
}

// indexes builds name → index maps and reports duplicate names.
func (v *validator) indexes(cfg Config) (hosts, groups, profiles, clients map[string]int) {
	hosts = map[string]int{}
	groups = map[string]int{}
	profiles = map[string]int{}
	clients = map[string]int{}
	seen := func(m map[string]int, name, path, what string) {
		if name == "" {
			v.addf(path, "%s name is required", what)
			return
		}
		if _, dup := m[name]; dup {
			v.addf(path, "duplicate %s %q", what, name)
			return
		}
		m[name] = len(m)
	}
	for i, h := range cfg.Hosts {
		seen(hosts, h.Name, fmt.Sprintf("hosts[%d]", i), "host")
	}
	for i, g := range cfg.Groups {
		seen(groups, g.Name, fmt.Sprintf("groups[%d]", i), "group")
	}
	for i, p := range cfg.LoginProfiles {
		seen(profiles, p.Name, fmt.Sprintf("login_profiles[%d]", i), "login profile")
	}
	for i, c := range cfg.Clients {
		seen(clients, c.Name, fmt.Sprintf("clients[%d]", i), "client")
	}
	return hosts, groups, profiles, clients
}

func (v *validator) hosts(cfg Config, hosts, groups, profiles map[string]int) {
	for i, h := range cfg.Hosts {
		p := fmt.Sprintf("hosts[%d]", i)
		if h.Address == "" {
			v.addf(p+".address", "address is required")
		}
		if h.Port < 0 || h.Port > 65535 {
			v.addf(p+".port", "port %d out of range", h.Port)
		}
		for j, g := range h.Groups {
			if _, ok := groups[g]; !ok {
				v.addf(fmt.Sprintf("%s.groups[%d]", p, j), "unknown group %q", g)
			}
		}
		for j, jh := range h.Jump {
			if _, ok := hosts[jh]; !ok {
				v.addf(fmt.Sprintf("%s.jump[%d]", p, j), "unknown jump host %q", jh)
			}
		}
		if h.LoginProfile != "" {
			if _, ok := profiles[h.LoginProfile]; !ok {
				v.addf(p+".login_profile", "unknown login profile %q", h.LoginProfile)
			}
		}
		v.credentialRefs(p+".credentials", h.Credentials)
	}
}

func (v *validator) credentialRefs(p string, c CredentialRefs) {
	for field, ref := range map[string]string{
		"password": c.Password, "private_key": c.PrivateKey, "key_passphrase": c.KeyPassphrase,
		"agent": c.Agent, "certificate": c.Certificate, "interactive": c.Interactive, "mfa": c.MFA,
	} {
		if ref == "" {
			continue
		}
		if strings.ContainsAny(ref, " \t\n") || strings.Contains(ref, "BEGIN") {
			v.addf(p+"."+field, "credential entries must be references to the credential store, not secrets")
		}
	}
}

func (v *validator) groups(cfg Config, groups map[string]int) {
	// Detect cycles in the parent graph.
	const (
		white = 0
		grey  = 1
		black = 2
	)
	color := map[string]int{}
	var visit func(name string, path string)
	visit = func(name, path string) {
		switch color[name] {
		case grey:
			v.addf(path, "group cycle through %q", name)
			return
		case black:
			return
		}
		color[name] = grey
		idx, ok := groups[name]
		if !ok {
			v.addf(path, "unknown parent group %q", name)
			color[name] = black
			return
		}
		for _, parent := range cfg.Groups[idx].Parents {
			visit(parent, fmt.Sprintf("groups[%d].parents", idx))
		}
		color[name] = black
	}
	for i, g := range cfg.Groups {
		for _, parent := range g.Parents {
			visit(parent, fmt.Sprintf("groups[%d].parents", i))
		}
	}
}

func (v *validator) sessionAndHostSettings(cfg Config) {
	switch cfg.Sessions.Tmux {
	case TmuxOff, TmuxAuto, TmuxRequired:
	default:
		v.addf("sessions.tmux", "must be off, auto or required")
	}
	if cfg.Sessions.Keepalive.Duration < 0 || cfg.Sessions.IdleConnection.Duration < 0 || cfg.Sessions.IdleShell.Duration < 0 {
		v.addf("sessions", "durations must not be negative")
	}
	if cfg.Sessions.KeepaliveFailures < 1 {
		v.addf("sessions.keepalive_failures", "must be at least 1")
	}
	checkPatterns := func(where string, pats []string) {
		for k, f := range pats {
			if _, err := regexp.Compile(f); err != nil {
				v.addf(fmt.Sprintf("%s.fail_on[%d]", where, k), "invalid pattern: %v", err)
			}
		}
	}
	for i, h := range cfg.Hosts {
		path := fmt.Sprintf("hosts[%d]", i)
		switch h.Tmux {
		case "", TmuxOff, TmuxAuto, TmuxRequired:
		default:
			v.addf(path+".tmux", "must be off, auto or required")
		}
		checkPatterns(path, h.FailOn)
	}
	for i, g := range cfg.Groups {
		checkPatterns(fmt.Sprintf("groups[%d]", i), g.FailOn)
	}
}

func (v *validator) loginProfiles(cfg Config, _ map[string]int) {
	for i, p := range cfg.LoginProfiles {
		path := fmt.Sprintf("login_profiles[%d]", i)
		if len(p.Steps) == 0 {
			v.addf(path+".steps", "login profile needs at least one step")
		}
		for j, s := range p.Steps {
			sp := fmt.Sprintf("%s.steps[%d]", path, j)
			switch s.Action {
			case "ssh", "su", "sudo", "expect", "wait", "manual":
			default:
				v.addf(sp+".action", "unknown login step action %q", s.Action)
			}
			if (s.Action == "su" || s.Action == "sudo") && s.User == "" {
				v.addf(sp+".user", "required for %s steps", s.Action)
			}
			if s.Action == "ssh" && s.Host == "" {
				v.addf(sp+".host", "required for ssh steps")
			}
			if s.Timeout.Duration < 0 {
				v.addf(sp+".timeout", "must not be negative")
			}
			switch s.OnTimeout {
			case "", "fail", "manual", "continue":
			default:
				v.addf(sp+".on_timeout", "must be fail, manual or continue")
			}
			if (s.Action == "expect" || s.Action == "wait") && s.Expect == "" && len(s.Branches) == 0 {
				v.addf(sp+".expect", "required for %s steps without branches", s.Action)
			}
			for k, b := range s.Branches {
				bp := fmt.Sprintf("%s.branches[%d]", sp, k)
				if b.Match == "" {
					v.addf(bp+".match", "required")
					continue
				}
				if _, err := regexp.Compile(b.Match); err != nil {
					v.addf(bp+".match", "invalid pattern: %v", err)
				}
				choices := 0
				for _, set := range []bool{b.Send != "" || b.Credential != "", b.Fail != "", b.Manual} {
					if set {
						choices++
					}
				}
				if choices != 1 {
					v.addf(bp, "exactly one of send, fail or manual is required")
				}
			}
		}
		for k, f := range p.FailOn {
			if _, err := regexp.Compile(f); err != nil {
				v.addf(fmt.Sprintf("%s.fail_on[%d]", path, k), "invalid pattern: %v", err)
			}
		}
	}
}

func (v *validator) policies(cfg Config, clients map[string]int) {
	for i, p := range cfg.Policies {
		path := fmt.Sprintf("policies[%d]", i)
		switch p.Effect {
		case "allow", "ask", "deny":
		default:
			v.addf(path+".effect", "effect must be allow, ask or deny")
		}
		for j, c := range p.Match.Clients {
			if _, ok := clients[c]; !ok {
				v.addf(fmt.Sprintf("%s.match.clients[%d]", path, j), "unknown client %q", c)
			}
		}
		for j, a := range p.Match.Actions {
			if !validActionPattern(a) {
				v.addf(fmt.Sprintf("%s.match.actions[%d]", path, j), "invalid action %q", a)
			}
		}
		if p.Shell != "" && p.Shell != LevelL1 && p.Shell != LevelL2 && p.Shell != LevelL3 {
			v.addf(path+".shell_level", "unknown shell level %q", p.Shell)
		}
	}
}

// validActionPattern accepts "domain.verb" codes and the "domain.*" wildcard.
func validActionPattern(a string) bool {
	if a == "*" {
		return true
	}
	d, v, ok := strings.Cut(a, ".")
	if !ok || d == "" || v == "" {
		return false
	}
	for _, part := range []string{d, v} {
		if part == "*" {
			continue
		}
		for _, r := range part {
			if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' && r != '-' {
				return false
			}
		}
	}
	return true
}
