// Package userservice manages the optional user-level service that keeps the
// MSSH daemon running (Q176). It renders and installs native service files
// for systemd --user, launchd LaunchAgents and Windows Task Scheduler, and
// uses an injected command runner so lifecycle logic is testable on any host.
package userservice

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"mssh/internal/errcode"
)

// Service and task names registered with the operating system service manager.
const (
	ServiceName  = "com.mssh.daemon"
	WindowsTask  = "MSSH Daemon"
	LogFileName  = "daemon.log"
	serviceLabel = "mssh.service"
)

// Runner executes OS commands. The real implementation runs the command
// without a shell so arguments are passed literally.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) (string, error)
}

// ExecRunner runs commands through os/exec.
type ExecRunner struct{}

// Run implements Runner.
func (ExecRunner) Run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	return string(out), err
}

// Options configures a Manager. Zero values select sensible host defaults.
type Options struct {
	DataDir    string
	Executable string
	HomeDir    string
	GOOS       string
	UID        string
	Runner     Runner
}

// Manager owns the rendered service configuration for one data directory.
type Manager struct {
	dataDir string
	exe     string
	home    string
	goos    string
	uid     string
	runner  Runner
	logPath string
}

// New validates options and returns a Manager for the current host.
func New(opts Options) (*Manager, error) {
	if opts.GOOS == "" {
		opts.GOOS = runtime.GOOS
	}
	if opts.Runner == nil {
		opts.Runner = ExecRunner{}
	}
	if opts.HomeDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "cannot determine home directory", err)
		}
		opts.HomeDir = home
	}
	if opts.Executable == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeUnavailable, "cannot determine executable path", err)
		}
		if resolved, err := filepath.EvalSymlinks(exe); err == nil {
			exe = resolved
		}
		opts.Executable = exe
	}
	if opts.DataDir == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "data directory is required")
	}
	abs, err := filepath.Abs(opts.DataDir)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeInvalidArgument, "cannot resolve data directory", err)
	}
	opts.DataDir = abs
	if opts.GOOS == "darwin" && opts.UID == "" {
		opts.UID = strconv.Itoa(os.Getuid())
	}
	return &Manager{
		dataDir: opts.DataDir,
		exe:     opts.Executable,
		home:    opts.HomeDir,
		goos:    opts.GOOS,
		uid:     opts.UID,
		runner:  opts.Runner,
		logPath: LogPath(opts.DataDir),
	}, nil
}

// LogPath returns the daemon log file used by the user service.
func LogPath(dataDir string) string {
	return filepath.Join(dataDir, "logs", LogFileName)
}

// UnitPath returns the platform-specific service definition path.
func (m *Manager) UnitPath() string {
	switch m.goos {
	case "linux":
		return filepath.Join(m.home, ".config", "systemd", "user", serviceLabel)
	case "darwin":
		return filepath.Join(m.home, "Library", "LaunchAgents", ServiceName+".plist")
	case "windows":
		return filepath.Join(m.home, ".mssh", "service", "mssh-daemon.xml")
	default:
		return ""
	}
}

// Arguments returns the daemon command line used by the service definition.
func (m *Manager) Arguments() []string {
	return []string{"daemon", "run", "--data-dir", m.dataDir, "--log-file", m.logPath}
}

// Render returns the service definition for the target platform.
func (m *Manager) Render() ([]byte, error) {
	switch m.goos {
	case "linux":
		return m.renderSystemd(), nil
	case "darwin":
		return m.renderLaunchd(), nil
	case "windows":
		return m.renderWindowsTask(), nil
	default:
		return nil, errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
	}
}

func (m *Manager) renderSystemd() []byte {
	var b strings.Builder
	b.WriteString("[Unit]\nDescription=MSSH per-user daemon\nAfter=network.target\n\n")
	b.WriteString("[Service]\nType=simple\n")
	b.WriteString("ExecStart=" + systemdQuote(m.exe) + " daemon run --data-dir " + systemdQuote(m.dataDir) + " --log-file " + systemdQuote(m.logPath) + "\n")
	b.WriteString("Restart=on-failure\nRestartSec=2\n")
	b.WriteString("\n[Install]\nWantedBy=default.target\n")
	return []byte(b.String())
}

func (m *Manager) renderLaunchd() []byte {
	args := append([]string{m.exe}, m.Arguments()...)
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	b.WriteString("  <key>Label</key><string>" + ServiceName + "</string>\n")
	b.WriteString("  <key>ProgramArguments</key>\n  <array>\n")
	for _, a := range args {
		b.WriteString("    <string>" + xmlEscape(a) + "</string>\n")
	}
	b.WriteString("  </array>\n")
	b.WriteString("  <key>RunAtLoad</key><true/>\n")
	b.WriteString("  <key>KeepAlive</key><false/>\n")
	b.WriteString("  <key>StandardOutPath</key><string>" + xmlEscape(m.logPath) + "</string>\n")
	b.WriteString("  <key>StandardErrorPath</key><string>" + xmlEscape(m.logPath) + "</string>\n")
	b.WriteString("</dict>\n</plist>\n")
	return []byte(b.String())
}

func (m *Manager) renderWindowsTask() []byte {
	// A logon trigger runs the daemon with the standard user token only.
	return []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n" +
		"<Task version=\"1.2\" xmlns=\"http://schemas.microsoft.com/windows/2004/02/mit/task\">\r\n" +
		"  <Triggers><LogonTrigger><Enabled>true</Enabled></LogonTrigger></Triggers>\r\n" +
		"  <Principals><Principal id=\"Author\"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>\r\n" +
		"  <Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><ExecutionTimeLimit>PT0S</ExecutionTimeLimit></Settings>\r\n" +
		"  <Actions Context=\"Author\"><Exec><Command>" + xmlEscape(m.exe) + "</Command><Arguments>" + xmlEscape("daemon run --data-dir \""+m.dataDir+"\" --log-file \""+m.logPath+"\"") + "</Arguments></Exec></Actions>\r\n" +
		"</Task>\r\n")
}

// Install writes the service definition and starts it. It never invokes a
// shell; the rendered file is the only persistent configuration.
func (m *Manager) Install(ctx context.Context) error {
	data, err := m.Render()
	if err != nil {
		return err
	}
	path := m.UnitPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "cannot create service directory", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return errcode.Wrap(errcode.CodeUnavailable, "cannot write service file", err)
	}
	switch m.goos {
	case "linux":
		if err := m.run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
		if err := m.run(ctx, "systemctl", "--user", "enable", serviceLabel); err != nil {
			return err
		}
		return m.run(ctx, "systemctl", "--user", "start", serviceLabel)
	case "darwin":
		domain := "gui/" + m.uid
		if err := m.run(ctx, "launchctl", "bootstrap", domain, path); err != nil {
			return err
		}
		return m.run(ctx, "launchctl", "kickstart", "-k", domain+"/"+ServiceName)
	case "windows":
		if err := m.run(ctx, "schtasks", "/Create", "/TN", WindowsTask, "/XML", path, "/F"); err != nil {
			return err
		}
		return m.run(ctx, "schtasks", "/Run", "/TN", WindowsTask)
	}
	return errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
}

// Start starts the installed service.
func (m *Manager) Start(ctx context.Context) error {
	switch m.goos {
	case "linux":
		return m.run(ctx, "systemctl", "--user", "start", serviceLabel)
	case "darwin":
		return m.run(ctx, "launchctl", "kickstart", "-k", "gui/"+m.uid+"/"+ServiceName)
	case "windows":
		return m.run(ctx, "schtasks", "/Run", "/TN", WindowsTask)
	}
	return errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
}

// Stop stops the service without removing it.
func (m *Manager) Stop(ctx context.Context) error {
	switch m.goos {
	case "linux":
		return m.run(ctx, "systemctl", "--user", "stop", serviceLabel)
	case "darwin":
		return m.run(ctx, "launchctl", "kill", "SIGTERM", "gui/"+m.uid+"/"+ServiceName)
	case "windows":
		return m.run(ctx, "schtasks", "/End", "/TN", WindowsTask)
	}
	return errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
}

// Restart restarts the installed service.
func (m *Manager) Restart(ctx context.Context) error {
	if m.goos == "linux" {
		return m.run(ctx, "systemctl", "--user", "restart", serviceLabel)
	}
	if err := m.Stop(ctx); err != nil {
		return err
	}
	return m.Start(ctx)
}

// Status reports whether the service is currently active.
func (m *Manager) Status(ctx context.Context) (string, error) {
	var out string
	var err error
	switch m.goos {
	case "linux":
		out, err = m.runOutput(ctx, "systemctl", "--user", "is-active", serviceLabel)
	case "darwin":
		out, err = m.runOutput(ctx, "launchctl", "print", "gui/"+m.uid+"/"+ServiceName)
	case "windows":
		out, err = m.runOutput(ctx, "schtasks", "/Query", "/TN", WindowsTask, "/FO", "LIST")
	default:
		return "", errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
	}
	if err != nil {
		if m.goos == "linux" || m.goos == "windows" {
			if _, statErr := os.Stat(m.UnitPath()); statErr == nil {
				return "inactive", nil
			}
			return "not installed", nil
		}
		if _, statErr := os.Stat(m.UnitPath()); statErr == nil {
			return "inactive", nil
		}
		return "not installed", nil
	}
	if m.goos == "linux" {
		return strings.TrimSpace(out), nil
	}
	if m.goos == "darwin" {
		return parseLaunchdStatus(out), nil
	}
	if m.goos == "windows" {
		return parseSchtasksStatus(out), nil
	}
	return "active", nil
}

func parseLaunchdStatus(out string) string {
	low := strings.ToLower(out)
	if strings.Contains(low, "state = running") {
		return "active"
	}
	return "inactive"
}

func parseSchtasksStatus(out string) string {
	for _, line := range strings.Split(out, "\n") {
		low := strings.ToLower(strings.TrimSpace(line))
		if !strings.HasPrefix(low, "status:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(low, "status:"))
		switch val {
		case "running":
			return "active"
		case "disabled":
			return "disabled"
		default:
			return "inactive"
		}
	}
	return "inactive"
}

// Logs returns up to lines trailing log entries from the daemon log file.
func (m *Manager) Logs(lines int) ([]string, error) {
	if lines <= 0 {
		lines = 50
	}
	f, err := os.Open(m.logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, errcode.New(errcode.CodeNotFound, "daemon log not found at "+m.logPath)
		}
		return nil, errcode.Wrap(errcode.CodeUnavailable, "cannot open daemon log", err)
	}
	defer func() { _ = f.Close() }()
	var all []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		all = append(all, sc.Text())
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return all, nil
}

// Remove stops, unregisters and deletes the service definition.
func (m *Manager) Remove(ctx context.Context) error {
	switch m.goos {
	case "linux":
		_ = m.run(ctx, "systemctl", "--user", "disable", "--now", serviceLabel)
		err := os.Remove(m.UnitPath())
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return errcode.Wrap(errcode.CodeUnavailable, "cannot remove service file", err)
		}
		return m.run(ctx, "systemctl", "--user", "daemon-reload")
	case "darwin":
		_ = m.run(ctx, "launchctl", "bootout", "gui/"+m.uid+"/"+ServiceName)
		if err := os.Remove(m.UnitPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errcode.Wrap(errcode.CodeUnavailable, "cannot remove service file", err)
		}
		return nil
	case "windows":
		_ = m.run(ctx, "schtasks", "/End", "/TN", WindowsTask)
		err := m.run(ctx, "schtasks", "/Delete", "/TN", WindowsTask, "/F")
		if err != nil {
			if _, statErr := os.Stat(m.UnitPath()); errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
			return err
		}
		_ = os.Remove(m.UnitPath())
		return nil
	}
	return errcode.New(errcode.CodeCapabilityUnavailable, "user services are not supported on "+m.goos)
}

func (m *Manager) run(ctx context.Context, name string, args ...string) error {
	out, err := m.runner.Run(ctx, name, args...)
	if err != nil {
		msg := strings.TrimSpace(out)
		if msg == "" {
			msg = err.Error()
		}
		return errcode.New(errcode.CodeUnavailable, fmt.Sprintf("%s %s: %s", name, strings.Join(args, " "), msg))
	}
	return nil
}

func (m *Manager) runOutput(ctx context.Context, name string, args ...string) (string, error) {
	out, err := m.runner.Run(ctx, name, args...)
	if err != nil {
		return out, err
	}
	return out, nil
}

func systemdQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}
