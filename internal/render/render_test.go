package render_test

import (
	"encoding/csv"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"mssh/internal/render"
)

type row struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Count  int    `json:"count"`
	Note   string `json:"note,omitempty"`
}

var rows = []row{{Name: "node-a", Status: "ready", Count: 2}, {Name: "node-b", Status: "closed", Count: 0}}

func TestJSONAndYAMLFormats(t *testing.T) {
	b, err := render.Encode(rows, render.Options{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	var parsed []map[string]any
	if err := json.Unmarshal(b, &parsed); err != nil {
		t.Fatalf("json: %v\n%s", err, b)
	}
	if len(parsed) != 2 || parsed[0]["name"] != "node-a" || parsed[0]["count"] != float64(2) {
		t.Fatalf("parsed: %v", parsed)
	}
	y, err := render.Encode(rows, render.Options{Format: "yaml"})
	if err != nil {
		t.Fatal(err)
	}
	var yp []map[string]any
	if err := yaml.Unmarshal(y, &yp); err != nil {
		t.Fatalf("yaml: %v\n%s", err, y)
	}
	if len(yp) != 2 || yp[1]["status"] != "closed" {
		t.Fatalf("yaml parsed: %v", yp)
	}
	if strings.Contains(string(y), "Name:") {
		t.Fatalf("yaml must use json field names, got %s", y)
	}
}

func TestJSONLLines(t *testing.T) {
	b, err := render.Encode(rows, render.Options{Format: "jsonl"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("jsonl lines: %q", b)
	}
	var one map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &one); err != nil || one["name"] != "node-a" {
		t.Fatalf("jsonl first line: %v %v", err, one)
	}
}

func TestCSVMarkdownTableAndQuiet(t *testing.T) {
	b, err := render.Encode(rows, render.Options{Format: "csv"})
	if err != nil {
		t.Fatal(err)
	}
	recs, err := csv.NewReader(strings.NewReader(string(b))).ReadAll()
	if err != nil {
		t.Fatalf("csv: %v\n%s", err, b)
	}
	if len(recs) != 3 || recs[0][0] != "name" || recs[0][2] != "count" || recs[1][0] != "node-a" {
		t.Fatalf("csv recs: %v", recs)
	}
	md, err := render.Encode(rows, render.Options{Format: "markdown"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(md), "| name | status | count | note |") || !strings.Contains(string(md), "| node-b | closed | 0 |  |") {
		t.Fatalf("markdown:\n%s", md)
	}
	tb, err := render.Encode(rows, render.Options{Format: "table"})
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(tb), "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[0], "name ") {
		t.Fatalf("table:\n%s", tb)
	}
	q, err := render.Encode(rows, render.Options{Format: "quiet"})
	if err != nil {
		t.Fatal(err)
	}
	if string(q) != "node-a\nnode-b\n" {
		t.Fatalf("quiet: %q", q)
	}
}

func TestTextAndColumns(t *testing.T) {
	txt, err := render.Encode(rows, render.Options{Format: "text"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(txt), "name: node-a\nstatus: ready\ncount: 2\n") || !strings.Contains(string(txt), "name: node-b") {
		t.Fatalf("text:\n%s", txt)
	}
	q, err := render.Encode(rows, render.Options{Format: "quiet", Columns: []string{"status"}})
	if err != nil {
		t.Fatal(err)
	}
	if string(q) != "ready\nclosed\n" {
		t.Fatalf("quiet columns: %q", q)
	}
	scalar, _ := render.Encode("hello", render.Options{Format: "text"})
	if string(scalar) != "hello\n" {
		t.Fatalf("scalar text: %q", scalar)
	}
}

func TestInvalidFormatAndEmpty(t *testing.T) {
	if _, err := render.Encode(rows, render.Options{Format: "xml"}); err == nil {
		t.Fatal("expected error for unknown format")
	}
	empty, err := render.Encode([]row{}, render.Options{Format: "table"})
	if err != nil || len(empty) != 0 {
		t.Fatalf("empty table: %q %v", empty, err)
	}
}
