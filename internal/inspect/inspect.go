// Package inspect parses read-only host evidence: disk, CPU, memory,
// processes, ports, services, load and uptime (Q57). Raw command output is
// always retained; when a probe fails or cannot be parsed the failure is
// reported explicitly instead of being hidden.
package inspect

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Runner executes a read-only shell command on a host.
type Runner interface {
	Run(ctx context.Context, command string) (stdout, stderr string, err error)
}

// Options controls collection.
type Options struct {
	// Probes limits which evidence probes run. Empty runs all.
	Probes []string
	// MaxProcesses bounds the process list (default 100).
	MaxProcesses int
	// Commands overrides probe command candidates.
	Commands map[string][]string
	// Now overrides the clock.
	Now func() time.Time
}

// ProbeError records a failed probe and keeps the raw output.
type ProbeError struct {
	Probe   string `json:"probe"`
	Command string `json:"command"`
	Error   string `json:"error"`
	Raw     string `json:"raw,omitempty"`
}

// DiskMount is one filesystem usage row.
type DiskMount struct {
	Filesystem string `json:"filesystem"`
	SizeKB     int64  `json:"size_kb"`
	UsedKB     int64  `json:"used_kb"`
	AvailKB    int64  `json:"avail_kb"`
	UsePercent int    `json:"use_percent"`
	Mount      string `json:"mount"`
}

// CPUInfo is the CPU summary.
type CPUInfo struct {
	Model string `json:"model,omitempty"`
	Cores int    `json:"cores,omitempty"`
}

// MemoryInfo is the memory summary in KiB.
type MemoryInfo struct {
	MemTotalKB     int64 `json:"mem_total_kb"`
	MemAvailableKB int64 `json:"mem_available_kb"`
	MemFreeKB      int64 `json:"mem_free_kb,omitempty"`
	SwapTotalKB    int64 `json:"swap_total_kb"`
	SwapFreeKB     int64 `json:"swap_free_kb"`
}

// LoadInfo is the load average.
type LoadInfo struct {
	One     float64 `json:"one"`
	Five    float64 `json:"five"`
	Fifteen float64 `json:"fifteen"`
	Running int     `json:"running,omitempty"`
	Total   int     `json:"total,omitempty"`
}

// UptimeInfo is the host uptime.
type UptimeInfo struct {
	Seconds float64 `json:"seconds"`
	// IdleSeconds is the total CPU idle seconds when /proc/uptime was read.
	IdleSeconds float64 `json:"idle_seconds,omitempty"`
}

// Process is one process row.
type Process struct {
	PID        int     `json:"pid"`
	User       string  `json:"user"`
	CPUPercent float64 `json:"cpu_percent"`
	MemPercent float64 `json:"mem_percent"`
	State      string  `json:"state,omitempty"`
	Command    string  `json:"command"`
}

// Port is one listening socket.
type Port struct {
	Proto   string `json:"proto"`
	Address string `json:"address"`
	Port    int    `json:"port"`
	Process string `json:"process,omitempty"`
}

// Service is one systemd/service row.
type Service struct {
	Name        string `json:"name"`
	Load        string `json:"load,omitempty"`
	Active      string `json:"active,omitempty"`
	Sub         string `json:"sub,omitempty"`
	Description string `json:"description,omitempty"`
}

// Snapshot is the read-only host evidence (Q57). Nil pointers mean the probe
// did not produce a value; Errors says why.
type Snapshot struct {
	Host        string            `json:"host"`
	CollectedAt time.Time         `json:"collected_at"`
	Disk        *DiskInfo         `json:"disk,omitempty"`
	CPU         *CPUInfo          `json:"cpu,omitempty"`
	Memory      *MemoryInfo       `json:"memory,omitempty"`
	Load        *LoadInfo         `json:"load,omitempty"`
	Uptime      *UptimeInfo       `json:"uptime,omitempty"`
	Processes   []Process         `json:"processes,omitempty"`
	Ports       []Port            `json:"ports,omitempty"`
	Services    []Service         `json:"services,omitempty"`
	Raw         map[string]string `json:"raw,omitempty"`
	Errors      []ProbeError      `json:"errors,omitempty"`
	// Unchecked lists probes that produced no value.
	Unchecked []string `json:"unchecked,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// DiskInfo groups disk mounts.
type DiskInfo struct {
	Mounts []DiskMount `json:"mounts"`
}

// Probes lists every probe name.
func Probes() []string {
	return []string{"disk", "cpu", "memory", "load", "uptime", "processes", "ports", "services"}
}

var defaultCommands = map[string][]string{
	"disk":      {"df -P -k"},
	"cpu":       {"nproc; grep -m1 'model name' /proc/cpuinfo; true", "sysctl -n hw.ncpu; sysctl -n machdep.cpu.brand_string"},
	"memory":    {"cat /proc/meminfo", "free -k"},
	"load":      {"cat /proc/loadavg", "uptime"},
	"uptime":    {"cat /proc/uptime", "uptime"},
	"processes": {"ps -eo pid=,user=,pcpu=,pmem=,stat=,comm= --sort=-pcpu", "ps aux"},
	"ports":     {"ss -ltnp", "netstat -ltnp", "netstat -an"},
	"services":  {"systemctl list-units --type=service --no-pager --plain", "service --status-all"},
}

// Collect runs the read-only probes and returns the parsed snapshot.
func Collect(ctx context.Context, host string, r Runner, opts Options) *Snapshot {
	if opts.MaxProcesses <= 0 {
		opts.MaxProcesses = 100
	}
	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	snap := &Snapshot{Host: host, CollectedAt: now(), Raw: map[string]string{}}
	probes := opts.Probes
	if len(probes) == 0 {
		probes = Probes()
	}
	if r == nil {
		for _, p := range probes {
			snap.Errors = append(snap.Errors, ProbeError{Probe: p, Error: "no runner configured"})
			snap.Unchecked = append(snap.Unchecked, p)
		}
		return snap
	}
	for _, probe := range probes {
		cmds := defaultCommands[probe]
		if c, ok := opts.Commands[probe]; ok && len(c) > 0 {
			cmds = c
		}
		if len(cmds) == 0 {
			snap.Errors = append(snap.Errors, ProbeError{Probe: probe, Error: "unknown probe"})
			snap.Unchecked = append(snap.Unchecked, probe)
			continue
		}
		ok, err := collectProbe(ctx, r, probe, cmds, snap, opts.MaxProcesses)
		if !ok {
			pe := ProbeError{Probe: probe, Error: err.Error()}
			if err != nil {
				snap.Errors = append(snap.Errors, pe)
			}
			snap.Unchecked = append(snap.Unchecked, probe)
		}
	}
	return snap
}

func collectProbe(ctx context.Context, r Runner, probe string, cmds []string, snap *Snapshot, maxProc int) (bool, error) {
	var lastErr error
	var lastRaw string
	for i, cmd := range cmds {
		stdout, stderr, err := r.Run(ctx, cmd)
		raw := stdout
		if raw == "" {
			raw = stderr
		}
		if i == 0 || raw != "" {
			snap.Raw[probe] = raw
		}
		lastRaw = raw
		if err != nil {
			if te, ok := err.(interface{ Timeout() bool }); ok && te.Timeout() {
				return false, fmt.Errorf("%s: command timed out", probe)
			}
			if ctx.Err() != nil {
				return false, fmt.Errorf("%s: %v", probe, ctx.Err())
			}
			lastErr = fmt.Errorf("%s: command failed: %v", probe, err)
			if strings.TrimSpace(stderr) != "" {
				snap.Notes = append(snap.Notes, probe+": stderr: "+firstLine(stderr))
			}
			continue
		}
		var perr error
		switch probe {
		case "disk":
			perr = parseDisk(raw, snap)
		case "cpu":
			perr = parseCPU(raw, snap)
		case "memory":
			perr = parseMemory(raw, snap)
		case "load":
			perr = parseLoad(raw, snap)
		case "uptime":
			perr = parseUptime(raw, snap)
		case "processes":
			perr = parseProcesses(raw, snap, maxProc)
		case "ports":
			perr = parsePorts(raw, snap)
		case "services":
			perr = parseServices(raw, snap)
		default:
			return false, fmt.Errorf("unknown probe %q", probe)
		}
		if perr == nil {
			if i > 0 {
				snap.Notes = append(snap.Notes, probe+": used fallback command "+cmd)
			}
			return true, nil
		}
		lastErr = fmt.Errorf("%s: %v", probe, perr)
		// Keep the raw output of an unparseable attempt for troubleshooting.
		snap.Raw[probe] = raw
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("%s: no output", probe)
	}
	if lastRaw == "" {
		snap.Notes = append(snap.Notes, probe+": empty output")
	}
	return false, lastErr
}

func parseDisk(raw string, snap *Snapshot) error {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return errors.New("empty df output")
	}
	info := &DiskInfo{}
	started := false
	for _, line := range lines {
		fields := strings.Fields(line)
		if !started {
			if strings.HasPrefix(line, "Filesystem") {
				started = true
			}
			continue
		}
		if len(fields) < 6 {
			continue
		}
		// df -P -k: FS 1K-blocks Used Available Capacity Mounted
		size, e1 := strconv.ParseInt(fields[1], 10, 64)
		used, e2 := strconv.ParseInt(fields[2], 10, 64)
		avail, e3 := strconv.ParseInt(fields[3], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		pct := strings.TrimSuffix(fields[4], "%")
		usePct, _ := strconv.Atoi(pct)
		mount := strings.Join(fields[5:], " ")
		info.Mounts = append(info.Mounts, DiskMount{Filesystem: fields[0], SizeKB: size, UsedKB: used, AvailKB: avail, UsePercent: usePct, Mount: mount})
	}
	if len(info.Mounts) == 0 {
		return errors.New("no df rows parsed")
	}
	sort.SliceStable(info.Mounts, func(i, j int) bool { return info.Mounts[i].Mount < info.Mounts[j].Mount })
	snap.Disk = info
	return nil
}

func parseCPU(raw string, snap *Snapshot) error {
	info := &CPUInfo{}
	for _, line := range nonEmptyLines(raw) {
		t := strings.TrimSpace(line)
		if n, err := strconv.Atoi(t); err == nil && n > 0 {
			if info.Cores == 0 {
				info.Cores = n
			}
			continue
		}
		if strings.HasPrefix(strings.ToLower(t), "model name") || strings.Contains(t, "brand_string") {
			if i := strings.Index(t, ":"); i >= 0 {
				info.Model = strings.TrimSpace(t[i+1:])
			} else {
				info.Model = t
			}
			continue
		}
		// sysctl -n machdep.cpu.brand_string prints the model alone
		if info.Model == "" && !strings.Contains(t, "=") && len(t) > 3 {
			if _, err := strconv.ParseFloat(t, 64); err != nil {
				info.Model = t
			}
		}
	}
	if info.Cores == 0 && info.Model == "" {
		return errors.New("no cpu information parsed")
	}
	snap.CPU = info
	return nil
}

func parseMemory(raw string, snap *Snapshot) error {
	info := &MemoryInfo{}
	if strings.Contains(raw, "MemTotal") || strings.Contains(raw, "meminfo") || strings.Contains(raw, ":") && strings.Contains(raw, "kB") {
		for _, line := range nonEmptyLines(raw) {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			val, err := strconv.ParseInt(fields[1], 10, 64)
			if err != nil {
				continue
			}
			switch strings.TrimSuffix(fields[0], ":") {
			case "MemTotal":
				info.MemTotalKB = val
			case "MemAvailable":
				info.MemAvailableKB = val
			case "MemFree":
				info.MemFreeKB = val
			case "SwapTotal":
				info.SwapTotalKB = val
			case "SwapFree":
				info.SwapFreeKB = val
			}
		}
		if info.MemTotalKB > 0 {
			snap.Memory = info
			return nil
		}
	}
	// free -k: header line then Mem: and Swap:
	lines := nonEmptyLines(raw)
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "Mem:") || strings.HasPrefix(strings.TrimSpace(line), "Swap:") {
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			vals := make([]int64, 0, 6)
			for _, f := range fields[1:] {
				v, err := strconv.ParseInt(f, 10, 64)
				if err != nil {
					v = -1
				}
				vals = append(vals, v)
			}
			if fields[0] == "Mem:" && len(vals) >= 3 {
				info.MemTotalKB = vals[0]
				info.MemFreeKB = vals[2]
				if len(lines) > i+1 {
					sf := strings.Fields(lines[i+1])
					if len(sf) >= 4 && sf[0] == "Swap:" {
						st, _ := strconv.ParseInt(sf[1], 10, 64)
						sfree, _ := strconv.ParseInt(sf[3], 10, 64)
						info.SwapTotalKB, info.SwapFreeKB = st, sfree
					}
				}
				if len(vals) >= 6 {
					info.MemAvailableKB = vals[5]
				} else {
					info.MemAvailableKB = info.MemFreeKB
				}
			}
		}
	}
	if info.MemTotalKB > 0 {
		snap.Memory = info
		return nil
	}
	return errors.New("no memory information parsed")
}

func parseLoad(raw string, snap *Snapshot) error {
	info := &LoadInfo{}
	t := strings.TrimSpace(raw)
	// /proc/loadavg: 0.50 0.40 0.30 1/300 12345
	if strings.Contains(t, "/") && !strings.Contains(t, "load average") {
		fields := strings.Fields(t)
		if len(fields) >= 3 {
			one, e1 := strconv.ParseFloat(fields[0], 64)
			five, e2 := strconv.ParseFloat(fields[1], 64)
			fifteen, e3 := strconv.ParseFloat(fields[2], 64)
			if e1 == nil && e2 == nil && e3 == nil {
				info.One, info.Five, info.Fifteen = one, five, fifteen
				if len(fields) >= 4 {
					if parts := strings.Split(fields[3], "/"); len(parts) == 2 {
						info.Running, _ = strconv.Atoi(parts[0])
						info.Total, _ = strconv.Atoi(parts[1])
					}
				}
				snap.Load = info
				return nil
			}
		}
	}
	// uptime: ... load average: 0.50, 0.40, 0.30
	if i := strings.Index(t, "load average"); i >= 0 {
		rest := t[i+len("load average"):]
		rest = strings.TrimLeft(rest, ": ")
		parts := strings.Split(rest, ",")
		if len(parts) >= 3 {
			one, e1 := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
			five, e2 := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
			fifteen, e3 := strconv.ParseFloat(strings.TrimSpace(parts[2]), 64)
			if e1 == nil && e2 == nil && e3 == nil {
				info.One, info.Five, info.Fifteen = one, five, fifteen
				snap.Load = info
				return nil
			}
		}
	}
	return errors.New("no load average parsed")
}

func parseUptime(raw string, snap *Snapshot) error {
	t := strings.TrimSpace(raw)
	// /proc/uptime: "12345.67 98765.43"
	if fields := strings.Fields(t); len(fields) >= 1 && !strings.Contains(t, "up") {
		if secs, err := strconv.ParseFloat(fields[0], 64); err == nil {
			info := &UptimeInfo{Seconds: secs}
			if len(fields) >= 2 {
				info.IdleSeconds, _ = strconv.ParseFloat(fields[1], 64)
			}
			snap.Uptime = info
			return nil
		}
	}
	// uptime: "... up 3 days, 4:05, 2 users, load averages: ..." or "up 2 hours, 3 minutes"
	if i := strings.Index(t, " up "); i >= 0 {
		rest := strings.TrimSpace(t[i+4:])
		if j := strings.Index(rest, ",  load"); j >= 0 {
			rest = rest[:j]
		}
		if j := strings.Index(rest, " load average"); j >= 0 {
			rest = rest[:j]
		}
		if secs, ok := parseUptimeText(rest); ok {
			snap.Uptime = &UptimeInfo{Seconds: secs}
			return nil
		}
	}
	return errors.New("no uptime parsed")
}

func parseUptimeText(s string) (float64, bool) {
	var secs float64
	matched := false
	fields := strings.Fields(strings.NewReplacer(",", " ", "-", " ").Replace(s))
	for i := 0; i < len(fields); i++ {
		switch fields[i] {
		case "day", "days":
			if i > 0 {
				if v, err := strconv.ParseFloat(fields[i-1], 64); err == nil {
					secs += v * 86400
					matched = true
				}
			}
		case "hour", "hours", "hr", "hrs":
			if i > 0 {
				if v, err := strconv.ParseFloat(fields[i-1], 64); err == nil {
					secs += v * 3600
					matched = true
				}
			}
		case "min", "mins", "minute", "minutes":
			if i > 0 {
				if v, err := strconv.ParseFloat(fields[i-1], 64); err == nil {
					secs += v * 60
					matched = true
				}
			}
		}
		if strings.Contains(fields[i], ":") {
			parts := strings.Split(fields[i], ":")
			if len(parts) == 2 {
				h, e1 := strconv.ParseFloat(parts[0], 64)
				m, e2 := strconv.ParseFloat(parts[1], 64)
				if e1 == nil && e2 == nil {
					secs += h*3600 + m*60
					matched = true
				}
			}
		}
	}
	return secs, matched
}

func parseProcesses(raw string, snap *Snapshot, max int) error {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return errors.New("empty process list")
	}
	var out []Process
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.EqualFold(fields[0], "USER") {
			continue // ps aux header
		}
		var p Process
		if strings.EqualFold(fields[0], "PID") {
			continue
		}
		if _, err := strconv.Atoi(fields[0]); err == nil {
			// pid=,user=,pcpu=,pmem=,stat=,comm= format
			if len(fields) < 5 {
				continue
			}
			p.PID, _ = strconv.Atoi(fields[0])
			p.User = fields[1]
			p.CPUPercent, _ = strconv.ParseFloat(fields[2], 64)
			p.MemPercent, _ = strconv.ParseFloat(fields[3], 64)
			if len(fields) >= 6 {
				p.State = fields[4]
				p.Command = strings.Join(fields[5:], " ")
			} else {
				p.Command = fields[len(fields)-1]
			}
		} else if len(fields) >= 11 {
			// ps aux: USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND
			p.User = fields[0]
			pid, err := strconv.Atoi(fields[1])
			if err != nil {
				continue
			}
			p.PID = pid
			p.CPUPercent, _ = strconv.ParseFloat(fields[2], 64)
			p.MemPercent, _ = strconv.ParseFloat(fields[3], 64)
			p.State = fields[7]
			p.Command = strings.Join(fields[10:], " ")
		} else {
			continue
		}
		if p.PID > 0 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return errors.New("no process rows parsed")
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CPUPercent != out[j].CPUPercent {
			return out[i].CPUPercent > out[j].CPUPercent
		}
		return out[i].PID < out[j].PID
	})
	if len(out) > max {
		out = out[:max]
	}
	snap.Processes = out
	return nil
}

func parsePorts(raw string, snap *Snapshot) error {
	lines := nonEmptyLines(raw)
	var out []Port
	seen := map[string]bool{}
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		fields := strings.Fields(t)
		if len(fields) < 4 {
			continue
		}
		lower0 := strings.ToLower(fields[0])
		proto := ""
		var local, process string
		switch {
		case tcpLike(fields[0]):
			// ss -ltnp: State Recv-Q Send-Q Local Peer Process
			if len(fields) < 5 {
				continue
			}
			proto = "tcp"
			if strings.EqualFold(fields[0], "UNCONN") {
				proto = "udp"
			}
			local = fields[3]
			if len(fields) > 5 {
				process = strings.Join(fields[5:], " ")
			}
		case strings.HasPrefix(lower0, "tcp") || strings.HasPrefix(lower0, "udp"):
			// netstat -ltnp: Proto Recv-Q Send-Q Local Foreign State PID/Program
			if len(fields) < 5 {
				continue
			}
			if len(fields) >= 6 && !strings.EqualFold(fields[5], "LISTEN") {
				continue
			}
			proto = lower0
			local = fields[3]
			if len(fields) > 6 {
				process = strings.Join(fields[6:], " ")
			}
		default:
			continue
		}
		addr, port, ok := splitHostPort(local)
		if !ok {
			continue
		}
		key := proto + "|" + local
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Port{Proto: proto, Address: addr, Port: port, Process: cleanProcess(process)})
	}
	if len(out) == 0 {
		return errors.New("no listening ports parsed")
	}
	snap.Ports = out
	return nil
}

func tcpLike(s string) bool {
	switch strings.ToUpper(s) {
	case "LISTEN", "UNCONN", "ESTAB", "TIME-WAIT", "ESTABLISHED":
		return true
	}
	return false
}

func splitHostPort(s string) (string, int, bool) {
	// ss prints 0.0.0.0:22, [::]:22, *:22, 127.0.0.53%lo:53
	i := strings.LastIndex(s, ":")
	if i < 0 {
		return "", 0, false
	}
	host := s[:i]
	portStr := s[i+1:]
	if j := strings.Index(portStr, "%"); j >= 0 {
		portStr = portStr[:j]
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, false
	}
	return host, port, true
}

func cleanProcess(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	// users:(("sshd",pid=1,fd=3))
	if i := strings.Index(s, "users:"); i >= 0 {
		s = s[i:]
	}
	return s
}

func parseServices(raw string, snap *Snapshot) error {
	lines := nonEmptyLines(raw)
	if len(lines) == 0 {
		return errors.New("empty service list")
	}
	var out []Service
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "●") {
			t = strings.TrimSpace(strings.TrimPrefix(t, "●"))
		}
		fields := strings.Fields(t)
		if len(fields) == 0 {
			continue
		}
		if strings.HasPrefix(t, "LOAD") || strings.HasPrefix(t, "UNIT") || strings.HasPrefix(t, "Legend") || strings.HasPrefix(t, "To show") || strings.HasPrefix(t, "list") || strings.HasPrefix(t, "Loaded:") || strings.HasPrefix(t, "Active:") {
			continue
		}
		// service --status-all: " [ + ]  cron"
		if strings.HasPrefix(fields[0], "[") {
			joined := strings.Join(fields, " ")
			state := ""
			if strings.Contains(joined, "+") {
				state = "running"
			} else if strings.Contains(joined, "-") {
				state = "stopped"
			}
			if i := strings.LastIndex(joined, "]"); i >= 0 && i+1 < len(joined) {
				name := strings.TrimSpace(joined[i+1:])
				if name != "" {
					out = append(out, Service{Name: name, Active: state})
				}
			}
			continue
		}
		// systemctl list-units: UNIT LOAD ACTIVE SUB DESCRIPTION...
		if len(fields) >= 4 && strings.Contains(fields[0], ".") && (fields[1] == "loaded" || fields[1] == "not-found" || fields[1] == "masked") {
			svc := Service{Name: fields[0], Load: fields[1], Active: fields[2], Sub: fields[3]}
			if len(fields) > 4 {
				svc.Description = strings.Join(fields[4:], " ")
			}
			out = append(out, svc)
		}
	}
	if len(out) == 0 {
		return errors.New("no services parsed")
	}
	snap.Services = out
	return nil
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) != "" {
			out = append(out, line)
		}
	}
	return out
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}
