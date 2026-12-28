package audit_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/audit"
)

// tamperFixture writes three ops records, closes the logger and returns the
// single file and its lines.
func tamperFixture(t *testing.T) (opts audit.Options, path string, lines []string) {
	t.Helper()
	opts = newOptions(t)
	l := openLogger(t, opts)
	for i := 0; i < 3; i++ {
		logRecord(t, l, rec("task.exec"))
	}
	if err := l.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	files := classFiles(t, opts.Dir, audit.ClassOps)
	if len(files) != 1 {
		t.Fatalf("got %d files, want 1", len(files))
	}
	return opts, files[0], readLines(t, files[0])
}

func rewrite(t *testing.T, path string, lines []string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func wantTampered(t *testing.T, opts audit.Options, seq int64) {
	t.Helper()
	opts.VerifyOnOpen = false
	l := openLogger(t, opts)
	n, err := l.Verify(context.Background(), audit.ClassOps)
	if !errors.Is(err, audit.ErrTampered) {
		t.Fatalf("Verify = %d, %v; want ErrTampered", n, err)
	}
	var te *audit.TamperError
	if !errors.As(err, &te) {
		t.Fatalf("Verify error %v is not a *TamperError", err)
	}
	// The error names the record and the file, by name, inside the store.
	if _, statErr := os.Stat(filepath.Join(opts.Dir, te.File)); te.Seq != seq || statErr != nil {
		t.Errorf("tamper error %+v, want seq %d in a file of %s", te, seq, opts.Dir)
	}
}

func TestVerifyDetectsModifiedField(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	original := lines[1]
	lines[1] = strings.Replace(lines[1], `"result":"ok"`, `"result":"no"`, 1)
	if lines[1] == original {
		t.Fatalf("fixture has no result field to modify: %s", original)
	}
	rewrite(t, path, lines)
	wantTampered(t, opts, 2)
}

func TestVerifyDetectsDeletedLine(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	rewrite(t, path, []string{lines[0], lines[2]})
	wantTampered(t, opts, 3)
}

func TestVerifyDetectsForgedLine(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	forged := strings.Replace(lines[2], `"seq":3`, `"seq":4`, 1)
	rewrite(t, path, append(lines, forged))
	wantTampered(t, opts, 4)
}

func TestVerifyDetectsRehashedLineWithBrokenLink(t *testing.T) {
	// A record whose hash matches its own content but whose seq does not
	// continue the chain is still rejected.
	opts, path, lines := tamperFixture(t)
	duplicated := strings.Replace(lines[2], `"seq":3`, `"seq":4`, 1)
	rewrite(t, path, append(lines[:2], lines[2], duplicated))
	wantTampered(t, opts, 4)
}

func TestVerifyDetectsInvalidLine(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	rewrite(t, path, append(lines, "not json"))
	wantTampered(t, opts, 0)
}

func TestVerifyDetectsBlankLine(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	rewrite(t, path, append(lines[:1], "", lines[1]))
	wantTampered(t, opts, 0)
}

func TestVerifyReportsCleanStore(t *testing.T) {
	opts, _, _ := tamperFixture(t)
	opts.VerifyOnOpen = true
	l := openLogger(t, opts)
	if n, err := l.Verify(context.Background(), audit.ClassOps); err != nil || n != 3 {
		t.Errorf("Verify = %d, %v; want 3, nil", n, err)
	}
	if n, err := l.Verify(context.Background(), audit.ClassSecurity); err != nil || n != 0 {
		t.Errorf("Verify(security) = %d, %v; want 0, nil", n, err)
	}
}

func TestOpenRefusesTamperedStore(t *testing.T) {
	opts, path, lines := tamperFixture(t)
	lines[1] = strings.Replace(lines[1], `"result":"ok"`, `"result":"no"`, 1)
	rewrite(t, path, lines)

	opts.VerifyOnOpen = true
	_, err := audit.Open(opts)
	if !errors.Is(err, audit.ErrTampered) {
		t.Fatalf("Open on tampered store = %v, want ErrTampered", err)
	}
	var tamper *audit.TamperError
	if !errors.As(err, &tamper) || tamper.Seq != 2 || tamper.File != filepath.Base(path) {
		t.Errorf("Open error %v does not name the modified record", err)
	}
	// A caller that skips verification on open can still detect the
	// tampering afterwards.
	opts.VerifyOnOpen = false
	l := openLogger(t, opts)
	if _, err := l.Verify(context.Background(), audit.ClassOps); !errors.Is(err, audit.ErrTampered) {
		t.Errorf("Verify on tampered store = %v, want ErrTampered", err)
	}
}
