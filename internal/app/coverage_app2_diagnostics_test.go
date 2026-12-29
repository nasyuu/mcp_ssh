package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/app"
	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// covApp2DiagnosticsApp builds the SSH fixture with a log profile pointing
// at a temporary log file readable by the fixture host shell.
func covApp2DiagnosticsApp(t *testing.T) (*fixture, *app.App, string) {
	t.Helper()
	logFile := filepath.Join(t.TempDir(), "app.log")
	body := []byte("2026-03-01 10:00:00 ERROR boom alpha\n2026-03-01 10:00:01 INFO quiet alpha\n2026-03-01 10:00:02 ERROR boom beta\n")
	if err := os.WriteFile(logFile, body, 0o600); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, `
log_profiles:
  - name: app
    kind: file
    path: `+logFile+`
    format: text
    timezone: UTC
`)
	a := openApp(t, f)
	if err := a.Unlock(context.Background(), []byte(masterPass), true); err != nil {
		t.Fatalf("unlock: %v", err)
	}
	return f, a, logFile
}

// TestCovApp2DiagnosticsInspect collects a host snapshot over the isolated
// SSH fixture and checks the read-only evidence is populated or explicitly
// unavailable rather than failing the call.
func TestCovApp2DiagnosticsInspect(t *testing.T) {
	_, a, _ := covApp2DiagnosticsApp(t)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	snap, err := a.Diagnostics().Inspect(ctx, human, wire.InspectRequest{Host: "node", MaxProcesses: 5})
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if snap == nil || snap.Host != "node" {
		t.Fatalf("inspect snapshot = %+v", snap)
	}
	if _, err := a.Diagnostics().Inspect(ctx, human, wire.InspectRequest{Host: "ghost"}); errcode.Code(err) != errcode.CodeHostNotFound {
		t.Fatalf("inspect unknown host error = %v", err)
	}
}

// TestCovApp2DiagnosticsLogQuery pages historical log events and applies
// filters over an explicit file source and a configured profile.
func TestCovApp2DiagnosticsLogQuery(t *testing.T) {
	_, a, logFile := covApp2DiagnosticsApp(t)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	d := a.Diagnostics()
	src := logsource.Source{Name: "app", Kind: "file", Path: logFile, Format: logsource.FormatText}

	first, err := d.LogQuery(ctx, human, wire.LogQueryRequest{
		Host: "node", Sources: []logsource.Source{src},
		Filter: logsource.Filter{Keywords: []string{"ERROR"}}, PageSize: 1,
	})
	if err != nil {
		t.Fatalf("log query: %v", err)
	}
	if first.Host != "node" || len(first.Sources) != 1 || first.Sources[0] != "app" {
		t.Fatalf("log query header = %+v", first)
	}
	if len(first.Events) != 1 || !strings.Contains(first.Events[0].Raw, "boom alpha") {
		t.Fatalf("first page events = %+v", first.Events)
	}
	if !first.HasMore || first.NextCursor == 0 || !first.Truncated {
		t.Fatalf("paging state = %+v", first)
	}
	second, err := d.LogQuery(ctx, human, wire.LogQueryRequest{
		Host: "node", Sources: []logsource.Source{src},
		Filter: logsource.Filter{Keywords: []string{"ERROR"}}, PageSize: 1, Cursor: first.NextCursor,
	})
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(second.Events) != 1 || !strings.Contains(second.Events[0].Raw, "boom beta") {
		t.Fatalf("second page events = %+v", second.Events)
	}

	// The configured profile is used when no explicit source is requested; a
	// temporary path overrides the profile path.
	if res, err := d.LogQuery(ctx, human, wire.LogQueryRequest{Host: "node", Profile: "app"}); err != nil {
		t.Fatalf("profile query: %v", err)
	} else if len(res.Events) != 3 {
		t.Fatalf("profile query events = %d", len(res.Events))
	}
	if res, err := d.LogQuery(ctx, human, wire.LogQueryRequest{Host: "node", Profile: "app", TemporaryPath: logFile}); err != nil {
		t.Fatalf("temporary path query: %v", err)
	} else if len(res.Events) != 3 {
		t.Fatalf("temporary path events = %d", len(res.Events))
	}
	if _, err := d.LogQuery(ctx, human, wire.LogQueryRequest{Host: "node", Sources: []logsource.Source{{Name: "missing", Kind: "file", Path: filepath.Join(t.TempDir(), "absent.log")}}}); err == nil {
		t.Fatal("querying a missing log file should fail")
	}
}

// TestCovApp2DiagnosticsDiagnose covers correlated diagnosis with log events
// and the inspect-only / skipped-evidence branches.
func TestCovApp2DiagnosticsDiagnose(t *testing.T) {
	_, a, logFile := covApp2DiagnosticsApp(t)
	ctx := context.Background()
	human := policy.ClientInfo{Kind: "cli", Name: "operator", Human: true}
	d := a.Diagnostics()
	src := logsource.Source{Name: "app", Kind: "file", Path: logFile, Format: logsource.FormatText}
	fields := diagnosis.DefaultTraceFields()

	res, err := d.Diagnose(ctx, human, wire.DiagnoseRequest{
		Host: "node", Sources: []logsource.Source{src}, SkipInspect: true,
		Filter: logsource.Filter{Levels: []string{"error"}}, TraceFields: &fields, Grouped: true,
	})
	if err != nil {
		t.Fatalf("diagnose: %v", err)
	}
	if res.Host != "node" || len(res.Sources) != 1 || res.Inspect != nil {
		t.Fatalf("diagnose header = %+v", res)
	}
	if res.Timeline == nil || len(res.Timeline.Events) == 0 || res.Correlation == nil {
		t.Fatalf("diagnose analysis missing: timeline=%+v correlation=%+v", res.Timeline, res.Correlation)
	}

	// Inspect-only diagnosis without log sources collects host evidence.
	inspectOnly, err := d.Diagnose(ctx, human, wire.DiagnoseRequest{Host: "node", SkipLogs: true})
	if err != nil {
		t.Fatalf("inspect-only diagnose: %v", err)
	}
	if inspectOnly.Inspect == nil || inspectOnly.Inspect.Host != "node" || inspectOnly.Timeline != nil {
		t.Fatalf("inspect-only result = %+v", inspectOnly)
	}

	// Both evidence families skipped still returns a valid empty package.
	empty, err := d.Diagnose(ctx, human, wire.DiagnoseRequest{Host: "node", SkipLogs: true, SkipInspect: true})
	if err != nil {
		t.Fatalf("empty diagnose: %v", err)
	}
	if empty.Inspect != nil || empty.Timeline != nil || empty.Host != "node" {
		t.Fatalf("empty diagnose = %+v", empty)
	}
}
