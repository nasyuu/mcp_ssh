package files

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func requireValidation(t *testing.T, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("expected validation error, got nil")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("expected ErrValidation, got %v", err)
	}
}

func TestCoverageStructuredValidateSyntaxAndPath(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		data    []byte
		wantErr bool
	}{
		{"unknown extension accepts anything", "notes.txt", []byte("free text"), false},
		{"invalid json", "a.json", []byte("{bad"), true},
		{"empty json", "a.json", []byte("  \n"), false},
		{"invalid yaml", "a.yaml", []byte("a: [1,\n"), true},
		{"empty yaml", "a.yml", []byte(" \n"), false},
		{"invalid xml end tag", "a.xml", []byte("</a>"), true},
		{"invalid xml mismatched tag", "a.xml", []byte("<a></b>"), true},
		{"invalid xml unclosed", "a.xml", []byte("<a>"), true},
		{"invalid xml text outside root", "a.xml", []byte("text<a>x</a>"), true},
		{"empty xml", "a.xml", []byte("  "), false},
		{"invalid toml line", "a.toml", []byte("[bad"), true},
		{"invalid ini line", "a.ini", []byte("nokey"), true},
		{"properties sections rejected", "a.properties", []byte("[section]"), true},
		{"env sections rejected", ".env", []byte("[section]"), true},
		{"env empty name", ".env", []byte("=value"), true},
		{"env empty exported name", ".env", []byte("export =value"), true},
		{"valid env", ".env", []byte("export A=1\n# c\n; c2\nB: 2\n"), false},
		{"valid ini colon", "a.ini", []byte("[s]\nk: v\n"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSyntax(tc.path, tc.data)
			if tc.wantErr {
				requireValidation(t, err)
				return
			}
			if err != nil {
				t.Fatalf("ValidateSyntax: %v", err)
			}
		})
	}

	segs, err := parsePath("/a.b[2]@x")
	if err != nil {
		t.Fatalf("parsePath: %v", err)
	}
	want := []segment{{key: "a"}, {key: "b", index: 2, hasIndex: true, attr: "x"}}
	if !reflect.DeepEqual(segs, want) {
		t.Fatalf("parsePath = %+v, want %+v", segs, want)
	}
	for _, p := range []string{"", "a..b", "a[x]", "a[-1]", "a@", "@attr"} {
		if _, err := parsePath(p); err == nil {
			t.Fatalf("parsePath(%q) expected error", p)
		} else {
			requireValidation(t, err)
		}
	}
}

func TestCoverageStructuredJSONHelpers(t *testing.T) {
	// Indexed set on a nil value creates an array.
	got, err := setGeneric(nil, []segment{{key: "items", hasIndex: true, index: 0}}, "x")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []any{"x"}) {
		t.Fatalf("setGeneric nil = %#v", got)
	}
	if _, err := setGeneric(map[string]any{}, []segment{{key: "items", hasIndex: true, index: 1}}, "x"); err == nil {
		t.Fatal("expected index out of range error")
	}
	// Child error in the mapping-key branch.
	if _, err := setGeneric(map[string]any{"a": []any{}}, []segment{
		{key: "a", hasIndex: true, index: 0},
		{key: "b", hasIndex: true, index: 1},
	}, "x"); err == nil {
		t.Fatal("expected nested array index error")
	}
	// Child error in the array branch.
	if _, err := setGeneric(map[string]any{"a": []any{}}, []segment{
		{key: "a", hasIndex: true, index: 5},
	}, "x"); err == nil {
		t.Fatal("expected nested index error")
	}
	// Child error in the plain mapping branch.
	if _, err := setGeneric(map[string]any{}, []segment{
		{key: "a"},
		{key: "b", hasIndex: true, index: 1},
	}, "x"); err == nil {
		t.Fatal("expected nested key error")
	}

	// Deleting an indexed key missing from the mapping.
	if _, err := deleteGeneric(map[string]any{}, []segment{{key: "a", hasIndex: true, index: 0}}); err == nil {
		t.Fatal("expected missing key error")
	}
	// Deleting a nested field inside an array element.
	got, err = deleteGeneric([]any{map[string]any{"x": 1}}, []segment{
		{key: "a", hasIndex: true, index: 0},
		{key: "x"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []any{map[string]any{}}) {
		t.Fatalf("nested array delete = %#v", got)
	}
	if _, err := deleteGeneric([]any{map[string]any{}}, []segment{
		{key: "a", hasIndex: true, index: 0},
		{key: "x"},
	}); err == nil {
		t.Fatal("expected nested delete error")
	}
	if _, err := deleteGeneric([]any{}, []segment{
		{key: "a", hasIndex: true, index: 0},
		{key: "x"},
	}); err == nil {
		t.Fatal("expected array out of range error")
	}
	if _, err := deleteGeneric("scalar", []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected non-map delete error")
	}
	if _, err := deleteGeneric(map[string]any{}, []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected nested missing key error")
	}
	if _, err := deleteGeneric(map[string]any{"a": "scalar"}, []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected nested non-map error")
	}
	got, err = deleteGeneric(map[string]any{"a": map[string]any{"x": 1}}, []segment{{key: "a"}, {key: "x"}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, map[string]any{"a": map[string]any{}}) {
		t.Fatalf("nested map delete = %#v", got)
	}

	// End to end: invalid JSON edits and creation of new JSON documents.
	fsys, root := newLocal(t)
	ctx := context.Background()
	bad := writeFixture(t, root, "bad.json", []byte("{bad"))
	if _, err := StructuredEdit(ctx, fsys, bad, StructuredEditRequest{Path: "a", Value: 1}); err == nil {
		t.Fatal("expected invalid JSON error")
	} else {
		requireValidation(t, err)
	}
	created := filepath.Join(root, "new.json")
	res, err := StructuredEdit(ctx, fsys, created, StructuredEditRequest{Path: "server.port", Value: json.Number("8080")})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Created || res.Format != "json" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if got := readFile(t, created); strings.TrimSpace(got) != "{\n  \"server\": {\n    \"port\": 8080\n  }\n}" {
		t.Fatalf("unexpected JSON: %q", got)
	}
}

func coverageYAMLMapping(pairs ...*yaml.Node) *yaml.Node {
	return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: pairs}
}

func coverageYAMLStr(s string) *yaml.Node {
	return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
}

func TestCoverageStructuredYAMLHelpers(t *testing.T) {
	// yamlSet on nil starts a mapping.
	n, err := yamlSet(nil, []segment{{key: "a"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if n.Kind != yaml.MappingNode || len(n.Content) != 2 || n.Content[0].Value != "a" {
		t.Fatalf("unexpected node: %+v", n)
	}
	// yamlSet with no segments returns a value node.
	n, err = yamlSet(nil, nil, "v")
	if err != nil || n.Value != "v" {
		t.Fatalf("yamlSet empty = %+v, %v", n, err)
	}
	// Non-mapping root is replaced by a mapping.
	n, err = yamlSet(coverageYAMLStr("scalar"), []segment{{key: "a"}}, "v")
	if err != nil || n.Kind != yaml.MappingNode {
		t.Fatalf("yamlSet scalar root = %+v, %v", n, err)
	}
	// Existing key with a child error.
	root := coverageYAMLMapping(coverageYAMLStr("a"), coverageYAMLStr("x"))
	if _, err := yamlSet(root, []segment{{key: "a"}, {key: "b", hasIndex: true, index: 2}}, "v"); err == nil {
		t.Fatal("expected child error on existing key")
	}
	// Missing non-indexed key creates nested mappings.
	root = coverageYAMLMapping()
	n, err = yamlSet(root, []segment{{key: "a"}, {key: "b"}}, "v")
	if err != nil || n.Kind != yaml.MappingNode {
		t.Fatalf("yamlSet nested = %+v, %v", n, err)
	}

	// yamlValueNode: nil and marshal errors.
	nullNode, err := yamlValueNode(nil)
	if err != nil || nullNode.Tag != "!!null" {
		t.Fatalf("yamlValueNode(nil) = %+v, %v", nullNode, err)
	}

	// yamlDelete direct error and success branches.
	if _, err := yamlDelete(nil, []segment{{key: "a"}}); err == nil {
		t.Fatal("expected nil node error")
	}
	if _, err := yamlDelete(coverageYAMLMapping(), nil); err == nil {
		t.Fatal("expected empty path error")
	}
	if _, err := yamlDelete(coverageYAMLMapping(), []segment{{key: "a", hasIndex: true, index: 0}}); err == nil {
		t.Fatal("expected missing indexed key error")
	}
	if _, err := yamlDelete(coverageYAMLStr("x"), []segment{{key: "0", hasIndex: true, index: 0}}); err == nil {
		t.Fatal("expected non-sequence index error")
	}
	if _, err := yamlDelete(coverageYAMLStr("x"), []segment{{key: "a"}}); err == nil {
		t.Fatal("expected non-mapping delete error")
	}
	if _, err := yamlDelete(coverageYAMLMapping(), []segment{{key: "a"}}); err == nil {
		t.Fatal("expected missing key error")
	}
	if _, err := yamlDelete(coverageYAMLStr("x"), []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected nested non-mapping error")
	}
	// Nested mapping child error and missing key.
	root = coverageYAMLMapping(coverageYAMLStr("a"), coverageYAMLMapping(coverageYAMLStr("x"), coverageYAMLStr("1")))
	if _, err := yamlDelete(root, []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected nested missing key error")
	}
	if _, err := yamlDelete(coverageYAMLMapping(), []segment{{key: "a"}, {key: "b"}}); err == nil {
		t.Fatal("expected missing nested key error")
	}
	// Valid nested mapping delete.
	root = coverageYAMLMapping(coverageYAMLStr("a"), coverageYAMLMapping(coverageYAMLStr("x"), coverageYAMLStr("1")))
	n, err = yamlDelete(root, []segment{{key: "a"}, {key: "x"}})
	if err != nil || len(n.Content[1].Content) != 0 {
		t.Fatalf("yamlDelete nested = %+v, %v", n, err)
	}
	// Indexed mapping key recursing into a sequence.
	item := coverageYAMLMapping(coverageYAMLStr("host"), coverageYAMLStr("h"))
	seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{item}}
	root = coverageYAMLMapping(coverageYAMLStr("servers"), seq)
	n, err = yamlDelete(root, []segment{{key: "servers", hasIndex: true, index: 0}, {key: "host"}})
	if err != nil {
		t.Fatalf("yamlDelete indexed: %v", err)
	}
	if len(n.Content[1].Content) != 1 || len(n.Content[1].Content[0].Content) != 0 {
		t.Fatalf("unexpected sequence after delete: %+v", n.Content[1])
	}
	// Indexed sequence child error.
	item = coverageYAMLMapping(coverageYAMLStr("host"), coverageYAMLStr("h"))
	root = coverageYAMLMapping(coverageYAMLStr("servers"), &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{item}})
	if _, err := yamlDelete(root, []segment{{key: "servers", hasIndex: true, index: 0}, {key: "missing"}}); err == nil {
		t.Fatal("expected indexed child delete error")
	}
	if _, err := yamlDelete(root, []segment{{key: "servers", hasIndex: true, index: 3}}); err == nil {
		t.Fatal("expected sequence index out of range")
	}
	// Single indexed segment on a sequence removes the element.
	seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{coverageYAMLStr("a"), coverageYAMLStr("b")}}
	n, err = yamlDelete(seq, []segment{{key: "0", hasIndex: true, index: 1}})
	if err != nil || len(n.Content) != 1 || n.Content[0].Value != "a" {
		t.Fatalf("yamlDelete sequence = %+v, %v", n, err)
	}

	// editYAML: comment-only document has an empty Content slice.
	out, err := editYAML([]byte("# only comment\n"), []segment{{key: "a"}}, StructuredEditRequest{Value: "x"})
	if err != nil || !strings.Contains(string(out), "a: x") {
		t.Fatalf("editYAML comment-only = %q, %v", out, err)
	}
	// Invalid YAML through StructuredEdit.
	fsys, rootDir := newLocal(t)
	bad := writeFixture(t, rootDir, "bad.yaml", []byte("a: [1,\n"))
	if _, err := StructuredEdit(context.Background(), fsys, bad, StructuredEditRequest{Path: "a", Value: 1}); err == nil {
		t.Fatal("expected invalid YAML error")
	} else {
		requireValidation(t, err)
	}
	// Existing indexed key and out-of-range errors through StructuredEdit.
	servers := writeFixture(t, rootDir, "servers.yaml", []byte("servers:\n  - host: a\n"))
	if _, err := StructuredEdit(context.Background(), fsys, servers, StructuredEditRequest{Path: "servers[0].host", Value: "b"}); err != nil {
		t.Fatalf("yaml indexed edit: %v", err)
	}
	if got := readFile(t, servers); !strings.Contains(got, "- host: b") {
		t.Fatalf("unexpected YAML: %q", got)
	}
	if _, err := StructuredEdit(context.Background(), fsys, servers, StructuredEditRequest{Path: "servers[2].host", Value: "c"}); err == nil {
		t.Fatal("expected YAML index error")
	} else {
		requireValidation(t, err)
	}
	if _, err := StructuredEdit(context.Background(), fsys, servers, StructuredEditRequest{Path: "servers[0].host[2].x", Value: "c"}); err == nil {
		t.Fatal("expected YAML child index error")
	}
	// Scalar value replaced by a sequence for an indexed path.
	scalar := writeFixture(t, rootDir, "scalar.yaml", []byte("servers: nope\n"))
	if _, err := StructuredEdit(context.Background(), fsys, scalar, StructuredEditRequest{Path: "servers[0].host", Value: "b"}); err != nil {
		t.Fatalf("yaml scalar-to-sequence: %v", err)
	}
	if got := readFile(t, scalar); !strings.Contains(got, "- host: b") {
		t.Fatalf("unexpected YAML: %q", got)
	}
}

func TestCoverageStructuredLineEdits(t *testing.T) {
	type editCase struct {
		name    string
		file    string
		content string
		req     StructuredEditRequest
		want    string
		wantErr bool
	}
	cases := []editCase{
		{
			name: "toml root key update", file: "config.toml",
			content: "title = \"demo\"\nport = 1\n\n[server]\nport = 2\n",
			req:     StructuredEditRequest{Path: "port", Value: 3},
			want:    "title = \"demo\"\nport = 3\n\n[server]\nport = 2\n",
		},
		{
			name: "toml root key insert trims blank lines", file: "config.toml",
			content: "a = 1\n\n[server]\nx = 2\n\n[other]\ny = 3\n",
			req:     StructuredEditRequest{Path: "b", Value: true},
			want:    "a = 1\nb = true\n\n[server]\nx = 2\n\n[other]\ny = 3\n",
		},
		{
			name: "toml insert into existing section", file: "config.toml",
			content: "[a]\nx = 1\n\n[b]\ny = 2\n",
			req:     StructuredEditRequest{Path: "a.z", Value: 5},
			want:    "[a]\nx = 1\nz = 5\n\n[b]\ny = 2\n",
		},
		{
			name: "toml nil and quoted string values", file: "config.toml",
			content: "k = \"old\"\n",
			req:     StructuredEditRequest{Path: "k", Value: nil},
			want:    "k = \"\"\n",
		},
		{
			name: "toml string escaping", file: "config.toml",
			content: "s = \"old\"\n",
			req:     StructuredEditRequest{Path: "s", Value: "a\"b"},
			want:    "s = \"a\\\"b\"\n",
		},
		{
			name: "ini colon separator preserved with crlf", file: "app.ini",
			content: "[s]\r\nkey: old\r\n",
			req:     StructuredEditRequest{Path: "s.key", Value: "new"},
			want:    "[s]\r\nkey: new\r\n",
		},
		{
			name: "ini append new section", file: "app.ini",
			content: "[a]\nx=1\n",
			req:     StructuredEditRequest{Path: "b.y", Value: 2},
			want:    "[a]\nx=1\n\n[b]\ny=2\n",
		},
		{
			name: "ini delete missing key in section", file: "app.ini",
			content: "[a]\nx=1\n",
			req:     StructuredEditRequest{Path: "a.y", Delete: true},
			wantErr: true,
		},
		{
			name: "ini delete missing section", file: "app.ini",
			content: "[a]\nx=1\n",
			req:     StructuredEditRequest{Path: "b.y", Delete: true},
			wantErr: true,
		},
		{
			name: "ini no trailing newline", file: "app.ini",
			content: "[s]\nkey=old",
			req:     StructuredEditRequest{Path: "s.key", Value: "new"},
			want:    "[s]\nkey=new",
		},
		{
			name: "env export prefix preserved", file: ".env",
			content: "export A=1\n# comment\n",
			req:     StructuredEditRequest{Path: "A", Value: "2"},
			want:    "export A=2\n# comment\n",
		},
		{
			name: "properties multiline value fails validation", file: "app.properties",
			content: "x=1\n",
			req:     StructuredEditRequest{Path: "x", Value: "line1\nline2"},
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fsys, root := newLocal(t)
			p := writeFixture(t, root, tc.file, []byte(tc.content))
			_, err := StructuredEdit(context.Background(), fsys, p, tc.req)
			if tc.wantErr {
				requireValidation(t, err)
				return
			}
			if err != nil {
				t.Fatalf("StructuredEdit: %v", err)
			}
			if got := readFile(t, p); got != tc.want {
				t.Fatalf("content = %q, want %q", got, tc.want)
			}
		})
	}

	// New .env and .properties documents exercise value formatting branches.
	t.Run("new env and properties values", func(t *testing.T) {
		fsys, root := newLocal(t)
		ctx := context.Background()
		envPath := filepath.Join(root, ".env")
		if _, err := StructuredEdit(ctx, fsys, envPath, StructuredEditRequest{Path: "FOO", Value: "bar"}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, envPath); got != "FOO=bar\n" {
			t.Fatalf("env content = %q", got)
		}
		props := filepath.Join(root, "app.properties")
		edits := []struct {
			path  string
			value any
		}{
			{"a.b", []string{"x", "y"}},
			{"flag", true},
			{"num", json.Number("42")},
			{"n", nil},
			{"f", float64(1.5)},
			{"i", int64(9)},
		}
		for _, e := range edits {
			if _, err := StructuredEdit(ctx, fsys, props, StructuredEditRequest{Path: e.path, Value: e.value}); err != nil {
				t.Fatalf("edit %s: %v", e.path, err)
			}
		}
		want := "a.b=[\"x\",\"y\"]\nflag=true\nnum=42\nn=\nf=1.5\ni=9\n"
		if got := readFile(t, props); got != want {
			t.Fatalf("properties content = %q, want %q", got, want)
		}
	})

	// Format cannot be inferred and unsupported formats are rejected.
	t.Run("unsupported and unknown formats", func(t *testing.T) {
		fsys, root := newLocal(t)
		p := writeFixture(t, root, "notes.txt", []byte("hello"))
		if _, err := StructuredEdit(context.Background(), fsys, p, StructuredEditRequest{Path: "a", Value: 1}); err == nil {
			t.Fatal("expected inference error")
		} else {
			requireValidation(t, err)
		}
		if _, err := StructuredEdit(context.Background(), fsys, p, StructuredEditRequest{Path: "a", Value: 1, Format: "csv"}); err == nil {
			t.Fatal("expected unsupported format error")
		} else {
			requireValidation(t, err)
		}
	})

	// Directory targets fail in readCurrent.
	t.Run("directory target", func(t *testing.T) {
		fsys, root := newLocal(t)
		dir := filepath.Join(root, "dir.json")
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := StructuredEdit(context.Background(), fsys, dir, StructuredEditRequest{Path: "a", Value: 1}); !errors.Is(err, ErrNotRegular) {
			t.Fatalf("expected ErrNotRegular, got %v", err)
		}
	})
}

func TestCoverageStructuredLineHelpers(t *testing.T) {
	if _, ok := lineKeyValue("=value"); ok {
		t.Fatal("expected empty key to be rejected")
	}
	if k, ok := lineKeyValue("export key = v"); !ok || k != "key" {
		t.Fatalf("lineKeyValue export = %q, %v", k, ok)
	}
	if sec, key := sectionOf("toml", []segment{{key: "only"}}); sec != "" || key != "only" {
		t.Fatalf("sectionOf toml single = %q, %q", sec, key)
	}
	if sec, key := sectionOf("toml", []segment{{key: "a"}, {key: "b"}}); sec != "a" || key != "b" {
		t.Fatalf("sectionOf toml nested = %q, %q", sec, key)
	}
	if sec, key := sectionOf("properties", []segment{{key: "a"}, {key: "b", hasIndex: true, index: 2}}); sec != "" || key != "a.b[2]" {
		t.Fatalf("sectionOf properties = %q, %q", sec, key)
	}
	vals := []struct {
		format string
		value  any
		want   string
	}{
		{"toml", nil, `""`},
		{"ini", nil, ""},
		{"toml", true, "true"},
		{"ini", float64(1.25), "1.25"},
		{"ini", json.Number("42"), "42"},
		{"ini", int(7), "7"},
		{"toml", int64(8), "8"},
		{"ini", []int{1, 2}, "[1,2]"},
		{"toml", "s", `"s"`},
	}
	for _, v := range vals {
		if got := formatLineValue(v.format, v.value); got != v.want {
			t.Fatalf("formatLineValue(%s, %#v) = %q, want %q", v.format, v.value, got, v.want)
		}
	}
}

func TestCoverageStructuredXMLHelpers(t *testing.T) {
	fsys, root := newLocal(t)
	ctx := context.Background()

	// New XML file: root element is created.
	created := filepath.Join(root, "new.xml")
	res, err := StructuredEdit(ctx, fsys, created, StructuredEditRequest{Path: "config.host", Value: "h"})
	if err != nil {
		t.Fatalf("create XML: %v", err)
	}
	if !res.Created || readFile(t, created) != "<config><host>h</host></config>" {
		t.Fatalf("unexpected XML: %q", readFile(t, created))
	}

	// Top-level and nested comments survive an edit.
	comments := writeFixture(t, root, "comments.xml", []byte(`<!-- top --><config><host>a</host><!-- inner --></config><!-- tail -->`))
	if _, err := StructuredEdit(ctx, fsys, comments, StructuredEditRequest{Path: "host", Value: "b"}); err != nil {
		t.Fatalf("comment XML edit: %v", err)
	}
	if got := readFile(t, comments); got != `<!-- top --><config><host>b</host><!-- inner --></config><!-- tail -->` {
		t.Fatalf("comment XML = %q", got)
	}

	// A comment-only document gains the root element before the comment.
	only := writeFixture(t, root, "onlycomment.xml", []byte(`<!-- only -->`))
	if _, err := StructuredEdit(ctx, fsys, only, StructuredEditRequest{Path: "config.host", Value: "h"}); err != nil {
		t.Fatalf("comment-only XML edit: %v", err)
	}
	if got := readFile(t, only); got != `<config><host>h</host></config><!-- only -->` {
		t.Fatalf("comment-only XML = %q", got)
	}

	// Nested directives are preserved and chardata is escaped on render.
	directives := writeFixture(t, root, "directives.xml", []byte(`<config><!DOCTYPE x><host>a</host></config>`))
	if _, err := StructuredEdit(ctx, fsys, directives, StructuredEditRequest{Path: "host", Value: "a<b&c"}); err != nil {
		t.Fatalf("directive XML edit: %v", err)
	}
	if got := readFile(t, directives); got != `<config><!DOCTYPE x><host>a&lt;b&amp;c</host></config>` {
		t.Fatalf("directive XML = %q", got)
	}

	// Attribute update, insertion, quote escaping and removal.
	attrs := writeFixture(t, root, "attrs.xml", []byte(`<config port="80" host="h"><x/></config>`))
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@port", Value: 8080}); err != nil {
		t.Fatalf("update attr: %v", err)
	}
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@note", Value: `a"b`}); err != nil {
		t.Fatalf("insert attr: %v", err)
	}
	got := readFile(t, attrs)
	if !strings.Contains(got, `port="8080"`) || !strings.Contains(got, `note="a&#34;b"`) {
		t.Fatalf("attrs XML = %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@port", Delete: true}); err != nil {
		t.Fatalf("delete attr: %v", err)
	}
	if got := readFile(t, attrs); strings.Contains(got, "port=") {
		t.Fatalf("attribute not deleted: %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@missing", Delete: true}); err == nil {
		t.Fatal("expected missing attribute error")
	} else {
		requireValidation(t, err)
	}
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@port.x", Value: "y"}); err == nil {
		t.Fatal("expected attribute-must-be-final error")
	}
	if _, err := StructuredEdit(ctx, fsys, attrs, StructuredEditRequest{Path: "config@port.x", Delete: true}); err == nil {
		t.Fatal("expected attribute-must-be-final delete error")
	}

	// Indexed elements: out of range errors and explicit existing element.
	indexed := writeFixture(t, root, "indexed.xml", []byte(`<config><item>a</item><item>b</item></config>`))
	if _, err := StructuredEdit(ctx, fsys, indexed, StructuredEditRequest{Path: "item[3].x", Value: "v"}); err == nil {
		t.Fatal("expected element index out of range")
	} else {
		requireValidation(t, err)
	}
	if _, err := StructuredEdit(ctx, fsys, indexed, StructuredEditRequest{Path: "missing[1]", Value: "v"}); err == nil {
		t.Fatal("expected missing indexed element error")
	}
	if _, err := StructuredEdit(ctx, fsys, indexed, StructuredEditRequest{Path: "item[1]", Value: "B"}); err != nil {
		t.Fatalf("update second element: %v", err)
	}
	if got := readFile(t, indexed); got != `<config><item>a</item><item>B</item></config>` {
		t.Fatalf("indexed XML = %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, indexed, StructuredEditRequest{Path: "item[0]", Delete: true}); err != nil {
		t.Fatalf("delete first element: %v", err)
	}
	if got := readFile(t, indexed); got != `<config><item>B</item></config>` {
		t.Fatalf("after delete XML = %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, indexed, StructuredEditRequest{Path: "item[1]", Delete: true}); err == nil {
		t.Fatal("expected delete index out of range")
	}

	// Setting a nil value clears children.
	nils := writeFixture(t, root, "nils.xml", []byte(`<config><x><y>1</y></x><z>2</z></config>`))
	if _, err := StructuredEdit(ctx, fsys, nils, StructuredEditRequest{Path: "x", Value: nil}); err != nil {
		t.Fatalf("clear children: %v", err)
	}
	if got := readFile(t, nils); got != `<config><x/><z>2</z></config>` {
		t.Fatalf("nil XML = %q", got)
	}

	// Nested deletes, missing elements and root deletion.
	nested := writeFixture(t, root, "nested.xml", []byte(`<!-- keep --><config><srv><host>a</host><port>1</port></srv></config>`))
	if _, err := StructuredEdit(ctx, fsys, nested, StructuredEditRequest{Path: "srv.missing", Delete: true}); err == nil {
		t.Fatal("expected nested delete error")
	}
	if _, err := StructuredEdit(ctx, fsys, nested, StructuredEditRequest{Path: "missing", Delete: true}); err == nil {
		t.Fatal("expected missing element delete error")
	}
	if _, err := StructuredEdit(ctx, fsys, nested, StructuredEditRequest{Path: "srv.host", Delete: true}); err != nil {
		t.Fatalf("nested delete: %v", err)
	}
	if got := readFile(t, nested); !strings.Contains(got, `<srv><port>1</port></srv>`) {
		t.Fatalf("nested delete XML = %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, nested, StructuredEditRequest{Path: "config", Delete: true}); err != nil {
		t.Fatalf("root delete: %v", err)
	}
	if got := readFile(t, nested); got != `<!-- keep -->` {
		t.Fatalf("root delete XML = %q", got)
	}
	if _, err := StructuredEdit(ctx, fsys, nested, StructuredEditRequest{Path: "config", Delete: true}); err == nil {
		t.Fatal("expected empty document delete error")
	}

	// Invalid XML input is reported by editXML.
	bad := writeFixture(t, root, "bad.xml", []byte("<a>"))
	if _, err := StructuredEdit(ctx, fsys, bad, StructuredEditRequest{Path: "a", Value: "x"}); err == nil {
		t.Fatal("expected invalid XML error")
	} else {
		requireValidation(t, err)
	}

	// Direct helper coverage for empty segments.
	nodes := []*xmlNode{{kind: "element", name: xml.Name{Local: "a"}}}
	if out, err := xmlSet(nodes, nil, "x"); err != nil || len(out) != 1 {
		t.Fatalf("xmlSet empty segs = %v, %v", out, err)
	}
	if _, err := xmlDelete(nil, nil); err == nil {
		t.Fatal("expected xmlDelete empty segs error")
	}
}
