package logsource

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type archiveFakeRunner struct {
	cmds     []string
	out      []byte
	execErr  error
	testErr  error
	contexts []context.Context
}

func (r *archiveFakeRunner) Exec(ctx context.Context, command string) ([]byte, error) {
	r.cmds = append(r.cmds, command)
	r.contexts = append(r.contexts, ctx)
	if strings.Contains(command, " -t -- ") {
		if r.testErr != nil {
			return nil, r.testErr
		}
		return nil, nil
	}
	if r.execErr != nil {
		return nil, r.execErr
	}
	return r.out, nil
}

func TestCommandOpenerReadArchiveRangeUsesBoundedPipeline(t *testing.T) {
	runner := &archiveFakeRunner{out: []byte("0123456789")}
	opener := CommandOpener{Runner: runner}
	src := Source{Kind: "file", Path: "/var/log/app.log.gz", Compressed: true}
	got, err := opener.ReadArchiveRange(t.Context(), src, 100, 10)
	if err != nil || string(got) != "0123456789" {
		t.Fatalf("range=%q err=%v", got, err)
	}
	if len(runner.cmds) != 1 {
		t.Fatalf("full range should not run integrity test: %v", runner.cmds)
	}
	if !strings.Contains(runner.cmds[0], "tail -c +101") || !strings.Contains(runner.cmds[0], "head -c 10") {
		t.Fatalf("unexpected command %q", runner.cmds[0])
	}
}

func TestCommandOpenerReadArchiveRangeVerifiesShortArchive(t *testing.T) {
	runner := &archiveFakeRunner{out: []byte("short")}
	opener := CommandOpener{Runner: runner}
	src := Source{Kind: "file", Path: "app.log.bz2", Compressed: true}
	got, err := opener.ReadArchiveRange(t.Context(), src, 0, 10)
	if err != nil || string(got) != "short" {
		t.Fatalf("valid short archive: %q, %v", got, err)
	}
	if len(runner.cmds) != 2 || !strings.Contains(runner.cmds[1], "bzip2 -t -- 'app.log.bz2'") {
		t.Fatalf("missing integrity test: %v", runner.cmds)
	}
	runner = &archiveFakeRunner{out: []byte("short"), testErr: errors.New("corrupt")}
	if _, err := (CommandOpener{Runner: runner}).ReadArchiveRange(t.Context(), src, 0, 10); err == nil {
		t.Fatal("corrupt short archive accepted")
	}
}

func TestCommandOpenerReadArchiveRangeRejectsBadInputs(t *testing.T) {
	runner := &archiveFakeRunner{out: []byte("0123456789")}
	opener := CommandOpener{Runner: runner}
	src := Source{Kind: "file", Path: "app.log.gz", Compressed: true}
	if _, err := opener.ReadArchiveRange(t.Context(), src, -1, 10); err == nil {
		t.Fatal("negative offset accepted")
	}
	if _, err := opener.ReadArchiveRange(t.Context(), src, 0, 0); err == nil {
		t.Fatal("zero size accepted")
	}
	if _, err := opener.ReadArchiveRange(t.Context(), src, 0, MaxRangeBytes+1); err == nil {
		t.Fatal("oversize accepted")
	}
	if _, err := opener.ReadArchiveRange(t.Context(), Source{Path: "a.log"}, 0, 10); err == nil {
		t.Fatal("uncompressed source accepted")
	}
	if len(runner.cmds) != 0 {
		t.Fatalf("invalid input executed commands: %v", runner.cmds)
	}
	runner = &archiveFakeRunner{out: make([]byte, 11)}
	if _, err := (CommandOpener{Runner: runner}).ReadArchiveRange(t.Context(), src, 0, 10); err == nil {
		t.Fatal("oversized pipeline output accepted")
	}
}

func TestCommandOpenerReadArchiveRangePropagatesRunnerError(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	runner := &archiveFakeRunner{out: []byte("0123456789"), execErr: context.Canceled}
	if _, err := (CommandOpener{Runner: runner}).ReadArchiveRange(ctx, Source{Kind: "file", Path: "a.gz", Compressed: true}, 0, 10); !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v", err)
	}
	if len(runner.cmds) != 0 {
		t.Fatalf("cancelled context executed commands: %v", runner.cmds)
	}
}
