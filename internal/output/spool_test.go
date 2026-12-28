package output_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"mssh/internal/output"
	"mssh/internal/redact"
)

func openTestSpool(t *testing.T, opts output.SpoolOptions) *output.Spool {
	t.Helper()
	if opts.Dir == "" {
		opts.Dir = filepath.Join(t.TempDir(), "history")
	}
	s, err := output.OpenSpool(opts)
	if err != nil {
		t.Fatalf("OpenSpool: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func TestSpoolCreateAppendAndView(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "session-alpha")
	s := openTestSpool(t, output.SpoolOptions{Dir: dir})

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatalf("Stat dir: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o700 {
		t.Fatalf("dir mode = %o, want 0700", info.Mode().Perm())
	}
	if got := s.Files(); got != 0 {
		t.Fatalf("Files before append = %d", got)
	}

	c1, err := s.Append([]byte("first\nsec"))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if want := (output.Cursor{Seq: 1, Offset: 9}); c1 != want {
		t.Fatalf("cursor = %+v, want %+v", c1, want)
	}
	c2, err := s.Append([]byte("ond\nthird\n"))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if want := (output.Cursor{Seq: 1, Offset: 19}); c2 != want {
		t.Fatalf("cursor = %+v, want %+v", c2, want)
	}
	if got := s.Files(); got != 1 {
		t.Fatalf("Files = %d, want 1", got)
	}

	info, err = os.Stat(filepath.Join(dir, "000001.log"))
	if err != nil {
		t.Fatalf("Stat file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("file mode = %o, want 0600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(filepath.Join(dir, "000001.log"))
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if string(raw) != "first\nsecond\nthird\n" {
		t.Fatalf("file content = %q", raw)
	}

	since := mustView(t, s, output.ViewSpec{Mode: output.ModeSince, Cursor: c1})
	if string(since.Bytes) != "ond\nthird\n" || since.Truncated || since.Dropped {
		t.Fatalf("since(c1) = %+v (%q)", since, since.Bytes)
	}
	since2 := mustView(t, s, output.ViewSpec{Mode: output.ModeSince, Cursor: c2})
	if len(since2.Bytes) != 0 {
		t.Fatalf("since(c2) = %q", since2.Bytes)
	}
	tail := mustView(t, s, output.ViewSpec{Mode: output.ModeTail, Lines: 2})
	if string(tail.Bytes) != "second\nthird\n" || tail.Lines != 2 {
		t.Fatalf("tail = %+v (%q)", tail, tail.Bytes)
	}
	head := mustView(t, s, output.ViewSpec{Mode: output.ModeHead, Lines: 1})
	if string(head.Bytes) != "first\n" {
		t.Fatalf("head = %q", head.Bytes)
	}
	full := mustView(t, s, output.ViewSpec{Mode: output.ModeFull})
	if string(full.Bytes) != "first\nsecond\nthird\n" || full.Total != 19 || full.Lines != 3 || full.Truncated || full.Dropped {
		t.Fatalf("full = %+v (%q)", full, full.Bytes)
	}
	if full.StartedAt.IsZero() || full.LastAt.IsZero() {
		t.Fatalf("full view times are zero: %+v", full)
	}
}

func TestSpoolRotationKeepsCursorsValid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rot")
	s := openTestSpool(t, output.SpoolOptions{Dir: dir, MaxFileBytes: 30})

	var first output.Cursor
	for i := 0; i < 10; i++ {
		c, err := s.Append([]byte("0123456789\n"))
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if i == 0 {
			first = c
		}
	}
	if got := s.Files(); got < 3 {
		t.Fatalf("Files = %d, want at least 3 after rotation", got)
	}
	since := mustView(t, s, output.ViewSpec{Mode: output.ModeSince, Cursor: first})
	if string(since.Bytes) != strings.Repeat("0123456789\n", 9) || since.Dropped || since.Truncated {
		t.Fatalf("since(first) = %+v (%q)", since, since.Bytes)
	}
	// Rotation may split a line: the concatenated stream must stay intact.
	full := mustView(t, s, output.ViewSpec{Mode: output.ModeFull})
	if string(full.Bytes) != strings.Repeat("0123456789\n", 10) || full.Lines != 10 {
		t.Fatalf("full = %+v (%q)", full, full.Bytes)
	}
	last := mustView(t, s, output.ViewSpec{Mode: output.ModeTail, Lines: 3})
	if string(last.Bytes) != strings.Repeat("0123456789\n", 3) || last.Dropped {
		t.Fatalf("tail = %+v (%q)", last, last.Bytes)
	}
}

func TestSpoolMaxFilesDeletesOldest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keep")
	s := openTestSpool(t, output.SpoolOptions{Dir: dir, MaxFileBytes: 50, MaxFiles: 2})

	var first output.Cursor
	for i := 0; i < 8; i++ {
		c, err := s.Append([]byte("0123456789012345678901234567890123456789\n"))
		if err != nil {
			t.Fatalf("Append: %v", err)
		}
		if i == 0 {
			first = c
		}
	}
	if got := s.Files(); got != 2 {
		t.Fatalf("Files = %d, want 2", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("dir has %d files, want 2: %v", len(entries), entries)
	}
	since := mustView(t, s, output.ViewSpec{Mode: output.ModeSince, Cursor: first})
	if !since.Dropped {
		t.Fatalf("since(dropped cursor) = %+v, want Dropped", since)
	}
	if string(since.Bytes) != string(mustView(t, s, output.ViewSpec{Mode: output.ModeFull}).Bytes) {
		t.Fatalf("since(dropped) = %q, want the oldest retained data", since.Bytes)
	}
	head := mustView(t, s, output.ViewSpec{Mode: output.ModeHead, Lines: 1})
	if !head.Dropped {
		t.Fatal("head after deletion must report Dropped")
	}

	unlimited := openTestSpool(t, output.SpoolOptions{Dir: filepath.Join(t.TempDir(), "unlimited"), MaxFileBytes: 10, MaxFiles: 0})
	for i := 0; i < 6; i++ {
		if _, err := unlimited.Append([]byte("0123456789\n")); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	if got := unlimited.Files(); got != 6 {
		t.Fatalf("Files = %d, want 6 (unlimited)", got)
	}
}

func TestSpoolReopenContinuesSequence(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "reopen")
	s := openTestSpool(t, output.SpoolOptions{Dir: dir, MaxFileBytes: 30})
	for i := 0; i < 5; i++ {
		if _, err := s.Append([]byte("0123456789\n")); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	before := s.Files()
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	s2, err := output.OpenSpool(output.SpoolOptions{Dir: dir, MaxFileBytes: 30})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = s2.Close() }()
	if s2.Files() != before {
		t.Fatalf("Files after reopen = %d, want %d", s2.Files(), before)
	}
	c, err := s2.Append([]byte("again\n"))
	if err != nil {
		t.Fatalf("Append after reopen: %v", err)
	}
	if c.Seq <= 1 {
		t.Fatalf("reopened spool restarted the sequence: %+v", c)
	}
	since := mustView(t, s2, output.ViewSpec{Mode: output.ModeSince, Cursor: c})
	if len(since.Bytes) != 0 {
		t.Fatalf("since(end) = %q", since.Bytes)
	}
	full := mustView(t, s2, output.ViewSpec{Mode: output.ModeFull})
	if !strings.HasSuffix(string(full.Bytes), "again\n") || full.Lines != 6 {
		t.Fatalf("full after reopen = %+v (%q)", full, full.Bytes)
	}
}

func TestSpoolRedactsAtRest(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "redacted")
	s := openTestSpool(t, output.SpoolOptions{Dir: dir, Redactor: redactAdapter{redact.New()}})
	assertNoSecret := func(secret string) {
		t.Helper()
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir: %v", err)
		}
		for _, e := range entries {
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%s holds the secret: %q", e.Name(), raw)
			}
		}
	}
	if _, err := s.Append([]byte("password=hunter2\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	assertNoSecret("hunter2")
	if _, err := s.Append([]byte("password=")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	assertNoSecret("hunter2")
	if _, err := s.Append([]byte("hunter2\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	assertNoSecret("hunter2")
	// A secret that only matches once the line is complete must not be
	// left behind by the first chunk's standalone redaction either.
	const jwt = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.eyJzaWduIjoiYWJjIn0"
	for _, chunk := range []string{"Authorization: Be", "arer " + jwt, "\n"} {
		if _, err := s.Append([]byte(chunk)); err != nil {
			t.Fatalf("Append: %v", err)
		}
		assertNoSecret(jwt)
	}
	v := mustView(t, s, output.ViewSpec{Mode: output.ModeFull})
	if bytes.Contains(v.Bytes, []byte("hunter2")) || !bytes.Contains(v.Bytes, []byte("password=[REDACTED]\n")) {
		t.Fatalf("view = %q", v.Bytes)
	}
	if bytes.Contains(v.Bytes, []byte(jwt)) || !bytes.Contains(v.Bytes, []byte("Authorization: Bearer [REDACTED]\n")) {
		t.Fatalf("view after split authorization line = %q", v.Bytes)
	}
}

func TestSpoolExport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "export-session")
	now := time.Date(2026, 12, 29, 3, 0, 0, 0, time.FixedZone("CST", 8*3600))
	s := openTestSpool(t, output.SpoolOptions{Dir: dir, Redactor: redactAdapter{redact.New()}, Now: func() time.Time { return now }})

	if _, err := s.Append([]byte("```go\nfmt.Println(`hi`)\n```\npassword=hunter2\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	time.Sleep(10 * time.Millisecond)
	if _, err := s.Append([]byte("done\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}

	var md bytes.Buffer
	if err := s.Export(&md, "markdown"); err != nil {
		t.Fatalf("Export markdown: %v", err)
	}
	out := md.String()
	for _, want := range []string{"export-session", "2026-12-29T03:00:00+08:00", "password=[REDACTED]", "done"} {
		if !strings.Contains(out, want) {
			t.Fatalf("markdown export lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hunter2") {
		t.Fatalf("markdown export leaked a secret:\n%s", out)
	}
	if strings.Count(out, "password=hunter2") != 0 {
		t.Fatal("unreachable")
	}
	// The fence must be longer than any backtick run in the content.
	fence := longestBacktickRun(out)
	if fence < 4 {
		t.Fatalf("fence run = %d, want a fence longer than the content's ```", fence)
	}
	if !strings.Contains(out, strings.Repeat("`", fence)+" text\n") {
		t.Fatalf("fence with info string missing:\n%s", out)
	}
	if strings.Count(out, "\n"+strings.Repeat("`", fence)) != 2 {
		t.Fatalf("expected exactly two fence lines:\n%s", out)
	}

	var text bytes.Buffer
	if err := s.Export(&text, "text"); err != nil {
		t.Fatalf("Export text: %v", err)
	}
	if text.String() != "```go\nfmt.Println(`hi`)\n```\npassword=[REDACTED]\ndone\n" {
		t.Fatalf("text export = %q", text.String())
	}

	if err := s.Export(&bytes.Buffer{}, "html"); !errors.Is(err, output.ErrInvalid) {
		t.Fatalf("Export(unknown) error = %v, want ErrInvalid", err)
	}
}

func longestBacktickRun(s string) int {
	best, run := 0, 0
	for _, c := range s {
		if c == '`' {
			run++
			if run > best {
				best = run
			}
		} else {
			run = 0
		}
	}
	return best
}

func TestSpoolExportEmptyAndEmptySpool(t *testing.T) {
	s := openTestSpool(t, output.SpoolOptions{})
	var md bytes.Buffer
	if err := s.Export(&md, "markdown"); err != nil {
		t.Fatalf("Export on empty spool: %v", err)
	}
	if !strings.Contains(md.String(), "```") {
		t.Fatalf("empty export lacks a fence:\n%s", md.String())
	}
}

func TestSpoolCloseAndErrors(t *testing.T) {
	s := openTestSpool(t, output.SpoolOptions{})
	if _, err := s.Append([]byte("x\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := s.Append([]byte("y\n")); !errors.Is(err, output.ErrClosed) {
		t.Fatalf("Append after Close error = %v", err)
	}
	if _, err := s.View(output.ViewSpec{Mode: output.ModeTail, Lines: 1}); !errors.Is(err, output.ErrClosed) {
		t.Fatalf("View after Close error = %v", err)
	}
	if err := s.Export(&bytes.Buffer{}, "text"); !errors.Is(err, output.ErrClosed) {
		t.Fatalf("Export after Close error = %v", err)
	}
	if _, err := output.OpenSpool(output.SpoolOptions{Dir: filepath.Join(t.TempDir(), "f", "x")}); err != nil {
		t.Fatalf("OpenSpool creates parent dirs: %v", err)
	}
	if _, err := output.OpenSpool(output.SpoolOptions{Dir: ""}); err == nil {
		t.Fatal("OpenSpool with empty Dir must fail")
	}
}

func TestSpoolReplayPolicyDefaultsOff(t *testing.T) {
	s := openTestSpool(t, output.SpoolOptions{})
	if p := s.Replay(); p.Enabled {
		t.Fatalf("Replay default = %+v, want disabled", p)
	}
	if _, err := s.Append([]byte("a\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	// The policy never blocks reads; the caller gates the replay feature.
	v := mustView(t, s, output.ViewSpec{Mode: output.ModeFull})
	if string(v.Bytes) != "a\n" {
		t.Fatalf("full view under default policy = %q", v.Bytes)
	}
	s.SetReplay(output.ReplayPolicy{Enabled: true})
	if p := s.Replay(); !p.Enabled {
		t.Fatal("SetReplay did not take effect")
	}
}

func TestSpoolViewSinceWithFilter(t *testing.T) {
	s := openTestSpool(t, output.SpoolOptions{})
	c, err := s.Append([]byte("keep 1\nskip\nkeep 2\n"))
	if err != nil {
		t.Fatalf("Append: %v", err)
	}
	if _, err := s.Append([]byte("keep 3\n")); err != nil {
		t.Fatalf("Append: %v", err)
	}
	v := mustView(t, s, output.ViewSpec{Mode: output.ModeSince, Cursor: c, Filter: "keep"})
	if string(v.Bytes) != "keep 3\n" || v.Lines != 1 || v.Truncated {
		t.Fatalf("since+filter = %+v (%q)", v, v.Bytes)
	}
}

func TestSpoolViewRangeAcrossRotation(t *testing.T) {
	s := openTestSpool(t, output.SpoolOptions{MaxFileBytes: 24, Now: time.Now})
	for i := 0; i < 6; i++ {
		if _, err := s.Append([]byte("line\n")); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	if s.Files() < 2 {
		t.Fatalf("Files = %d, want rotation", s.Files())
	}
	rng := mustView(t, s, output.ViewSpec{Mode: output.ModeRange, FromLine: 2, ToLine: 4})
	if string(rng.Bytes) != "line\nline\nline\n" || rng.Lines != 3 {
		t.Fatalf("range across rotation = %+v (%q)", rng, rng.Bytes)
	}
	ref := mustView(t, s, output.ViewSpec{Mode: output.ModeReference})
	if ref.Lines != 6 || ref.Total != 30 {
		t.Fatalf("reference = %+v", ref)
	}
}
