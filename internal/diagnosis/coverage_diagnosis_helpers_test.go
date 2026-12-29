package diagnosis

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestCovMid2DiagnosisStringify(t *testing.T) {
	if got := stringFields(nil); got != nil {
		t.Fatalf("stringFields(nil) = %v", got)
	}
	in := map[string]any{
		"str":    "x",
		"true":   true,
		"false":  false,
		"nil":    nil,
		"num":    float64(3),
		"frac":   float64(2.5),
		"arr":    []any{"a", float64(1), true},
		"nested": map[string]any{"b": "2", "a": "1"},
		"time":   time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	got := stringFields(in)
	want := map[string]string{
		"str":    "x",
		"true":   "true",
		"false":  "false",
		"nil":    "",
		"num":    "3",
		"frac":   "2.5",
		"arr":    "[a,1,true]",
		"nested": "{a=1,b=2}",
		"time":   "2026-01-02T03:04:05Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("stringFields = %#v want %#v", got, want)
	}
	// trimString collapses newlines and surrounding quotes/space.
	if s := trimString(" \"a\nb\" "); s != "a b" {
		t.Fatalf("trimString = %q", s)
	}
	if s := stringify(int64(7)); s != "7" {
		t.Fatalf("stringify int64 = %q", s)
	}
}

func TestCovMid2DiagnosisSmallHelpers(t *testing.T) {
	if got := firstNonEmpty("", "", "x", "y"); got != "x" {
		t.Fatalf("firstNonEmpty = %q", got)
	}
	if got := firstNonEmpty("", ""); got != "" {
		t.Fatalf("firstNonEmpty empty = %q", got)
	}
	ranks := map[string]int{"added": 0, "removed": 1, "increased": 2, "decreased": 3, "same": 4}
	for status, want := range ranks {
		if got := diffRank(status); got != want {
			t.Fatalf("diffRank(%q) = %d want %d", status, got, want)
		}
	}
	if !isErrorLevel("ERROR") || !isErrorLevel("fatal") || isErrorLevel("info") {
		t.Fatal("isErrorLevel mismatch")
	}
	if got := worstLevel("info", "error"); got != "error" {
		t.Fatalf("worstLevel(a,b) = %q", got)
	}
	if got := worstLevel("warn", "info"); got != "warn" {
		t.Fatalf("worstLevel keeps a = %q", got)
	}
	list := addUnique(nil, "")
	if list != nil {
		t.Fatal("empty value must not be added")
	}
	list = addUnique(list, "a")
	list = addUnique(list, "a")
	list = addUnique(list, "b")
	if !reflect.DeepEqual(list, []string{"a", "b"}) {
		t.Fatalf("addUnique = %v", list)
	}
	if got := sortedKeys(map[string]int{"b": 1, "a": 2}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("sortedKeys = %v", got)
	}
	if got := firstLine("  first\nsecond"); got != "first" {
		t.Fatalf("firstLine = %q", got)
	}
	long := strings.Repeat("x", 80)
	if got := truncateRaw(long, 64); utf8.RuneCountInString(got) != 65 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncateRaw long = %q", got)
	}
	if got := truncateRaw("short", 64); got != "short" {
		t.Fatalf("truncateRaw short = %q", got)
	}
	if got := firstLine(long); utf8.RuneCountInString(got) != 65 {
		t.Fatalf("firstLine long runes = %d", utf8.RuneCountInString(got))
	}
}

func TestCovMid2DiagnosisIntFormatting(t *testing.T) {
	cases := []struct {
		n    int64
		want string
	}{
		{0, "0"}, {1, "1"}, {10, "10"}, {-1, "-1"}, {-205, "-205"}, {123456, "123456"},
	}
	for _, tc := range cases {
		if got := itoa64(tc.n); got != tc.want {
			t.Fatalf("itoa64(%d) = %q want %q", tc.n, got, tc.want)
		}
	}
	if got := itoa(-42); got != "-42" {
		t.Fatalf("itoa = %q", got)
	}
	if got := fitoa(42); got != "42" {
		t.Fatalf("fitoa = %q", got)
	}
}
