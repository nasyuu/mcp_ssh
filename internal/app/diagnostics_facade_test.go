package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/capture"
	"mssh/internal/config"
	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

func openDiagnosticsApp(t *testing.T, extra string) (*App, string) {
	t.Helper()
	dataDir := t.TempDir()
	body := "version: 1\nmode: operations\ncredential_store:\n  backend: file\n" + extra
	if err := os.WriteFile(filepath.Join(dataDir, "config.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	loader := config.NewLoader(config.LoaderOptions{DataDir: dataDir})
	cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
	if err != nil {
		t.Fatal(err)
	}
	a, err := Open(context.Background(), Options{DataDir: dataDir, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a, dataDir
}

func TestDiagnosticsCaptureLocalLifecycle(t *testing.T) {
	a := localApp(t)
	d := a.Diagnostics()
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

	if _, err := d.Capture(ctx, who, wire.CaptureRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty action err = %v", err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown action err = %v", err)
	}
	// Validation errors before capture creation.
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "start"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("start without name err = %v", err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "get", CaptureID: "absent"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("get absent err = %v", err)
	}

	now := time.Now()
	from := now.Add(-time.Hour)
	to := now.Add(time.Hour)
	res, err := d.Capture(ctx, who, wire.CaptureRequest{
		Action: "start", Name: "incident", Purpose: "diagnose", Tasks: []string{"t-1"},
		Sources: []capture.SourceInfo{{Node: "node", Source: "app"}}, From: &from, To: &to,
	})
	if err != nil || res.Capture == nil || res.Capture.ID == "" {
		t.Fatalf("start capture = %+v, %v", res, err)
	}
	id := res.Capture.ID
	if res.Capture.Purpose != "diagnose" || !res.Capture.Window.From.Equal(from) || !res.Capture.Window.To.Equal(to) {
		t.Fatalf("capture options not applied: %+v", res.Capture)
	}

	mres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "mark", CaptureID: id, Mark: &capture.Mark{Name: "deploy", Detail: "started"}})
	if err != nil || mres.Mark == nil || mres.Mark.Name != "deploy" || mres.Mark.By != "tester" {
		t.Fatalf("mark = %+v, %v", mres, err)
	}
	mres, err = d.Capture(ctx, who, wire.CaptureRequest{Action: "mark", CaptureID: id, Name: "fallback", Purpose: "detail fallback"})
	if err != nil || mres.Mark == nil || mres.Mark.Name != "fallback" || mres.Mark.Detail != "detail fallback" {
		t.Fatalf("mark fallback = %+v, %v", mres, err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "mark", CaptureID: id}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("mark missing name err = %v", err)
	}

	ev := diagnosis.TimelineEvent{ID: "e1", Node: "node", Source: "app", Time: now, Raw: "boom", Message: "boom"}
	ares, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "add_events", CaptureID: id, Events: []diagnosis.TimelineEvent{ev}})
	if err != nil || ares.Capture == nil || len(ares.Capture.Events) != 1 {
		t.Fatalf("add events = %+v, %v", ares, err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "add_events", CaptureID: "absent", Events: []diagnosis.TimelineEvent{ev}}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("add events absent err = %v", err)
	}

	gres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "get", CaptureID: id})
	if err != nil || gres.Capture == nil || gres.Capture.ID != id {
		t.Fatalf("get capture = %+v, %v", gres, err)
	}
	lres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "list"})
	if err != nil || len(lres.Summaries) != 1 {
		t.Fatalf("list captures = %+v, %v", lres, err)
	}
	sres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "summary", CaptureID: id})
	if err != nil || sres.Summary == nil || sres.Summary.ID != id {
		t.Fatalf("summary = %+v, %v", sres, err)
	}

	outDir := t.TempDir()
	eres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "export", CaptureID: id, Format: "json", OutDir: outDir, FileName: "incident.json"})
	if err != nil || eres.Export == nil || eres.Export.Path == "" {
		t.Fatalf("export = %+v, %v", eres, err)
	}
	if _, err := os.Stat(eres.Export.Path); err != nil {
		t.Fatalf("export file: %v", err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "export", CaptureID: "absent"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("export absent err = %v", err)
	}

	second, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "start", Name: "comparison"})
	if err != nil {
		t.Fatal(err)
	}
	cres, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "compare", CaptureID: id, CompareID: second.Capture.ID})
	if err != nil || cres.Compare == nil {
		t.Fatalf("compare = %+v, %v", cres, err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "compare", CaptureID: "absent", CompareID: second.Capture.ID}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("compare absent err = %v", err)
	}

	stop, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "stop", CaptureID: id})
	if err != nil || stop.Capture == nil || stop.Capture.Status != capture.StatusStopped {
		t.Fatalf("stop = %+v, %v", stop, err)
	}
	if _, err := d.Capture(ctx, who, wire.CaptureRequest{Action: "stop", CaptureID: "absent"}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("stop absent err = %v", err)
	}

	if got := d.clientOf(appContextWith(who), policy.ClientInfo{}); got.Name != who.Name {
		t.Fatalf("clientOf context = %+v", got)
	}
	if got := d.clientOf(ctx, who); got.Name != who.Name {
		t.Fatalf("clientOf explicit = %+v", got)
	}
	if got := d.clientOf(ctx, policy.ClientInfo{}); got.Name != "" {
		t.Fatalf("clientOf empty = %+v", got)
	}
	if errcode.Code(captureErr(capture.ErrNotFound)) != errcode.CodeNotFound {
		t.Fatal("captureErr must preserve ErrNotFound code")
	}
	if errcode.Code(captureErr(errors.New("other"))) != errcode.CodeInvalidArgument {
		t.Fatal("captureErr other must map to INVALID_ARGUMENT")
	}
}

func appContextWith(c policy.ClientInfo) context.Context { return WithClient(context.Background(), c) }

func TestDiagnosticsResolveSourcesAndValidation(t *testing.T) {
	logFile := filepath.Join(t.TempDir(), "app.log")
	a, _ := openDiagnosticsApp(t, `
log_profiles:
  - name: app
    kind: file
    path: `+logFile+`
    format: text
    timezone: UTC
  - name: extra
    kind: file
    paths: [`+logFile+`]
hosts:
  - name: node
    address: 127.0.0.1
    user: ops
    groups: [group-a]
    log_profiles: [extra]
groups:
  - name: group-a
    log_profiles: [app]
`)
	d := a.Diagnostics()
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}

	// Explicit sources get default names and kind.
	out, err := d.resolveSources("node", []logsource.Source{{Path: "/x.log"}, {Kind: "command", Name: "cmd"}}, "", "")
	if err != nil || len(out) != 2 || out[0].Name != "/x.log" || out[0].Kind != "file" || out[1].Name != "cmd" {
		t.Fatalf("explicit sources = %+v, %v", out, err)
	}
	// Host profile is used when no explicit profile is requested.
	out, err = d.resolveSources("node", nil, "", "")
	if err != nil || len(out) != 1 || out[0].Name != "extra" {
		t.Fatalf("host log profile = %+v, %v", out, err)
	}
	// A profile not listed on the host still resolves through the global table.
	out, err = d.resolveSources("other", nil, "app", "")
	if err != nil || len(out) != 1 || out[0].Name != "app" {
		t.Fatalf("explicit profile = %+v, %v", out, err)
	}
	if _, err := d.resolveSources("node", nil, "missing", ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("unknown profile err = %v", err)
	}
	// Unknown host without explicit profile falls back to all configured profiles.
	out, err = d.resolveSources("missing", nil, "", "")
	if err != nil || len(out) != 2 || out[0].Name != "app" || out[1].Name != "extra" {
		t.Fatalf("all profiles = %+v, %v", out, err)
	}
	if p, ok := profileByName(a.Config().LogProfiles, "app"); !ok || p.Path != logFile {
		t.Fatalf("profileByName = %+v, %v", p, ok)
	}
	if _, ok := profileByName(a.Config().LogProfiles, "nope"); ok {
		t.Fatal("profileByName unexpectedly found")
	}
	ls := logProfileToLogsource(a.Config().LogProfiles[0])
	if ls.Name != "app" || ls.Path != logFile || ls.Format != logsource.FormatText || ls.Timezone != "UTC" {
		t.Fatalf("logProfileToLogsource = %+v", ls)
	}
	if got := a.configSnapshot().LogProfiles; len(got) != 2 {
		t.Fatalf("config snapshot profiles = %d", len(got))
	}

	// Empty configuration has no sources to resolve.
	plain := localApp(t)
	if _, err := plain.Diagnostics().resolveSources("node", nil, "", ""); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("no configured sources err = %v", err)
	}

	// Validation paths before any network dial.
	if _, err := d.LogQuery(ctx, who, wire.LogQueryRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("LogQuery empty host err = %v", err)
	}
	if _, err := d.Inspect(ctx, who, wire.InspectRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("Inspect empty host err = %v", err)
	}
	if _, err := d.Diagnose(ctx, who, wire.DiagnoseRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("Diagnose empty host err = %v", err)
	}
	if _, err := d.LogQuery(ctx, who, wire.LogQueryRequest{Host: "unknown", Sources: []logsource.Source{{Name: "x", Kind: "file"}}}); errcode.Code(err) != errcode.CodeHostNotFound {
		t.Fatalf("LogQuery unknown host err = %v", err)
	}
	if _, err := d.LogWatch(ctx, who, wire.LogWatchRequest{}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("LogWatch empty action err = %v", err)
	}
	if _, err := d.LogWatch(ctx, who, wire.LogWatchRequest{Action: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("LogWatch unknown action err = %v", err)
	}
	if _, err := d.LogWatch(ctx, who, wire.LogWatchRequest{Action: "start"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("LogWatch start empty host err = %v", err)
	}
	if _, err := d.LogWatch(ctx, who, wire.LogWatchRequest{Action: "start", Host: "node", Profile: "missing"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("LogWatch unknown profile err = %v", err)
	}
	if _, err := d.LogWatch(ctx, who, wire.LogWatchRequest{Action: "start", Host: "unknown", Sources: []logsource.Source{{Name: "x", Kind: "file"}}}); errcode.Code(err) != errcode.CodeHostNotFound {
		t.Fatalf("LogWatch unknown host err = %v", err)
	}
	if _, _, _, err := d.dial(ctx, who, "unknown"); errcode.Code(err) != errcode.CodeHostNotFound {
		t.Fatalf("dial unknown host err = %v", err)
	}
	if err := d.authorize(ctx, who, policy.ActionLogRead, "", "x"); err != nil {
		t.Fatalf("authorize human: %v", err)
	}
}

func TestExecRunnerAdaptersWithoutConnection(t *testing.T) {
	r := &execRunner{}
	if _, err := r.run(context.Background(), "id"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("run nil conn err = %v", err)
	}
	if _, err := r.Exec(context.Background(), "id"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("Exec nil conn err = %v", err)
	}
	if _, _, err := r.Run(context.Background(), "id"); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("Run nil conn err = %v", err)
	}
	if _, err := (remoteOpener{runner: r}).Open(context.Background(), logsource.Source{Name: "x", Kind: "file", Path: "/tmp/x"}); err == nil {
		t.Fatal("remoteOpener.Open must fail without connection")
	}
	if _, err := (remoteOpener{runner: r}).Stat(context.Background(), logsource.Source{Name: "x", Kind: "file", Path: "/tmp/x"}); errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("remoteOpener.Stat nil conn err = %v", err)
	}
}

func TestDiagnosticsLogWatchActionsWithLocalWatcher(t *testing.T) {
	logDir := t.TempDir()
	logPath := filepath.Join(logDir, "app.log")
	if err := os.WriteFile(logPath, []byte("2026-03-01 10:00:00 ERROR first\n2026-03-01 10:00:01 ERROR second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := logsource.Source{Name: "app.log", Kind: "file", Path: "app.log", Format: logsource.FormatText}
	now := time.Date(2026, 3, 1, 10, 0, 2, 0, time.UTC)
	w, err := logwatch.New(logwatch.Config{
		Name: "local", Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: logDir},
		Triggers:     []logwatch.TriggerSpec{{ID: "err", Levels: []string{"error"}}},
		PollInterval: time.Hour, MaxEvents: 10, Now: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}

	a := localApp(t)
	d := a.Diagnostics()
	ctx := context.Background()
	who := policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}
	d.mu.Lock()
	d.seq = 1
	d.watches["w-1"] = &watchEntry{id: "w-1", watcher: w, sources: []logsource.Source{src}}
	d.mu.Unlock()

	check := func(action string, mutate func(*wire.LogWatchRequest)) (*wire.LogWatchResult, error) {
		req := wire.LogWatchRequest{Action: action, Watch: "w-1"}
		if mutate != nil {
			mutate(&req)
		}
		return d.LogWatch(ctx, who, req)
	}
	if _, err := check("stats", nil); err != nil {
		t.Fatalf("stats: %v", err)
	}
	if _, err := check("list", nil); err != nil {
		t.Fatalf("list: %v", err)
	}
	if _, err := check("events", func(r *wire.LogWatchRequest) { r.Limit = 1 }); err != nil {
		t.Fatalf("events: %v", err)
	}
	if res, err := check("events", func(r *wire.LogWatchRequest) { r.Limit = 1 }); err != nil || !res.Truncated || len(res.Events) != 1 {
		t.Fatalf("limited events = %+v, %v", res, err)
	}
	if res, err := check("pause", nil); err != nil || res.Watch == nil || !res.Watch.Stats.Paused {
		t.Fatalf("pause = %+v, %v", res, err)
	}
	if res, err := check("resume", nil); err != nil || res.Watch == nil || res.Watch.Stats.Paused {
		t.Fatalf("resume = %+v, %v", res, err)
	}
	if _, err := check("save_checkpoint", func(r *wire.LogWatchRequest) { r.Checkpoint = "bad name!" }); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid checkpoint err = %v", err)
	}
	if _, err := check("save_checkpoint", func(r *wire.LogWatchRequest) { r.Checkpoint = "cp1" }); err != nil {
		t.Fatalf("save checkpoint: %v", err)
	}
	tmp, err := check("temp_checkpoint", nil)
	if err != nil || !logwatch.ValidCheckpointName(tmp.Checkpoint) {
		t.Errorf("temporary checkpoint: %v", err)
	} else {
		if _, err := check("delete_checkpoint", func(r *wire.LogWatchRequest) { r.Checkpoint = tmp.Checkpoint }); err != nil {
			t.Error(err)
		}
		if _, err := d.checkpointStore().Load(tmp.Checkpoint); !os.IsNotExist(err) {
			t.Errorf("deleted checkpoint: %v", err)
		}
	}
	if res, err := check("checkpoints", nil); err != nil || !strings.Contains(res.Checkpoint, "cp1") {
		t.Fatalf("checkpoints = %+v, %v", res, err)
	}
	if _, err := check("load_checkpoint", func(r *wire.LogWatchRequest) { r.Checkpoint = "missing" }); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("load missing checkpoint err = %v", err)
	}
	if _, err := check("load_checkpoint", func(r *wire.LogWatchRequest) { r.Checkpoint = "cp1" }); err != nil {
		t.Fatalf("load checkpoint: %v", err)
	}
	if _, err := check("wait_trigger", nil); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("wait trigger missing id err = %v", err)
	}
	if _, err := check("wait_trigger", func(r *wire.LogWatchRequest) { r.Trigger = "nope" }); errcode.Code(err) != errcode.CodeCommandTimeout {
		t.Fatalf("wait unknown trigger err = %v", err)
	}
	if res, err := check("wait_trigger", func(r *wire.LogWatchRequest) { r.Trigger = "err" }); err != nil || res.Trigger != "err" {
		t.Fatalf("wait fired trigger = %+v, %v", res, err)
	}
	// Invalid and missing watch handles.
	if _, err := check("stats", func(r *wire.LogWatchRequest) { r.Watch = "" }); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("empty watch id err = %v", err)
	}
	if _, err := check("stats", func(r *wire.LogWatchRequest) { r.Watch = "w-999" }); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing watch id err = %v", err)
	}
	if _, err := check("stop", nil); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if _, err := check("stats", nil); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("stats after stop err = %v", err)
	}

	// close releases entries created by the service.
	w2, err := logwatch.New(logwatch.Config{Name: "two", Sources: []logsource.Source{src}, Opener: logsource.FileOpener{Root: logDir}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	d.watches["w-close"] = &watchEntry{id: "w-close", watcher: w2}
	d.mu.Unlock()
	d.close()
	d.mu.Lock()
	left := len(d.watches)
	d.mu.Unlock()
	if left != 0 {
		t.Fatalf("close left %d watchers", left)
	}
}

func TestCheckpointRejectsDifferentWatchTarget(t *testing.T) {
	d := localApp(t).Diagnostics()
	w, err := logwatch.New(logwatch.Config{Name: "node", Sources: []logsource.Source{{Name: "app", Kind: "file", Path: "app.log"}}, Opener: logsource.FileOpener{Root: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	d.watches["w-1"] = &watchEntry{id: "w-1", watcher: w, host: policy.HostInfo{Name: "node"}}
	store := d.checkpointStore()
	if err := store.Save("existing", logwatch.Checkpoint{Watch: "different"}); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"load_checkpoint", "save_checkpoint", "delete_checkpoint"} {
		_, err := d.LogWatch(t.Context(), policy.ClientInfo{Kind: "cli", Name: "tester", Human: true}, wire.LogWatchRequest{Action: action, Watch: "w-1", Checkpoint: "existing"})
		if errcode.Code(err) != errcode.CodePermissionDenied {
			t.Errorf("%s: %v", action, err)
		}
	}
	cp, err := store.Load("existing")
	if err != nil || cp.Watch != "different" {
		t.Fatalf("checkpoint changed: %v", err)
	}
}
