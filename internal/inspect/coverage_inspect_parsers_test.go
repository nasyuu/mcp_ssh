package inspect

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type TestCovMid2Runner struct {
	outputs map[string]string
	errs    map[string]error
}

func (r *TestCovMid2Runner) Run(ctx context.Context, cmd string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	if err := r.errs[cmd]; err != nil {
		return r.outputs[cmd], "stderr line one\nsecond", err
	}
	return r.outputs[cmd], "", nil
}

type TestCovMid2TimeoutError struct{}

func (TestCovMid2TimeoutError) Error() string { return "timed out" }
func (TestCovMid2TimeoutError) Timeout() bool { return true }

func TestCovMid2InspectParseMemory(t *testing.T) {
	var snap Snapshot
	// meminfo variant: malformed rows skipped, missing fields skipped.
	raw := "MemTotal:\nMemTotal: notanumber kB\nNoColon 5 kB\nMemTotal: 100 kB\nMemAvailable: 40 kB\nMemFree: 20 kB\nSwapTotal: 10 kB\nSwapFree: 5 kB\n"
	if err := parseMemory(raw, &snap); err != nil {
		t.Fatalf("meminfo parse: %v", err)
	}
	if snap.Memory == nil || snap.Memory.MemTotalKB != 100 || snap.Memory.MemFreeKB != 20 || snap.Memory.SwapTotalKB != 10 {
		t.Fatalf("meminfo = %+v", snap.Memory)
	}

	// free -k variant without kB marker.
	snap = Snapshot{}
	freeRaw := "              total        used        free      shared  buff/cache   available\nMem:        8000000     1000000     2000000        1000     5000000     3000000\nSwap:       2000000           0     2000000\n"
	if err := parseMemory(freeRaw, &snap); err != nil {
		t.Fatalf("free parse: %v", err)
	}
	if snap.Memory == nil || snap.Memory.MemTotalKB != 8000000 || snap.Memory.MemFreeKB != 2000000 || snap.Memory.MemAvailableKB != 3000000 || snap.Memory.SwapTotalKB != 2000000 || snap.Memory.SwapFreeKB != 2000000 {
		t.Fatalf("free = %+v", snap.Memory)
	}

	// free variant with non-numeric field and too-short lines.
	snap = Snapshot{}
	freeOdd := "Mem: 8000000 nope 2000000\nSwap: 1 2\n"
	if err := parseMemory(freeOdd, &snap); err != nil {
		t.Fatalf("odd free parse: %v", err)
	}
	if snap.Memory == nil || snap.Memory.MemTotalKB != 8000000 || snap.Memory.MemFreeKB != 2000000 {
		t.Fatalf("odd free = %+v", snap.Memory)
	}

	snap = Snapshot{}
	if err := parseMemory("Mem: 8000000 1\n", &snap); err == nil {
		t.Fatal("expected too-short free line error")
	}
	if err := parseMemory("MemTotal: 0 kB\nMem total: bad\n", &snap); err == nil {
		t.Fatalf("expected error, got %+v", snap.Memory)
	}
}

func TestCovMid2InspectParseServices(t *testing.T) {
	raw := strings.Join([]string{
		"● nginx.service loaded active running Web server",
		"LOAD   = Reflects",
		"UNIT LOAD ACTIVE SUB DESCRIPTION",
		"Legend: yes",
		"To show all installed unit files use 'systemctl list-unit-files'.",
		"list loading units",
		"Loaded: loaded",
		"Active: active",
		" [ + ]  cron",
		" [ - ]  ntp",
		"[ + ] ",
		"dbus.service    not-found inactive dead",
		"masked.service  masked    inactive dead",
		"short.service   loaded    active  running",
		"random words without a unit",
	}, "\n")
	var snap Snapshot
	if err := parseServices(raw, &snap); err != nil {
		t.Fatalf("parseServices: %v", err)
	}
	if len(snap.Services) != 6 {
		t.Fatalf("services = %+v", snap.Services)
	}
	if snap.Services[0].Name != "nginx.service" || snap.Services[1].Name != "cron" || snap.Services[1].Active != "running" ||
		snap.Services[2].Name != "ntp" || snap.Services[2].Active != "stopped" {
		t.Fatalf("services details = %+v", snap.Services)
	}
	if snap.Services[3].Load != "not-found" || snap.Services[5].Description != "" {
		t.Fatalf("services load/description = %+v", snap.Services)
	}
	if err := parseServices("  \n", &snap); err == nil {
		t.Fatal("expected empty service list error")
	}
	if err := parseServices("headers only\nUNIT LOAD ACTIVE SUB\n", &snap); err == nil {
		t.Fatal("expected no services parsed error")
	}
}

func TestCovMid2InspectParseUptimeText(t *testing.T) {
	cases := []struct {
		in   string
		want float64
		ok   bool
	}{
		{"3 days, 4:05", 3*86400 + 4*3600 + 5*60, true},
		{"2 hours, 3 minutes", 2*3600 + 3*60, true},
		{"1 day, 2 hrs, 3 mins, 4 minutes", 86400 + 2*3600 + 3*60 + 4*60, true},
		{"nope days, nope hours, nope minutes", 0, false},
		{"7:garbage", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		got, ok := parseUptimeText(tc.in)
		if ok != tc.ok || (ok && got != tc.want) {
			t.Errorf("parseUptimeText(%q) = %v,%v want %v,%v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
	var snap Snapshot
	if err := parseUptime("12345.5\n", &snap); err != nil || snap.Uptime.IdleSeconds != 0 {
		t.Fatalf("single-field uptime = %+v err=%v", snap.Uptime, err)
	}
	snap = Snapshot{}
	if err := parseUptime(" 10:00 up 2 hours, load average: 0.1, 0.2, 0.3", &snap); err != nil || snap.Uptime.Seconds != 7200 {
		t.Fatalf("uptime text = %+v err=%v", snap.Uptime, err)
	}
	snap = Snapshot{}
	if err := parseUptime("10:00 up 30 min,  load averages: 0.1", &snap); err != nil || snap.Uptime.Seconds != 1800 {
		t.Fatalf("uptime mac text = %+v err=%v", snap.Uptime, err)
	}
	if err := parseUptime("garbage", &snap); err == nil {
		t.Fatal("expected uptime parse error")
	}
}

func TestCovMid2InspectParseCPUAndDisk(t *testing.T) {
	var snap Snapshot
	if err := parseCPU("8\nmodel name\t: Example CPU\n", &snap); err != nil || snap.CPU.Cores != 8 || snap.CPU.Model != "Example CPU" {
		t.Fatalf("cpu model name = %+v err=%v", snap.CPU, err)
	}
	snap = Snapshot{}
	if err := parseCPU("1.5\nApple M1\n12\n", &snap); err != nil || snap.CPU.Model != "Apple M1" || snap.CPU.Cores != 12 {
		t.Fatalf("cpu plain model = %+v err=%v", snap.CPU, err)
	}
	snap = Snapshot{}
	if err := parseCPU("brand_string = Example\n", &snap); err != nil || snap.CPU.Model != "brand_string = Example" {
		t.Fatalf("cpu brand string = %+v err=%v", snap.CPU, err)
	}
	snap = Snapshot{}
	if err := parseCPU("model name\n", &snap); err != nil || snap.CPU.Model != "model name" {
		t.Fatalf("cpu no colon = %+v err=%v", snap.CPU, err)
	}
	if err := parseCPU("1.5\n", &snap); err == nil {
		t.Fatal("expected no cpu info error")
	}

	snap = Snapshot{}
	diskRaw := "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda1 100 40 60 40% /\nshort row\n/dev/sdb1 bad 1 2 3% /mnt\n"
	if err := parseDisk(diskRaw, &snap); err != nil || len(snap.Disk.Mounts) != 1 {
		t.Fatalf("disk = %+v err=%v", snap.Disk, err)
	}
	if err := parseDisk("   \n", &snap); err == nil {
		t.Fatal("expected empty df error")
	}
	if err := parseDisk("Filesystem 1024-blocks Used Available Capacity Mounted on\n", &snap); err == nil {
		t.Fatal("expected no df rows error")
	}
}

func TestCovMid2InspectParseProcesses(t *testing.T) {
	var snap Snapshot
	raw := strings.Join([]string{
		"USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND",
		"PID USER %CPU %MEM STAT COMMAND",
		"1 root 50.0 1.0 S /sbin/init",
		"20 root 10.0 2.0",
		"root 1 0.5 1.0 100 200 ? Ss 10:00 0:00 /sbin/init extra",
		"root notapid 0.1 0.1 100 200 ? Ss 10:00 0:00 ignored",
		"weird line",
		"2 www 5.0 1.0",
		"3 www 5.0 1.0",
	}, "\n")
	if err := parseProcesses(raw, &snap, 10); err != nil {
		t.Fatalf("parseProcesses: %v", err)
	}
	// pid format rows require >=5 fields: rows 3, 8, 9 qualify; ps aux row qualifies; invalid pid skipped.
	if len(snap.Processes) != 2 {
		t.Fatalf("processes = %+v", snap.Processes)
	}
	if snap.Processes[0].PID != 1 || snap.Processes[0].State != "S" || snap.Processes[0].Command != "/sbin/init" {
		t.Fatalf("pid format = %+v", snap.Processes[0])
	}
	if snap.Processes[1].Command != "/sbin/init extra" {
		t.Fatalf("ps aux format = %+v", snap.Processes[1])
	}
	if err := parseProcesses("  \n", &snap, 10); err == nil {
		t.Fatal("expected empty process list error")
	}
	if err := parseProcesses("USER PID\nonly header\n", &snap, 10); err == nil {
		t.Fatal("expected no processes parsed error")
	}
}

func TestCovMid2InspectParsePorts(t *testing.T) {
	var snap Snapshot
	raw := strings.Join([]string{
		"State Recv-Q Send-Q Local Address:Port Peer Address:Port Process",
		"UNCONN 0 0 0.0.0.0:53 0.0.0.0:* users:((\"dns\",pid=2))",
		"LISTEN 0 128 0.0.0.0:22 0.0.0.0:*",
		"tcp 0 0 127.0.0.1:8080 0.0.0.0:* LISTEN 123/java",
		"udp 0 0 127.0.0.1:9000 0.0.0.0:* 456/agent",
		"tcp 0 0 127.0.0.1:9090 0.0.0.0:* ESTABLISHED 789/x",
		"tcp 0 0 127.0.0.1:9999",
		"LISTEN 0 128 127.0.0.1:abc 0.0.0.0:*",
		"LISTEN 0 128 nocolon 0.0.0.0:*",
		"LISTEN 0 128 0.0.0.0:22 0.0.0.0:*",
		"LISTEN 0 128 0.0.0.0:22",
		"LISTEN 0 128",
		"bogus 0 0 0.0.0.0:7000 0.0.0.0:*",
	}, "\n")
	if err := parsePorts(raw, &snap); err != nil {
		t.Fatalf("parsePorts: %v", err)
	}
	if len(snap.Ports) != 3 {
		t.Fatalf("ports = %+v", snap.Ports)
	}
	if snap.Ports[0].Proto != "udp" || snap.Ports[0].Port != 53 || snap.Ports[0].Process == "" {
		t.Fatalf("unconn = %+v", snap.Ports[0])
	}
	if snap.Ports[1].Proto != "tcp" || snap.Ports[1].Port != 22 || snap.Ports[1].Process != "" {
		t.Fatalf("listen without process = %+v", snap.Ports[1])
	}
	if snap.Ports[2].Proto != "tcp" || snap.Ports[2].Port != 8080 || !strings.Contains(snap.Ports[2].Process, "java") {
		t.Fatalf("netstat tcp = %+v", snap.Ports[2])
	}
	if err := parsePorts("nothing here\n", &snap); err == nil {
		t.Fatal("expected no ports error")
	}
	if cleanProcess("   ") != "" || cleanProcess(" prefix users:((\"x\"))") != "users:((\"x\"))" {
		t.Fatal("cleanProcess unexpected")
	}
}

func TestCovMid2InspectCollectProbeEdges(t *testing.T) {
	// timeout error surfaces as timed out.
	r := &TestCovMid2Runner{outputs: map[string]string{}, errs: map[string]error{"df -P -k": TestCovMid2TimeoutError{}}}
	snap := Collect(context.Background(), "h", r, Options{Probes: []string{"disk"}})
	if len(snap.Errors) != 1 || !strings.Contains(snap.Errors[0].Error, "timed out") {
		t.Fatalf("timeout = %+v", snap.Errors)
	}

	// canceled context.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r = &TestCovMid2Runner{outputs: map[string]string{"df -P -k": "ok\n"}}
	snap = Collect(ctx, "h", r, Options{Probes: []string{"disk"}})
	if len(snap.Errors) != 1 || !strings.Contains(snap.Errors[0].Error, "context canceled") {
		t.Fatalf("cancel = %+v", snap.Errors)
	}

	// fallback note when the first command fails and the second parses.
	r = &TestCovMid2Runner{
		outputs: map[string]string{"cat /proc/meminfo": "garbage", "free -k": "Mem: 100 50 20\nSwap: 10 0 10\n"},
		errs:    map[string]error{"cat /proc/meminfo": errors.New("exit 1")},
	}
	snap = Collect(context.Background(), "h", r, Options{Probes: []string{"memory"}})
	if snap.Memory == nil || len(snap.Notes) == 0 || !strings.Contains(snap.Notes[0], "stderr") {
		t.Fatalf("fallback = memory=%+v notes=%v", snap.Memory, snap.Notes)
	}

	// empty output on every command.
	r = &TestCovMid2Runner{outputs: map[string]string{}}
	snap = Collect(context.Background(), "h", r, Options{Probes: []string{"cpu"}})
	if len(snap.Errors) != 1 || len(snap.Unchecked) != 1 || !strings.Contains(snap.Errors[0].Error, "cpu") {
		t.Fatalf("empty = %+v", snap)
	}

	// custom commands override defaults, and a successful parse records use of the override.
	r = &TestCovMid2Runner{outputs: map[string]string{"custom disk": "Filesystem x\n/dev/sda1 1 1 1 1% /\n"}}
	snap = Collect(context.Background(), "h", r, Options{Probes: []string{"disk"}, Commands: map[string][]string{"disk": {"custom disk"}}})
	if snap.Disk == nil || len(snap.Disk.Mounts) != 1 {
		t.Fatalf("custom command = %+v errors=%+v", snap.Disk, snap.Errors)
	}

	// firstLine helper.
	if firstLine("a\nb") != "a" || firstLine(" b ") != "b" || time.Since(time.Now()) > time.Second {
		t.Fatal("firstLine unexpected")
	}
}
