package files

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestCoverageStructuredYAMLMissingIndexedKey guards against unbounded
// recursion when a path addresses an array under a key that does not yet
// exist in a YAML mapping (for example "servers[0].host").
func TestCoverageStructuredYAMLMissingIndexedKey(t *testing.T) {
	fsys, root := newLocal(t)
	p := writeFixture(t, root, "config.yaml", []byte("server:\n  host: a\n"))
	res, err := StructuredEdit(context.Background(), fsys, p, StructuredEditRequest{
		Path:  "servers[0].host",
		Value: "b",
	})
	if err != nil {
		t.Fatalf("StructuredEdit: %v", err)
	}
	if res.Format != "yaml" || !strings.Contains(res.Diff, "servers") {
		t.Fatalf("unexpected result: %+v", res)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	if !strings.Contains(got, "server:\n") || !strings.Contains(got, "servers:\n") || !strings.Contains(got, "- host: b") {
		t.Fatalf("unexpected YAML content:\n%s", got)
	}
}
