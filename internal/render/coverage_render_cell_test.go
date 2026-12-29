package render

import (
	"reflect"
	"strings"
	"testing"
)

type TestCovMid2Inner struct {
	Name string `json:"name"`
}

type TestCovMid2All struct {
	Str      string            `json:"str"`
	Bool     bool              `json:"bool"`
	Int      int               `json:"int"`
	Uint     uint              `json:"uint"`
	Float    float64           `json:"float"`
	Ptr      *int              `json:"ptr"`
	NilPtr   *int              `json:"nil_ptr"`
	Slice    []string          `json:"slice"`
	Map      map[string]string `json:"map"`
	Hidden   string            `json:"-"`
	NoTag    string
	unexport string
}

func TestCovMid2RenderCellKinds(t *testing.T) {
	n := 7
	v := TestCovMid2All{Str: "s", Bool: true, Int: -3, Uint: 9, Float: 1.5, Ptr: &n, Slice: []string{"a"}, Map: map[string]string{"k": "v"}, Hidden: "h", NoTag: "plain", unexport: "u"}
	cols, rows := tabular(v, nil)
	if len(cols) == 0 || len(rows) != 1 {
		t.Fatalf("tabular = %v %v", cols, rows)
	}
	row := map[string]string{}
	for i, c := range cols {
		row[c] = rows[0][i]
	}
	if row["str"] != "s" || row["bool"] != "true" || row["int"] != "-3" || row["uint"] != "9" || row["float"] != "1.5" ||
		row["ptr"] != "7" || row["nil_ptr"] != "" || !strings.Contains(row["slice"], `"a"`) || !strings.Contains(row["map"], `"k"`) ||
		row["NoTag"] != "plain" {
		t.Fatalf("row = %+v", row)
	}
	if _, ok := row["Hidden"]; ok {
		t.Fatalf("hidden tag column leaked: %+v", row)
	}
	if _, ok := row["unexport"]; ok {
		t.Fatalf("unexported column leaked: %+v", row)
	}

	// cell edge cases that never appear through tabular.
	if cell(reflect.Value{}) != "" {
		t.Fatal("invalid value should be empty")
	}
	var nilPtr *int
	if cell(reflect.ValueOf(nilPtr)) != "" {
		t.Fatal("nil pointer should be empty")
	}
	// json.Marshal fallback for composite kinds.
	if got := cell(reflect.ValueOf([]int{1, 2})); got != "[1,2]" {
		t.Fatalf("slice cell = %q", got)
	}
	// json.Marshal error falls back to fmt.Sprint.
	if got := cell(reflect.ValueOf(make(chan int))); got == "" {
		t.Fatalf("channel cell = %q", got)
	}
}

func TestCovMid2RenderRowMapsAndKeys(t *testing.T) {
	// nil and pointer edge cases in rowKeys/rowMap.
	if rowKeys(reflect.ValueOf((*TestCovMid2Inner)(nil))) != nil {
		t.Fatal("nil pointer keys should be nil")
	}
	if len(rowMap(reflect.ValueOf((*TestCovMid2Inner)(nil)))) != 0 {
		t.Fatal("nil pointer rowMap should be empty")
	}
	rv := reflect.ValueOf(&TestCovMid2Inner{Name: "x"})
	if keys := rowKeys(rv); len(keys) != 1 || keys[0] != "name" {
		t.Fatalf("pointer keys = %v", keys)
	}
	if rowMap(rv)["name"] != "x" {
		t.Fatal("pointer rowMap mismatch")
	}
	// map keys sorted and values stringified.
	m := map[string]int{"b": 2, "a": 1}
	cols, rows := tabular(m, nil)
	if strings.Join(cols, ",") != "a,b" || strings.Join(rows[0], ",") != "1,2" {
		t.Fatalf("map tabular = %v %v", cols, rows)
	}
	// scalar falls back to a single value column.
	cols, rows = tabular("scalar", nil)
	if len(cols) != 1 || cols[0] != "value" || rows[0][0] != "scalar" {
		t.Fatalf("scalar tabular = %v %v", cols, rows)
	}
	// pointer to struct literal field order preserved; no wanted columns.
	cols, rows = tabular([]TestCovMid2Inner{{Name: "a"}, {Name: "b"}}, nil)
	if strings.Join(cols, ",") != "name" || len(rows) != 2 || rows[1][0] != "b" {
		t.Fatalf("slice tabular = %v %v", cols, rows)
	}
	// nil and typed-nil inputs.
	if cols, rows = tabular(nil, []string{"x"}); len(cols) != 1 || rows != nil {
		t.Fatalf("nil tabular = %v %v", cols, rows)
	}
	if cols, rows = tabular((*TestCovMid2Inner)(nil), nil); len(cols) != 0 || rows != nil {
		t.Fatalf("typed nil tabular = %v %v", cols, rows)
	}
	if cols, rows = tabular([]TestCovMid2Inner{}, []string{"name"}); len(cols) != 1 || len(rows) != 0 {
		t.Fatalf("empty slice tabular = %v %v", cols, rows)
	}
	// mixed maps: extra keys from later rows appended sorted.
	mixed := []any{map[string]any{"b": 1}, map[string]any{"a": 2, "b": 3}}
	cols, _ = tabular(mixed, nil)
	if strings.Join(cols, ",") != "b,a" {
		t.Fatalf("mixed keys = %v", cols)
	}
	// orderedKeys on scalar first value with only value key.
	if got := orderedKeys(reflect.ValueOf(3), map[string]bool{"value": true}); len(got) != 1 || got[0] != "value" {
		t.Fatalf("scalar orderedKeys = %v", got)
	}
	if got := orderedKeys(reflect.ValueOf(3), map[string]bool{"other": true}); len(got) != 1 || got[0] != "other" {
		t.Fatalf("rest orderedKeys = %v", got)
	}
	// fieldName tag with options and without tag.
	typ := reflect.TypeOf(TestCovMid2All{})
	f, _ := typ.FieldByName("Str")
	if fieldName(f) != "str" {
		t.Fatalf("fieldName tag = %q", fieldName(f))
	}
	f, _ = typ.FieldByName("NoTag")
	if fieldName(f) != "NoTag" {
		t.Fatalf("fieldName plain = %q", fieldName(f))
	}
}

func TestCovMid2RenderEncodeErrors(t *testing.T) {
	// channel cannot be marshaled as JSON or YAML.
	if _, err := Encode(make(chan int), Options{Format: "json"}); err == nil {
		t.Fatal("expected json error")
	}
	if _, err := Encode(make(chan int), Options{Format: "yaml"}); err == nil {
		t.Fatal("expected yaml error")
	}
	if _, err := Encode(make(chan int), Options{Format: "jsonl"}); err == nil {
		t.Fatal("expected jsonl error")
	}
	// nil pointer in jsonl encodes null; pointer to slice is unwrapped.
	out, err := Encode((*[]int)(nil), Options{Format: "jsonl"})
	if err != nil || strings.TrimSpace(string(out)) != "null" {
		t.Fatalf("jsonl nil = %q err=%v", out, err)
	}
	ptr := &[]int{1, 2}
	out, err = Encode(ptr, Options{Format: "jsonl"})
	if err != nil || string(out) != "1\n2\n" {
		t.Fatalf("jsonl ptr = %q err=%v", out, err)
	}
	// quiet skips empty rows and prints the first column.
	out, err = Encode([]map[string]any{{"a": "1"}, {"a": "2"}}, Options{Format: "quiet", Columns: []string{"a"}})
	if err != nil || string(out) != "1\n2\n" {
		t.Fatalf("quiet = %q err=%v", out, err)
	}
	// explicit columns produce empty cells for missing keys and table pads.
	out, err = Encode([]map[string]any{{"a": "1"}}, Options{Format: "table", Columns: []string{"a", "b"}})
	if err != nil || !strings.Contains(string(out), "a") {
		t.Fatalf("table = %q err=%v", out, err)
	}
}
