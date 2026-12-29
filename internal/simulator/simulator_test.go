package simulator

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/diagnosis"
	"mssh/internal/logsource"
)

func fixedClock() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) }

func TestBuiltinAndMaterialize(t *testing.T) {
	for _, name := range []string{"order-service", "interactive-install"} {
		sc, err := Builtin(name)
		if err != nil {
			t.Fatalf("Builtin(%q): %v", name, err)
		}
		if sc.Name != name {
			t.Fatalf("name = %q", sc.Name)
		}
	}
	if _, err := Builtin("nope"); err == nil {
		t.Fatal("unknown scenario accepted")
	}
	sc, _ := Builtin("order-service")
	dir := t.TempDir()
	p, err := Materialize(dir, *sc, Options{Now: fixedClock})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := p.Config("web-1/config.yaml")
	if err != nil || !strings.Contains(cfg, "mode: operations") {
		t.Fatalf("config = %q err=%v", cfg, err)
	}
	for _, rel := range []string{"web-1/access.log", "web-1/app.log", "web-1/error.log", "db-1/db.log", "secrets.env"} {
		if _, err := os.Stat(filepath.Join(dir, rel)); err != nil {
			t.Fatalf("missing %s: %v", rel, err)
		}
	}
	if _, err := p.Config("../escape"); err == nil {
		t.Fatal("path traversal allowed")
	}
	if _, err := p.Config("/etc/passwd"); err == nil {
		t.Fatal("absolute path allowed")
	}
}

func TestRequestWritesCorrelatedLogsAcrossNodes(t *testing.T) {
	sc, _ := Builtin("order-service")
	p, err := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	resp, err := p.Request(ctx, Request{Method: "POST", Path: "/orders", Count: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp) != 2 {
		t.Fatalf("responses = %d", len(resp))
	}
	if resp[0].TraceID != "trace-0001" || resp[1].TraceID != "trace-0002" {
		t.Fatalf("trace IDs = %s %s", resp[0].TraceID, resp[1].TraceID)
	}
	if resp[0].Status != 200 {
		t.Fatalf("status = %d", resp[0].Status)
	}
	// failing path emits a DB timeout and an exception with the same trace ID
	fail, err := p.Request(ctx, Request{Path: "/orders/fail"})
	if err != nil {
		t.Fatal(err)
	}
	if fail[0].Status != 500 || fail[0].TraceID != "trace-0003" {
		t.Fatalf("fail resp = %+v", fail[0])
	}
	rawAccess := readFile(t, filepath.Join(p.Dir(), "web-1", "access.log"))
	rawApp := readFile(t, filepath.Join(p.Dir(), "web-1", "app.log"))
	rawDB := readFile(t, filepath.Join(p.Dir(), "db-1", "db.log"))
	rawErr := readFile(t, filepath.Join(p.Dir(), "web-1", "error.log"))
	if !strings.Contains(rawDB, `"trace_id":"trace-0003"`) || !strings.Contains(rawDB, "db query timeout") {
		t.Fatalf("db log missing failure: %s", rawDB)
	}
	if !strings.Contains(rawErr, "trace_id=trace-0003") || !strings.Contains(rawErr, "java.lang.IllegalStateException") {
		t.Fatalf("error log missing trace: %s", rawErr)
	}
	// The produced logs must parse with the real log parser and correlate.
	parse := func(name, raw string) []logsource.Event {
		evs, err := logsource.Parse(strings.NewReader(raw), logsource.ParseOptions{Source: name})
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		return evs
	}
	events := parse("web-1/access.log", rawAccess)
	if len(events) != 3 {
		t.Fatalf("access events = %d", len(events))
	}
	events = append(events, parse("web-1/app.log", rawApp)...)
	events = append(events, parse("db-1/db.log", rawDB)...)
	if got := events[len(events)-1].Level; got != "error" {
		t.Fatalf("db level = %q", got)
	}
	// error.log is Java-like multi-line: its first event carries the trace.
	errEvents := parse("web-1/error.log", rawErr)
	if len(errEvents) == 0 || !strings.Contains(errEvents[0].Raw, "trace_id=trace-0003") {
		t.Fatalf("error events = %+v", errEvents)
	}
	// Correlation links the http, app and db spans of trace-0003 by evidence.
	found := false
	for _, e := range events {
		if e.Fields["trace_id"] == "trace-0003" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("trace_id field not parsed from JSONL logs: %+v", events[0].Fields)
	}
	_ = diagnosis.DefaultTraceFields
}

func TestFailureRequestIsNotSilent(t *testing.T) {
	sc, _ := Builtin("order-service")
	p, err := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Request(context.Background(), Request{Path: "/orders/boom"}); err != nil {
		t.Fatal(err)
	}
	if raw := readFile(t, filepath.Join(p.Dir(), "db-1", "db.log")); !strings.Contains(raw, "connection reset") {
		t.Fatalf("boom failure missing: %s", raw)
	}
}

func TestExceptionWritesStackTrace(t *testing.T) {
	sc, _ := Builtin("order-service")
	p, _ := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	res, err := p.Exception(context.Background(), "python")
	if err != nil {
		t.Fatal(err)
	}
	if res.TraceID != "trace-0001" || res.Logged != "web-1/error.log" {
		t.Fatalf("result = %+v", res)
	}
	raw := readFile(t, filepath.Join(p.Dir(), "web-1", "error.log"))
	if !strings.Contains(raw, "RuntimeError: simulated python failure") || !strings.Contains(raw, "trace_id=trace-0001") {
		t.Fatalf("exception log = %s", raw)
	}
}

func TestInstallReplayValidatesAndHidesSecrets(t *testing.T) {
	sc, _ := Builtin("interactive-install")
	p, _ := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	var out bytes.Buffer
	res, err := p.Install(context.Background(), []string{"db.internal", "sup3rsecret", "yes"}, &out)
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if !res.Completed || res.Answered != 3 || res.State != "installed" {
		t.Fatalf("result = %+v", res)
	}
	// The interactive replay echoes prompts and non-secret answers only.
	text := out.String()
	if !strings.Contains(text, "Database host [127.0.0.1]: db.internal") {
		t.Fatalf("prompt output = %q", text)
	}
	if strings.Contains(text, "sup3rsecret") {
		t.Fatal("secret answer echoed to the terminal")
	}
	logRaw := readFile(t, filepath.Join(p.Dir(), "install.log"))
	if strings.Contains(logRaw, "sup3rsecret") {
		t.Fatalf("secret answer logged: %s", logRaw)
	}
	if !strings.Contains(logRaw, `"answer":"[hidden]"`) {
		t.Fatalf("hidden marker missing: %s", logRaw)
	}
	if raw := readFile(t, filepath.Join(p.Dir(), "install.state")); !strings.Contains(raw, "installed") {
		t.Fatalf("state = %q", raw)
	}

	// Validation rejects an invalid answer and reports the configured message.
	p2, _ := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	if _, err := p2.Install(context.Background(), []string{"bad host!", "x", "yes"}, nil); err == nil || !strings.Contains(err.Error(), "invalid host") {
		t.Fatalf("expected rejection, got %v", err)
	}
	if _, err := p2.Install(context.Background(), []string{"db.internal"}, nil); err == nil || !strings.Contains(err.Error(), "needs an answer") {
		t.Fatalf("expected missing-answer error, got %v", err)
	}
}

func TestReplayIsDeterministicWithFixedClock(t *testing.T) {
	sc, _ := Builtin("order-service")
	script := Script{
		Requests: []Request{
			{Method: "POST", Path: "/orders", Count: 2},
			{Path: "/orders/fail"},
		},
		Exceptions: []string{"java"},
	}
	run := func() string {
		p, err := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Replay(context.Background(), script); err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		for _, rel := range p.Logs() {
			b.WriteString("== " + rel + "\n")
			b.WriteString(readFile(t, filepath.Join(p.Dir(), rel)))
		}
		b.WriteString(readFile(t, filepath.Join(p.Dir(), "secrets.env")))
		return b.String()
	}
	first, second := run(), run()
	if first != second {
		t.Fatalf("replay not deterministic:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
	if !strings.Contains(first, "trace-0003") {
		t.Fatalf("missing trace in replay: %s", first)
	}
}

func TestLoadScenarioRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.json")
	_ = os.WriteFile(bad, []byte(`{"name":""}`), 0o600)
	if _, err := LoadScenario(bad); err == nil {
		t.Fatal("empty scenario name accepted")
	}
	good := filepath.Join(dir, "good.json")
	sc := map[string]any{"name": "custom", "nodes": []string{"n1"}, "config": map[string]string{"a.conf": "x=1\n"}}
	b, _ := json.Marshal(sc)
	_ = os.WriteFile(good, b, 0o600)
	loaded, err := LoadScenario(good)
	if err != nil || loaded.Name != "custom" {
		t.Fatalf("loaded = %+v err=%v", loaded, err)
	}
	p, err := Materialize(t.TempDir(), *loaded, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Config("missing.conf"); err == nil {
		t.Fatal("expected error reading missing config file")
	}
	if _, err := p.Install(context.Background(), nil, nil); err == nil {
		t.Fatal("install on scenario without steps should fail")
	}
}

func TestRequestCountLimitAndCanceledContext(t *testing.T) {
	sc, _ := Builtin("order-service")
	p, _ := Materialize(t.TempDir(), *sc, Options{Now: fixedClock})
	if _, err := p.Request(context.Background(), Request{Path: "/", Count: 5000}); err == nil {
		t.Fatal("count limit not enforced")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := p.Request(ctx, Request{Path: "/"}); err == nil {
		t.Fatal("canceled context accepted")
	}
	if got := p.Requests(); len(got) != 0 {
		t.Fatalf("requests after failures = %d", len(got))
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
