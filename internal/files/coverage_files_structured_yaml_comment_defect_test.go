package files

import (
	"context"
	"strings"
	"testing"
)

// TestCoverageStructuredYAMLCommentOnlyDocument guards editing a YAML file
// that currently contains only comments: the decoded node has empty Content
// and must still be encoded as a document.
func TestCoverageStructuredYAMLCommentOnlyDocument(t *testing.T) {
	fsys, root := newLocal(t)
	p := writeFixture(t, root, "only-comment.yaml", []byte("# keep me\n"))
	if _, err := StructuredEdit(context.Background(), fsys, p, StructuredEditRequest{
		Path:  "server.host",
		Value: "127.0.0.1",
	}); err != nil {
		t.Fatalf("StructuredEdit: %v", err)
	}
	if got := readFile(t, p); !strings.Contains(got, "host: 127.0.0.1") {
		t.Fatalf("unexpected YAML: %q", got)
	}
}
