package batch

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func targets(names ...string) []Target {
	out := make([]Target, 0, len(names))
	for _, n := range names {
		out = append(out, Target{Name: n, Groups: []string{"web"}})
	}
	return out
}

func TestFreezeAndDigest(t *testing.T) {
	ts := targets("b", "a", "b", "c")
	frozen := Freeze(ts)
	if len(frozen) != 3 || frozen[0].Name != "a" || frozen[1].Name != "b" || frozen[2].Name != "c" {
		t.Fatalf("unexpected freeze: %+v", frozen)
	}
	d1 := Digest(frozen, "echo hi", "parallel")
	d2 := Digest(Freeze(targets("a", "b", "c")), "echo hi", "parallel")
	if d1 != d2 {
		t.Fatalf("digest not deterministic")
	}
	if d1 == Digest(frozen, "echo bye", "parallel") {
		t.Fatalf("digest ignores content")
	}
	if d1 == Digest(Freeze(targets("a", "b", "d")), "echo hi", "parallel") {
		t.Fatalf("digest ignores targets")
	}
}

func TestSerialOrder(t *testing.T) {
	var mu sync.Mutex
	var order []string
	res := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3")}, Options{Strategy: StrategySerial}, func(_ context.Context, tg Target) Outcome {
		mu.Lock()
		order = append(order, tg.Name)
		mu.Unlock()
		return Outcome{Status: StatusSucceeded}
	})
	if res.Status != StatusSucceeded || res.Succeeded != 3 || len(order) != 3 {
		t.Fatalf("unexpected result: %+v order=%v", res, order)
	}
	for i, want := range []string{"t1", "t2", "t3"} {
		if order[i] != want {
			t.Fatalf("serial order %v, want t1,t2,t3", order)
		}
	}
}

func TestParallelConcurrencyBound(t *testing.T) {
	var cur, max int32
	res := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4", "t5", "t6")}, Options{Strategy: StrategyParallel, Concurrency: 3}, func(_ context.Context, _ Target) Outcome {
		n := atomic.AddInt32(&cur, 1)
		for {
			m := atomic.LoadInt32(&max)
			if n <= m || atomic.CompareAndSwapInt32(&max, m, n) {
				break
			}
		}
		time.Sleep(15 * time.Millisecond)
		atomic.AddInt32(&cur, -1)
		return Outcome{Status: StatusSucceeded}
	})
	if res.Succeeded != 6 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if max > 3 || max < 2 {
		t.Fatalf("parallel width max=%d, want <=3 and >1", max)
	}
}

func TestRollingBatches(t *testing.T) {
	var mu sync.Mutex
	var order []string
	res := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategyRolling, BatchSize: 2, Concurrency: 2, Interval: 5 * time.Millisecond}, func(_ context.Context, tg Target) Outcome {
		mu.Lock()
		order = append(order, tg.Name)
		mu.Unlock()
		return Outcome{Status: StatusSucceeded}
	})
	if res.Status != StatusSucceeded || res.Succeeded != 4 {
		t.Fatalf("unexpected result: %+v", res)
	}
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	maxFirst := maxInt(pos["t1"], pos["t2"])
	minSecond := minInt(pos["t3"], pos["t4"])
	if maxFirst > minSecond {
		t.Fatalf("rolling did not respect batches: %v", order)
	}
}

func TestCanaryFailureSkipsRemainder(t *testing.T) {
	calls := int32(0)
	res := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3")}, Options{Strategy: StrategyCanary, Canary: 1}, func(_ context.Context, tg Target) Outcome {
		atomic.AddInt32(&calls, 1)
		if tg.Name == "t1" {
			return Outcome{Status: StatusFailed, Error: "boom"}
		}
		return Outcome{Status: StatusSucceeded}
	})
	if res.Status != StatusFailed || res.Failed != 1 || res.Skipped != 2 || res.Succeeded != 0 {
		t.Fatalf("unexpected result: %+v", res)
	}
	if calls != 1 {
		t.Fatalf("canary failure should stop promotion, calls=%d", calls)
	}
	if !res.Stopped || res.StoppedReason == "" {
		t.Fatalf("expected stopped reason: %+v", res)
	}
	// A passing canary promotes the rest.
	res = Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3")}, Options{Strategy: StrategyCanary, Canary: 1}, func(_ context.Context, _ Target) Outcome {
		return Outcome{Status: StatusSucceeded}
	})
	if res.Status != StatusSucceeded || res.Succeeded != 3 {
		t.Fatalf("unexpected canary promotion result: %+v", res)
	}
}

func TestGroupStrategyOrder(t *testing.T) {
	ts := []Target{{Name: "b1", Groups: []string{"b"}}, {Name: "a1", Groups: []string{"a"}}, {Name: "a2", Groups: []string{"a"}}, {Name: "b2", Groups: []string{"b"}}}
	var mu sync.Mutex
	var order []string
	res := Execute(context.Background(), Plan{Targets: ts}, Options{Strategy: StrategyGroup, Concurrency: 1}, func(_ context.Context, tg Target) Outcome {
		mu.Lock()
		order = append(order, tg.Name)
		mu.Unlock()
		return Outcome{Status: StatusSucceeded}
	})
	if res.Status != StatusSucceeded || res.Succeeded != 4 {
		t.Fatalf("unexpected result: %+v", res)
	}
	pos := map[string]int{}
	for i, n := range order {
		pos[n] = i
	}
	if maxInt(pos["a1"], pos["a2"]) > minInt(pos["b1"], pos["b2"]) {
		t.Fatalf("groups not sequential: %v", order)
	}
}

func TestFailureThresholdStopsDispatch(t *testing.T) {
	calls := int32(0)
	res := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategySerial, FailureThreshold: 2}, func(_ context.Context, tg Target) Outcome {
		atomic.AddInt32(&calls, 1)
		if tg.Name == "t1" || tg.Name == "t2" {
			return Outcome{Status: StatusFailed, Error: "boom"}
		}
		return Outcome{Status: StatusSucceeded}
	})
	if res.Failed != 2 || res.Skipped != 2 || res.Status != StatusFailed {
		t.Fatalf("unexpected guard result: %+v", res)
	}
	if calls != 2 {
		t.Fatalf("dispatch should stop at threshold, calls=%d", calls)
	}
	// Ratio threshold: 1 failure out of 1 completed hits 0.5.
	calls = 0
	res = Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategySerial, FailureRatio: 0.5}, func(_ context.Context, _ Target) Outcome {
		atomic.AddInt32(&calls, 1)
		return Outcome{Status: StatusFailed, Error: "boom"}
	})
	if res.Failed != 1 || res.Skipped != 3 || calls != 1 {
		t.Fatalf("unexpected ratio guard result: %+v calls=%d", res, calls)
	}
}

func TestPolicyHandlingModes(t *testing.T) {
	runner := func(_ context.Context, tg Target) Outcome {
		if tg.Name == "t2" {
			return Outcome{Status: StatusFailed, Error: "denied by policy", PolicyBlocked: true}
		}
		return Outcome{Status: StatusSucceeded}
	}
	pause := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategySerial, OnPolicy: OnPolicyPause}, runner)
	if pause.Status != "paused" || pause.Skipped != 3 || pause.Succeeded != 1 {
		t.Fatalf("pause: %+v", pause)
	}
	if pause.Targets[1].Status != StatusSkipped || !pause.Targets[1].PolicyBlocked {
		t.Fatalf("blocked target outcome: %+v", pause.Targets[1])
	}
	skip := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategySerial, OnPolicy: OnPolicySkip}, runner)
	if skip.Status != StatusSucceeded || skip.Skipped != 1 || skip.Succeeded != 3 {
		t.Fatalf("skip: %+v", skip)
	}
	term := Execute(context.Background(), Plan{Targets: targets("t1", "t2", "t3", "t4")}, Options{Strategy: StrategySerial, OnPolicy: OnPolicyTerminate}, runner)
	if term.Status != "terminated" || term.Skipped != 3 || term.Succeeded != 1 {
		t.Fatalf("terminate: %+v", term)
	}
}

func TestUnknownAndCancelled(t *testing.T) {
	unknown := Execute(context.Background(), Plan{Targets: targets("t1")}, Options{}, func(_ context.Context, _ Target) Outcome {
		return Outcome{Status: StatusUnknown, Error: "connection lost"}
	})
	if unknown.Unknown != 1 || unknown.Status != StatusUnknown {
		t.Fatalf("unknown: %+v", unknown)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cancelled := Execute(ctx, Plan{Targets: targets("t1", "t2")}, Options{}, func(_ context.Context, _ Target) Outcome {
		t.Fatalf("runner must not run on a cancelled context")
		return Outcome{}
	})
	if cancelled.Status != "cancelled" || cancelled.Skipped != 2 {
		t.Fatalf("cancelled: %+v", cancelled)
	}
	invalid := Execute(context.Background(), Plan{Targets: targets("t1")}, Options{Strategy: "bogus"}, func(context.Context, Target) Outcome { return Outcome{} })
	if invalid.Status != StatusFailed || invalid.StoppedReason == "" {
		t.Fatalf("invalid options must not execute: %+v", invalid)
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
