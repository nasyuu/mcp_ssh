package container

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

func TestProcessesRuntimeArgsAndParsing(t *testing.T) {
	var got []string
	c := NewClient("docker", RunnerFunc(func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, int, error) {
		got = append([]string(nil), argv...)
		return []byte("PID PPID USER STAT ELAPSED %CPU %MEM COMMAND\n1 0 root S 00:01 0.0 0.1 /bin/sh\n42 1 app R 00:00 1.5 2.0 worker --token secret\n"), nil, 0, nil
	}))
	pl, err := c.Processes(context.Background(), "web")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docker", "top", "web", "-eo", "pid,ppid,user,stat,etime,pcpu,pmem,args"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("argv = %v, want %v", got, want)
	}
	if pl.Container != "web" || len(pl.Processes) != 2 || len(pl.Missing) != 0 {
		t.Fatalf("process list = %+v", pl)
	}
	p := pl.Processes[1]
	if p.PID != 42 || p.PPID != 1 || p.User != "app" || p.State != "R" || p.Elapsed != "00:00" || p.CPUPerc != "1.5" || p.MemPerc != "2.0" || p.Args != "worker --token secret" {
		t.Fatalf("process row = %+v", p)
	}

	var podmanArgv []string
	pc := NewClient("podman", RunnerFunc(func(_ context.Context, argv []string, _ []byte) ([]byte, []byte, int, error) {
		podmanArgv = append([]string(nil), argv...)
		return []byte("PID PPID USER STAT ELAPSED %CPU %MEM COMMAND\n7 1 root S 1 0.0 0.1 sleep\n"), nil, 0, nil
	}))
	if _, err := pc.Processes(context.Background(), "c1"); err != nil {
		t.Fatal(err)
	}
	wantPodman := []string{"podman", "top", "c1", "pid", "ppid", "user", "stat", "etime", "pcpu", "pmem", "args"}
	if !reflect.DeepEqual(podmanArgv, wantPodman) {
		t.Fatalf("podman argv = %v, want %v", podmanArgv, wantPodman)
	}
}

func TestProcessesMissingAndValidation(t *testing.T) {
	empty := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return []byte("PID PPID USER STAT ELAPSED %CPU %MEM COMMAND\n"), nil, 0, nil
	}))
	pl, err := empty.Processes(context.Background(), "web")
	if err != nil {
		t.Fatal(err)
	}
	if len(pl.Processes) != 0 || !reflect.DeepEqual(pl.Missing, []string{"processes"}) {
		t.Fatalf("empty list = %+v", pl)
	}
	if _, err := empty.Processes(context.Background(), " "); err == nil {
		t.Fatal("empty container id accepted")
	}

	bad := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return []byte("1 not-appid root S 0 0 0 cmd\n"), nil, 0, nil
	}))
	if _, err := bad.Processes(context.Background(), "web"); err == nil {
		t.Fatal("malformed ppid accepted")
	}

	failing := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		return nil, []byte("top not supported"), 1, nil
	}))
	if _, err := failing.Processes(context.Background(), "web"); err == nil {
		t.Fatal("runtime command failure ignored")
	} else {
		var ce *CommandError
		if !errors.As(err, &ce) || ce.Exit != 1 {
			t.Fatalf("error = %v", err)
		}
	}
}

func TestStatsSeriesValidationAndSamples(t *testing.T) {
	calls := 0
	c := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		calls++
		if calls == 1 {
			return []byte(`{"Name":"web","CPUPerc":"1.0%","MemUsage":"1MiB / 10MiB","MemPerc":"10%","NetIO":"1B / 2B","BlockIO":"0B / 0B","PIDs":"2"}` + "\n"), nil, 0, nil
		}
		return []byte(`{"Name":"web","CPUPerc":"2.0%","MemUsage":"2MiB / 10MiB","MemPerc":"20%","NetIO":"1B / 2B","BlockIO":"0B / 0B"}` + "\n"), nil, 0, nil
	}))
	series, err := c.StatsSeries(context.Background(), "web", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || series.Container != "web" || len(series.Samples) != 2 || series.Samples[1].CPUPerc != "2.0%" {
		t.Fatalf("series = %+v, calls=%d", series, calls)
	}
	if !reflect.DeepEqual(series.Missing, []string{"pids"}) {
		t.Fatalf("missing union = %v", series.Missing)
	}
	for _, tc := range []struct {
		count int
		iv    time.Duration
	}{{0, 0}, {61, 0}, {1, -time.Second}} {
		if _, err := c.StatsSeries(context.Background(), "web", tc.count, tc.iv); err == nil {
			t.Fatalf("invalid series %+v accepted", tc)
		}
	}
	if _, err := c.StatsSeries(context.Background(), " ", 1, 0); err == nil {
		t.Fatal("empty container id accepted")
	}
}

func TestStatsSeriesHonoursContextWhileWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	c := NewClient("docker", RunnerFunc(func(context.Context, []string, []byte) ([]byte, []byte, int, error) {
		calls++
		if calls == 1 {
			cancel()
		}
		return []byte(`{"Name":"web","CPUPerc":"1.0%","MemUsage":"1MiB / 10MiB","MemPerc":"10%","NetIO":"1B / 2B","BlockIO":"0B / 0B","PIDs":"2"}` + "\n"), nil, 0, nil
	}))
	series, err := c.StatsSeries(ctx, "web", 3, time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(series.Samples) != 1 || calls != 1 {
		t.Fatalf("series = %+v calls=%d", series, calls)
	}
}
