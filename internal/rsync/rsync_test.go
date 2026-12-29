package rsync

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/mirror"
)

type scriptedRunner struct {
	calls  [][]string
	output []string // one stdout per call; last entry repeats
	stderr string
	exit   int
	err    error
}

func (r *scriptedRunner) Run(_ context.Context, argv []string, _ io.Reader) ([]byte, []byte, int, error) {
	r.calls = append(r.calls, append([]string(nil), argv...))
	out := ""
	if len(r.output) > 0 {
		i := len(r.calls) - 1
		if i >= len(r.output) {
			i = len(r.output) - 1
		}
		out = r.output[i]
	}
	return []byte(out), []byte(r.stderr), r.exit, r.err
}

func TestCompareBuildsFlagsAndParsesItemize(t *testing.T) {
	r := &scriptedRunner{output: []string{
		">f+++++++ 5 a.txt\n" +
			">f.st...... 3 sub/b.txt\n" +
			"cd+++++++ 96 sub/\n" +
			"*deleting old.bin\n" +
			"*deleting olddir/\n" +
			"some noise line\n",
	}}
	changes, err := Compare(context.Background(), r, "/src", "/dst", mirror.Options{
		Include:      []string{"*.txt"},
		Exclude:      []string{"*.log"},
		Recursive:    true,
		Delete:       true,
		PreserveMode: true,
		PreserveTime: true,
	})
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1", len(r.calls))
	}
	want := []string{"-r", "-t", "-p", "--exclude=*.log", "--include=*.txt", "--include=*/", "--exclude=*",
		"--delete", "-n", "--out-format=%i %l %n", "--", "/src/", "/dst/"}
	if got := r.calls[0]; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	wantChanges := []mirror.Change{
		{Path: "a.txt", Kind: mirror.KindAdd, Size: 5},
		{Path: "old.bin", Kind: mirror.KindDelete},
		{Path: "olddir", Kind: mirror.KindDelete, Reason: "directory"},
		{Path: "sub", Kind: mirror.KindMkdir},
		{Path: "sub/b.txt", Kind: mirror.KindUpdate, Size: 3},
	}
	if fmt.Sprint(changes) != fmt.Sprint(wantChanges) {
		t.Fatalf("changes = %+v, want %+v", changes, wantChanges)
	}
}

func TestApplyRunsCompareThenTransferAndCountsSummary(t *testing.T) {
	r := &scriptedRunner{output: []string{
		">f+++++++ 5 a.txt\ncd+++++++ 96 sub/\n>f.st...... 3 sub/b.txt\n*deleting old.bin\n",
		"",
	}}
	sum, err := Apply(context.Background(), r, "/src", "/dst", mirror.Options{Recursive: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("calls = %d, want 2", len(r.calls))
	}
	if !containsFlag(r.calls[0], "-n") {
		t.Fatalf("first call must be a dry run: %q", r.calls[0])
	}
	if containsFlag(r.calls[1], "-n") {
		t.Fatalf("second call must apply: %q", r.calls[1])
	}
	if containsFlag(r.calls[0], "--delete") {
		t.Fatalf("default sync must not delete: %q", r.calls[0])
	}
	if sum.Copied != 2 || sum.Mkdirs != 1 || sum.Deleted != 1 || sum.Bytes != 8 || sum.DryRun {
		t.Fatalf("summary = %+v", sum)
	}
	if len(sum.Changes) != 4 {
		t.Fatalf("changes = %+v", sum.Changes)
	}
}

func TestApplyNoChangesSkipsTransfer(t *testing.T) {
	r := &scriptedRunner{output: []string{""}}
	sum, err := Apply(context.Background(), r, "/src", "/dst", mirror.Options{Recursive: true, PreserveTime: true})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("calls = %d, want 1 (compare only): %q", len(r.calls), r.calls)
	}
	if sum.Copied != 0 || len(sum.Changes) != 0 || sum.DryRun {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestApplyDryRunWritesNothing(t *testing.T) {
	r := &scriptedRunner{output: []string{">f+++++++ 5 a.txt\n"}}
	sum, err := Apply(context.Background(), r, "/src", "/dst", mirror.Options{Recursive: true, DryRun: true})
	if err != nil {
		t.Fatalf("apply dry run: %v", err)
	}
	if len(r.calls) != 1 || !containsFlag(r.calls[0], "-n") {
		t.Fatalf("dry run calls = %q", r.calls)
	}
	if !sum.DryRun || sum.Copied != 0 || len(sum.Changes) != 1 {
		t.Fatalf("summary = %+v", sum)
	}
}

func TestToolMissingAndFailureExitAreDistinct(t *testing.T) {
	_, err := Compare(context.Background(), &scriptedRunner{err: fmt.Errorf("%w: rsync", ErrToolMissing)},
		"/src", "/dst", mirror.Options{})
	if errcode.Code(err) != errcode.CodeCapabilityUnavailable {
		t.Fatalf("missing tool error = %v (%s), want CAPABILITY_UNAVAILABLE", err, errcode.Code(err))
	}

	r := &scriptedRunner{exit: 23, stderr: "rsync: send_files failed: Permission denied\n"}
	_, err = Apply(context.Background(), r, "/src", "/dst", mirror.Options{})
	if errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("failure exit error = %v (%s), want UNAVAILABLE", err, errcode.Code(err))
	}
	if !strings.Contains(err.Error(), "status 23") || !strings.Contains(err.Error(), "Permission denied") {
		t.Fatalf("failure exit message = %v", err)
	}
	// The real transfer must not be attempted after a failed comparison.
	if len(r.calls) != 1 {
		t.Fatalf("calls after failed compare = %d, want 1", len(r.calls))
	}

	// A cancelled copy must surface as cancellation, not as a tool failure.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Compare(ctx, &scriptedRunner{}, "/src", "/dst", mirror.Options{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled compare error = %v, want context.Canceled", err)
	}
}

func TestUnsupportedOptionsAndPathBoundariesRejectedBeforeRunning(t *testing.T) {
	cases := []struct {
		name string
		src  string
		dst  string
		opt  mirror.Options
		code string
	}{
		{"max bytes", "/src", "/dst", mirror.Options{MaxBytes: 10}, errcode.CodeCapabilityUnavailable},
		{"reject symlinks", "/src", "/dst", mirror.Options{Symlinks: "reject"}, errcode.CodeCapabilityUnavailable},
		{"unknown symlinks", "/src", "/dst", mirror.Options{Symlinks: "follow-all"}, errcode.CodeInvalidArgument},
		{"relative source", "src", "/dst", mirror.Options{}, errcode.CodeInvalidArgument},
		{"relative destination", "/src", "dst", mirror.Options{}, errcode.CodeInvalidArgument},
		{"source parent", "/src/../etc", "/dst", mirror.Options{}, errcode.CodeInvalidArgument},
		{"destination parent", "/src", "/dst/..", mirror.Options{}, errcode.CodeInvalidArgument},
		{"newline in path", "/src\nx", "/dst", mirror.Options{}, errcode.CodeInvalidArgument},
		{"bad include pattern", "/src", "/dst", mirror.Options{Include: []string{"bad\x00"}}, errcode.CodeInvalidArgument},
		{"bad exclude pattern", "/src", "/dst", mirror.Options{Exclude: []string{"bad\nline"}}, errcode.CodeInvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &scriptedRunner{output: []string{">f+++++++ 1 a\n"}}
			if _, err := Compare(context.Background(), r, tc.src, tc.dst, tc.opt); errcode.Code(err) != tc.code {
				t.Fatalf("error = %v (%s), want %s", err, errcode.Code(err), tc.code)
			}
			if len(r.calls) != 0 {
				t.Fatalf("runner was invoked for rejected input: %q", r.calls)
			}
		})
	}
}

func TestExecuteRevalidatesPlan(t *testing.T) {
	r := &scriptedRunner{output: []string{">f+++++++ 5 a.txt\n", ">f+++++++ 5 a.txt\n>f+++++++ 1 new.txt\n"}}
	plan, err := Preview(context.Background(), r, "/src", "/dst", mirror.Options{Recursive: true})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("preview calls = %d, want 1", len(r.calls))
	}
	if _, err := Execute(context.Background(), r, plan, "/src", "/dst"); !errors.Is(err, mirror.ErrStalePlan) {
		t.Fatalf("stale execute error = %v, want ErrStalePlan", err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("stale execute must not run the transfer: calls = %q", r.calls)
	}
}

func TestLocalRunnerMissingBinary(t *testing.T) {
	_, _, _, err := (&LocalRunner{Path: filepath.Join(t.TempDir(), "no-such-rsync")}).Run(context.Background(), []string{"--version"}, nil)
	if !errors.Is(err, ErrToolMissing) {
		t.Fatalf("missing binary error = %v, want ErrToolMissing", err)
	}
}

func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	base := time.Unix(1700000000, 0)
	for name, content := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(full, base, base); err != nil {
			t.Fatal(err)
		}
	}
}

func requireRsync(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("rsync"); err != nil {
		t.Skip("rsync binary not available in this environment")
	}
}

func TestRealRsyncIncludeExcludeNoChangeAndDelete(t *testing.T) {
	requireRsync(t)
	ctx := context.Background()
	src, dst := t.TempDir(), t.TempDir()
	writeTree(t, src, map[string]string{
		"a.txt":     "alpha",
		"b.log":     "beta",
		"sub/c.txt": "gamma",
		"sub/d.log": "delta",
	})
	writeTree(t, dst, map[string]string{"extra.txt": "keep"})
	r := &LocalRunner{}
	opt := mirror.Options{Recursive: true, PreserveTime: true, Include: []string{"*.txt"}}
	changes, err := Compare(ctx, r, src, dst, opt)
	if err != nil {
		t.Fatalf("compare: %v", err)
	}
	seen := map[string]string{}
	for _, ch := range changes {
		if ch.Kind == mirror.KindAdd || ch.Kind == mirror.KindUpdate {
			seen[ch.Path] = ch.Kind
		}
	}
	if seen["a.txt"] != mirror.KindAdd || seen["sub/c.txt"] != mirror.KindAdd {
		t.Fatalf("included files missing from changes: %+v", changes)
	}
	for _, name := range []string{"b.log", "sub/d.log"} {
		if _, ok := seen[name]; ok {
			t.Fatalf("excluded file in changes: %+v", changes)
		}
	}
	// Dry run must not write files.
	if _, err := os.Stat(filepath.Join(dst, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry-run compare wrote a file")
	}
	sum, err := Apply(ctx, r, src, dst, opt)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if sum.Copied == 0 {
		t.Fatalf("apply copied nothing: %+v", sum)
	}
	for name, want := range map[string]string{"a.txt": "alpha", "sub/c.txt": "gamma"} {
		got, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s = %q (%v), want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"b.log", "sub/d.log"} {
		if _, err := os.Stat(filepath.Join(dst, name)); !os.IsNotExist(err) {
			t.Fatalf("excluded %s was copied", name)
		}
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); err != nil {
		t.Fatalf("default sync deleted destination-only file: %v", err)
	}
	// A second comparison after a complete sync reports no changes.
	changes, err = Compare(ctx, r, src, dst, opt)
	if err != nil {
		t.Fatalf("re-compare: %v", err)
	}
	if len(changes) != 0 {
		t.Fatalf("expected no changes after sync, got %+v", changes)
	}
	// Mirror mode deletes only when explicitly requested.
	opt.Delete = true
	opt.Include = nil
	sum, err = Apply(ctx, r, src, dst, opt)
	if err != nil {
		t.Fatalf("mirror apply: %v", err)
	}
	if sum.Deleted == 0 {
		t.Fatalf("mirror apply deleted nothing: %+v", sum)
	}
	if _, err := os.Stat(filepath.Join(dst, "extra.txt")); !os.IsNotExist(err) {
		t.Fatalf("mirror apply kept destination-only file")
	}
	// Update detection: changed content and size.
	writeTree(t, src, map[string]string{"a.txt": "alpha-changed"})
	changes, err = Compare(ctx, r, src, dst, opt)
	if err != nil {
		t.Fatalf("update compare: %v", err)
	}
	foundUpdate := false
	for _, ch := range changes {
		if ch.Path == "a.txt" && ch.Kind == mirror.KindUpdate {
			foundUpdate = true
		}
	}
	if !foundUpdate {
		t.Fatalf("changed file not reported as update: %+v", changes)
	}
}

func TestRealRsyncErrorExit(t *testing.T) {
	requireRsync(t)
	src := t.TempDir()
	writeTree(t, src, map[string]string{"a.txt": "hello"})
	dstFile := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(dstFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Apply(context.Background(), &LocalRunner{}, src, dstFile, mirror.Options{Recursive: true})
	if errcode.Code(err) != errcode.CodeUnavailable {
		t.Fatalf("error = %v (%s), want UNAVAILABLE", err, errcode.Code(err))
	}
	if !strings.Contains(err.Error(), "rsync exited with status") {
		t.Fatalf("error message = %v", err)
	}
}

func containsFlag(argv []string, flag string) bool {
	for _, a := range argv {
		if a == flag {
			return true
		}
	}
	return false
}
