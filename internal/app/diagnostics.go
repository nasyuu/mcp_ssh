package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"mssh/internal/capture"
	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/host"
	"mssh/internal/inspect"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
	"mssh/internal/policy"
	"mssh/internal/sshx"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// Diagnostics is the Phase 07 facade: read-only host inspection, historical
// log queries, live log watching, operations capture and correlated
// diagnosis (Q57–Q74). It owns the capture manager and the running watches;
// both are released by Close.
type Diagnostics struct {
	a        *App
	captures *capture.Manager

	checkpointMu sync.Mutex
	mu           sync.Mutex
	watches      map[string]*watchEntry
	seq          int
}

type watchEntry struct {
	host    policy.HostInfo
	id      string
	watcher *logwatch.Watcher
	conn    *connect.Connection
	cancel  context.CancelFunc
	sources []logsource.Source
}

// newDiagnostics builds the diagnostics service. It is called from Open.
func newDiagnostics(a *App, dataDir string) (*Diagnostics, error) {
	m, err := capture.NewManager(capture.Options{
		DataDir:    dataDir,
		BundlesDir: filepath.Join(dataDir, "bundles"),
		Now:        a.now,
		Redactor:   a.redact,
	})
	if err != nil {
		return nil, err
	}
	return &Diagnostics{a: a, captures: m, watches: map[string]*watchEntry{}}, nil
}

// Diagnostics returns the diagnostics service of the application.
func (a *App) Diagnostics() *Diagnostics { return a.diag }

// Captures returns the capture manager (used by tests and CLI export).
func (d *Diagnostics) Captures() *capture.Manager { return d.captures }

func (d *Diagnostics) close() {
	d.mu.Lock()
	entries := make([]*watchEntry, 0, len(d.watches))
	for _, e := range d.watches {
		entries = append(entries, e)
	}
	d.watches = map[string]*watchEntry{}
	d.mu.Unlock()
	for _, e := range entries {
		e.watcher.Stop()
		if e.cancel != nil {
			e.cancel()
		}
		if e.conn != nil {
			_ = e.conn.Release()
		}
	}
}

func (a *App) configSnapshot() config.Config {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.snap == nil || a.snap.Config == nil {
		return config.Config{}
	}
	return *a.snap.Config
}

func (d *Diagnostics) clientOf(ctx context.Context, client policy.ClientInfo) policy.ClientInfo {
	if client.Name == "" {
		if c, ok := ClientFromContext(ctx); ok {
			return c
		}
	}
	return client
}

// authorizeDiagnostics enforces policy for a diagnostic action against a
// host target.
func (d *Diagnostics) authorize(ctx context.Context, client policy.ClientInfo, action, hostSpec, target string) error {
	client = d.clientOf(ctx, client)
	var hostInfo policy.HostInfo
	if hostSpec != "" {
		if hosts := d.a.Hosts(); hosts != nil {
			if t, err := hosts.Resolve(hostSpec, host.Call{}); err == nil {
				hostInfo = policy.HostInfo{Name: t.Name, Groups: t.Groups, Address: t.Address}
			}
		}
	}
	_, err := d.a.Authorize(ctx, policy.Request{
		Action: action,
		Client: client,
		Host:   hostInfo,
	}, Subject{Action: action, Target: target, Detail: map[string]string{"host": hostSpec}}, AuthorizeOptions{})
	return err
}

func (d *Diagnostics) dial(ctx context.Context, client policy.ClientInfo, hostSpec string) (*connect.Connection, host.Target, func(), error) {
	hosts := d.a.Hosts()
	if hosts == nil {
		return nil, host.Target{}, nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	target, err := hosts.Resolve(hostSpec, host.Call{})
	if err != nil {
		return nil, host.Target{}, nil, connect.ClassifyTargetError(err)
	}
	conn, err := d.a.Connect().Dial(ctx, hostSpec, host.Call{}, client)
	if err != nil {
		return nil, host.Target{}, nil, err
	}
	return conn, *target, func() { _ = conn.Release() }, nil
}

// --- command runner adapters ---------------------------------------------

type execRunner struct {
	conn *connect.Connection
}

func (r *execRunner) run(ctx context.Context, command string) (sshx.ExecResult, error) {
	if r.conn == nil {
		return sshx.ExecResult{}, errcode.New(errcode.CodeUnavailable, "no connection")
	}
	return r.conn.Exec(ctx, command, nil)
}

// Exec implements logsource.Runner for remote command sources.
func (r *execRunner) Exec(ctx context.Context, command string) ([]byte, error) {
	res, err := r.run(ctx, command)
	if err != nil {
		return nil, err
	}
	if res.ExitCode != nil && *res.ExitCode != 0 {
		return nil, errcode.New(errcode.CodeConnectionFailed, fmt.Sprintf("log command exited with code %d: %s", *res.ExitCode, strings.TrimSpace(res.Stderr)))
	}
	if res.StdoutTruncated {
		return nil, errcode.New(errcode.CodeConnectionFailed, "log command output exceeded the transfer limit; retry with a narrower log range")
	}
	return []byte(res.Stdout), nil
}

// Run implements inspect.Runner.
func (r *execRunner) Run(ctx context.Context, command string) (string, string, error) {
	res, err := r.run(ctx, command)
	if err != nil {
		return "", "", err
	}
	if res.ExitCode != nil && *res.ExitCode != 0 {
		return res.Stdout, res.Stderr, fmt.Errorf("command %q exited with code %d", command, *res.ExitCode)
	}
	return res.Stdout, res.Stderr, nil
}

// remoteOpener implements logsource.Opener and logsource.Stater over an
// exec runner so logwatch can follow remote files incrementally.
type remoteOpener struct {
	runner *execRunner
}

func (o remoteOpener) Open(ctx context.Context, src logsource.Source) (io.ReadCloser, error) {
	return logsource.CommandOpener{Runner: o.runner}.Open(ctx, src)
}

func (o remoteOpener) Stat(ctx context.Context, src logsource.Source) (logsource.FileStat, error) {
	cmd := fmt.Sprintf("stat -c '%%d %%i %%s %%Y' -- %s 2>/dev/null || stat -f '%%d %%i %%z %%m' -- %s", logsource.ShellQuote(src.Path), logsource.ShellQuote(src.Path))
	out, err := o.runner.Exec(ctx, cmd)
	if err != nil {
		return logsource.FileStat{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) < 4 {
		return logsource.FileStat{}, fmt.Errorf("logsource: unexpected stat output %q", strings.TrimSpace(string(out)))
	}
	dev, err1 := strconv.ParseUint(fields[0], 10, 64)
	ino, err2 := strconv.ParseUint(fields[1], 10, 64)
	size, err3 := strconv.ParseInt(fields[2], 10, 64)
	mtime, err4 := strconv.ParseInt(fields[3], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
		return logsource.FileStat{}, fmt.Errorf("logsource: bad stat output %q", strings.TrimSpace(string(out)))
	}
	return logsource.FileStat{Dev: dev, Ino: ino, Size: size, ModTime: time.Unix(mtime, 0)}, nil
}

// --- host inspection -----------------------------------------------------

// Inspect collects read-only host evidence (Q57).
func (d *Diagnostics) Inspect(ctx context.Context, client policy.ClientInfo, req wire.InspectRequest) (*inspect.Snapshot, error) {
	hostName := strings.TrimSpace(req.Host)
	if hostName == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "host is required")
	}
	client = d.clientOf(ctx, client)
	if err := d.authorize(ctx, client, policy.ActionHostRead, hostName, hostName); err != nil {
		return nil, err
	}
	conn, target, release, err := d.dial(ctx, client, hostName)
	if err != nil {
		return nil, err
	}
	defer release()
	runner := &execRunner{conn: conn}
	snap := inspect.Collect(ctx, target.Name, runner, inspect.Options{
		Probes:       req.Probes,
		MaxProcesses: req.MaxProcesses,
		Now:          d.a.now,
	})
	return snap, nil
}

// --- log query -----------------------------------------------------------

// resolveSources turns explicit sources, or profile references from the
// configuration, into concrete log sources (Q59).
func (d *Diagnostics) resolveSources(hostSpec string, explicit []logsource.Source, profile, temporaryPath string) ([]logsource.Source, error) {
	if len(explicit) > 0 {
		out := make([]logsource.Source, 0, len(explicit))
		for _, s := range explicit {
			if s.Name == "" {
				s.Name = s.Path
			}
			if s.Name == "" {
				s.Name = s.Kind
			}
			if s.Kind == "" {
				s.Kind = "file"
			}
			out = append(out, s)
		}
		return out, nil
	}
	cfg := d.a.configSnapshot()
	profiles := map[string]logsource.Profile{}
	for _, p := range cfg.LogProfiles {
		profiles[p.Name] = logProfileToLogsource(p)
	}
	// Host and group references extend the global profile table.
	hostRefs := hostSpec
	for _, h := range cfg.Hosts {
		if h.Name != hostRefs {
			continue
		}
		for _, g := range h.Groups {
			for _, grp := range cfg.Groups {
				if grp.Name != g {
					continue
				}
				for _, name := range grp.LogProfiles {
					if p, ok := profileByName(cfg.LogProfiles, name); ok {
						profiles[name] = logProfileToLogsource(p)
					}
				}
			}
		}
		for _, name := range h.LogProfiles {
			if p, ok := profileByName(cfg.LogProfiles, name); ok {
				profiles[name] = logProfileToLogsource(p)
			}
		}
	}
	var names []string
	switch {
	case profile != "":
		names = []string{profile}
	default:
		for _, h := range cfg.Hosts {
			if h.Name == hostSpec {
				names = append(names, h.LogProfiles...)
			}
		}
		if len(names) == 0 {
			for name := range profiles {
				names = append(names, name)
			}
			sort.Strings(names)
		}
	}
	if len(names) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "no log sources configured; provide sources or configure log_profiles")
	}
	var out []logsource.Source
	for i, name := range names {
		p, ok := profiles[name]
		if !ok {
			return nil, errcode.New(errcode.CodeInvalidArgument, "unknown log profile "+name)
		}
		tmp := ""
		if i == 0 {
			tmp = temporaryPath
		}
		out = append(out, logsource.SourcesFromProfile(p, tmp)...)
	}
	return out, nil
}

func profileByName(ps []config.LogProfile, name string) (config.LogProfile, bool) {
	for _, p := range ps {
		if p.Name == name {
			return p, true
		}
	}
	return config.LogProfile{}, false
}

func logProfileToLogsource(p config.LogProfile) logsource.Profile {
	return logsource.Profile{
		Name:      p.Name,
		Kind:      p.Kind,
		Path:      p.Path,
		Paths:     p.Paths,
		Format:    logsource.Format(p.Format),
		Timezone:  p.Timezone,
		Command:   p.Command,
		System:    p.System,
		Container: p.Container,
		Namespace: p.Namespace,
		Pod:       p.Pod,
		MaxDepth:  p.MaxDepth,
	}
}

func (d *Diagnostics) querySources(ctx context.Context, runner *execRunner, _ string, sources []logsource.Source, filter logsource.Filter, maxEvents int) ([]logsource.Event, []string, bool, error) {
	opts := logsource.QueryOptions{MaxEvents: maxEvents, MaxBytes: logsource.MaxQueryBytes}
	if maxEvents == 0 {
		// Diagnosis keeps its full-scan intent but remains bounded by the
		// engine's hard limits and reports truncation explicitly.
		opts.PageSize = logsource.MaxQueryEvents
	}
	res, names, err := d.querySourcesPage(ctx, runner, sources, filter, opts)
	return res.Events, names, res.Truncated, err
}

// LogQuery reads historical logs from a host (Q58–Q62).
func (d *Diagnostics) LogQuery(ctx context.Context, client policy.ClientInfo, req wire.LogQueryRequest) (*wire.LogQueryResult, error) {
	hostName := strings.TrimSpace(req.Host)
	if hostName == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "host is required")
	}
	client = d.clientOf(ctx, client)
	if err := d.authorize(ctx, client, policy.ActionLogRead, hostName, hostName); err != nil {
		return nil, err
	}
	if req.Discovery != nil {
		return d.discoverLogs(ctx, client, hostName, *req.Discovery)
	}
	sources, err := d.resolveSources(hostName, req.Sources, req.Profile, req.TemporaryPath)
	if err != nil {
		return nil, err
	}
	conn, target, release, err := d.dial(ctx, client, hostName)
	if err != nil {
		return nil, err
	}
	defer release()
	runner := &execRunner{conn: conn}
	opts := logsource.QueryOptions{
		Mode:      req.Mode,
		Context:   req.Context,
		Before:    req.Before,
		After:     req.After,
		PageSize:  req.PageSize,
		Cursor:    req.Cursor,
		MaxEvents: req.MaxEvents,
		MaxBytes:  req.MaxBytes,
	}
	res, names, err := d.querySourcesPage(ctx, runner, sources, req.Filter, opts)
	if err != nil {
		return nil, err
	}
	return &wire.LogQueryResult{Host: target.Name, Sources: names, Events: res.Events, Truncated: res.Truncated, NextCursor: res.NextCursor, HasMore: res.HasMore}, nil
}

// --- live log watch ------------------------------------------------------

// LogWatch drives live log watchers (Q63–Q68). Watchers belong to the
// daemon and survive client reconnects until stopped or the daemon closes.
func (d *Diagnostics) LogWatch(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	client = d.clientOf(ctx, client)
	action := req.Action
	if action == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "action is required")
	}
	switch action {
	case "start":
		return d.watchStart(ctx, client, req)
	case "stop":
		return d.watchStop(ctx, client, req)
	case "pause", "resume":
		return d.watchToggle(ctx, client, req, action == "pause")
	case "events":
		return d.watchEvents(ctx, client, req)
	case "stats":
		return d.watchStats(ctx, client, req)
	case "list":
		return d.watchList(client)
	case "save_checkpoint", "load_checkpoint", "temp_checkpoint", "delete_checkpoint", "checkpoints":
		return d.watchCheckpoint(ctx, client, req, action)
	case "wait_trigger":
		return d.watchWaitTrigger(ctx, client, req)
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown log watch action "+action)
	}
}

func (d *Diagnostics) watchStart(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	hostName := strings.TrimSpace(req.Host)
	if hostName == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "host is required")
	}
	if err := d.authorize(ctx, client, policy.ActionLogRead, hostName, hostName); err != nil {
		return nil, err
	}
	sources, err := d.resolveSources(hostName, req.Sources, req.Profile, "")
	if err != nil {
		return nil, err
	}
	conn, target, release, err := d.dial(ctx, client, hostName)
	if err != nil {
		return nil, err
	}
	interval := time.Duration(req.PollIntervalSeconds) * time.Second
	if interval <= 0 {
		interval = time.Second
	}
	maxEvents := req.MaxEvents
	if maxEvents <= 0 {
		maxEvents = 2000
	}
	opener := remoteOpener{runner: &execRunner{conn: conn}}
	cfg := logwatch.Config{
		Name:         target.Name,
		Sources:      sources,
		Opener:       opener,
		Filter:       req.Filter,
		Triggers:     req.Triggers,
		PollInterval: interval,
		MaxEvents:    maxEvents,
		Now:          d.a.now,
	}
	w, err := logwatch.New(cfg)
	if err != nil {
		release()
		return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid log watch configuration", err)
	}
	if req.Checkpoint != "" {
		if err := d.applyWatchCheckpoint(w, req.Checkpoint, false); err != nil {
			release()
			return nil, err
		}
	}
	watchCtx, cancel := context.WithCancel(context.Background())
	if err := w.Start(watchCtx); err != nil {
		cancel()
		release()
		return nil, errcode.Wrap(errcode.CodeUnavailable, "start log watch", err)
	}
	d.mu.Lock()
	d.seq++
	id := fmt.Sprintf("w-%d", d.seq)
	for d.watches[id] != nil {
		d.seq++
		id = fmt.Sprintf("w-%d", d.seq)
	}
	entry := &watchEntry{id: id, host: policy.HostInfo{Name: target.Name, Address: target.Address, Groups: target.Groups}, watcher: w, conn: conn, cancel: cancel, sources: sources}
	d.watches[id] = entry
	d.mu.Unlock()
	return &wire.LogWatchResult{Watch: watchInfo(entry)}, nil
}

func (d *Diagnostics) lookupWatch(ctx context.Context, client policy.ClientInfo, id string) (*watchEntry, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "watch is required")
	}
	d.mu.Lock()
	e := d.watches[id]
	d.mu.Unlock()
	if e == nil {
		return nil, errcode.New(errcode.CodeNotFound, "watch "+id+" not found")
	}
	// The request may omit or override Host. Only the resolved target of
	// the running watch identifies the resource being accessed.
	if _, err := d.a.Authorize(ctx, e.readRequest(client), Subject{Action: policy.ActionLogRead, Target: e.host.Name, Detail: map[string]string{"watch": e.id}}, AuthorizeOptions{}); err != nil {
		return nil, err
	}
	return e, nil
}

func (e *watchEntry) readRequest(client policy.ClientInfo) policy.Request {
	return policy.Request{Action: policy.ActionLogRead, Client: client, Host: e.host}
}

func watchInfo(e *watchEntry) *wire.LogWatchInfo {
	return &wire.LogWatchInfo{
		WatchID:  e.id,
		Name:     e.watcher.Name(),
		Stats:    e.watcher.Stats(),
		Triggers: e.watcher.Triggers(),
		Gaps:     e.watcher.Gaps(),
	}
}

func (d *Diagnostics) watchStop(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	e, err := d.lookupWatch(ctx, client, req.Watch)
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	delete(d.watches, e.id)
	d.mu.Unlock()
	e.watcher.Stop()
	stats := e.watcher.Stats()
	if e.cancel != nil {
		e.cancel()
	}
	if e.conn != nil {
		_ = e.conn.Release()
	}
	return &wire.LogWatchResult{Watch: &wire.LogWatchInfo{WatchID: e.id, Name: e.watcher.Name(), Stats: stats, Triggers: e.watcher.Triggers(), Gaps: e.watcher.Gaps()}}, nil
}

func (d *Diagnostics) watchToggle(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest, pause bool) (*wire.LogWatchResult, error) {
	e, err := d.lookupWatch(ctx, client, req.Watch)
	if err != nil {
		return nil, err
	}
	if pause {
		e.watcher.Pause()
	} else {
		e.watcher.Resume()
	}
	return &wire.LogWatchResult{Watch: watchInfo(e)}, nil
}

func (d *Diagnostics) watchEvents(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	e, err := d.lookupWatch(ctx, client, req.Watch)
	if err != nil {
		return nil, err
	}
	events, next, truncated := e.watcher.Events(req.SinceSeq)
	if req.Limit > 0 && len(events) > req.Limit {
		events = events[:req.Limit]
		if len(events) > 0 {
			next = events[len(events)-1].Seq
		}
		truncated = true
	}
	return &wire.LogWatchResult{Events: events, Cursor: next, Truncated: truncated, Gaps: e.watcher.Gaps()}, nil
}

func (d *Diagnostics) watchStats(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	e, err := d.lookupWatch(ctx, client, req.Watch)
	if err != nil {
		return nil, err
	}
	return &wire.LogWatchResult{Watch: watchInfo(e)}, nil
}

func (d *Diagnostics) watchList(client policy.ClientInfo) (*wire.LogWatchResult, error) {
	d.mu.Lock()
	entries := make([]*watchEntry, 0, len(d.watches))
	for _, e := range d.watches {
		entries = append(entries, e)
	}
	d.mu.Unlock()
	sort.Slice(entries, func(i, j int) bool { return entries[i].id < entries[j].id })
	out := make([]wire.LogWatchInfo, 0, len(entries))
	engine := d.a.Policy()
	for _, e := range entries {
		// Enumeration must not create approval requests for hidden watches.
		if engine == nil || engine.Decide(e.readRequest(client)).Effect != policy.Allow {
			continue
		}
		out = append(out, *watchInfo(e))
	}
	return &wire.LogWatchResult{Watches: out}, nil
}

func (d *Diagnostics) checkpointStore() logwatch.CheckpointStore {
	return logwatch.CheckpointStore{Dir: filepath.Join(d.a.opts.DataDir, "checkpoints")}
}

// checkpointVisible resolves the saved watch name rather than trusting a host
// supplied in the list request. Unknown targets stay hidden.
func (d *Diagnostics) checkpointVisible(client policy.ClientInfo, name string) bool {
	engine := d.a.Policy()
	if engine == nil || name == "" {
		return false
	}
	hosts := d.a.Hosts()
	if hosts != nil {
		if target, err := hosts.Resolve(name, host.Call{}); err == nil {
			h := policy.HostInfo{Name: target.Name, Address: target.Address, Groups: target.Groups}
			return engine.Decide(policy.Request{Action: policy.ActionLogRead, Client: client, Host: h}).Effect == policy.Allow
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, entry := range d.watches {
		if entry.watcher.Name() == name {
			return engine.Decide(entry.readRequest(client)).Effect == policy.Allow
		}
	}
	return false
}

// Serialize the ownership check and replacement across concurrent saves.
func (d *Diagnostics) saveWatchCheckpoint(store logwatch.CheckpointStore, name string, cp logwatch.Checkpoint) error {
	d.checkpointMu.Lock()
	defer d.checkpointMu.Unlock()
	previous, err := store.Load(name)
	if err == nil && previous.Watch != cp.Watch {
		return errcode.New(errcode.CodePermissionDenied, "checkpoint belongs to another target")
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return errcode.Wrap(errcode.CodeInternal, "check existing checkpoint", err)
	}
	if err := store.Save(name, cp); err != nil {
		return errcode.Wrap(errcode.CodeInternal, "save checkpoint", err)
	}
	return nil
}

func (d *Diagnostics) watchCheckpoint(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest, action string) (*wire.LogWatchResult, error) {
	store := d.checkpointStore()
	switch action {
	case "checkpoints":
		names, err := store.List()
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeInternal, "list checkpoints", err)
		}
		visible := names[:0]
		for _, name := range names {
			cp, err := store.Load(name)
			if err == nil && d.checkpointVisible(client, cp.Watch) {
				visible = append(visible, name)
			}
		}
		return &wire.LogWatchResult{Checkpoint: strings.Join(visible, ",")}, nil
	case "save_checkpoint", "temp_checkpoint":
		if action == "temp_checkpoint" {
			req.Checkpoint = logwatch.TempCheckpointName()
		}
		e, err := d.lookupWatch(ctx, client, req.Watch)
		if err != nil {
			return nil, err
		}
		if !logwatch.ValidCheckpointName(req.Checkpoint) {
			return nil, errcode.New(errcode.CodeInvalidArgument, "invalid checkpoint name")
		}
		if err := d.saveWatchCheckpoint(store, req.Checkpoint, e.watcher.Checkpoint()); err != nil {
			return nil, err
		}
		return &wire.LogWatchResult{Watch: watchInfo(e), Checkpoint: req.Checkpoint}, nil
	case "load_checkpoint", "delete_checkpoint":
		e, err := d.lookupWatch(ctx, client, req.Watch)
		if err != nil {
			return nil, err
		}
		if err := d.applyWatchCheckpoint(e.watcher, req.Checkpoint, action == "delete_checkpoint"); err != nil {
			return nil, err
		}
		return &wire.LogWatchResult{Watch: watchInfo(e), Checkpoint: req.Checkpoint}, nil
	}
	return nil, errcode.New(errcode.CodeInvalidArgument, "unknown checkpoint action")
}

func (d *Diagnostics) applyWatchCheckpoint(w *logwatch.Watcher, name string, remove bool) error {
	if !logwatch.ValidCheckpointName(name) {
		return errcode.New(errcode.CodeInvalidArgument, "invalid checkpoint name")
	}
	d.checkpointMu.Lock()
	defer d.checkpointMu.Unlock()
	store := d.checkpointStore()
	cp, err := store.Load(name)
	if err != nil {
		return errcode.Wrap(errcode.CodeNotFound, "load checkpoint", err)
	}
	if cp.Watch != w.Name() {
		return errcode.New(errcode.CodePermissionDenied, "checkpoint belongs to another target")
	}
	if remove {
		if err := store.Delete(name); err != nil {
			return errcode.Wrap(errcode.CodeInternal, "delete checkpoint", err)
		}
		return nil
	}
	w.Restore(cp)
	return nil
}

func (d *Diagnostics) watchWaitTrigger(ctx context.Context, client policy.ClientInfo, req wire.LogWatchRequest) (*wire.LogWatchResult, error) {
	e, err := d.lookupWatch(ctx, client, req.Watch)
	if err != nil {
		return nil, err
	}
	if req.Trigger == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "trigger is required")
	}
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	if err := e.watcher.WaitTrigger(ctx, req.Trigger); err != nil {
		return nil, errcode.Wrap(errcode.CodeCommandTimeout, "trigger did not fire", err)
	}
	// Firing a trigger only notifies; it never authorises an operation (Q68).
	return &wire.LogWatchResult{Watch: watchInfo(e), Trigger: req.Trigger}, nil
}

// --- capture -------------------------------------------------------------

// Capture drives capture records and local-only bundles (Q73–Q74).
func (d *Diagnostics) Capture(ctx context.Context, client policy.ClientInfo, req wire.CaptureRequest) (*wire.CaptureResult, error) {
	client = d.clientOf(ctx, client)
	action := req.Action
	if action == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "action is required")
	}
	owner := transfer.Owner(ctx)
	if owner == "" && client.Name != "" {
		// In-process callers have no IPC registration. Keep them in a separate namespace.
		owner = "local:" + client.Kind + ":" + client.Name
	}
	if owner == "" {
		return nil, errcode.New(errcode.CodePermissionDenied, "capture requires an authenticated client")
	}
	switch action {
	case "list", "stop", "summary", "get", "start", "mark", "add_events", "compare", "export":
		if err := d.authorize(ctx, client, policy.ActionLogRead, "", "capture."+action); err != nil {
			return nil, err
		}
		if action != "list" && action != "start" && !d.captures.OwnedBy(req.CaptureID, owner) {
			return nil, captureErr(capture.ErrNotFound)
		}
		if action == "compare" && !d.captures.OwnedBy(req.CompareID, owner) {
			return nil, captureErr(capture.ErrNotFound)
		}
	}
	switch action {
	case "start":
		opts := capture.StartOptions{
			Owner:   owner,
			Name:    req.Name,
			Purpose: req.Purpose,
			Sources: req.Sources,
			Tasks:   req.Tasks,
			By:      client.Name,
		}
		if req.From != nil || req.To != nil {
			w := capture.Window{}
			if req.From != nil {
				w.From = *req.From
			}
			if req.To != nil {
				w.To = *req.To
			}
			opts.Window = &w
		}
		c, err := d.captures.Start(opts)
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "start capture", err)
		}
		return &wire.CaptureResult{Capture: c}, nil
	case "mark":
		mark := capture.Mark{}
		if req.Mark != nil {
			mark = *req.Mark
		}
		if mark.Name == "" {
			mark.Name = req.Name
		}
		if mark.Detail == "" {
			mark.Detail = req.Purpose
		}
		mark.By = client.Name
		m, err := d.captures.AddMark(req.CaptureID, mark)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Mark: m}, nil
	case "stop":
		c, err := d.captures.Stop(req.CaptureID)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Capture: c, Summary: c.Summary()}, nil
	case "summary":
		sum, err := d.captures.Summary(req.CaptureID)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Summary: sum}, nil
	case "get":
		c, err := d.captures.Get(req.CaptureID)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Capture: c, Summary: c.Summary()}, nil
	case "list":
		return &wire.CaptureResult{Summaries: d.captures.ListOwned(owner)}, nil
	case "add_events":
		c, err := d.captures.AddEvents(req.CaptureID, req.Events)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Capture: c}, nil
	case "export":
		client = d.clientOf(ctx, client)
		if err := d.authorize(ctx, client, policy.ActionCaptureExport, "", req.CaptureID); err != nil {
			return nil, err
		}
		res, err := d.captures.Export(ctx, req.CaptureID, capture.ExportOptions{
			Format:   req.Format,
			OutDir:   req.OutDir,
			FileName: req.FileName,
			OmitRaw:  req.OmitRaw,
		})
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Export: res}, nil
	case "compare":
		if err := d.authorize(ctx, client, policy.ActionCaptureExport, "", req.CaptureID); err != nil {
			return nil, err
		}
		res, err := d.captures.Compare(req.CaptureID, req.CompareID, req.IgnoreFields)
		if err != nil {
			return nil, captureErr(err)
		}
		return &wire.CaptureResult{Compare: res}, nil
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown capture action "+action)
	}
}

func captureErr(err error) error {
	if errors.Is(err, capture.ErrNotFound) {
		return errcode.New(errcode.CodeNotFound, "capture not found")
	}
	return errcode.Wrap(errcode.CodeInvalidArgument, "capture", err)
}

// --- diagnosis -------------------------------------------------------------

// Diagnose gathers host evidence and logs, then builds a merged timeline,
// trace correlation and anomaly clusters (Q69–Q72). Missing evidence is
// reported, never fabricated.
func (d *Diagnostics) Diagnose(ctx context.Context, client policy.ClientInfo, req wire.DiagnoseRequest) (*wire.DiagnoseResult, error) {
	hostName := strings.TrimSpace(req.Host)
	if hostName == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "host is required")
	}
	client = d.clientOf(ctx, client)
	if err := d.authorize(ctx, client, policy.ActionLogRead, hostName, hostName); err != nil {
		return nil, err
	}
	result := &wire.DiagnoseResult{Host: hostName}
	var events []logsource.Event
	if len(req.Sources) > 0 || req.Profile != "" || !req.SkipLogs {
		var sources []logsource.Source
		if len(req.Sources) > 0 || req.Profile != "" {
			s, err := d.resolveSources(hostName, req.Sources, req.Profile, "")
			if err != nil {
				return nil, err
			}
			sources = s
			conn, target, release, err := d.dial(ctx, client, hostName)
			if err != nil {
				return nil, err
			}
			runner := &execRunner{conn: conn}
			evs, names, truncated, qerr := d.querySources(ctx, runner, target.Name, sources, req.Filter, req.MaxEvents)
			release()
			if qerr != nil {
				return nil, qerr
			}
			events = evs
			result.Sources = names
			result.Truncated = truncated
		}
	}
	if !req.SkipInspect && len(req.Sources) == 0 && req.Profile == "" {
		conn, target, release, err := d.dial(ctx, client, hostName)
		if err != nil {
			return nil, err
		}
		runner := &execRunner{conn: conn}
		if err := d.authorize(ctx, client, policy.ActionHostRead, hostName, hostName); err == nil {
			snap := inspect.Collect(ctx, target.Name, runner, inspect.Options{Probes: req.Probes, Now: d.a.now})
			result.Inspect = snap
		}
		release()
	}
	if events != nil {
		now := d.a.now()
		tl := diagnosis.BuildTimeline([]diagnosis.NodeEvents{{Node: hostName, Events: events, ObservedAt: now}}, diagnosis.TimelineOptions{Grouped: req.Grouped})
		fields := diagnosis.DefaultTraceFields()
		if req.TraceFields != nil {
			fields = *req.TraceFields
		}
		result.Timeline = tl
		result.Correlation = diagnosis.Correlate(tl.Events, fields)
		result.Clusters = diagnosis.ClusterAnomalies(tl.Events, diagnosis.ClusterOptions{})
	}
	return result, nil
}

// ReadRange uses fixed-size blocks so POSIX dd can seek directly on large
// regular files without GNU-specific byte flags. Discard alignment padding.
func (o remoteOpener) ReadRange(ctx context.Context, src logsource.Source, off int64, size int) ([]byte, error) {
	if off < 0 || size <= 0 || size > 4<<20 || src.Compressed || !isWatchFile(src.Kind) {
		return nil, errcode.New(errcode.CodeInvalidArgument, "invalid log file range")
	}
	if _, err := logsource.CommandFor(src); err != nil {
		return nil, err
	}
	block := int64(min(size, 64<<10))
	skip := off / block
	padding := int(off % block)
	blocks := (int64(padding+size) + block - 1) / block
	cmd := fmt.Sprintf("dd bs=%d skip=%d count=%d < %s", block, skip, blocks, logsource.ShellQuote(src.Path))
	result, err := o.runner.run(ctx, cmd)
	if err != nil {
		return nil, err
	}
	if result.ExitCode == nil || *result.ExitCode != 0 || result.StdoutTruncated {
		return nil, errcode.New(errcode.CodeConnectionFailed, "bounded log read failed; check dd and file access")
	}
	if len(result.Stdout) < padding+size {
		return nil, io.ErrUnexpectedEOF
	}
	return []byte(result.Stdout[padding : padding+size]), nil
}

// ReadArchiveRange reads a bounded range of a compressed archive's
// decompressed content through the remote command opener (Q58, Q75).
func (o remoteOpener) ReadArchiveRange(ctx context.Context, src logsource.Source, off int64, size int) ([]byte, error) {
	if off < 0 || size <= 0 || size > logsource.MaxRangeBytes || !isWatchFile(src.Kind) || !logsource.IsCompressedSource(src) {
		return nil, errcode.New(errcode.CodeInvalidArgument, "invalid log archive range")
	}
	src.Compressed = true
	return (logsource.CommandOpener{Runner: o.runner}).ReadArchiveRange(ctx, src, off, size)
}

func isWatchFile(kind string) bool { return kind == "" || kind == "file" || kind == "rotated" }
