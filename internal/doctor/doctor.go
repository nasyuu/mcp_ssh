// Package doctor implements the environment and configuration checks behind
// `mssh doctor` (Q169). Checks are read-only: they inspect the daemon
// protocol handshake, local file permissions, the published MCP tools, the
// presence of referenced credentials and the shape of the configured login
// paths. Remote probing happens only when explicitly enabled.
package doctor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/mcpserver"
	"mssh/internal/wire"
)

// Check status values.
const (
	StatusOK      = "ok"
	StatusWarn    = "warn"
	StatusFail    = "fail"
	StatusSkipped = "skipped"
)

// Check is one diagnostic item.
type Check struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Detail string `json:"detail"`
}

// Report is the result of all checks.
type Report struct {
	Checks []Check `json:"checks"`
	OK     bool    `json:"ok"`
}

// Options configures a doctor run.
type Options struct {
	Backend     wire.Backend
	Config      *config.Config
	Preset      string
	Version     string
	RemoteProbe bool
	Timeout     time.Duration
	// Dial overrides the network dialer used by the remote probe (tests).
	Dial func(ctx context.Context, network, addr string) error
}

var knownStepActions = map[string]bool{
	"ssh": true, "su": true, "sudo": true, "expect": true, "wait": true, "manual": true,
}

// Run performs every check and returns the report. A failure in one check
// never stops the others.
func Run(ctx context.Context, opts Options) Report {
	if opts.Timeout <= 0 {
		opts.Timeout = 3 * time.Second
	}
	var checks []Check
	add := func(id, status, detail string) {
		checks = append(checks, Check{ID: id, Status: status, Detail: detail})
	}

	// 1. Protocol: the daemon answers and reports a compatible version.
	st, err := opts.Backend.Status(ctx)
	if err != nil {
		add("protocol", StatusFail, "daemon not reachable: "+message(err))
	} else {
		detail := fmt.Sprintf("daemon reachable (pid %d, version %s, protocol ok)", st.PID, st.Version)
		if opts.Version != "" && st.Version != "" && opts.Version != st.Version {
			add("protocol", StatusWarn, detail+fmt.Sprintf("; client version %s differs from daemon %s", opts.Version, st.Version))
		} else {
			add("protocol", StatusOK, detail)
		}
		if st.ConfigError != "" {
			add("config", StatusWarn, "daemon reload failed: "+st.ConfigError)
		}
	}

	// 2. Permissions and configuration validity.
	if opts.Config != nil {
		if err := config.Validate(*opts.Config, "doctor"); err != nil {
			add("permissions", StatusFail, "configuration is invalid: "+message(err))
		}
	}
	if st != nil && st.DataDir != "" {
		if info, err := statPath(st.DataDir); err != nil {
			add("permissions", StatusWarn, "data directory not inspectable: "+message(err))
		} else if info.Mode().Perm()&0o077 != 0 {
			add("permissions", StatusWarn, fmt.Sprintf("data directory %s is accessible by other users (mode %04o, want 0700)", st.DataDir, info.Mode().Perm()))
		} else {
			add("permissions", StatusOK, fmt.Sprintf("data directory %s is private (mode %04o)", st.DataDir, info.Mode().Perm()))
		}
	} else {
		add("permissions", StatusWarn, "data directory unknown: daemon status unavailable")
	}

	// 3. Tools: the MCP server builds and publishes a non-empty tool set.
	toolNames := []string{}
	if srv, err := mcpserver.New(mcpserver.Options{Backend: opts.Backend, Preset: opts.Preset, Version: opts.Version}); err != nil {
		add("tools", StatusFail, "cannot build MCP server: "+message(err))
	} else {
		toolNames = append(toolNames, srv.Tools()...)
		if len(toolNames) == 0 {
			add("tools", StatusFail, "no MCP tools are published for preset "+presetLabel(opts.Preset))
		} else {
			add("tools", StatusOK, fmt.Sprintf("%d tools published (%s): %s", len(toolNames), presetLabel(opts.Preset), strings.Join(toolNames, ", ")))
		}
	}

	// 4. Credentials: referenced names must exist in the vault directory.
	referenced := referencedCredentials(opts.Config)
	available := map[string]bool{}
	creds, err := opts.Backend.CredentialList(ctx)
	if err != nil {
		if errcode.Code(err) == errcode.CodeCredentialLocked {
			add("credentials", StatusWarn, "credential store is locked; unlock it (mssh daemon unlock) to check references")
		} else {
			add("credentials", StatusFail, "cannot list credentials: "+message(err))
		}
	} else {
		for _, c := range creds {
			available[c.Name] = true
		}
		if len(referenced) == 0 {
			add("credentials", StatusOK, fmt.Sprintf("%d credential entries stored; none referenced by hosts or login profiles", len(creds)))
		} else {
			var missing []string
			for _, name := range referenced {
				if !available[name] {
					missing = append(missing, name)
				}
			}
			if len(missing) > 0 {
				add("credentials", StatusFail, fmt.Sprintf("credentials referenced but missing from the store: %s", strings.Join(missing, ", ")))
			} else {
				add("credentials", StatusOK, fmt.Sprintf("%d credential entries stored; all %d referenced names present", len(creds), len(referenced)))
			}
		}
	}

	// 5. Login paths: every profile is well formed and references known profiles.
	if opts.Config == nil {
		add("login_paths", StatusSkipped, "configuration not loaded")
	} else {
		profiles := map[string]bool{}
		for _, p := range opts.Config.LoginProfiles {
			profiles[p.Name] = true
		}
		var problems []string
		for _, p := range opts.Config.LoginProfiles {
			if len(p.Steps) == 0 {
				problems = append(problems, fmt.Sprintf("profile %q has no steps", p.Name))
			}
			for i, step := range p.Steps {
				if !knownStepActions[step.Action] {
					problems = append(problems, fmt.Sprintf("profile %q step %d has unknown action %q", p.Name, i+1, step.Action))
				}
				if step.Profile != "" && !profiles[step.Profile] {
					problems = append(problems, fmt.Sprintf("profile %q step %d references unknown profile %q", p.Name, i+1, step.Profile))
				}
				for j, br := range step.Branches {
					if br.Manual && br.Fail != "" {
						problems = append(problems, fmt.Sprintf("profile %q step %d branch %d is both manual and fail", p.Name, i+1, j+1))
					}
				}
			}
		}
		for _, h := range opts.Config.Hosts {
			if h.LoginProfile != "" && !profiles[h.LoginProfile] {
				problems = append(problems, fmt.Sprintf("host %q references unknown login profile %q", h.Name, h.LoginProfile))
			}
		}
		if len(problems) > 0 {
			add("login_paths", StatusFail, strings.Join(problems, "; "))
		} else {
			add("login_paths", StatusOK, fmt.Sprintf("%d login profile(s) valid", len(opts.Config.LoginProfiles)))
		}
	}

	// 6. Remote probes are opt-in.
	if !opts.RemoteProbe {
		add("remote_probe", StatusSkipped, "remote probing disabled (pass --remote-probe to probe hosts)")
	} else {
		hosts, herr := opts.Backend.HostList(ctx)
		switch {
		case herr != nil:
			add("remote_probe", StatusFail, "cannot list hosts: "+message(herr))
		case len(hosts) == 0:
			add("remote_probe", StatusOK, "no hosts configured")
		default:
			dial := opts.Dial
			if dial == nil {
				dial = func(ctx context.Context, network, addr string) error {
					d := net.Dialer{Timeout: opts.Timeout}
					conn, err := d.DialContext(ctx, network, addr)
					if err != nil {
						return err
					}
					return conn.Close()
				}
			}
			var okHosts, badHosts []string
			for _, h := range hosts {
				port := h.Port
				if port <= 0 {
					port = 22
				}
				pctx, cancel := context.WithTimeout(ctx, opts.Timeout)
				err := dial(pctx, "tcp", net.JoinHostPort(h.Address, strconv.Itoa(port)))
				cancel()
				if err != nil {
					badHosts = append(badHosts, fmt.Sprintf("%s (%s): %v", h.Name, net.JoinHostPort(h.Address, strconv.Itoa(port)), err))
				} else {
					okHosts = append(okHosts, h.Name)
				}
			}
			if len(badHosts) > 0 {
				add("remote_probe", StatusFail, fmt.Sprintf("unreachable hosts: %s", strings.Join(badHosts, "; ")))
			} else {
				add("remote_probe", StatusOK, fmt.Sprintf("reachable: %s", strings.Join(okHosts, ", ")))
			}
		}
	}

	report := Report{Checks: checks, OK: true}
	for _, c := range checks {
		if c.Status == StatusFail {
			report.OK = false
		}
	}
	return report
}

func statPath(path string) (os.FileInfo, error) { return os.Stat(path) }

// referencedCredentials collects the credential names referenced by host
// bindings and login profile steps, sorted and de-duplicated.
func referencedCredentials(cfg *config.Config) []string {
	if cfg == nil {
		return nil
	}
	seen := map[string]bool{}
	add := func(name string) {
		if name != "" {
			seen[name] = true
		}
	}
	for _, h := range cfg.Hosts {
		add(h.Credentials.Password)
		add(h.Credentials.PrivateKey)
		add(h.Credentials.KeyPassphrase)
		add(h.Credentials.Certificate)
		add(h.Credentials.Interactive)
		add(h.Credentials.MFA)
	}
	for _, p := range cfg.LoginProfiles {
		for _, step := range p.Steps {
			add(step.Credential)
			for _, br := range step.Branches {
				add(br.Credential)
			}
		}
	}
	out := make([]string, 0, len(seen))
	for name := range seen {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func presetLabel(preset string) string {
	if preset == "" {
		return "default"
	}
	return preset
}

func message(err error) string {
	if err == nil {
		return ""
	}
	var coded *errcode.Error
	if errors.As(err, &coded) && coded.Message != "" {
		return coded.Message
	}
	return err.Error()
}
