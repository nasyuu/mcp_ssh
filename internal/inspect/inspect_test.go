package inspect

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type fakeRunner struct {
	outputs map[string]string
	errs    map[string]error
	seen    []string
}

func (f *fakeRunner) Run(_ context.Context, command string) (string, string, error) {
	f.seen = append(f.seen, command)
	if err := f.errs[command]; err != nil {
		return f.outputs[command], "stderr detail", err
	}
	return f.outputs[command], "", nil
}

func TestCollectParsesLinuxEvidence(t *testing.T) {
	r := &fakeRunner{outputs: map[string]string{
		"df -P -k": "Filesystem     1024-blocks    Used Available Capacity Mounted on\n/dev/sda1          100000   40000     60000      40% /\n/dev/sdb1          200000  150000     50000      75% /data extra\n",
		"nproc; grep -m1 'model name' /proc/cpuinfo; true": "8\nmodel name\t: Example CPU @ 2.00GHz\n",
		"cat /proc/meminfo": "MemTotal:        8000000 kB\nMemFree:         1000000 kB\nMemAvailable:    3000000 kB\nSwapTotal:       2000000 kB\nSwapFree:        1500000 kB\n",
		"cat /proc/loadavg": "0.50 0.40 0.30 1/300 12345\n",
		"cat /proc/uptime":  "12345.67 98765.43\n",
		"ps -eo pid=,user=,pcpu=,pmem=,stat=,comm= --sort=-pcpu": "   10 root  25.0  3.5 Ss  nginx\n  250 www    5.0  1.0 S   php-fpm\n",
		"ss -ltnp": "State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process\nLISTEN 0      128    0.0.0.0:22         0.0.0.0:*         users:((\"sshd\",pid=1,fd=3))\nLISTEN 0      511    [::]:443           [::]:*            users:((\"nginx\",pid=10,fd=4))\n",
		"systemctl list-units --type=service --no-pager --plain": "UNIT            LOAD   ACTIVE SUB     DESCRIPTION\nnginx.service   loaded active running A high performance web server\n",
	}}
	now := func() time.Time { return time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC) }
	snap := Collect(context.Background(), "node-1", r, Options{MaxProcesses: 1, Now: now})
	if len(snap.Errors) != 0 || len(snap.Unchecked) != 0 {
		t.Fatalf("errors = %+v unchecked=%v", snap.Errors, snap.Unchecked)
	}
	if snap.Host != "node-1" || !snap.CollectedAt.Equal(now()) {
		t.Fatalf("header = %+v", snap)
	}
	if snap.Disk == nil || len(snap.Disk.Mounts) != 2 || snap.Disk.Mounts[1].Mount != "/data extra" || snap.Disk.Mounts[1].UsedKB != 150000 || snap.Disk.Mounts[1].UsePercent != 75 {
		t.Fatalf("disk = %+v", snap.Disk)
	}
	if snap.CPU == nil || snap.CPU.Cores != 8 || !strings.Contains(snap.CPU.Model, "Example CPU") {
		t.Fatalf("cpu = %+v", snap.CPU)
	}
	if snap.Memory == nil || snap.Memory.MemTotalKB != 8000000 || snap.Memory.MemAvailableKB != 3000000 || snap.Memory.SwapFreeKB != 1500000 {
		t.Fatalf("memory = %+v", snap.Memory)
	}
	if snap.Load == nil || snap.Load.One != 0.5 || snap.Load.Fifteen != 0.3 || snap.Load.Total != 300 {
		t.Fatalf("load = %+v", snap.Load)
	}
	if snap.Uptime == nil || snap.Uptime.Seconds != 12345.67 {
		t.Fatalf("uptime = %+v", snap.Uptime)
	}
	if len(snap.Processes) != 1 || snap.Processes[0].PID != 10 || snap.Processes[0].Command != "nginx" {
		t.Fatalf("processes = %+v", snap.Processes)
	}
	if len(snap.Ports) != 2 || snap.Ports[0].Address != "0.0.0.0" || snap.Ports[0].Port != 22 || !strings.Contains(snap.Ports[0].Process, "sshd") || snap.Ports[1].Address != "[::]" || snap.Ports[1].Port != 443 {
		t.Fatalf("ports = %+v", snap.Ports)
	}
	if len(snap.Services) != 1 || snap.Services[0].Name != "nginx.service" || snap.Services[0].Sub != "running" {
		t.Fatalf("services = %+v", snap.Services)
	}
	if len(snap.Raw) != 8 || snap.Raw["disk"] == "" {
		t.Fatalf("raw keys = %v", snap.Raw)
	}
}

func TestCollectFallbacksAndFailuresKeepRaw(t *testing.T) {
	r := &fakeRunner{
		outputs: map[string]string{
			"ss -ltnp":          "Error: not found\n",
			"netstat -ltnp":     "Proto Recv-Q Send-Q Local Address Foreign Address State PID/Program name\ntcp 0 0 127.0.0.1:8080 0.0.0.0:* LISTEN 123/java\n",
			"cat /proc/loadavg": "garbage without numbers",
			"uptime":            " 10:00:00 up 2 days,  3:04,  2 users,  load average: 1.25, 0.50, 0.25\n",
			"ps -eo pid=,user=,pcpu=,pmem=,stat=,comm= --sort=-pcpu": "USER PID %CPU %MEM VSZ RSS TTY STAT START TIME COMMAND\nroot 1 0.1 0.2 1000 200 ? Ss 10:00 0:00 /sbin/init\n",
			"df -P -k": "not a df output",
		},
		errs: map[string]error{
			"ss -ltnp": errors.New("exit status 1"),
		},
	}
	snap := Collect(context.Background(), "node-2", r, Options{Probes: []string{"ports", "load", "uptime", "processes", "disk"}})
	if snap.Load == nil || snap.Load.One != 1.25 {
		t.Fatalf("load fallback = %+v", snap.Load)
	}
	if snap.Uptime == nil || snap.Uptime.Seconds != 2*86400+3*3600+4*60 {
		t.Fatalf("uptime fallback = %+v", snap.Uptime)
	}
	if len(snap.Ports) != 1 || snap.Ports[0].Port != 8080 || !strings.Contains(snap.Ports[0].Process, "java") {
		t.Fatalf("ports fallback = %+v", snap.Ports)
	}
	// ps fallback is ps aux format but the first attempt output is ps aux-like; parse should still succeed
	if len(snap.Processes) != 1 || snap.Processes[0].PID != 1 {
		t.Fatalf("processes = %+v", snap.Processes)
	}
	// disk unparseable: error recorded, raw kept, unchecked listed
	if snap.Disk != nil {
		t.Fatalf("disk should be nil: %+v", snap.Disk)
	}
	if len(snap.Unchecked) != 1 || snap.Unchecked[0] != "disk" {
		t.Fatalf("unchecked = %v", snap.Unchecked)
	}
	if len(snap.Errors) != 1 || snap.Errors[0].Probe != "disk" || !strings.Contains(snap.Errors[0].Error, "df") {
		t.Fatalf("errors = %+v", snap.Errors)
	}
	if snap.Raw["disk"] != "not a df output" {
		t.Fatalf("raw disk = %q", snap.Raw["disk"])
	}
	// ss failure: stderr retained as raw for the failed attempt (then replaced by netstat output? we keep final raw)
	if !strings.Contains(snap.Raw["ports"], "8080") {
		t.Fatalf("raw ports = %q", snap.Raw["ports"])
	}
}

func TestCollectNoRunnerAndUnknownProbe(t *testing.T) {
	snap := Collect(context.Background(), "node", nil, Options{Probes: []string{"disk"}})
	if len(snap.Errors) != 1 || len(snap.Unchecked) != 1 {
		t.Fatalf("no runner = %+v", snap)
	}
	r := &fakeRunner{outputs: map[string]string{}}
	snap = Collect(context.Background(), "node", r, Options{Probes: []string{"nope"}})
	if len(snap.Errors) != 1 || !strings.Contains(snap.Errors[0].Error, "unknown probe") {
		t.Fatalf("unknown probe = %+v", snap)
	}
}
