// Package batch executes one operation across a frozen set of targets with
// parallel, serial, rolling, canary and group strategies, failure thresholds
// and policy-blocked handling (Q50, Q51, Q131, Q132).
package batch

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"sync"
	"time"

	"mssh/internal/errcode"
)

// Strategies.
const (
	StrategyParallel = "parallel"
	StrategySerial   = "serial"
	StrategyRolling  = "rolling"
	StrategyCanary   = "canary"
	StrategyGroup    = "group"
)

// Policy handling modes when a target is blocked by policy (Q132).
const (
	OnPolicyPause     = "pause"
	OnPolicySkip      = "skip"
	OnPolicyTerminate = "terminate"
)

// Outcome statuses reported per target.
const (
	StatusSucceeded = "succeeded"
	StatusFailed    = "failed"
	StatusSkipped   = "skipped"
	StatusUnknown   = "unknown"
)

// Target is one frozen batch target.
type Target struct {
	Name   string            `json:"name"`
	Groups []string          `json:"groups,omitempty"`
	Tags   map[string]string `json:"tags,omitempty"`
}

// Outcome is the result for one target.
type Outcome struct {
	Target        string `json:"target"`
	TaskID        string `json:"task_id,omitempty"`
	Status        string `json:"status"`
	ExitCode      int    `json:"exit_code,omitempty"`
	Output        string `json:"output,omitempty"`
	Error         string `json:"error,omitempty"`
	PolicyBlocked bool   `json:"policy_blocked,omitempty"`
}

// Runner executes the operation on one target. It must not mutate targets.
type Runner func(ctx context.Context, target Target) Outcome

// Options control scheduling (Q51).
type Options struct {
	Strategy         string        `json:"strategy,omitempty"`
	Concurrency      int           `json:"concurrency,omitempty"` // parallel width; default 1
	BatchSize        int           `json:"batch_size,omitempty"`  // rolling batch size; default 1
	Canary           int           `json:"canary,omitempty"`      // leading targets; default 1
	Interval         time.Duration `json:"interval,omitempty"`    // wait between batches/canary/groups
	FailureThreshold int           `json:"failure_threshold,omitempty"`
	FailureRatio     float64       `json:"failure_ratio,omitempty"` // 0..1
	OnPolicy         string        `json:"on_policy,omitempty"`     // pause | skip | terminate
}

// Plan is the frozen target list and scheduling options of one batch.
type Plan struct {
	Targets []Target `json:"targets"`
	Options Options  `json:"options"`
	Digest  string   `json:"digest"`
}

// Result is the batch outcome.
type Result struct {
	Status        string    `json:"status"` // succeeded | failed | unknown | paused | terminated | cancelled
	Targets       []Outcome `json:"targets"`
	Succeeded     int       `json:"succeeded"`
	Failed        int       `json:"failed"`
	Skipped       int       `json:"skipped"`
	Unknown       int       `json:"unknown"`
	Stopped       bool      `json:"stopped,omitempty"`
	StoppedReason string    `json:"stopped_reason,omitempty"`
}

// Freeze deduplicates and sorts targets so the plan is deterministic and
// independent of later configuration changes (Q50).
func Freeze(targets []Target) []Target {
	seen := map[string]bool{}
	out := make([]Target, 0, len(targets))
	for _, t := range targets {
		if t.Name == "" || seen[t.Name] {
			continue
		}
		seen[t.Name] = true
		if len(t.Groups) > 0 {
			g := append([]string(nil), t.Groups...)
			sort.Strings(g)
			t.Groups = g
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Digest hashes the frozen targets and content parts so an approval is bound
// to exactly what will run (Q131).
func Digest(targets []Target, parts ...string) string {
	h := sha256.New()
	for _, t := range targets {
		h.Write([]byte("target:" + t.Name))
		g := append([]string(nil), t.Groups...)
		sort.Strings(g)
		for _, grp := range g {
			h.Write([]byte("g:" + grp))
		}
		h.Write([]byte{0})
	}
	for _, p := range parts {
		h.Write([]byte("part:" + p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Normalize validates and fills scheduling defaults.
func Normalize(opts Options) (Options, error) {
	if opts.Strategy == "" {
		opts.Strategy = StrategyParallel
	}
	switch opts.Strategy {
	case StrategyParallel, StrategySerial, StrategyRolling, StrategyCanary, StrategyGroup:
	default:
		return opts, errcode.New(errcode.CodeInvalidArgument, "unknown batch strategy "+opts.Strategy)
	}
	if opts.Concurrency == 0 {
		opts.Concurrency = 1
	}
	if opts.Concurrency < 0 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "concurrency must be positive")
	}
	if opts.BatchSize == 0 {
		opts.BatchSize = 1
	}
	if opts.BatchSize < 0 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "batch_size must be positive")
	}
	if opts.Canary == 0 {
		opts.Canary = 1
	}
	if opts.Canary < 0 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "canary must be positive")
	}
	if opts.Interval < 0 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "interval must not be negative")
	}
	if opts.FailureThreshold < 0 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "failure_threshold must not be negative")
	}
	if opts.FailureRatio < 0 || opts.FailureRatio > 1 {
		return opts, errcode.New(errcode.CodeInvalidArgument, "failure_ratio must be between 0 and 1")
	}
	if opts.OnPolicy == "" {
		opts.OnPolicy = OnPolicyPause
	}
	switch opts.OnPolicy {
	case OnPolicyPause, OnPolicySkip, OnPolicyTerminate:
	default:
		return opts, errcode.New(errcode.CodeInvalidArgument, "on_policy must be pause, skip or terminate")
	}
	return opts, nil
}

type indexedOutcome struct {
	idx int
	out Outcome
}

// Execute runs the frozen plan. Every target ends with exactly one outcome:
// succeeded, failed, skipped or unknown.
func Execute(ctx context.Context, plan Plan, opts Options, runner Runner) Result {
	opts, err := Normalize(opts)
	if err != nil {
		return Result{Status: StatusFailed, Stopped: true, StoppedReason: err.Error()}
	}
	n := len(plan.Targets)
	res := Result{Targets: make([]Outcome, n), Status: StatusSucceeded}
	if n == 0 {
		return Result{Status: StatusFailed, Stopped: true, StoppedReason: "no targets"}
	}
	for i, t := range plan.Targets {
		res.Targets[i] = Outcome{Target: t.Name, Status: StatusSkipped}
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	launched := make([]bool, n)
	completed, failed, unknown := 0, 0, 0
	halt := false
	haltStatus, haltReason := "", ""

	record := func(io indexedOutcome) {
		mu.Lock()
		defer mu.Unlock()
		out := io.out
		if out.Target == "" {
			out.Target = plan.Targets[io.idx].Name
		}
		if out.PolicyBlocked {
			switch opts.OnPolicy {
			case OnPolicySkip:
				out.Status = StatusSkipped
				if out.Error == "" {
					out.Error = "blocked by policy"
				}
			case OnPolicyPause:
				out.Status = StatusSkipped
				if out.Error == "" {
					out.Error = "blocked by policy"
				}
				halt, haltStatus, haltReason = true, "paused", "policy blocked target "+out.Target
			case OnPolicyTerminate:
				out.Status = StatusSkipped
				if out.Error == "" {
					out.Error = "blocked by policy"
				}
				halt, haltStatus, haltReason = true, "terminated", "policy blocked target "+out.Target
			}
		}
		out.Status = normalizeStatus(out.Status)
		res.Targets[io.idx] = out
		completed++
		switch out.Status {
		case StatusFailed:
			failed++
		case StatusUnknown:
			unknown++
		}
		if !halt {
			if opts.FailureThreshold > 0 && failed+unknown >= opts.FailureThreshold {
				halt, haltStatus, haltReason = true, "failed", "failure threshold reached"
			} else if opts.FailureRatio > 0 && completed > 0 && float64(failed+unknown)/float64(completed) >= opts.FailureRatio {
				halt, haltStatus, haltReason = true, "failed", "failure ratio threshold reached"
			}
		}
	}
	sem := make(chan struct{}, opts.Concurrency)
	launch := func(idx int, limit chan struct{}) bool {
		select {
		case limit <- struct{}{}:
		case <-ctx.Done():
			return false
		}
		mu.Lock()
		stop := halt || ctx.Err() != nil
		mu.Unlock()
		if stop {
			<-limit
			return false
		}
		launched[idx] = true
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-limit }()
			out := runner(ctx, plan.Targets[idx])
			record(indexedOutcome{idx: idx, out: out})
		}()
		return true
	}
	isHalted := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return halt || ctx.Err() != nil
	}
	sleep := func(d time.Duration) bool {
		if d <= 0 {
			return ctx.Err() == nil
		}
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-t.C:
			return true
		case <-ctx.Done():
			return false
		}
	}
	runBatch := func(indexes []int, limit chan struct{}) bool {
		launchedAny := false
		for _, idx := range indexes {
			if isHalted() {
				break
			}
			if !launch(idx, limit) {
				break
			}
			launchedAny = true
		}
		wg.Wait()
		return launchedAny
	}
	all := make([]int, n)
	for i := range all {
		all[i] = i
	}
	switch opts.Strategy {
	case StrategyParallel:
		runBatch(all, sem)
	case StrategySerial:
		runBatch(all, make(chan struct{}, 1))
	case StrategyRolling:
		for start := 0; start < n; start += opts.BatchSize {
			if start > 0 {
				if isHalted() || !sleep(opts.Interval) {
					break
				}
			}
			end := start + opts.BatchSize
			if end > n {
				end = n
			}
			runBatch(all[start:end], sem)
		}
	case StrategyCanary:
		cn := opts.Canary
		if cn > n {
			cn = n
		}
		canaryLimit := make(chan struct{}, 1)
		for _, idx := range all[:cn] {
			if isHalted() {
				break
			}
			if !launch(idx, canaryLimit) {
				break
			}
			wg.Wait()
			mu.Lock()
			bad := res.Targets[idx].Status == StatusFailed || res.Targets[idx].Status == StatusUnknown
			if bad && !halt {
				halt, haltStatus, haltReason = true, "failed", "canary target failed"
			}
			mu.Unlock()
			if bad {
				break
			}
		}
		if !isHalted() && n > cn && sleep(opts.Interval) {
			runBatch(all[cn:], sem)
		}
	case StrategyGroup:
		groups := groupOrder(plan.Targets)
		for gi, gidx := range groups {
			if gi > 0 {
				if isHalted() || !sleep(opts.Interval) {
					break
				}
			}
			runBatch(gidx, sem)
		}
	}
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	finalStatus, finalReason := haltStatus, haltReason
	if ctx.Err() != nil {
		finalStatus, finalReason = "cancelled", "batch cancelled"
	} else if finalStatus == "" {
		switch {
		case failed > 0:
			finalStatus = StatusFailed
		case unknown > 0:
			finalStatus = StatusUnknown
		case completed == 0:
			finalStatus = "paused"
		default:
			finalStatus = StatusSucceeded
		}
	}
	failed, unknown = 0, 0
	for i := range res.Targets {
		if !launched[i] {
			reason := finalReason
			if reason == "" {
				reason = "not dispatched"
			}
			res.Targets[i] = Outcome{Target: plan.Targets[i].Name, Status: StatusSkipped, Error: reason}
		}
		switch res.Targets[i].Status {
		case StatusSucceeded:
			res.Succeeded++
		case StatusFailed:
			res.Failed++
			failed++
		case StatusSkipped:
			res.Skipped++
		case StatusUnknown:
			res.Unknown++
			unknown++
		}
	}
	res.Status = finalStatus
	if finalStatus != StatusSucceeded {
		res.Stopped = true
		res.StoppedReason = finalReason
	}
	return res
}

func normalizeStatus(s string) string {
	switch s {
	case StatusSucceeded, StatusFailed, StatusSkipped, StatusUnknown:
		return s
	case "ok", "success":
		return StatusSucceeded
	default:
		return StatusFailed
	}
}

// groupOrder partitions target indexes by their first sorted group; targets
// without a group form a trailing group.
func groupOrder(targets []Target) [][]int {
	byGroup := map[string][]int{}
	var names []string
	seen := map[string]bool{}
	for i, t := range targets {
		g := ""
		if len(t.Groups) > 0 {
			gs := append([]string(nil), t.Groups...)
			sort.Strings(gs)
			g = gs[0]
		}
		if !seen[g] {
			seen[g] = true
			names = append(names, g)
		}
		byGroup[g] = append(byGroup[g], i)
	}
	sort.Slice(names, func(i, j int) bool {
		if names[i] == "" {
			return false
		}
		if names[j] == "" {
			return true
		}
		return names[i] < names[j]
	})
	out := make([][]int, 0, len(names))
	for _, n := range names {
		out = append(out, byGroup[n])
	}
	return out
}
