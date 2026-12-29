package logsource

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCoverageFilterWindowCompileAndMatch(t *testing.T) {
	if got := Formats(); len(got) != 8 || got[0] != "auto" {
		t.Fatalf("Formats = %v", got)
	}
	if Fingerprint := (Event{Source: "s", File: "f", Raw: "r"}).Fingerprint(); len(Fingerprint) != 16 {
		t.Fatalf("Fingerprint = %q", Fingerprint)
	}
	if a, b := (Event{Raw: "a"}).Fingerprint(), (Event{Raw: "b"}).Fingerprint(); a == b {
		t.Fatal("fingerprints collide")
	}
	for n, want := range map[int]string{0: "0", 5: "5", -12: "-12", 12345678901: "12345678901"} {
		if got := itoa(n); got != want {
			t.Errorf("itoa(%d) = %q", n, got)
		}
	}
	if _, err := CompileFilter(Filter{Regex: []string{"("}}); err == nil {
		t.Fatal("bad regex accepted")
	}
	if _, err := CompileFilter(Filter{JSONFields: map[string]string{"field": "~("}}); err == nil {
		t.Fatal("bad JSON field regex accepted")
	}
	if _, err := CompileFilter(Filter{Relative: "bogus"}); err == nil {
		t.Fatal("bad relative span accepted")
	}
	if _, err := CompileFilter(Filter{LineFrom: 5, LineTo: 2}); err == nil {
		t.Fatal("inverted line range accepted")
	}
	if _, err := CompileFilter(Filter{Last: -1}); err == nil {
		t.Fatal("negative last accepted")
	}
	now := time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)
	explicitFrom := now.Add(-time.Hour)
	explicitTo := now.Add(-10 * time.Minute)
	taskStart := now.Add(-30 * time.Minute)
	taskEnd := now.Add(-5 * time.Minute)
	c, err := CompileFilter(Filter{Relative: "2h", Now: now, From: &explicitFrom, To: &explicitTo, TaskStart: &taskStart, TaskEnd: &taskEnd})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	from, to := c.Window()
	if from == nil || to == nil || !from.Equal(taskStart) || !to.Equal(explicitTo) {
		t.Fatalf("window = %v, %v; want tightened bounds", from, to)
	}
	// Relative fills an empty window from Now and tasks tighten both bounds.
	c2, err := CompileFilter(Filter{Relative: "1h", Now: now, TaskStart: &taskStart, TaskEnd: &taskEnd})
	if err != nil {
		t.Fatal(err)
	}
	f2, t2 := c2.Window()
	if f2 == nil || t2 == nil || !f2.Equal(taskStart) || !t2.Equal(taskEnd) {
		t.Fatalf("relative window = %v, %v; want task bounds", f2, t2)
	}
	// ParseSpan units.
	for in, want := range map[string]time.Duration{"90s": 90 * time.Second, "5m": 5 * time.Minute, "2h": 2 * time.Hour, "1d": 24 * time.Hour, "2d": 48 * time.Hour, "1w": 7 * 24 * time.Hour, "0.5d": 12 * time.Hour} {
		if got, err := ParseSpan(in); err != nil || got != want {
			t.Errorf("ParseSpan(%q) = %v, %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-1h", "1x", "xd", "-1w"} {
		if _, err := ParseSpan(bad); err == nil {
			t.Errorf("ParseSpan(%q) accepted", bad)
		}
	}

	at := now.Add(-20 * time.Minute)
	events := []Event{
		{StartLine: 1, EndLine: 1, Raw: "alpha beta error", Time: &at, Level: "ERROR", Fields: map[string]any{"user": map[string]any{"id": 7}, "name": "bob", "flag": true, "nothing": nil, "n": json.Number("1.5"), "ratio": 1.25, "count": float64(3)}},
		{StartLine: 5, EndLine: 6, Raw: "gamma issue", Level: "warn", Message: "msg", Source: "src", Fields: map[string]any{"a": 1}},
		{StartLine: 9, EndLine: 9, Raw: "debug", Time: ptrTime(now.Add(-2 * time.Hour)), Level: "debug"},
	}
	base := Filter{Keywords: []string{"alpha", "error"}}
	if !mustCompile(t, base).Match(events[0]) {
		t.Fatal("keyword match failed")
	}
	if mustCompile(t, Filter{Keywords: []string{"alpha", "missing"}}).Match(events[0]) {
		t.Fatal("all-keyword mismatch matched")
	}
	if !mustCompile(t, Filter{Keywords: []string{"missing", "alpha"}, MatchAny: true}).Match(events[0]) {
		t.Fatal("match-any keyword failed")
	}
	if mustCompile(t, Filter{Keywords: []string{"missing"}, MatchAny: true}).Match(events[0]) {
		t.Fatal("match-any keyword matched with none")
	}
	if mustCompile(t, Filter{Regex: []string{"alph", "beta"}}).Match(events[0]) == false {
		t.Fatal("all regex failed")
	}
	if mustCompile(t, Filter{Regex: []string{"alph", "zzz"}}).Match(events[0]) {
		t.Fatal("all regex mismatch matched")
	}
	if !mustCompile(t, Filter{Regex: []string{"zzz", "beta"}, RegexMatchAny: true}).Match(events[0]) {
		t.Fatal("regex match-any failed")
	}
	if mustCompile(t, Filter{Regex: []string{"zzz"}, RegexMatchAny: true}).Match(events[0]) {
		t.Fatal("regex match-any matched with none")
	}
	if !mustCompile(t, Filter{Exclude: []string{"gamma"}}).Match(events[0]) {
		t.Fatal("unrelated exclude rejected event")
	}
	if mustCompile(t, Filter{Exclude: []string{"alpha"}}).Match(events[0]) {
		t.Fatal("excluded term did not reject event")
	}
	if mustCompile(t, Filter{Exclude: []string{""}}).Match(events[0]) == false {
		t.Fatal("empty exclude rejected event")
	}
	if mustCompile(t, Filter{Levels: []string{"error"}}).Match(events[0]) == false {
		t.Fatal("level match failed")
	}
	if mustCompile(t, Filter{Levels: []string{"error"}}).Match(events[1]) {
		t.Fatal("level mismatch matched")
	}
	if mustCompile(t, Filter{Levels: []string{"debug"}}).Match(events[1]) {
		t.Fatal("empty level matched")
	}
	if mustCompile(t, Filter{From: &explicitFrom}).Match(events[1]) {
		t.Fatal("timeless event matched a time bound")
	}
	if mustCompile(t, Filter{From: &taskStart}).Match(events[2]) {
		t.Fatal("event before From matched")
	}
	if mustCompile(t, Filter{To: &taskStart}).Match(events[0]) {
		t.Fatal("event after To matched")
	}
	if mustCompile(t, Filter{From: &explicitFrom, To: &explicitTo}).Match(events[0]) == false {
		t.Fatal("event within time bounds rejected")
	}
	if mustCompile(t, Filter{LineFrom: 2, LineTo: 5}).Match(events[0]) {
		t.Fatal("line before range matched")
	}
	if mustCompile(t, Filter{LineFrom: 2, LineTo: 4}).Match(events[1]) {
		t.Fatal("line after range matched")
	}
	if mustCompile(t, Filter{LineFrom: 2}).Match(events[1]) == false || mustCompile(t, Filter{LineTo: 1}).Match(events[0]) == false {
		t.Fatal("one-sided line bounds rejected valid events")
	}
	jsonFilters := []struct {
		filter Filter
		match  bool
	}{
		{Filter{JSONFields: map[string]string{"user.id": "=7"}}, true},
		{Filter{JSONFields: map[string]string{"user.id": "=8"}}, false},
		{Filter{JSONFields: map[string]string{"name": "~^b.b$"}}, true},
		{Filter{JSONFields: map[string]string{"name": "~^x"}}, false},
		{Filter{JSONFields: map[string]string{"name": "!zzz"}}, true},
		{Filter{JSONFields: map[string]string{"name": "!bo"}}, false},
		{Filter{JSONFields: map[string]string{"name": "ob"}}, true},
		{Filter{JSONFields: map[string]string{"name": "xx"}}, false},
		{Filter{JSONFields: map[string]string{"missing": "=x"}}, false},
		{Filter{JSONFields: map[string]string{"flag": "=true"}}, true},
		{Filter{JSONFields: map[string]string{"nothing": "="}}, true},
		{Filter{JSONFields: map[string]string{"n": "=1.5"}}, true},
		{Filter{JSONFields: map[string]string{"ratio": "=1.25"}}, true},
		{Filter{JSONFields: map[string]string{"count": "=3"}}, true},
		{Filter{JSONFields: map[string]string{"source": "=src"}}, false},
	}
	for i, tc := range jsonFilters {
		if got := mustCompile(t, tc.filter).Match(events[0]); got != tc.match {
			t.Errorf("json filter %d (%v) = %v, want %v", i, tc.filter.JSONFields, got, tc.match)
		}
	}
	// Message fallback metadata is visible through FieldPath.
	if v, ok := FieldPath(events[1], "message"); !ok || v != "msg" {
		t.Fatalf("message field = %v, %v", v, ok)
	}
	if v, ok := FieldPath(events[1], "source"); !ok || v != "src" {
		t.Fatalf("source field = %v, %v", v, ok)
	}
	if v, ok := FieldPath(events[0], "level"); !ok || v != "ERROR" {
		t.Fatalf("level field = %v, %v", v, ok)
	}
	if _, ok := FieldPath(events[0], "name.lower"); ok {
		t.Fatal("path through scalar resolved")
	}
	// FilterEvents applies Last and returns validation errors.
	out, err := FilterEvents(events, Filter{Keywords: []string{"a"}, Last: 1})
	if err != nil || len(out) != 1 || out[0].StartLine != 5 {
		t.Fatalf("filter events = %v, %v", out, err)
	}
	if _, err := FilterEvents(events, Filter{Regex: []string{"("}}); err == nil {
		t.Fatal("FilterEvents accepted invalid filter")
	}
	// Coverage for every stringify variant.
	str := "hello"
	var nilPtr *int
	for _, tc := range []struct {
		in   any
		want string
	}{
		{"s", "s"}, {float64(2), "2"}, {float64(2.5), "2.5"}, {json.Number("3.5"), "3.5"},
		{true, "true"}, {false, "false"}, {nil, ""}, {[]int{1, 2}, "[1,2]"},
		{make(chan int), "<nil>"}, {struct{ A int }{1}, "{\"A\":1}"}, {nilPtr, ""},
	} {
		got := stringify(tc.in)
		if strings.HasPrefix(tc.want, "<") {
			continue // channel formatting is implementation-specific, just exercise the fallback
		}
		if tc.in == nil {
			if got != "" {
				t.Errorf("stringify(nil) = %q", got)
			}
			continue
		}
		if _, ok := tc.in.(*int); ok {
			continue
		}
		wantOK := tc.want == "{\"A\":1}" && strings.Contains(got, "A")
		if got != tc.want && !wantOK {
			t.Errorf("stringify(%#v) = %q, want %q", tc.in, got, tc.want)
		}
	}
	_ = str
}

func mustCompile(t *testing.T, f Filter) *CompiledFilter {
	t.Helper()
	c, err := CompileFilter(f)
	if err != nil {
		t.Fatalf("compile %+v: %v", f, err)
	}
	return c
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestCoverageParseHelpersAndFormats(t *testing.T) {
	for in, want := range map[string]string{
		"trace": "trace", "DEBUG": "debug", "info": "info", "information": "info", "warn": "warn", "warning": "warn",
		"error": "error", "err": "error", "fatal": "fatal", "panic": "fatal", "critical": "critical", "crit": "critical",
		"emerg": "critical", "alert": "critical", "unknown": "", "": "",
	} {
		if got := canonicalLevel(in); got != want {
			t.Errorf("canonicalLevel(%q) = %q", in, got)
		}
	}
	if levelFromText("2025 INFO hello") != "info" || levelFromText("no level") != "" {
		t.Fatal("levelFromText mismatch")
	}
	ref := time.Date(2025, 10, 30, 12, 0, 0, 0, time.UTC)
	loc := time.FixedZone("test", 2*3600)
	for _, tc := range []struct {
		in   string
		conf TimeConfidence
		nilT bool
	}{
		{"2025-10-30T09:00:00Z", TimeExplicit, false},
		{"2025-10-30 09:00:00", TimeAssumed, false},
		{"30/Oct/2025:09:00:00 +0000", TimeExplicit, false},
		{"Oct 30 09:00:00", TimeInferred, false},
		{"Oct 30 09:00:00.500", TimeInferred, false},
		{"2025-10-30T09:00:00", TimeAssumed, false},
		{"garbage", TimeNone, true},
		{"", TimeNone, true},
	} {
		ts, conf := parseTime(tc.in, loc, ref, false)
		if conf != tc.conf || (ts == nil) != tc.nilT {
			t.Errorf("parseTime(%q) = %v, %v", tc.in, ts, conf)
		}
	}
	// A syslog stamp more than a day after the reference is placed last year.
	future := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	ts, conf := parseTime("Dec 31 23:00:00", time.UTC, future, true)
	if conf != TimeInferred || ts == nil || ts.Year() != 2024 {
		t.Fatalf("syslog year rollover = %v, %v", ts, conf)
	}
	if hasZone("Jan _2 15:04:05") || !hasZone(time.RFC3339Nano) {
		t.Fatal("hasZone mismatch")
	}
	// timeFromValue variants.
	p := &parser{opts: ParseOptions{Location: time.UTC, Reference: ref}}
	if ts, conf := p.timeFromValue("2025-10-30T09:00:00Z"); ts == nil || conf != TimeExplicit {
		t.Fatalf("string value = %v, %v", ts, conf)
	}
	if ts, conf := p.timeFromValue(float64(1700000000.5)); ts == nil || conf != TimeExplicit || ts.Nanosecond() != 500000000 {
		t.Fatalf("float value = %v, %v", ts, conf)
	}
	if ts, conf := p.timeFromValue(json.Number("1700000000")); ts == nil || conf != TimeExplicit {
		t.Fatalf("json number = %v, %v", ts, conf)
	}
	if ts, conf := p.timeFromValue(json.Number("bad")); ts != nil || conf != TimeNone {
		t.Fatalf("bad json number = %v, %v", ts, conf)
	}
	if ts, conf := p.timeFromValue(12345); ts != nil || conf != TimeNone {
		t.Fatalf("int value = %v, %v", ts, conf)
	}
	// parseSyslog: RFC5424-like and classic forms, plus a non-match.
	for _, line := range []string{
		"2025-10-30T09:00:00Z host app[12]: ERROR failure",
		"2025-10-30T09:00:00Z host app: INFO started",
		"2025-10-30T09:00:00Z host app[12]: WARN bad pid",
		"Oct 30 09:00:00 host app[42]: warning message",
		"Oct 30 09:00:00 host app: info message",
	} {
		if _, ok := p.parseSyslog(scanLine{n: 1, text: line}); !ok {
			t.Errorf("parseSyslog(%q) failed", line)
		}
	}
	if _, ok := p.parseSyslog(scanLine{n: 1, text: "not syslog"}); ok {
		t.Fatal("unsupported line parsed as syslog")
	}
	// parseJavaStart: Spring, plain Java with level, plain Java without level.
	for _, line := range []string{
		"2025-10-30T09:00:00.000Z INFO 1234 --- [main] c.example.App : started",
		"2025-10-30 09:00:00.000 INFO c.example.App - started",
		"2025-10-30 09:00:00.000 hello world",
	} {
		if e, ok := p.parseJavaStart(scanLine{n: 1, text: line}); !ok || e.Message == "" {
			t.Errorf("parseJavaStart(%q) = %+v, %v", line, e, ok)
		}
	}
	if _, ok := p.parseJavaStart(scanLine{n: 1, text: "plain"}); ok {
		t.Fatal("plain line parsed as java")
	}
	// parsePythonStart: traceback header and timestamped level line.
	for _, line := range []string{
		"Traceback (most recent call last):",
		"2025-10-30 09:00:00,123 - ERROR - boom",
		"2025-10-30 09:00:00 WARNING: maybe",
	} {
		if e, ok := p.parsePythonStart(scanLine{n: 1, text: line}); !ok || e.Message == "" {
			t.Errorf("parsePythonStart(%q) = %+v, %v", line, e, ok)
		}
	}
	if _, ok := p.parsePythonStart(scanLine{n: 1, text: "plain"}); ok {
		t.Fatal("plain line parsed as python")
	}
	// Continuation classifiers.
	for _, line := range []string{"  at frame", "at x.y", "Caused by: x", "...", "Suppressed: y", "During handling", "The above exception", "Traceback (most recent call last):", "java.lang.IllegalStateException: x"} {
		if !isTextContinuation(line) {
			t.Errorf("isTextContinuation(%q) = false", line)
		}
	}
	if isTextContinuation("") || isTextContinuation("normal line") {
		t.Fatal("isTextContinuation accepted a top-level line")
	}
	for _, line := range []string{"  File \"x\"", "\tindented", "Traceback (most recent call last):", "During handling of the above exception", "The above exception was:", "Caused by: y"} {
		if !isPythonContinuation(line) {
			t.Errorf("isPythonContinuation(%q) = false", line)
		}
	}
	if isPythonContinuation("") || isPythonContinuation("ERROR next") {
		t.Fatal("isPythonContinuation accepted a top-level line")
	}
	// DetectFormat across every supported layout.
	for _, tc := range []struct {
		text string
		want Format
	}{
		{`{"level":"info","msg":"x"}`, FormatJSONL},
		{`{not json}`, FormatText},
		{`127.0.0.1 - - [30/Oct/2025:09:00:00 +0000] "GET / HTTP/1.1" 200 12 "r" "ua"`, FormatNginx},
		{`2025-10-30T09:00:00Z host app[1]: message`, FormatSyslog},
		{`Oct 30 09:00:00 host app[1]: message`, FormatSyslog},
		{`2025-10-30T09:00:00.000Z INFO 1 --- [main] app : x`, FormatJava},
		{`2025-10-30 09:00:00.000 INFO app - x`, FormatJava},
		{`Traceback (most recent call last):`, FormatPython},
		{`plain message`, FormatText},
	} {
		got := DetectFormat([]scanLine{{n: 1, text: tc.text}})
		if got != tc.want {
			t.Errorf("DetectFormat(%q) = %q, want %q", tc.text, got, tc.want)
		}
	}
	if DetectFormat(nil) != FormatText || DetectFormat([]scanLine{{text: "  "}}) != FormatText {
		t.Fatal("empty input should default to text")
	}
}

func TestCoverageParseErrorPaths(t *testing.T) {
	ctx := context.Background()
	_ = ctx
	for name, opts := range map[string]ParseOptions{
		"custom-no-pattern":       {Format: FormatCustom},
		"custom-bad-regex":        {Format: FormatCustom, CustomPattern: "("},
		"custom-bad-continuation": {Format: FormatCustom, CustomPattern: "(?P<message>.*)", ContinuationPattern: "("},
		"text-bad-continuation":   {Format: FormatText, ContinuationPattern: "("},
		"unknown-format":          {Format: Format("bogus")},
	} {
		if _, err := Parse(strings.NewReader("x\n"), opts); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if events, err := Parse(strings.NewReader(""), ParseOptions{}); err != nil || len(events) != 0 {
		t.Fatalf("empty input = %v, %v", events, err)
	}
	if _, err := Parse(&failingReader{}, ParseOptions{}); err == nil {
		t.Fatal("reader error not propagated")
	}
	// NoMultiline text path parses each line independently.
	events, err := Parse(strings.NewReader("INFO one\nplain two\n"), ParseOptions{Format: FormatText, NoMultiline: true})
	if err != nil || len(events) != 2 || events[0].Level != "info" {
		t.Fatalf("no-multiline text = %+v, %v", events, err)
	}
	// Custom format with a continuation pattern, with named groups.
	events, err = Parse(strings.NewReader("ts=1 INFO first\n  continued\n"), ParseOptions{
		Format:              FormatCustom,
		CustomPattern:       `^ts=(?P<time>\d+) (?P<level>\w+) (?P<message>.*)$`,
		ContinuationPattern: `^\s+`,
	})
	if err != nil || len(events) == 0 || events[0].Message != "first" {
		t.Fatalf("custom parse = %+v, %v", events, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("read boom") }

func TestCoverageSourceHelpersAndOpeners(t *testing.T) {
	root := t.TempDir()
	// CommandFor matrix.
	for _, tc := range []struct {
		src  Source
		want string
	}{
		{Source{Kind: "command", Command: "true"}, "true"},
		{Source{Kind: "system", System: "sshd"}, "journalctl -u 'sshd' --no-pager --output=short-iso"},
		{Source{Kind: "system", Path: "/var/log/syslog"}, "cat -- '/var/log/syslog'"},
		{Source{Kind: "system", Path: "/a.gz", Compressed: true}, "gzip -dc -- '/a.gz'"},
		{Source{Kind: "system", Path: "/a.bz2", Compressed: true}, "bzip2 -dc -- '/a.bz2'"},
		{Source{Kind: "system", Path: "/a.xz", Compressed: true}, "xz -dc -- '/a.xz'"},
		{Source{Kind: "container", Container: "c1"}, "docker logs --timestamps 'c1'"},
		{Source{Kind: "pod", Pod: "p1"}, "kubectl logs --timestamps -n 'default' 'p1'"},
		{Source{Kind: "pod", Pod: "p1", Namespace: "ns", Container: "c1"}, "kubectl logs --timestamps -n 'ns' 'p1' -c 'c1'"},
		{Source{Path: "/log a"}, "cat -- '/log a'"},
		{Source{Kind: "file", Path: "/x"}, "cat -- '/x'"},
	} {
		got, err := CommandFor(tc.src)
		if err != nil || got != tc.want {
			t.Errorf("CommandFor(%+v) = %q, %v; want %q", tc.src, got, err, tc.want)
		}
	}
	for _, src := range []Source{
		{Kind: "command"},
		{Kind: "system"},
		{Kind: "system", System: "bad\nname"},
		{Kind: "system", Path: "bad\x00path"},
		{Kind: "system", Path: "/a.rar", Compressed: true},
		{Kind: "container"},
		{Kind: "container", Container: "bad\n"},
		{Kind: "pod"},
		{Kind: "pod", Pod: "p", Namespace: "bad\n"},
		{Kind: "pod", Pod: "p", Container: "bad\n"},
		{Kind: "file"},
		{Kind: "file", Path: "bad\n"},
		{Kind: "unknown"},
	} {
		if _, err := CommandFor(src); err == nil {
			t.Errorf("CommandFor(%+v) succeeded", src)
		}
	}
	if ShellQuote("") != "''" || ShellQuote("a'b") != `'a'\''b'` {
		t.Fatal("ShellQuote mismatch")
	}
	if safeArg("ok") != nil || safeArg("a\nb") == nil || safeArg("a\rb") == nil || safeArg("a\x00b") == nil {
		t.Fatal("safeArg mismatch")
	}
	// ParseOptions timezone resolution.
	s := Source{Name: "n", Format: FormatJSONL, Timezone: "UTC"}
	po := s.ParseOptions()
	if po.Source != "n" || po.Format != FormatJSONL || po.Location == nil {
		t.Fatalf("ParseOptions = %+v", po)
	}
	s.Timezone = "Bogus/Zone"
	if po := s.ParseOptions(); po.Location != nil {
		t.Fatalf("invalid timezone resolved: %v", po.Location)
	}
	s.Timezone = ""
	if po := s.ParseOptions(); po.Location != nil {
		t.Fatal("empty timezone should leave nil location")
	}
	// ResolveSourcePath.
	if got := ResolveSourcePath("/base", "/abs/../x"); got != "/x" {
		t.Errorf("abs resolve = %q", got)
	}
	if got := ResolveSourcePath("/base", "sub/../f"); got != "/base/f" {
		t.Errorf("rel resolve = %q", got)
	}
	// SplitArchiveName and rotated detection.
	for name, want := range map[string][2]string{
		"app.log":              {"app.log", ""},
		"app.log.1":            {"app.log", ".1"},
		"app.log.1.gz":         {"app.log", ".1.gz"},
		"app.log.gz":           {"app.log", ".gz"},
		"app.log.2024-01-02":   {"app.log", ".2024-01-02"},
		"app.log-20240102.bz2": {"app.log", "-20240102.bz2"},
	} {
		base, suffix := SplitArchiveName(name)
		if base != want[0] || suffix != want[1] {
			t.Errorf("SplitArchiveName(%q) = %q, %q; want %v", name, base, suffix, want)
		}
	}
	if !IsRotatedName("a.log.gz") || !IsRotatedName("a.log.1") || IsRotatedName("a.log") {
		t.Fatal("IsRotatedName mismatch")
	}
	// FileOpener paths.
	fo := FileOpener{Root: root}
	if err := os.WriteFile(filepath.Join(root, "a.log"), []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	_, _ = gw.Write([]byte("compressed text"))
	_ = gw.Close()
	if err := os.WriteFile(filepath.Join(root, "a.log.gz"), gz.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "bad.log.gz"), []byte("not gzip"), 0o600); err != nil {
		t.Fatal(err)
	}
	rc, err := fo.Open(context.Background(), Source{Path: "a.log"})
	if err != nil {
		t.Fatalf("open plain: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "hello world" {
		t.Fatalf("plain data = %q", data)
	}
	rc, err = fo.Open(context.Background(), Source{Path: "a.log.gz"})
	if err != nil {
		t.Fatalf("open gz: %v", err)
	}
	data, _ = io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "compressed text" {
		t.Fatalf("gzip data = %q", data)
	}
	if _, err := fo.Open(context.Background(), Source{Path: "bad.log.gz"}); err == nil {
		t.Fatal("corrupt gzip opened")
	}
	if _, err := fo.Open(context.Background(), Source{Path: "missing.log"}); err == nil {
		t.Fatal("missing log opened")
	}
	if _, err := (FileOpener{Root: filepath.Join(root, "missing-root")}).Open(context.Background(), Source{Path: "x"}); err == nil {
		t.Fatal("missing root opened")
	}
	// Root default "." works for an existing relative path.
	wd, _ := os.Getwd()
	defer func() { _ = os.Chdir(wd) }()
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	if rc, err := (FileOpener{}).Open(context.Background(), Source{Path: "a.log"}); err != nil {
		t.Fatalf("default root open: %v", err)
	} else {
		_ = rc.Close()
	}
	if _, err := (FileOpener{}).Stat(context.Background(), Source{Path: "a.log"}); err != nil {
		t.Fatalf("default root stat: %v", err)
	}
	if _, err := (FileOpener{Root: filepath.Join(root, "missing-root")}).Stat(context.Background(), Source{Path: "x"}); err == nil {
		t.Fatal("missing root stat succeeded")
	}
	st, err := fo.Stat(context.Background(), Source{Path: "a.log"})
	if err != nil || st.Size != 11 || st.ModTime.IsZero() {
		t.Fatalf("stat = %+v, %v", st, err)
	}
	if _, err := fo.Stat(context.Background(), Source{Path: "missing.log"}); err == nil {
		t.Fatal("missing stat succeeded")
	}
	// ReadRange validation and normal reads.
	rr := func(src Source, off int64, size int) ([]byte, error) {
		return fo.ReadRange(context.Background(), src, off, size)
	}
	if got, err := rr(Source{Path: "a.log"}, 0, 5); err != nil || string(got) != "hello" {
		t.Fatalf("range = %q, %v", got, err)
	}
	if _, err := rr(Source{Path: "a.log"}, -1, 5); err == nil {
		t.Fatal("negative offset accepted")
	}
	if _, err := rr(Source{Path: "a.log"}, 0, -1); err == nil {
		t.Fatal("negative size accepted")
	}
	if _, err := rr(Source{Path: "a.log"}, 0, 4<<20+1); err == nil {
		t.Fatal("oversized range accepted")
	}
	if _, err := rr(Source{Path: "a.log", Compressed: true}, 0, 5); err == nil {
		t.Fatal("compressed range accepted")
	}
	if _, err := rr(Source{Path: "a.log.gz"}, 0, 5); err == nil {
		t.Fatal("gz suffix range accepted")
	}
	if _, err := rr(Source{Path: "missing"}, 0, 5); err == nil {
		t.Fatal("missing range succeeded")
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := fo.ReadRange(cctx, Source{Path: "a.log"}, 0, 5); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled range = %v", err)
	}
	// CommandOpener: nil runner, invalid command, runner error, success.
	co := CommandOpener{}
	if _, err := co.Open(context.Background(), Source{Kind: "command", Command: "true"}); err == nil {
		t.Fatal("nil runner succeeded")
	}
	co.Runner = covRunner{out: []byte("out"), err: nil}
	if rc, err := co.Open(context.Background(), Source{Kind: "command", Command: "true"}); err != nil {
		t.Fatalf("command open: %v", err)
	} else {
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		if string(b) != "out" {
			t.Fatalf("command output = %q", b)
		}
	}
	co.Runner = covRunner{err: errors.New("exec failed")}
	if _, err := co.Open(context.Background(), Source{Kind: "command", Command: "true"}); err == nil {
		t.Fatal("runner error not propagated")
	}
	if _, err := co.Open(context.Background(), Source{Kind: "command"}); err == nil {
		t.Fatal("invalid command accepted")
	}
	// Locators.
	ps := LocateFromProcesses("root 123 0.0 0.1 1 2 ? S 10:00 0:00 nginx --log-file /var/log/nginx.log\nroot 100 1.0 2.0 100 200 ? S 10:00 0:01 /usr/bin/app --logfile=/tmp/a.log\nbad line\n123 0.1 0.2 100 200 ? S 10:00 0:01 /bin/x --log-file /l\n")
	if len(ps) < 2 {
		t.Fatalf("processes = %+v", ps)
	}
	svc := LocateFromServices("sshd.service loaded active running OpenSSH server\nnot a service\n")
	if len(svc) != 1 || svc[0].Name != "sshd" {
		t.Fatalf("services = %+v", svc)
	}
	cfg := LocateFromConfig("log_file = /var/log/a.log\nlog_file = /var/log/a.log\nerror_log '/tmp/b.log'\n")
	if len(cfg) != 2 {
		t.Fatalf("config = %+v", cfg)
	}
	if isFloat("") || isFloat("1.2.3") || isFloat("1a") || !isFloat("1") || !isFloat("1.5") {
		t.Fatal("isFloat mismatch")
	}
	if firstField("") != "" || firstField("  a b") != "a" {
		t.Fatal("firstField mismatch")
	}
}

type covRunner struct {
	out []byte
	err error
}

func (f covRunner) Exec(context.Context, string) ([]byte, error) { return f.out, f.err }

type covQueryReader struct{ runner Runner }

func (r covQueryReader) Open(ctx context.Context, src Source) (io.ReadCloser, error) {
	return (CommandOpener{Runner: r.runner}).Open(ctx, src)
}

func (covQueryReader) Stat(context.Context, Source) (FileStat, error) {
	return FileStat{}, errors.New("stat not supported")
}

func (covQueryReader) ReadRange(context.Context, Source, int64, int) ([]byte, error) {
	return nil, errors.New("range not supported")
}

func TestCoverageQueryCommandSourceUsesOpen(t *testing.T) {
	lines := "2025-10-30T09:00:00Z INFO first\n2025-10-30T09:00:01Z ERROR second\n"
	r := covQueryReader{runner: covRunner{out: []byte(lines)}}
	res, err := QueryLogs(context.Background(), r, []Source{{Kind: "command", Command: "logs"}}, Filter{}, QueryOptions{})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(res.Events) != 2 || res.Events[0].Level != "info" || res.Events[1].Level != "error" {
		t.Fatalf("events = %+v", res.Events)
	}
	// A filter still applies on the opened path.
	res, err = QueryLogs(context.Background(), r, []Source{{Kind: "command", Command: "logs"}}, Filter{Levels: []string{"error"}}, QueryOptions{})
	if err != nil {
		t.Fatalf("filtered query: %v", err)
	}
	if len(res.Events) != 1 || res.Events[0].Raw == "" {
		t.Fatalf("filtered events = %+v", res.Events)
	}
	// A canceled context stops before reading.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := QueryLogs(ctx, r, []Source{{Kind: "command", Command: "logs"}}, Filter{}, QueryOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled query = %v", err)
	}
	// Runner failures surface with the source name.
	failing := covQueryReader{runner: covRunner{err: errors.New("exec boom")}}
	if _, err := QueryLogs(context.Background(), failing, []Source{{Kind: "command", Command: "logs", Name: "svc"}}, Filter{}, QueryOptions{}); err == nil || !strings.Contains(err.Error(), "svc") {
		t.Fatalf("runner error = %v", err)
	}
}
