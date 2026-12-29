package capture

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/diagnosis"
	"mssh/internal/logwatch"
	"mssh/internal/redact"
)

const sentinel = "S3CR3T-SENTINEL-9f3a7b"

func fixedClock(t time.Time) func() time.Time {
	return func() time.Time { return t }
}

func TestCaptureLifecycleBoundsAndPersistence(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	clk := now
	m, err := NewManager(Options{DataDir: dir, Now: func() time.Time { return clk }})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Start(StartOptions{Name: "incident-1", Purpose: "debug", Sources: []SourceInfo{{Node: "web-1", Source: "app", Kind: "file"}}, MaxEvents: 2, By: "tester"})
	if err != nil {
		t.Fatal(err)
	}
	if c.ID == "" || c.Status != StatusRecording || !c.Window.From.Equal(now) || len(c.Sources) != 1 {
		t.Fatalf("capture = %+v", c)
	}
	ev := func(i int, at time.Time, msg string) diagnosis.TimelineEvent {
		return diagnosis.TimelineEvent{Node: "web-1", Source: "app", Time: at, Message: msg, Raw: msg, Level: "error", ID: string(rune('a' + i))}
	}
	// outside window (before start) is filtered
	if _, err := m.AddEvents(c.ID, []diagnosis.TimelineEvent{ev(0, now.Add(-time.Minute), "too early")}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddEvents(c.ID, []diagnosis.TimelineEvent{
		ev(1, now.Add(time.Second), "first"),
		ev(2, now.Add(2*time.Second), "second"),
		ev(3, now.Add(3*time.Second), "third"),
	}); err != nil {
		t.Fatal(err)
	}
	got, _ := m.Get(c.ID)
	if len(got.Events) != 2 || got.Events[0].Message != "second" || got.Events[1].Message != "third" || got.DroppedEvents != 1 {
		t.Fatalf("bounded events = %+v dropped=%d", got.Events, got.DroppedEvents)
	}
	if _, err := m.AddGap(c.ID, logwatch.Gap{Seq: 1, Source: "app", Kind: "rotation", Detail: "rotated"}); err != nil {
		t.Fatal(err)
	}
	mark, err := m.AddMark(c.ID, Mark{Name: "deploy", Detail: "v1.2", TaskID: "task-1"})
	if err != nil {
		t.Fatal(err)
	}
	if mark.ID != "mark-1" || !mark.At.Equal(now) {
		t.Fatalf("mark = %+v", mark)
	}
	if _, err := m.LinkTask(c.ID, "task-2"); err != nil {
		t.Fatal(err)
	}
	clk = now.Add(time.Minute)
	stopped, err := m.Stop(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Status != StatusStopped || !stopped.Window.To.Equal(clk) {
		t.Fatalf("stopped = %+v", stopped)
	}
	if _, err := m.AddEvents(c.ID, []diagnosis.TimelineEvent{ev(4, clk, "after stop")}); err == nil {
		t.Fatal("expected stopped capture to reject events")
	}
	sum, err := m.Summary(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sum.Events != 2 || sum.Gaps != 1 || sum.Marks != 1 || len(sum.Tasks) != 2 || sum.Nodes["web-1"] != 2 || sum.Levels["error"] != 2 {
		t.Fatalf("summary = %+v", sum)
	}
	// persisted across manager restarts
	m2, err := NewManager(Options{DataDir: dir, Now: func() time.Time { return clk }})
	if err != nil {
		t.Fatal(err)
	}
	list := m2.List()
	if len(list) != 1 || list[0].ID != c.ID || list[0].Events != 2 || list[0].CreatedAt.IsZero() {
		t.Fatalf("reloaded list = %+v", list)
	}
	if _, err := m2.Start(StartOptions{}); err == nil {
		t.Fatal("expected name validation")
	}
	if _, err := m2.Get("missing"); err == nil || !strings.Contains(err.Error(), "capture not found") {
		t.Fatalf("missing err = %v", err)
	}
}

func TestCaptureExportFormatsRedactionAndGaps(t *testing.T) {
	dir := t.TempDir()
	m, _ := NewManager(Options{DataDir: dir, BundlesDir: filepath.Join(dir, "out"), Now: fixedClock(time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC))})
	c, _ := m.Start(StartOptions{Name: "incident", Purpose: "diag", Sources: []SourceInfo{{Node: "web-1", Source: "app"}}})
	now := c.StartedAt
	secretEvent := diagnosis.TimelineEvent{
		Node: "web-1", Source: "app", File: "/var/log/app.log", StartLine: 41, Time: now.Add(time.Second),
		Level: "error", Message: "login failed password=" + sentinel,
		Raw:    "2026-03-01 ERROR Authorization: Bearer " + sentinel + " trace_id=t1 span_id=s1 request_id=r1",
		Fields: map[string]string{"password": sentinel, "trace_id": "t1", "span_id": "s1", "request_id": "r1", "order_id": "o-1"},
	}
	secretEvent.Position = "/var/log/app.log:41"
	child := diagnosis.TimelineEvent{
		Node: "db-1", Source: "db", Time: now.Add(2 * time.Second), Level: "info", Message: "query", Raw: "trace_id=t1 span_id=s2 parent_span_id=s1",
		Fields: map[string]string{"trace_id": "t1", "span_id": "s2", "parent_span_id": "s1"},
	}
	if _, err := m.AddEvents(c.ID, []diagnosis.TimelineEvent{secretEvent, child}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGap(c.ID, logwatch.Gap{Seq: 1, Source: "app", Kind: "rotation", Detail: "rotated at offset 100"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddMark(c.ID, Mark{Name: "release", Detail: "deployed token=" + sentinel}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Stop(c.ID); err != nil {
		t.Fatal(err)
	}
	formats := []struct{ in, ext string }{{"zip", "zip"}, {"tar.gz", "tar.gz"}, {"json", "json"}, {"markdown", "md"}}
	for _, f := range formats {
		res, err := m.Export(context.Background(), c.ID, ExportOptions{Format: f.in})
		if err != nil {
			t.Fatalf("export %s: %v", f.in, err)
		}
		data, err := os.ReadFile(res.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasSuffix(res.Path, "."+f.ext) || res.Bytes != int64(len(data)) || res.SHA256 == "" {
			t.Fatalf("result %s = %+v", f.in, res)
		}
		if info, _ := os.Stat(res.Path); info.Mode().Perm() != 0o600 {
			t.Fatalf("%s mode = %v", f.in, info.Mode())
		}
		if bytes.Contains(data, []byte(sentinel)) {
			t.Fatalf("%s leaked secret sentinel", f.in)
		}
		if !res.Manifest.Redacted || !res.Manifest.LocalOnly || len(res.Manifest.Gaps) != 1 {
			t.Fatalf("%s manifest = %+v", f.in, res.Manifest)
		}
		switch f.in {
		case "zip":
			files := readZip(t, data)
			for _, name := range []string{"manifest.json", "timeline.jsonl", "gaps.json", "marks.json", "analysis.json", "summary.md", "capture.json"} {
				if _, ok := files[name]; !ok {
					t.Fatalf("zip missing %s: %v", name, keys(files))
				}
			}
			if !bytes.Contains(files["timeline.jsonl"], []byte("query")) || !bytes.Contains(files["analysis.json"], []byte(`"trace_id": "t1"`)) {
				t.Fatalf("zip timeline/analysis content missing")
			}
			var mf Manifest
			if err := json.Unmarshal(files["manifest.json"], &mf); err != nil {
				t.Fatal(err)
			}
			if len(mf.Files) != 6 {
				t.Fatalf("manifest files = %d", len(mf.Files))
			}
		case "tar.gz":
			files := readTarGz(t, data)
			if _, ok := files["manifest.json"]; !ok {
				t.Fatalf("tar missing manifest")
			}
			if !bytes.Contains(files["gaps.json"], []byte("rotation")) {
				t.Fatalf("tar gaps = %s", files["gaps.json"])
			}
		case "json":
			var doc map[string]any
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("json bundle invalid: %v", err)
			}
			for _, k := range []string{"manifest", "capture", "timeline", "gaps", "marks", "analysis"} {
				if _, ok := doc[k]; !ok {
					t.Fatalf("json bundle missing %s", k)
				}
			}
		case "markdown":
			s := string(data)
			for _, want := range []string{"# Capture", "## Gaps", "rotation", "## Manifest"} {
				if !strings.Contains(s, want) {
					t.Fatalf("markdown missing %q", want)
				}
			}
		}
	}
	// OmitRaw removes raw content
	res, err := m.Export(context.Background(), c.ID, ExportOptions{Format: "json", OmitRaw: true, FileName: "no-raw.json"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Manifest.RawIncluded {
		t.Fatal("raw should be marked omitted")
	}
	noRaw, _ := os.ReadFile(res.Path)
	if strings.Contains(string(noRaw), "trace_id=s1") {
		t.Fatalf("omit raw still contains raw text")
	}
	// filename traversal rejected
	if _, err := m.Export(context.Background(), c.ID, ExportOptions{Format: "json", FileName: "../escape.json"}); err == nil {
		t.Fatal("expected traversal rejection")
	}
	// unsupported format
	if _, err := m.Export(context.Background(), c.ID, ExportOptions{Format: "rar"}); err == nil {
		t.Fatal("expected unsupported format error")
	}
	// custom redactor applied
	custom := redact.New(redact.WithPlaceholder("[X]"))
	m3, _ := NewManager(Options{DataDir: dir, BundlesDir: filepath.Join(dir, "out"), Redactor: custom, Now: fixedClock(now)})
	res, err = m3.Export(context.Background(), c.ID, ExportOptions{Format: "json", FileName: "custom"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(res.Path); err != nil || !strings.HasSuffix(res.Path, ".json") {
		t.Fatalf("custom path = %s err=%v", res.Path, err)
	}
}

func TestCompareCaptures(t *testing.T) {
	dir := t.TempDir()
	clk := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	m, _ := NewManager(Options{DataDir: dir, Now: func() time.Time { return clk }})
	a, _ := m.Start(StartOptions{Name: "before", Window: &Window{From: clk, To: clk.Add(time.Hour)}})
	b, _ := m.Start(StartOptions{Name: "after", Window: &Window{From: clk.Add(2 * time.Hour), To: clk.Add(3 * time.Hour)}})
	_, _ = m.AddEvents(a.ID, []diagnosis.TimelineEvent{
		{Node: "web-1", Time: clk.Add(time.Minute), Level: "error", Message: "timeout 10ms", Fields: map[string]string{"pid": "1"}},
		{Node: "web-1", Time: clk.Add(2 * time.Minute), Level: "info", Message: "old only"},
	})
	_, _ = m.AddEvents(b.ID, []diagnosis.TimelineEvent{
		{Node: "web-2", Time: clk.Add(2*time.Hour + time.Minute), Level: "error", Message: "timeout 99ms", Fields: map[string]string{"pid": "9"}},
		{Node: "web-2", Time: clk.Add(2*time.Hour + 2*time.Minute), Level: "warn", Message: "new only"},
	})
	res, err := m.Compare(a.ID, b.ID, []string{"pid"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Summary.Unchanged != 1 || res.Summary.Removed != 1 || res.Summary.Added != 1 {
		t.Fatalf("compare summary = %+v diffs=%+v", res.Summary, res.Diffs)
	}
}

func readZip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		_ = rc.Close()
		out[f.Name] = b
	}
	return out
}

func readTarGz(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gz)
	out := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[hdr.Name] = b
	}
	return out
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	return out
}
