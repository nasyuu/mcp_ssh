package audit_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"mssh/internal/audit"
)

// padded returns a record whose line is a few hundred bytes long.
func padded(action string) audit.Record {
	r := rec(action)
	r.Reason = "reason " + action + " " + fmt.Sprintf("%060d", 0)
	return r
}

func TestRotationKeepsChainAcrossFiles(t *testing.T) {
	opts := newOptions(t)
	opts.MaxSizeBytes = 700
	opts.Now = func() time.Time { return fixedTime }
	l := openLogger(t, opts)

	const n = 7
	for i := 1; i <= n; i++ {
		logRecord(t, l, padded(fmt.Sprintf("task.exec.%d", i)))
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) < 2 {
		t.Fatalf("expected rotation, got %d files", len(files))
	}
	// Rotation happens as soon as a write crosses the limit, so every file
	// fits the limit once its last record is removed.
	for _, f := range files {
		lines := readLines(t, f)
		var kept int
		for _, line := range lines[:len(lines)-1] {
			kept += len(line) + 1
		}
		if kept > int(opts.MaxSizeBytes) {
			t.Errorf("%s kept %d bytes before its last of %d records, above the %d byte limit", filepath.Base(f), kept, len(lines), opts.MaxSizeBytes)
		}
	}
	for i, f := range files {
		if seq, want := fileSeq(t, filepath.Base(f)), int64(i+1); seq != want {
			t.Errorf("file %d has seq %d, want %d", i, seq, want)
		}
		if filepath.Base(f) != fmt.Sprintf("ops-20261229-%d.jsonl", i+1) {
			t.Errorf("rotated file named %q", filepath.Base(f))
		}
	}

	// The chain continues across files: first record of file k links to the
	// last hash of file k-1 and seq never restarts.
	var prev string
	var seqs []int64
	for _, f := range files {
		var last int64
		last, prev = verifyChainFrom(t, f, prev)
		for _, line := range readLines(t, f) {
			seqs = append(seqs, num(t, decodeLine(t, line)["seq"]))
		}
		if last == 0 {
			t.Errorf("%s is empty", f)
		}
	}
	if len(seqs) != n {
		t.Fatalf("got %d records over %d files, want %d", len(seqs), len(files), n)
	}
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Errorf("record %d has seq %d", i, s)
		}
	}
	if got, err := l.Verify(context.Background(), audit.ClassOps); err != nil || got != n {
		t.Errorf("Verify = %d, %v; want %d, nil", got, err, n)
	}
}

func TestRotationUsesTheDayOfRotation(t *testing.T) {
	day := fixedTime
	opts := newOptions(t)
	opts.Now = func() time.Time { return day }
	l := openLogger(t, opts)
	logRecord(t, l, rec("task.exec"))
	day = day.Add(24 * time.Hour)
	if err := l.Rotate(); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	logRecord(t, l, rec("task.exec"))
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	if a, b := filepath.Base(files[0]), filepath.Base(files[1]); a != "ops-20261229-1.jsonl" || b != "ops-20261230-2.jsonl" {
		t.Errorf("rotated files named %q and %q", a, b)
	}
	_, prev := verifyChain(t, files[0])
	verifyChainFrom(t, files[1], prev)
}

func TestManualRotateStartsNewFileAndContinuesChain(t *testing.T) {
	opts := newOptions(t)
	l := openLogger(t, opts)
	logRecord(t, l, rec("task.exec"))
	logRecord(t, l, rec("task.exec"))
	if err := l.Rotate(); err != nil {
		t.Fatalf("Rotate: %v", err)
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 2 {
		t.Fatalf("got %d files after Rotate, want 2", len(files))
	}
	if fi, err := os.Stat(files[1]); err != nil || fi.Size() != 0 {
		t.Errorf("new active file after Rotate: %v, %v", fi, err)
	}
	logRecord(t, l, rec("task.exec"))
	logRecord(t, l, rec("task.exec"))
	files = classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 2 {
		t.Fatalf("got %d files, want 2", len(files))
	}
	last, prev := verifyChain(t, files[0])
	if last != 2 {
		t.Fatalf("first file ends at seq %d, want 2", last)
	}
	if last2, _ := verifyChainFrom(t, files[1], prev); last2 != 4 {
		t.Errorf("second file ends at seq %d, want 4", last2)
	}
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 4 {
		t.Errorf("Verify = %d, %v; want 4, nil", n, err)
	}
	// Rotating a class that has not written anything is a no-op.
	if err := l.Rotate(); err != nil {
		t.Errorf("Rotate: %v", err)
	}
	if got := classFiles(t, opts.Dir, audit.ClassOps); len(got) != 3 {
		t.Errorf("got %d files, want 3", len(got))
	}
	if err := l.Rotate(); err != nil {
		t.Errorf("Rotate of an empty active file: %v", err)
	}
	if got := classFiles(t, opts.Dir, audit.ClassOps); len(got) != 3 {
		t.Errorf("Rotate of an empty active file created a file: %d files", len(got))
	}
}

func TestOpenDeletesExpiredRotatedFilesButNeverTheActiveOne(t *testing.T) {
	opts := newOptions(t)
	opts.MaxAge = time.Hour
	opts.MaxSizeBytes = 600
	l := openLogger(t, opts)
	const n = 5
	for i := 0; i < n; i++ {
		logRecord(t, l, padded("task.exec"))
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) < 2 {
		t.Fatalf("expected rotation, got %d files", len(files))
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, f := range files { // the active file gets an old mtime too and must survive
		if err := os.Chtimes(f, old, old); err != nil {
			t.Fatal(err)
		}
	}
	stray := filepath.Join(opts.Dir, "notes.txt")
	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(stray, old, old); err != nil {
		t.Fatal(err)
	}

	l2 := openLogger(t, opts)
	for _, f := range files[:len(files)-1] {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("expired rotated file %s still exists (%v)", filepath.Base(f), err)
		}
	}
	if _, err := os.Stat(files[len(files)-1]); err != nil {
		t.Errorf("active file removed: %v", err)
	}
	if _, err := os.Stat(stray); err != nil {
		t.Errorf("unrelated file removed: %v", err)
	}
	// The surviving chain still verifies even though it no longer starts at seq 1.
	want := len(readLines(t, files[len(files)-1]))
	if got, err := l2.Verify(context.Background(), audit.ClassOps); err != nil || got != want {
		t.Errorf("Verify = %d, %v; want %d, nil", got, err, want)
	}
}

// File numbers keep growing after retention removed the oldest files, so a
// new file never reuses the name of a deleted one within the same day.
func TestRotationNumbersContinueAfterRetention(t *testing.T) {
	opts := newOptions(t)
	opts.MaxAge = time.Hour
	opts.MaxSizeBytes = 600
	l := openLogger(t, opts)
	const first, more = 5, 3
	for i := 0; i < first; i++ {
		logRecord(t, l, padded("task.exec"))
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	highest := fileSeq(t, filepath.Base(files[len(files)-1]))
	deleted := len(readLines(t, files[0]))
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	l2 := openLogger(t, opts) // retention removes files[0]
	if _, err := os.Stat(files[0]); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expired file still exists: %v", err)
	}

	for i := 0; i < more; i++ {
		logRecord(t, l2, padded("task.exec"))
	}
	after := classFiles(t, opts.Dir, audit.ClassOps)
	var numbers []int64
	for _, f := range after {
		numbers = append(numbers, fileSeq(t, filepath.Base(f)))
	}
	slices.Sort(numbers)
	for i, n := range numbers {
		if i > 0 && n == numbers[i-1] || n <= 0 {
			t.Errorf("file numbers %v repeat or start at zero", numbers)
		}
	}
	if numbers[len(numbers)-1] <= highest {
		t.Errorf("newest file number %d does not exceed the previous highest %d", numbers[len(numbers)-1], highest)
	}
	// The chain now starts at the first surviving record, whose prev link
	// points at the deleted file.
	var prev string
	if first := readLines(t, after[0]); len(first) > 0 {
		prev = str(t, decodeLine(t, first[0])["prev"])
	}
	var seqs []int64
	for _, f := range after {
		_, prev = verifyChainFrom(t, f, prev)
		for _, line := range readLines(t, f) {
			seqs = append(seqs, num(t, decodeLine(t, line)["seq"]))
		}
	}
	for i := 1; i < len(seqs); i++ {
		if seqs[i] != seqs[i-1]+1 {
			t.Errorf("seq %d follows %d", seqs[i], seqs[i-1])
		}
	}
	if got, want := len(seqs), first-deleted+more; got != want {
		t.Errorf("got %d records over the surviving files, want %d", got, want)
	}
}

func TestRotationSweepsExpiredRotatedFiles(t *testing.T) {
	opts := newOptions(t)
	opts.MaxAge = time.Hour
	opts.MaxSizeBytes = 1300 // two padded records per file
	// The clock runs two hours ahead of the file system so every rotated
	// file is already older than MaxAge when the next rotation sweeps.
	opts.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	l := openLogger(t, opts)
	const n = 5
	for i := 0; i < n; i++ {
		logRecord(t, l, padded("task.exec"))
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 1 {
		t.Fatalf("got %d files after sweeping, want only the active one", len(files))
	}
	lines := readLines(t, files[0])
	if len(lines) == 0 || len(lines) >= n {
		t.Fatalf("active file holds %d of %d records", len(lines), n)
	}
	for i := 1; i < len(lines); i++ {
		if prev, cur := num(t, decodeLine(t, lines[i-1])["seq"]), num(t, decodeLine(t, lines[i])["seq"]); cur != prev+1 {
			t.Errorf("kept seqs are not contiguous: %d then %d", prev, cur)
		}
	}
	if got, err := l.Verify(context.Background(), audit.ClassOps); err != nil || got != len(lines) {
		t.Errorf("Verify = %d, %v; want %d, nil", got, err, len(lines))
	}
	seqs := make([]int64, len(lines))
	for i, line := range lines {
		seqs[i] = num(t, decodeLine(t, line)["seq"])
	}
	if seqs[0] != int64(n-len(lines)+1) || seqs[len(seqs)-1] != n {
		t.Errorf("kept seqs %v, want %d..%d", seqs, n-len(lines)+1, n)
	}
}

func TestOpenAppliesRetentionPerClass(t *testing.T) {
	opts := newOptions(t)
	opts.MaxSizeBytes = 600
	opts.Retention = map[audit.Class]time.Duration{
		audit.ClassOps:      time.Hour,
		audit.ClassSecurity: 72 * time.Hour,
	}
	l := openLogger(t, opts)
	for i := 0; i < 3; i++ {
		logRecord(t, l, padded("task.exec"))
		s := padded("client.register")
		s.Class = audit.ClassSecurity
		logRecord(t, l, s)
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	old := time.Now().Add(-2 * time.Hour)
	for _, class := range []audit.Class{audit.ClassOps, audit.ClassSecurity} {
		files := classFiles(t, opts.Dir, class)
		if len(files) < 2 {
			t.Fatalf("%s: expected rotation, got %d files", class, len(files))
		}
		for _, f := range files {
			if err := os.Chtimes(f, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}

	openLogger(t, opts)
	if got := classFiles(t, opts.Dir, audit.ClassOps); len(got) != 1 {
		t.Errorf("ops: got %d files after retention, want 1", len(got))
	}
	if got := classFiles(t, opts.Dir, audit.ClassSecurity); len(got) < 2 {
		t.Errorf("security: got %d files after retention, want the rotated ones kept", len(got))
	}
}
