package files

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"mssh/internal/errcode"
)

func writeFixture(t *testing.T, root, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCoveragePreviewEncodingsAndRanges(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()

	// UTF-16 previews decode into UTF-8 text with the reported encoding.
	le := writeFixture(t, root, "le.txt", []byte{0xFF, 0xFE, 'h', 0, 'i', 0, '\n', 0})
	pv, err := PreviewFile(ctx, fs, le, PreviewOptions{Mode: "head"})
	if err != nil || pv.Binary || pv.Encoding != "utf-16le" || pv.Content != "hi" || pv.TotalLines != 1 {
		t.Fatalf("utf-16le preview: %+v, %v", pv, err)
	}
	be := writeFixture(t, root, "be.txt", []byte{0xFE, 0xFF, 0, 'o', 0, 'k'})
	pv, err = PreviewFile(ctx, fs, be, PreviewOptions{})
	if err != nil || pv.Encoding != "utf-16be" || pv.Content != "ok" {
		t.Fatalf("utf-16be preview: %+v, %v", pv, err)
	}

	lines := writeFixture(t, root, "lines.txt", []byte("l1\nl2\nl3\nl4\nl5\n"))
	// tail
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "tail", Lines: 2})
	if err != nil || pv.Content != "l4\nl5" || pv.StartLine != 4 || pv.EndLine != 5 || !pv.Truncated {
		t.Fatalf("tail preview: %+v, %v", pv, err)
	}
	// lines with context and bounds
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "lines", FromLine: 3, ToLine: 3, Context: 1})
	if err != nil || pv.Content != "l2\nl3\nl4" || pv.StartLine != 2 || pv.EndLine != 4 {
		t.Fatalf("lines preview: %+v, %v", pv, err)
	}
	// lines range starting past EOF yields an empty non-truncated view.
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "lines", FromLine: 99})
	if err != nil || pv.Content != "" || pv.StartLine != 99 || pv.EndLine != 98 || pv.Truncated {
		t.Fatalf("empty lines preview: %+v, %v", pv, err)
	}
	// head truncated by max bytes
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "head", Lines: 5, MaxBytes: 5})
	if err != nil || !pv.Truncated || len(pv.Content) > 5 {
		t.Fatalf("head max bytes: %+v, %v", pv, err)
	}
	// bytes range with offset and length, plus a truncated and out-of-range request.
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "bytes", Offset: 3, Length: 2})
	if err != nil || pv.Content != "l2" || pv.Offset != 3 {
		t.Fatalf("bytes preview: %+v, %v", pv, err)
	}
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "bytes", Offset: 2, MaxBytes: 4})
	if err != nil || !pv.Truncated || len(pv.Content) > 4 {
		t.Fatalf("bytes truncated preview: %+v, %v", pv, err)
	}
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "bytes", Offset: 1000})
	if err != nil || pv.Content != "" || pv.Offset != int64(len("l1\nl2\nl3\nl4\nl5\n")) {
		t.Fatalf("bytes past EOF preview: %+v, %v", pv, err)
	}
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "bytes", Offset: -5, Length: -1})
	if err != nil || pv.Offset != 0 || pv.Content == "" {
		t.Fatalf("negative bytes preview: %+v, %v", pv, err)
	}
	// invalid mode
	if _, err := PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "bogus"}); errcode.Code(err) != errcode.CodeInvalidArgument {
		t.Fatalf("invalid mode error = %v", err)
	}
	// missing file error maps to NotFound.
	if _, err := PreviewFile(ctx, fs, filepath.Join(root, "nope"), PreviewOptions{}); errcode.Code(err) != errcode.CodeNotFound {
		t.Fatalf("missing preview error = %v", err)
	}
	// cancelled context propagates.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := PreviewFile(cancelCtx, fs, lines, PreviewOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled preview error = %v", err)
	}
}

func TestCoveragePreviewBinary(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	bin := writeFixture(t, root, "bin.dat", []byte{0, 1, 2, 3, 0xff, 0xfe})
	pv, err := PreviewFile(ctx, fs, bin, PreviewOptions{MaxBytes: 4})
	if err != nil || !pv.Binary || !pv.Truncated || pv.Content != "AAEC" {
		t.Fatalf("binary preview: %+v, %v", pv, err)
	}
	pv, err = PreviewFile(ctx, fs, bin, PreviewOptions{})
	if err != nil || !pv.Binary || pv.Truncated || pv.Content == "" {
		t.Fatalf("full binary preview: %+v, %v", pv, err)
	}
	// Whole binary content is reported once as base64 regardless of a byte
	// range request, bounded only by MaxBytes.
	pv, err = PreviewFile(ctx, fs, bin, PreviewOptions{Mode: "bytes", Offset: 4, Length: 2, MaxBytes: 4})
	if err != nil || !pv.Binary || !pv.Truncated || pv.Content != "AAEC" {
		t.Fatalf("binary bytes preview: %+v, %v", pv, err)
	}
}

func TestCoveragePreviewLarge(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	// Larger than the hard preview ceiling forces the streaming path.
	big := bytes.Repeat([]byte("a"), int(HardMaxPreviewBytes)+10)
	lines := writeFixture(t, root, "big.txt", big)
	pv, err := PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "head", Lines: 10, MaxBytes: 64})
	if err != nil {
		t.Fatal(err)
	}
	if !pv.Truncated || pv.TotalBytes != -1 || pv.TotalLines != -1 || pv.StartLine != 1 || pv.EndLine != 1 ||
		pv.Encoding != "utf-8" || pv.Newlines != "none" || len(pv.Content) != 64 || pv.SHA256 == "" {
		t.Fatalf("large head preview: %+v", pv)
	}
	pv, err = PreviewFile(ctx, fs, lines, PreviewOptions{Mode: "tail", Lines: 1, MaxBytes: 32})
	if err != nil || !pv.Truncated || len(pv.Content) != 32 {
		t.Fatalf("large tail preview: %+v, %v", pv, err)
	}
	// Large binary content is reported as base64 without decoding.
	binData := append([]byte{0}, bytes.Repeat([]byte("b"), int(HardMaxPreviewBytes)+10)...)
	bin := writeFixture(t, root, "big.bin", binData)
	pv, err = PreviewFile(ctx, fs, bin, PreviewOptions{MaxBytes: 16})
	if err != nil || !pv.Binary || !pv.Truncated || pv.Content == "" {
		t.Fatalf("large binary preview: %+v, %v", pv, err)
	}
	// Multiple lines in the large head are joined and split by newlines.
	multi := strings.Repeat("line\n", int(HardMaxPreviewBytes/5)+100)
	mp := writeFixture(t, root, "big-lines.txt", []byte(multi))
	pv, err = PreviewFile(ctx, fs, mp, PreviewOptions{Lines: 3, MaxBytes: 12})
	if err != nil || pv.EndLine != 3 || !strings.HasPrefix(multi, pv.Content) || len(pv.Content) > 12 {
		t.Fatalf("large line preview: %+v, %v", pv, err)
	}
}

func TestCoverageStructuredDeletes(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	read := func(p string) string { b, _ := os.ReadFile(p); return string(b) }

	// YAML: delete mapping key, nested key, and sequence element.
	yp := writeFixture(t, root, "del.yaml", []byte("server:\n  host: a\n  ports:\n    - 80\n    - 443\nother: keep\n"))
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.host", Delete: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(read(yp), "host:") {
		t.Fatalf("yaml nested delete failed: %s", read(yp))
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.ports[0]", Delete: true}); err != nil {
		t.Fatal(err)
	}
	y := read(yp)
	if strings.Contains(y, "- 80") || !strings.Contains(y, "- 443") || !strings.Contains(y, "other: keep") {
		t.Fatalf("yaml sequence delete failed: %q", y)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.missing", Delete: true}); !errors.Is(err, ErrValidation) {
		t.Fatalf("yaml delete missing key error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.ports[9]", Delete: true}); !errors.Is(err, ErrValidation) {
		t.Fatalf("yaml delete out of range error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.missing[0]", Delete: true}); !errors.Is(err, ErrValidation) {
		t.Fatalf("yaml delete missing array key error = %v", err)
	}
	// YAML: set an existing sequence element through its mapping key, and
	// append a new element at the current length.
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.ports[0]", Value: 8443}); err != nil {
		t.Fatal(err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "server.ports[1]", Value: 9443}); err != nil {
		t.Fatal(err)
	}
	if y := read(yp); !strings.Contains(y, "8443") || !strings.Contains(y, "9443") {
		t.Fatalf("yaml array set failed: %q", y)
	}

	// JSON: delete array element and object key; reject missing/non-container.
	jp := writeFixture(t, root, "del.json", []byte(`{"items":[{"id":1},{"id":2}],"keep":true}`))
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "items[0]", Delete: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "keep", Delete: true}); err != nil {
		t.Fatal(err)
	}
	j := read(jp)
	if strings.Contains(j, `"keep"`) || !strings.Contains(j, `"id": 2`) || strings.Contains(j, `"id": 1`) {
		t.Fatalf("json deletes failed: %s", j)
	}
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "nope", Delete: true}); !errors.Is(err, ErrValidation) {
		t.Fatalf("json delete missing error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "items[9]", Delete: true}); !errors.Is(err, ErrValidation) {
		t.Fatalf("json delete out of range error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "items[5].x", Value: 1}); !errors.Is(err, ErrValidation) {
		t.Fatalf("json set out of range error = %v", err)
	}
	// JSON array append via set at index len.
	if _, err := StructuredEdit(ctx, fs, jp, StructuredEditRequest{Path: "items[1].name", Value: "x"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(read(jp), `"name": "x"`) {
		t.Fatalf("json array append failed: %s", read(jp))
	}

	// Unsupported explicit format, un-inferable format, invalid paths.
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "a", Value: 1, Format: "bogus"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("unsupported format error = %v", err)
	}
	noext := writeFixture(t, root, "noext", []byte("a=1\n"))
	if _, err := StructuredEdit(ctx, fs, noext, StructuredEditRequest{Path: "a", Value: "2"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("uninferable format error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "", Value: 1}); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty path error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "a..b", Value: 1}); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty segment error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "a@", Value: 1}); !errors.Is(err, ErrValidation) {
		t.Fatalf("empty attribute error = %v", err)
	}
	if _, err := StructuredEdit(ctx, fs, yp, StructuredEditRequest{Path: "a[bad]", Value: 1, Format: "json"}); !errors.Is(err, ErrValidation) {
		t.Fatalf("invalid index error = %v", err)
	}

	// Direct recursive helpers: nil/empty and non-container branches.
	segs := []segment{{key: "k"}}
	if _, err := yamlDelete(nil, segs); err == nil {
		t.Fatal("yamlDelete(nil) accepted")
	}
	if _, err := yamlDelete(&yaml.Node{Kind: yaml.MappingNode}, nil); err == nil {
		t.Fatal("yamlDelete(empty segs) accepted")
	}
	if _, err := deleteGeneric(map[string]any{"a": "scalar"}, []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("deleteGeneric nested scalar accepted")
	}
	if _, err := deleteGeneric("scalar", segs); err == nil {
		t.Fatal("deleteGeneric non-container accepted")
	}
	if _, err := deleteGeneric(nil, nil); err == nil {
		t.Fatal("deleteGeneric root accepted")
	}
	if _, err := deleteGeneric([]any{"x"}, []segment{{key: "0", hasIndex: true, index: 5}}); err == nil {
		t.Fatal("deleteGeneric index out of range accepted")
	}
	if _, err := setGeneric([]any{}, []segment{{key: "0", hasIndex: true, index: 3}}, "v"); err == nil {
		t.Fatal("setGeneric index out of range accepted")
	}
	if got, err := setGeneric("scalar", segs, "v"); err != nil || got.(map[string]any)["k"] != "v" {
		t.Fatalf("setGeneric scalar override = %#v, %v", got, err)
	}
}
