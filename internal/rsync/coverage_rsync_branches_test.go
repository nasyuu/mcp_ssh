package rsync

import (
	"context"
	"io"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"mssh/internal/mirror"
)

func TestCovMid2RsyncSameChanges(t *testing.T) {
	a := []mirror.Change{{Path: "a", Kind: mirror.KindAdd}, {Path: "b", Kind: mirror.KindDelete}}
	b := []mirror.Change{{Path: "a", Kind: mirror.KindAdd}, {Path: "b", Kind: mirror.KindDelete}}
	if !sameChanges(a, b) {
		t.Fatal("identical changes must compare equal")
	}
	if sameChanges(a, b[:1]) {
		t.Fatal("different lengths must compare unequal")
	}
	c := []mirror.Change{{Path: "a", Kind: mirror.KindAdd}, {Path: "c", Kind: mirror.KindDelete}}
	if sameChanges(a, c) {
		t.Fatal("different elements must compare unequal")
	}
}

func TestCovMid2RsyncParseDuplicateAndFailures(t *testing.T) {
	// A later line for the same path replaces the earlier change.
	out := ">f+++++++++ 3 a.txt\n>f.st...... 4 a.txt\n*deleting   old/\n"
	changes := parseOutput([]byte(out))
	want := []mirror.Change{
		{Path: "a.txt", Kind: mirror.KindUpdate, Size: 4},
		{Path: "old", Kind: mirror.KindDelete, Reason: "directory"},
	}
	if !reflect.DeepEqual(changes, want) {
		t.Fatalf("parseOutput = %+v want %+v", changes, want)
	}

	// A non-zero exit with an empty stderr falls back to stdout, and an
	// overlong detail is truncated.
	r := &covMid2Runner{stdout: strings.Repeat("x", 400), exit: 23}
	if _, err := Compare(context.Background(), r, "/a", "/b", mirror.Options{}); err == nil {
		t.Fatal("expected non-zero exit error")
	}
	if len(r.argv) == 0 {
		t.Fatal("runner was not invoked")
	}
}

func TestCovMid2RsyncLocalRunnerWithStdin(t *testing.T) {
	bin, err := exec.LookPath("true")
	if err != nil {
		t.Skip("true binary not available")
	}
	local := &LocalRunner{Path: bin}
	_, _, exit, err := local.Run(context.Background(), nil, strings.NewReader("ignored"))
	if err != nil || exit != 0 {
		t.Fatalf("LocalRunner with stdin: exit=%d err=%v", exit, err)
	}
}

type covMid2Runner struct {
	stdout string
	stderr string
	exit   int
	argv   []string
}

func (r *covMid2Runner) Run(_ context.Context, argv []string, _ io.Reader) ([]byte, []byte, int, error) {
	r.argv = argv
	return []byte(r.stdout), []byte(r.stderr), r.exit, nil
}
