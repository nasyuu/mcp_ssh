package logsource

import (
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseTextAndMultilineStack(t *testing.T) {
	input := strings.Join([]string{
		"2026-03-01 10:00:01 INFO server started",
		"2026-03-01 10:00:02 ERROR request failed",
		"java.lang.IllegalStateException: boom",
		"\tat com.example.App.run(App.java:42)",
		"\tat com.example.Main.main(Main.java:10)",
		"2026-03-01 10:00:03 WARN slow query",
		"unparsed garbage line",
	}, "\n")
	events, err := Parse(strings.NewReader(input), ParseOptions{Source: "app", File: "app.log", Format: FormatText})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(events) != 4 {
		t.Fatalf("events = %d, want 4: %+v", len(events), events)
	}
	errEvent := events[1]
	if errEvent.Level != "error" {
		t.Errorf("level = %q", errEvent.Level)
	}
	if !strings.Contains(errEvent.Raw, "java.lang.IllegalStateException") || !strings.Contains(errEvent.Raw, "App.java:42") {
		t.Errorf("stack not attached to event: %q", errEvent.Raw)
	}
	if errEvent.StartLine != 2 || errEvent.EndLine != 5 {
		t.Errorf("lines = %d-%d", errEvent.StartLine, errEvent.EndLine)
	}
	last := events[3]
	if last.Parsed || last.Raw != "unparsed garbage line" {
		t.Errorf("unparsed line not preserved: %+v", last)
	}
	if events[0].TimeConfidence != TimeAssumed {
		t.Errorf("time confidence = %q", events[0].TimeConfidence)
	}
}

func TestParseJSONLAndFields(t *testing.T) {
	input := "{\"time\":\"2026-03-01T10:00:00Z\",\"level\":\"error\",\"msg\":\"db down\",\"request_id\":\"r1\",\"user\":{\"id\":7}}\nnot json\n"
	events, err := Parse(strings.NewReader(input), ParseOptions{Format: FormatJSONL})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("events = %d", len(events))
	}
	if events[0].Message != "db down" || events[0].Level != "error" {
		t.Errorf("json fields: %+v", events[0])
	}
	if v, ok := FieldPath(events[0], "request_id"); !ok || v != "r1" {
		t.Errorf("request_id = %v %v", v, ok)
	}
	if v, ok := FieldPath(events[0], "user.id"); !ok || v != "7" {
		t.Errorf("user.id = %v %v", v, ok)
	}
	if events[1].Parsed || events[1].Raw != "not json" {
		t.Errorf("bad json not preserved: %+v", events[1])
	}
}

func TestParseFormatsAndTimezone(t *testing.T) {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	opts := ParseOptions{Format: FormatSyslog, Location: loc}
	ev, err := Parse(strings.NewReader("Mar  1 10:00:01 host sshd[12]: Accepted password\n"), opts)
	if err != nil || len(ev) != 1 {
		t.Fatalf("syslog: %v %v", err, ev)
	}
	if ev[0].Fields["host"] != "host" || ev[0].Fields["program"] != "sshd" {
		t.Errorf("syslog fields: %+v", ev[0].Fields)
	}
	if ev[0].Time == nil || ev[0].TimeConfidence != TimeInferred {
		t.Errorf("syslog time: %v %q", ev[0].Time, ev[0].TimeConfidence)
	}
	if ev[0].Time != nil && ev[0].Time.Location().String() != "Asia/Shanghai" {
		t.Errorf("syslog timezone = %s", ev[0].Time.Location())
	}

	nginx := `127.0.0.1 - - [01/Mar/2026:10:00:01 +0800] "GET /x HTTP/1.1" 502 12 "-" "curl/1"`
	ev, err = Parse(strings.NewReader(nginx), ParseOptions{Format: FormatNginx})
	if err != nil || len(ev) != 1 {
		t.Fatalf("nginx: %v %v", err, ev)
	}
	if ev[0].Level != "error" || ev[0].Fields["status"] != 502 || ev[0].Fields["request"] != "GET /x HTTP/1.1" {
		t.Errorf("nginx event: %+v", ev[0])
	}
	if ev[0].Time == nil || ev[0].Time.UTC().Format(time.RFC3339) != "2026-03-01T02:00:01Z" {
		t.Errorf("nginx time: %v", ev[0].Time)
	}

	java := `2026-03-01 10:00:01.123 ERROR [http-1] c.e.Controller - failed`
	ev, err = Parse(strings.NewReader(java), ParseOptions{Format: FormatJava})
	if err != nil || len(ev) != 1 || ev[0].Level != "error" || !strings.Contains(ev[0].Message, "c.e.Controller") {
		t.Errorf("java: %v %+v", err, ev)
	}

	py := `Traceback (most recent call last):` + "\n" + `  File "app.py", line 3, in <module>` + "\n" + `ValueError: bad`
	ev, err = Parse(strings.NewReader(py), ParseOptions{Format: FormatPython})
	if err != nil || len(ev) != 1 || !strings.Contains(ev[0].Raw, "ValueError") {
		t.Errorf("python: %v %+v", err, ev)
	}
}

func TestParseCustomAndDetect(t *testing.T) {
	custom := "2026-03-01T10:00:00Z|WARN|disk almost full\n"
	ev, err := Parse(strings.NewReader(custom), ParseOptions{Format: FormatCustom, CustomPattern: `^(?P<time>\S+)\|(?P<level>\w+)\|(?P<message>.*)$`})
	if err != nil || len(ev) != 1 || ev[0].Level != "warn" || ev[0].Message != "disk almost full" {
		t.Fatalf("custom: %v %+v", err, ev)
	}
	auto, err := Parse(strings.NewReader("{\"time\":\"2026-03-01T10:00:00Z\",\"msg\":\"x\"}\n"), ParseOptions{})
	if err != nil || len(auto) != 1 || auto[0].Format != FormatJSONL {
		t.Errorf("auto detect jsonl: %v %+v", err, auto)
	}
	auto, err = Parse(strings.NewReader(`127.0.0.1 - - [01/Mar/2026:10:00:01 +0800] "GET / HTTP/1.1" 200 1`+"\n"), ParseOptions{})
	if err != nil || len(auto) != 1 || auto[0].Format != FormatNginx {
		t.Errorf("auto detect nginx: %v %+v", err, auto)
	}
	if _, err := Parse(strings.NewReader(custom), ParseOptions{Format: FormatCustom, CustomPattern: `(`}); err == nil {
		t.Error("invalid custom pattern should fail")
	}
}

func TestFilter(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	input := strings.Join([]string{
		"2026-03-01T09:59:59Z INFO old request",
		"2026-03-01T10:00:01Z ERROR db down request=abc",
		"2026-03-01T10:00:02Z ERROR cache miss request=def",
		"2026-03-01T10:00:03Z INFO request=abc ok",
	}, "\n")
	events, _ := Parse(strings.NewReader(input), ParseOptions{Format: FormatText})

	from := base.Add(2 * time.Second)
	got, err := FilterEvents(events, Filter{From: &from, Keywords: []string{"request"}})
	if err != nil {
		t.Fatalf("Filter: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("from filter got %d: %+v", len(got), got)
	}
	got, _ = FilterEvents(events, Filter{Levels: []string{"error"}, Exclude: []string{"cache"}, Keywords: []string{"db"}})
	if len(got) != 1 || got[0].Message == "" {
		t.Fatalf("level+exclude got %+v", got)
	}
	got, _ = FilterEvents(events, Filter{Regex: []string{`ERROR.*request=(abc|def)`}})
	if len(got) != 2 {
		t.Fatalf("regex got %d", len(got))
	}
	// relative window: last 2 seconds before base+4s
	got, _ = FilterEvents(events, Filter{Relative: "2s", Now: base.Add(4 * time.Second)})
	if len(got) != 2 {
		t.Fatalf("relative got %d", len(got))
	}
	got, _ = FilterEvents(events, Filter{Last: 1})
	if len(got) != 1 || !strings.Contains(got[0].Raw, "10:00:03") {
		t.Fatalf("last got %+v", got)
	}
	got, _ = FilterEvents(events, Filter{LineFrom: 2, LineTo: 3})
	if len(got) != 2 {
		t.Fatalf("line range got %d", len(got))
	}
	// task window
	ts, te := base.Add(time.Second), base.Add(2*time.Second)
	got, _ = FilterEvents(events, Filter{TaskStart: &ts, TaskEnd: &te})
	if len(got) != 2 {
		t.Fatalf("task window got %d", len(got))
	}
	if _, err := CompileFilter(Filter{Regex: []string{"("}}); err == nil {
		t.Error("invalid regex should fail")
	}
	if _, err := CompileFilter(Filter{LineFrom: 5, LineTo: 2}); err == nil {
		t.Error("invalid line range should fail")
	}
}

func TestSourceDiscoveryProfilesAndOpen(t *testing.T) {
	dir := t.TempDir()
	mk := func(name string, data []byte) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mk("app.log", []byte("2026-03-01T10:00:00Z INFO a\n"))
	mk("app.log.1", []byte("old\n"))
	mk("sub/app.jsonl", []byte("{}\n"))
	mk("notes.txt", []byte("ignored\n"))
	mk(".hidden/secret.log", []byte("x\n"))

	srcs, err := Discover(dir, DiscoverOptions{IncludeRotated: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		if s.Name == "notes.txt" || strings.Contains(s.Name, ".hidden") || s.Rotated {
			t.Errorf("unexpected source %+v", s)
		}
	}
	if len(srcs) != 2 {
		t.Fatalf("sources = %+v", srcs)
	}
	all, _ := Discover(dir, DiscoverOptions{IncludeRotated: true})
	if len(all) != 3 {
		t.Fatalf("with rotated = %+v", all)
	}

	profiles := MergeProfiles(
		[]Profile{{Name: "app", Path: "/var/log/app.log", Format: FormatText}},
		[]Profile{{Name: "app", Path: "/srv/app.log", Format: FormatJSONL}},
	)
	if len(profiles) != 1 || profiles[0].Path != "/srv/app.log" {
		t.Errorf("merge: %+v", profiles)
	}
	src := SourcesFromProfile(profiles[0], "")
	if len(src) != 1 || src[0].Kind != "file" {
		t.Errorf("from profile: %+v", src)
	}
	temp := SourcesFromProfile(profiles[0], "/tmp/x.log")
	if len(temp) != 1 || temp[0].Path != "/tmp/x.log" || temp[0].Kind != "file" {
		t.Errorf("temporary path: %+v", temp)
	}
	cmdProf := SourcesFromProfile(Profile{Name: "svc", Kind: "command", Command: "echo hi"}, "/bin/other")
	if len(cmdProf) != 1 || cmdProf[0].Command != "/bin/other" {
		t.Errorf("temporary command: %+v", cmdProf)
	}

	// file opening via os.Root with gzip
	gzPath := filepath.Join(dir, "app.log.2.gz")
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte("compressed log line\n"))
	_ = zw.Close()
	if err := os.WriteFile(gzPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	rc, err := FileOpener{Root: dir}.Open(context.Background(), Source{Kind: "rotated", Path: "app.log.2.gz", Compressed: true})
	if err != nil {
		t.Fatalf("open gz: %v", err)
	}
	data, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(data) != "compressed log line\n" {
		t.Errorf("gz data = %q", data)
	}
	if _, err := (FileOpener{Root: dir}).Open(context.Background(), Source{Path: "../escape.log"}); err == nil {
		t.Error("path escape must fail")
	}
	if !IsRotatedName("app.log.2026-03-01.gz") || IsRotatedName("app.log") {
		t.Error("rotated detection")
	}
	base, suffix := SplitArchiveName("app.log.1.gz")
	if base != "app.log" || suffix != ".1.gz" {
		t.Errorf("split = %q %q", base, suffix)
	}
}

func TestCommandSourcesAndLocators(t *testing.T) {
	cases := []Source{
		{Kind: "system", System: "nginx"},
		{Kind: "system", Path: "/var/log/syslog"},
		{Kind: "container", Container: "web"},
		{Kind: "pod", Pod: "api-1", Namespace: "prod", Container: "c"},
		{Kind: "command", Command: "echo hi"},
	}
	for _, src := range cases {
		cmd, err := CommandFor(src)
		if err != nil || cmd == "" {
			t.Errorf("CommandFor(%+v) = %q, %v", src, cmd, err)
		}
	}
	cmd, _ := CommandFor(Source{Kind: "pod", Pod: "api-1", Namespace: "prod", Container: "c"})
	if cmd != "kubectl logs --timestamps -n 'prod' 'api-1' -c 'c'" {
		t.Errorf("pod cmd = %q", cmd)
	}
	if _, err := CommandFor(Source{Kind: "pod"}); err == nil {
		t.Error("pod without name must fail")
	}
	fake := &fakeRunner{out: []byte("line1\nline2\n")}
	rc, err := (CommandOpener{Runner: fake}).Open(context.Background(), Source{Kind: "command", Command: "echo hi"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(b) != "line1\nline2\n" || fake.cmd != "echo hi" {
		t.Errorf("command open: %q %q", b, fake.cmd)
	}

	ps := "  1 root 0.1 1.2 0 0 ? S 00:00 0:01 /usr/bin/nginx --log-file /var/log/nginx/access.log\n"
	if loc := LocateFromProcesses(ps); len(loc) != 1 || loc[0].Path != "/var/log/nginx/access.log" || loc[0].Name != "/usr/bin/nginx" {
		t.Errorf("processes: %+v", LocateFromProcesses(ps))
	}
	svcs := "nginx.service loaded active running A high performance web server\n"
	if loc := LocateFromServices(svcs); len(loc) != 1 || loc[0].Name != "nginx" {
		t.Errorf("services: %+v", LocateFromServices(svcs))
	}
	cfg := "log_file = /var/log/app.log\naccess_log /var/log/nginx/access.log;\n# comment\n"
	if loc := LocateFromConfig(cfg); len(loc) != 2 {
		t.Errorf("config: %+v", loc)
	}
}

type fakeRunner struct {
	cmd string
	out []byte
}

func (f *fakeRunner) Exec(_ context.Context, command string) ([]byte, error) {
	f.cmd = command
	return f.out, nil
}
