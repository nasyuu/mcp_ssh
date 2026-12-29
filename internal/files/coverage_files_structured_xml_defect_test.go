package files

import (
	"context"
	"os"
	"strings"
	"testing"
)

// TestCoverageStructuredXMLNamespaces guards namespace declarations and
// prefixed elements/attributes being preserved by a structured XML edit.
func TestCoverageStructuredXMLNamespaces(t *testing.T) {
	fsys, root := newLocal(t)
	ctx := context.Background()
	input := `<?xml version="1.0"?><!-- keep --><!DOCTYPE config><config xmlns="urn:x" xmlns:app="urn:app" app:mode="fast"><host>h</host><app:item>i</app:item></config>`
	p := writeFixture(t, root, "ns.xml", []byte(input))

	if _, err := StructuredEdit(ctx, fsys, p, StructuredEditRequest{Path: "host", Value: "h2"}); err != nil {
		t.Fatalf("StructuredEdit host: %v", err)
	}
	out := readFile(t, p)
	for _, want := range []string{
		`<?xml version="1.0"?>`,
		`<!-- keep -->`,
		`<!DOCTYPE config>`,
		`xmlns="urn:x"`,
		`xmlns:app="urn:app"`,
		`app:mode="fast"`,
		`<host>h2</host>`,
		`<app:item>i</app:item>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered XML missing %q:\n%s", want, out)
		}
	}

	// Update a prefixed attribute; the prefix and declaration must survive.
	if _, err := StructuredEdit(ctx, fsys, p, StructuredEditRequest{Path: "config@mode", Value: "slow"}); err != nil {
		t.Fatalf("StructuredEdit attribute: %v", err)
	}
	out = readFile(t, p)
	if !strings.Contains(out, `app:mode="slow"`) || !strings.Contains(out, `xmlns:app="urn:app"`) {
		t.Fatalf("prefixed attribute not updated:\n%s", out)
	}
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
