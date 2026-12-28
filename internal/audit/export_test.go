package audit_test

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"mssh/internal/audit"
)

func TestExportJSONLinesIncludeChainAndFilter(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	t1 := fixedTime
	t2 := fixedTime.Add(time.Minute)
	t3 := fixedTime.Add(2 * time.Minute)
	a := rec("task.exec")
	a.Time = t1
	logRecord(t, l, a)
	b := rec("client.register")
	b.Time = t2
	b.Class = audit.ClassSecurity
	b.Actor.ClientID = "mcp-1"
	logRecord(t, l, b)
	c := rec("policy.deny")
	c.Time = t3
	c.Actor.ClientID = "cli-2"
	logRecord(t, l, c)

	export := func(t *testing.T, f audit.Filter) []map[string]any {
		t.Helper()
		var buf bytes.Buffer
		if err := l.Export(context.Background(), &buf, audit.FormatJSON, f); err != nil {
			t.Fatalf("Export: %v", err)
		}
		s := buf.String()
		if s == "" {
			return nil
		}
		if !strings.HasSuffix(s, "\n") {
			t.Fatalf("JSON export %q is not newline-terminated", s)
		}
		var out []map[string]any
		for _, line := range strings.Split(strings.TrimSuffix(s, "\n"), "\n") {
			dec := json.NewDecoder(strings.NewReader(line))
			dec.UseNumber()
			var v map[string]any
			if err := dec.Decode(&v); err != nil {
				t.Fatalf("line %q: %v", line, err)
			}
			out = append(out, v)
		}
		return out
	}

	all := export(t, audit.Filter{})
	if len(all) != 3 {
		t.Fatalf("unfiltered export has %d records, want 3", len(all))
	}
	// Chronological across classes, with the chain fields present.
	want := []struct {
		action string
		class  string
		seq    int64
	}{{"task.exec", "ops", 1}, {"client.register", "security", 1}, {"policy.deny", "ops", 2}}
	for i, r := range all {
		if str(t, r["action"]) != want[i].action || str(t, r["class"]) != want[i].class || num(t, r["seq"]) != want[i].seq {
			t.Errorf("record %d = %s/%s/%v, want %v", i, r["action"], r["class"], r["seq"], want[i])
		}
		// The first record of a class links to the empty hash.
		if len(str(t, r["hash"])) != 64 || num(t, r["seq"]) == 1 && str(t, r["prev"]) != "" || num(t, r["seq"]) > 1 && len(str(t, r["prev"])) != 64 {
			t.Errorf("record %d has inconsistent chain fields: %v", i, r)
		}
	}

	if got := export(t, audit.Filter{Class: audit.ClassSecurity}); len(got) != 1 || str(t, got[0]["action"]) != "client.register" {
		t.Errorf("class filter = %v", got)
	}
	if got := export(t, audit.Filter{Action: "task.exec"}); len(got) != 1 || str(t, got[0]["action"]) != "task.exec" {
		t.Errorf("action filter = %v", got)
	}
	if got := export(t, audit.Filter{ClientID: "mcp-1"}); len(got) != 1 || str(t, got[0]["action"]) != "client.register" {
		t.Errorf("client filter = %v", got)
	}
	if got := export(t, audit.Filter{Since: t2}); len(got) != 2 || str(t, got[0]["action"]) != "client.register" {
		t.Errorf("since filter = %d records, want the last two", len(got))
	}
	if got := export(t, audit.Filter{Until: t3}); len(got) != 2 || str(t, got[1]["action"]) != "client.register" {
		t.Errorf("until filter = %d records, want the first two", len(got))
	}
	if got := export(t, audit.Filter{Since: t2, Until: t3}); len(got) != 1 {
		t.Errorf("since+until filter = %d records, want 1", len(got))
	}
	if got := export(t, audit.Filter{Limit: 2}); len(got) != 2 || str(t, got[0]["action"]) != "task.exec" || str(t, got[1]["action"]) != "client.register" {
		t.Errorf("limit filter returned %v", got)
	}
	if got := export(t, audit.Filter{Limit: 100}); len(got) != 3 {
		t.Errorf("limit above the record count returned %d records, want 3", len(got))
	}
	if got := export(t, audit.Filter{Action: "missing"}); len(got) != 0 {
		t.Errorf("filter matching nothing returned %d records", len(got))
	}
}

func TestExportCSVAndMarkdownShapes(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	hostile := rec("task.exec")
	hostile.Reason = `failed: "disk full", retry later | give up` + "\nsecond line"
	logRecord(t, l, hostile)
	s := rec("client.register")
	s.Class = audit.ClassSecurity
	s.Actor.UID = 1000
	logRecord(t, l, s)

	var buf bytes.Buffer
	if err := l.Export(context.Background(), &buf, audit.FormatCSV, audit.Filter{}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("CSV does not parse: %v", err)
	}
	if len(rows) != 3 {
		t.Fatalf("CSV has %d rows, want header + 2 records", len(rows))
	}
	header := rows[0]
	for _, col := range []string{"seq", "time", "class", "client_id", "client_kind", "os_user", "uid", "action", "target", "remote_user", "decision", "reason", "result", "risk", "approval_id", "correlation_id", "request_id", "session_id", "task_id", "duration_ms", "detail"} {
		if !slices.Contains(header, col) {
			t.Errorf("CSV header lacks %q: %v", col, header)
		}
	}
	for _, forbidden := range []string{"hash", "prev"} {
		if slices.Contains(header, forbidden) {
			t.Errorf("CSV header exposes chain field %q", forbidden)
		}
	}
	col := func(name string) int { return slices.Index(header, name) }
	if got := rows[1][col("reason")]; got != hostile.Reason {
		t.Errorf("CSV reason = %q, want %q", got, hostile.Reason)
	}
	if got := rows[2][col("uid")]; got != "1000" {
		t.Errorf("CSV uid = %q, want 1000", got)
	}
	if got := rows[2][col("class")]; got != "security" {
		t.Errorf("CSV class = %q", got)
	}
	var detail map[string]string
	if err := json.Unmarshal([]byte(rows[1][col("detail")]), &detail); err != nil || detail["key"] != "value" {
		t.Errorf("CSV detail = %q (%v), want JSON with key=value", rows[1][col("detail")], err)
	}

	buf.Reset()
	if err := l.Export(context.Background(), &buf, audit.FormatMarkdown, audit.Filter{Class: audit.ClassSecurity}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	md := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(md) != 3 {
		t.Fatalf("Markdown has %d lines, want header, separator and one record:\n%s", len(md), buf.String())
	}
	if !strings.HasPrefix(md[0], "| seq |") || !strings.Contains(md[0], "| action |") {
		t.Errorf("Markdown header row = %q", md[0])
	}
	if cells := strings.Split(strings.Trim(md[1], "|"), "|"); len(cells) != strings.Count(md[0], "|")-1 || slices.ContainsFunc(cells, func(c string) bool { return strings.TrimSpace(c) != "---" }) {
		t.Errorf("Markdown separator %q does not match header %q", md[1], md[0])
	}
	if !strings.Contains(md[2], "client.register") || strings.Contains(md[2], "task.exec") {
		t.Errorf("Markdown body row = %q, want only the security record", md[2])
	}
	if strings.Contains(buf.String(), "[REDACTED]") {
		t.Errorf("Markdown export redacted something unexpectedly: %s", buf.String())
	}

	// The Markdown view escapes the pipe so a hostile reason stays in one cell.
	buf.Reset()
	if err := l.Export(context.Background(), &buf, audit.FormatMarkdown, audit.Filter{Action: "task.exec"}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	body := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")[2]
	if !strings.Contains(body, "\\|") {
		t.Errorf("pipe was not escaped in Markdown cell: %q", body)
	}
	// Every unescaped pipe delimits a cell, so the row has as many cells as the header.
	if n := strings.Count(body, "|") - strings.Count(body, "\\|"); n != strings.Count(md[0], "|") {
		t.Errorf("body row has %d cell delimiters, header has %d", n, strings.Count(md[0], "|"))
	}
}

func TestExportRedactsAgainThroughHook(t *testing.T) {
	hook := &recordingHook{inner: redactText}
	opts := newOptions(t)
	opts.Redact = hook.call
	l := openLogger(t, opts)
	r := rec("task.exec")
	r.Target = "token=abc123"
	storedTarget := redactText(r.Target)
	if storedTarget == r.Target || !strings.Contains(storedTarget, "[REDACTED]") {
		t.Fatalf("redactor did not mask the secret: %q", storedTarget)
	}
	hook.reset()
	logRecord(t, l, r)
	hook.reset()

	var buf bytes.Buffer
	if err := l.Export(context.Background(), &buf, audit.FormatCSV, audit.Filter{}); err != nil {
		t.Fatalf("Export: %v", err)
	}
	// Export runs the stored, already redacted text through the hook again;
	// the plaintext never leaves the logger.
	for _, s := range []string{storedTarget, r.Reason} {
		if !hook.contains(s) {
			t.Errorf("export did not pass %q through the hook (saw %q)", s, hook.seenTexts())
		}
	}
	if hook.contains(r.Target) {
		t.Errorf("export passed the plaintext target %q to the hook", r.Target)
	}
	if strings.Contains(buf.String(), "token=abc123") {
		t.Errorf("export leaked the target: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "[REDACTED]") {
		t.Errorf("export did not apply the placeholder: %s", buf.String())
	}
}

func TestExportRejectsUnknownFormat(t *testing.T) {
	l := openLogger(t, newOptions(t))
	var buf bytes.Buffer
	if err := l.Export(context.Background(), &buf, "xml", audit.Filter{}); err == nil {
		t.Fatal("Export with an unknown format succeeded")
	}
	if buf.Len() != 0 {
		t.Errorf("Export wrote %q for an unknown format", buf.String())
	}
}

func TestExportFailsWhenWriterFails(t *testing.T) {
	l := openLogger(t, newOptions(t))
	logRecord(t, l, rec("task.exec"))
	for _, format := range []audit.Format{audit.FormatJSON, audit.FormatCSV, audit.FormatMarkdown} {
		if err := l.Export(context.Background(), failingWriter{}, format, audit.Filter{}); err == nil {
			t.Errorf("Export(%s) swallowed the writer error", format)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestLogHonoursContextCancellation(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := l.Log(ctx, rec("task.exec"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Log with a cancelled context = %v, want context.Canceled", err)
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 0 {
		t.Errorf("Verify = %d, %v; want 0 records", n, err)
	}
	if h := l.Health(); !h.Healthy || h.ConsecutiveFailures != 0 {
		t.Errorf("a cancelled Log degraded the store: %+v", h)
	}
}

func TestConcurrentLogKeepsChainConsistent(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	const workers, perWorker = 32, 50
	var wg sync.WaitGroup
	errs := make(chan error, workers*perWorker)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				r := rec("task.exec")
				r.TaskID = "worker-" + strconv.Itoa(w)
				if err := l.Log(context.Background(), r); err != nil {
					errs <- err
				}
			}
		}(w)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("Log: %v", err)
	}

	workersSeen := make(map[string]bool)
	var seqs []int64
	prev := ""
	for _, f := range classFiles(t, opts.Dir, audit.ClassOps) {
		_, prev = verifyChainFrom(t, f, prev)
		for _, line := range readLines(t, f) {
			got := decodeLine(t, line)
			seqs = append(seqs, num(t, got["seq"]))
			workersSeen[str(t, got["task_id"])] = true
		}
	}
	if len(seqs) != workers*perWorker {
		t.Fatalf("got %d records, want %d", len(seqs), workers*perWorker)
	}
	if len(workersSeen) != workers {
		t.Errorf("records came from %d workers, want %d", len(workersSeen), workers)
	}
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("record %d has seq %d", i, s)
		}
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != workers*perWorker {
		t.Errorf("Verify = %d, %v; want %d, nil", n, err, workers*perWorker)
	}
	if h := l.Health(); !h.Healthy || h.ConsecutiveFailures != 0 {
		t.Errorf("health after concurrent writes = %+v", h)
	}
}
