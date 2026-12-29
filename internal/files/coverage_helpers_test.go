package files

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mssh/internal/errcode"
)

func TestCoverageDecodeTextAndHelpers(t *testing.T) {
	// UTF-16 LE and BE with BOM.
	le, enc, bin := decodeText([]byte{0xFF, 0xFE, 'h', 0, 'i', 0})
	if bin || enc != "utf-16le" || le != "hi" {
		t.Fatalf("utf-16le = %q %q %v", le, enc, bin)
	}
	be, enc, bin := decodeText([]byte{0xFE, 0xFF, 0, 'h', 0, 'i'})
	if bin || enc != "utf-16be" || be != "hi" {
		t.Fatalf("utf-16be = %q %q %v", be, enc, bin)
	}
	// Odd trailing byte is ignored.
	if odd, _, _ := decodeText([]byte{0xFF, 0xFE, 'a', 0, 'b'}); odd != "a" {
		t.Fatalf("utf-16 odd length = %q", odd)
	}
	if s, enc, bin := decodeText([]byte("plain")); bin || enc != "utf-8" || s != "plain" {
		t.Fatalf("utf-8 = %q %q %v", s, enc, bin)
	}
	if s, enc, bin := decodeText([]byte{0xE9, 'x'}); bin || enc != "latin-1" || s != "\xe9x" {
		t.Fatalf("latin-1 = %q %q %v", s, enc, bin)
	}
	if _, enc, bin := decodeText([]byte{0, 1, 2}); !bin || enc != "binary" {
		t.Fatalf("binary = %q %v", enc, bin)
	}
	// Mostly control bytes without NUL are also binary.
	if _, _, bin := decodeText([]byte{0x80, 1, 2, 3}); !bin {
		t.Fatal("control bytes not classified binary")
	}
	if detectNewlines("a\r\nb") != "crlf" || detectNewlines("a\nb") != "lf" || detectNewlines("a\rb") != "cr" || detectNewlines("ab") != "none" {
		t.Fatal("newline detection mismatch")
	}
}

func TestCoverageCheckProbePath(t *testing.T) {
	if err := CheckProbePath("/data/app/config", []string{"/data"}); err != nil {
		t.Fatalf("valid probe path rejected: %v", err)
	}
	for _, p := range []string{"relative", "/data/../etc/passwd", "/other/x", "/data/"} {
		if err := CheckProbePath(p, []string{"/data"}); !errors.Is(err, ErrNotAuthorized) {
			t.Errorf("CheckProbePath(%q) = %v, want ErrNotAuthorized", p, err)
		}
	}
	if err := CheckProbePath("/any", []string{"/"}); err != nil {
		t.Fatalf("root probe path rejected: %v", err)
	}
}

func TestCoverageExistsGlobJoin(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	file := filepath.Join(root, "present.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ok, err := Exists(ctx, fs, file)
	if err != nil || !ok {
		t.Fatalf("Exists present = %v, %v", ok, err)
	}
	ok, err = Exists(ctx, fs, filepath.Join(root, "missing.txt"))
	if err != nil || ok {
		t.Fatalf("Exists missing = %v, %v", ok, err)
	}
	// A non-notfound error is propagated.
	if _, err := Exists(ctx, fs, "/etc/passwd"); !errors.Is(err, ErrNotAuthorized) {
		t.Fatalf("Exists outside roots = %v", err)
	}
	if !Glob("nginx.log", []string{"*.log"}) || Glob("nginx.log", []string{"*.txt"}) {
		t.Fatal("Glob mismatch")
	}
	if Join("a", "b", "..", "c") != "a/c" {
		t.Fatalf("Join = %q", Join("a", "b", "..", "c"))
	}
}

func TestCoverageReadCurrentAndErrors(t *testing.T) {
	fs, root := newLocal(t)
	ctx := context.Background()
	if _, exists, err := readCurrent(ctx, fs, filepath.Join(root, "absent"), 1024); err != nil || exists {
		t.Fatalf("missing readCurrent = exists=%v err=%v", exists, err)
	}
	if _, _, err := readCurrent(ctx, fs, root, 1024); !errors.Is(err, ErrNotRegular) {
		t.Fatalf("directory readCurrent = %v", err)
	}
	data, exists, err := readCurrent(ctx, fs, filepath.Join(root, "f.txt"), 1024)
	if err == nil {
		_ = data
		_ = exists
	} else if !isNotFound(err) {
		t.Fatalf("unexpected missing error: %v", err)
	}
	if isNotFound(nil) || isNotFound(errors.New("other")) {
		t.Fatal("isNotFound accepted nil/other")
	}
	if !isNotFound(errcode.New(errcode.CodeNotFound, "gone")) || !isNotFound(os.ErrNotExist) {
		t.Fatal("isNotFound missed not-found errors")
	}
	if !isNotFound(errcode.Wrap(errcode.CodeNotFound, "gone", os.ErrNotExist)) {
		t.Fatal("isNotFound missed wrapped not-found error")
	}
}

func TestCoverageParseChangesSerialized(t *testing.T) {
	changes := []StructuredChange{{Path: "a.b", Kind: "changed", Before: "old", After: "new"}}
	rendered := ParseChangesSerialized(changes)
	var got []StructuredChange
	if err := json.Unmarshal([]byte(rendered), &got); err != nil {
		t.Fatalf("ParseChangesSerialized not JSON: %v (%s)", err, rendered)
	}
	if len(got) != 1 || got[0].Path != "a.b" || got[0].Kind != "changed" {
		t.Fatalf("ParseChangesSerialized round trip: %+v", got)
	}
	if ParseChangesSerialized(nil) != "null" {
		t.Fatalf("nil changes = %q", ParseChangesSerialized(nil))
	}
}

func TestCoverageStructuredKeysAndHistoryDir(t *testing.T) {
	keys := StructuredKeys("json", []byte(`{"z":1,"a":{"b":2},"m":3}`))
	if strings.Join(keys, ",") != "a,m,z" {
		t.Fatalf("json keys = %v", keys)
	}
	if keys := StructuredKeys("yaml", []byte("z: 1\na: 2\n")); strings.Join(keys, ",") != "a,z" {
		t.Fatalf("yaml keys = %v", keys)
	}
	if keys := StructuredKeys("json", []byte("[1,2]")); keys != nil {
		t.Fatalf("non-object keys = %v", keys)
	}
	if keys := StructuredKeys("json", []byte("{bad")); keys != nil {
		t.Fatalf("invalid keys = %v", keys)
	}
	dir := t.TempDir()
	h := NewHistory(dir, 2)
	if h.Dir() != dir {
		t.Fatalf("History.Dir = %q, want %q", h.Dir(), dir)
	}
	if d := NewHistory("", 0).Dir(); d == "" {
		t.Fatal("default history dir empty")
	}
}
