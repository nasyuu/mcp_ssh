package logsource

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func writeQueryFile(t testing.TB, dir, name, content string) Source {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return Source{Name: name, Kind: "file", Path: name}
}

func writeQueryGzip(t testing.TB, dir, name, content string) Source {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return Source{Name: name, Kind: "rotated", Path: name, Compressed: true}
}

func TestQueryEventsPreservesMultilineAndContext(t *testing.T) {
	dir := t.TempDir()
	content := strings.Join([]string{
		"INFO before",
		"ERROR request failed",
		"  at main.go:10",
		"  at worker.go:20",
		"INFO after",
		"INFO tail",
	}, "\n") + "\n"
	src := writeQueryFile(t, dir, "app.log", content)
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}}, QueryOptions{Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 {
		t.Fatalf("got %d events: %+v", len(res.Events), res.Events)
	}
	got := res.Events
	if got[0].Raw != "INFO before" || got[0].StartLine != 1 {
		t.Fatalf("before context: %+v", got[0])
	}
	if got[1].StartLine != 2 || got[1].EndLine != 4 || !strings.Contains(got[1].Raw, "at worker.go:20") || !strings.Contains(got[1].Raw, "at main.go:10") {
		t.Fatalf("multiline match: %+v", got[1])
	}
	if len(got[1].Lines) != 3 {
		t.Fatalf("multiline lines: %d", len(got[1].Lines))
	}
	if got[2].Raw != "INFO after" {
		t.Fatalf("after context: %+v", got[2:])
	}
	if res.HasMore || res.NextCursor != 1 {
		t.Fatalf("unexpected page state: %+v", res)
	}
}

func TestQueryLineModePaginatesIndependently(t *testing.T) {
	dir := t.TempDir()
	content := "ERROR line one\nERROR line two\nERROR line three\nERROR line four\nERROR line five\n"
	src := writeQueryFile(t, dir, "app.log", content)
	opener := FileOpener{Root: dir}
	var got []int
	cursor := uint64(0)
	for page := 0; page < 3; page++ {
		res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}},
			QueryOptions{Mode: "line", PageSize: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range res.Events {
			if ev.Raw != strings.TrimSpace(ev.Raw) || len(ev.Lines) != 1 {
				t.Fatalf("line event not single physical line: %+v", ev)
			}
			if ev.StartLine != ev.EndLine {
				t.Fatalf("line range: %+v", ev)
			}
			got = append(got, ev.StartLine)
		}
		wantHasMore := page < 2
		if res.HasMore != wantHasMore || res.Truncated != wantHasMore {
			t.Fatalf("page %d state: %+v", page, res)
		}
		wantCursor := uint64((page + 1) * 2)
		if wantCursor > 5 {
			wantCursor = 5
		}
		if res.NextCursor != wantCursor {
			t.Fatalf("page %d cursor: %d", page, res.NextCursor)
		}
		cursor = res.NextCursor
	}
	for i, line := range got {
		if line != i+1 {
			t.Fatalf("lines out of order: %v", got)
		}
	}
	if len(got) != 5 {
		t.Fatalf("got %v", got)
	}
}

func TestQueryLineModeContextAndUnicode(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "INFO alpha 中文\nERROR beta 中文\nINFO gamma\nINFO delta\n")
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}}, QueryOptions{Mode: "line", Context: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 {
		t.Fatalf("got %+v", res.Events)
	}
	for _, ev := range res.Events {
		if !utf8.ValidString(ev.Raw) {
			t.Fatalf("invalid UTF-8: %q", ev.Raw)
		}
	}
	if !strings.Contains(res.Events[1].Raw, "beta 中文") {
		t.Fatalf("match line: %+v", res.Events[1])
	}
}

func TestQueryEventPaginationNoDuplicates(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "ERROR a\nERROR b\nERROR c\nERROR d\nERROR e\n")
	opener := FileOpener{Root: dir}
	seen := map[int]bool{}
	cursor := uint64(0)
	for i := 0; i < 3; i++ {
		res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}},
			QueryOptions{PageSize: 2, Cursor: cursor})
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range res.Events {
			if seen[ev.StartLine] {
				t.Fatalf("duplicate line %d", ev.StartLine)
			}
			seen[ev.StartLine] = true
		}
		if res.HasMore != (i < 2) {
			t.Fatalf("page %d: %+v", i, res)
		}
		cursor = res.NextCursor
	}
	if len(seen) != 5 {
		t.Fatalf("seen %v", seen)
	}
}

func TestQueryTailAndLegacyMaxEvents(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "ERROR a\nERROR b\nERROR c\nERROR d\nERROR e\n")
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}, Last: 2}, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || !strings.Contains(res.Events[0].Raw, "d") || !strings.Contains(res.Events[1].Raw, "e") {
		t.Fatalf("tail last: %+v", res.Events)
	}
	if res.Truncated || res.HasMore {
		t.Fatalf("tail truncation: %+v", res)
	}
	res, err = QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}}, QueryOptions{MaxEvents: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 2 || !strings.Contains(res.Events[0].Raw, "d") || !strings.Contains(res.Events[1].Raw, "e") {
		t.Fatalf("legacy max_events keeps tail: %+v", res.Events)
	}
	if !res.Truncated {
		t.Fatalf("legacy truncation must be explicit: %+v", res)
	}
}

func TestQueryPagedTail(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "ERROR a\nERROR b\nERROR c\nERROR d\nERROR e\n")
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}, Last: 4},
		QueryOptions{PageSize: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 || !strings.Contains(res.Events[0].Raw, "b") || !strings.Contains(res.Events[2].Raw, "d") {
		t.Fatalf("tail page 1: %+v", res.Events)
	}
	if !res.HasMore || !res.Truncated || res.NextCursor != 3 {
		t.Fatalf("tail page 1 state: %+v", res)
	}
	res, err = QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}, Last: 4},
		QueryOptions{PageSize: 3, Cursor: res.NextCursor})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || !strings.Contains(res.Events[0].Raw, "e") || res.HasMore || res.Truncated {
		t.Fatalf("tail page 2: %+v", res)
	}
}

func TestQueryDefaultLimitIsExplicit(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 0; i < DefaultQueryEvents+5; i++ {
		b.WriteString("INFO row\n")
	}
	src := writeQueryFile(t, dir, "app.log", b.String())
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"INFO"}}, QueryOptions{MaxBytes: MaxQueryBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != DefaultQueryEvents {
		t.Fatalf("got %d events", len(res.Events))
	}
	if !res.HasMore || !res.Truncated || res.NextCursor != DefaultQueryEvents {
		t.Fatalf("default limit must be explicit: hasMore=%v truncated=%v next=%d", res.HasMore, res.Truncated, res.NextCursor)
	}
	res, err = QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"INFO"}},
		QueryOptions{Cursor: res.NextCursor, MaxBytes: MaxQueryBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 5 || res.HasMore || res.Truncated || res.NextCursor != DefaultQueryEvents+5 {
		t.Fatalf("final page: events=%d state=%+v", len(res.Events), res)
	}
}

func TestQueryByteBudgetStopsAndResumes(t *testing.T) {
	dir := t.TempDir()
	line := "ERROR " + strings.Repeat("x", 200) + "\n"
	src := writeQueryFile(t, dir, "app.log", strings.Repeat(line, 10))
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}},
		QueryOptions{PageSize: 10, MaxBytes: 600})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) < 1 || len(res.Events) >= 10 {
		t.Fatalf("budget returned %d events", len(res.Events))
	}
	if !res.HasMore || !res.Truncated {
		t.Fatalf("budget truncation not explicit: %+v", res)
	}
	cursor := res.NextCursor
	seen := len(res.Events)
	for res.HasMore {
		res, err = QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"ERROR"}},
			QueryOptions{PageSize: 10, Cursor: cursor, MaxBytes: 600})
		if err != nil {
			t.Fatal(err)
		}
		seen += len(res.Events)
		if res.NextCursor <= cursor {
			t.Fatalf("cursor did not advance: %d", cursor)
		}
		cursor = res.NextCursor
	}
	if seen != 10 {
		t.Fatalf("seen %d", seen)
	}
}

func TestQueryContextDoesNotCrossSources(t *testing.T) {
	dir := t.TempDir()
	a := writeQueryFile(t, dir, "a.log", "INFO a1\nERROR a2\nINFO a3\nINFO a4\n")
	b := writeQueryFile(t, dir, "b.log", "INFO b1\nINFO b2\n")
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{a, b}, Filter{Keywords: []string{"ERROR"}}, QueryOptions{After: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 3 {
		t.Fatalf("context leaked across source boundary: %+v", res.Events)
	}
	for _, ev := range res.Events {
		if ev.Source != "a.log" {
			t.Fatalf("unexpected source: %+v", ev)
		}
	}
}

func TestQueryCanceledAndTimedOut(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "ERROR a\nERROR b\n")
	opener := FileOpener{Root: dir}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := QueryLogs(ctx, opener, []Source{src}, Filter{}, QueryOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error: %v", err)
	}
	ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if _, err := QueryLogs(ctx, opener, []Source{src}, Filter{}, QueryOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("deadline error: %v", err)
	}
}

func TestQueryRejectsInvalidOptions(t *testing.T) {
	dir := t.TempDir()
	src := writeQueryFile(t, dir, "app.log", "INFO a\n")
	opener := FileOpener{Root: dir}
	cases := []QueryOptions{
		{Mode: "bad"},
		{Context: -1},
		{Before: -1},
		{After: -1},
		{PageSize: -1},
		{MaxEvents: -1},
		{MaxBytes: -1},
		{PageSize: 1, MaxEvents: 1},
		{PageSize: MaxQueryEvents + 1},
		{MaxBytes: MaxQueryBytes + 1},
		{Context: MaxQueryContext + 1},
	}
	for _, opts := range cases {
		if _, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{}, opts); err == nil {
			t.Errorf("expected error for %+v", opts)
		}
	}
	if _, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Last: -1}, QueryOptions{}); err == nil {
		t.Error("expected error for negative last")
	}
	if _, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Regex: []string{"("}}, QueryOptions{}); err == nil {
		t.Error("expected error for invalid regex")
	}
}

func TestQueryCompressedCrossesDecompressedLineWindows(t *testing.T) {
	dir := t.TempDir()
	var b strings.Builder
	for i := 1; i <= 20000; i++ {
		if i == 17000 {
			b.WriteString("ERROR needle at 17000\n")
		} else {
			b.WriteString("INFO synthetic row\n")
		}
	}
	src := writeQueryGzip(t, dir, "app.log.1.gz", b.String())
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"needle"}}, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].StartLine != 17000 || res.Events[0].EndLine != 17000 {
		t.Fatalf("compressed window result: %+v", res.Events)
	}
	if res.Truncated {
		t.Fatalf("unexpected truncation: %+v", res)
	}
	all, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"INFO", "ERROR"}, MatchAny: true},
		QueryOptions{PageSize: 20000, MaxBytes: MaxQueryBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Events) != 20000 || all.HasMore || all.Truncated {
		t.Fatalf("all compressed events: count=%d hasMore=%v truncated=%v", len(all.Events), all.HasMore, all.Truncated)
	}
	for i, ev := range all.Events {
		if ev.StartLine != i+1 {
			t.Fatalf("duplicate or missing event at %d: %+v", i, ev)
		}
	}
}

func TestQueryPlainFileCrossesByteWindow(t *testing.T) {
	dir := t.TempDir()
	chunk := strings.Repeat("a", 900*1024)
	var b strings.Builder
	for i := 1; i <= 5; i++ {
		b.WriteString("INFO row ")
		b.WriteString(chunk)
		if i == 5 {
			b.WriteString(" needle")
		}
		b.WriteByte('\n')
	}
	src := writeQueryFile(t, dir, "big.log", b.String())
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"needle"}}, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || res.Events[0].StartLine != 5 {
		t.Fatalf("byte window result: %+v", res.Events)
	}
}

func TestQuerySurfacesParserTruncation(t *testing.T) {
	dir := t.TempDir()
	long := "INFO " + strings.Repeat("b", MaxLineBytes+10) + "\n"
	src := writeQueryFile(t, dir, "long.log", long)
	opener := FileOpener{Root: dir}
	res, err := QueryLogs(t.Context(), opener, []Source{src}, Filter{Keywords: []string{"INFO"}}, QueryOptions{MaxBytes: MaxQueryBytes})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Events) != 1 || !res.Events[0].Truncated || !res.Truncated {
		t.Fatalf("parser truncation not surfaced: %+v", res)
	}
}

func benchmarkSyntheticRows(b *testing.B) string {
	b.Helper()
	var sb strings.Builder
	for i := 1; i <= 20000; i++ {
		if i%200 == 0 {
			sb.WriteString("ERROR synthetic needle row\n")
		} else {
			sb.WriteString("INFO synthetic filler row\n")
		}
	}
	return sb.String()
}

func BenchmarkQueryCompressedWindows(b *testing.B) {
	content := benchmarkSyntheticRows(b)
	dir := b.TempDir()
	src := writeQueryGzip(b, dir, "app.log.1.gz", content)
	opener := FileOpener{Root: dir}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := QueryLogs(context.Background(), opener, []Source{src}, Filter{Keywords: []string{"needle"}},
			QueryOptions{PageSize: 50, MaxBytes: MaxQueryBytes})
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Events) != 50 || !res.HasMore {
			b.Fatalf("unexpected result: %d hasMore=%v", len(res.Events), res.HasMore)
		}
	}
}

func BenchmarkQueryLinePages(b *testing.B) {
	content := benchmarkSyntheticRows(b)
	dir := b.TempDir()
	src := writeQueryFile(b, dir, "app.log", content)
	opener := FileOpener{Root: dir}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := QueryLogs(context.Background(), opener, []Source{src}, Filter{Keywords: []string{"needle"}},
			QueryOptions{Mode: "line", PageSize: 50, MaxBytes: MaxQueryBytes})
		if err != nil {
			b.Fatal(err)
		}
		if len(res.Events) != 50 || !res.HasMore {
			b.Fatalf("unexpected result: %d hasMore=%v", len(res.Events), res.HasMore)
		}
	}
}
