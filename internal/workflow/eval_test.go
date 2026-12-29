package workflow

import (
	"testing"
)

func TestEvaluateConditionBranches(t *testing.T) {
	params := map[string]string{"env": "prod", "count": "3", "empty": "", "zero": "0", "truth": "true", "false": "false", "no": "no", "name": "alice", "spaced": " 4.5 "}
	steps := map[string]StepResult{
		"s1": {Status: "succeeded", ExitCode: 2, TaskID: "t1", Output: "hello world"},
		"s2": {Status: "failed", ExitCode: 0, Error: "boom"},
	}
	cases := []struct {
		src  string
		want bool
		bad  bool
	}{
		{"", true, false},
		{"   ", true, false},
		{"env == 'prod'", true, false},
		{"'prod' == env", true, false},
		{`params.env == "prod"`, true, false},
		{"env != 'dev'", true, false},
		{"steps.s1.status == 'succeeded'", true, false},
		{"steps.s1.status != 'failed'", true, false},
		{"steps.s1.exit_code >= 2", true, false},
		{"steps.s1.exit_code < 1", false, false},
		{"steps.s1.exit_code != 0", true, false},
		{"steps.s2.exit_code == 0", true, false},
		{"steps.s1.task_id == 't1'", true, false},
		{"steps.s1.output == 'hello world'", true, false},
		{"steps.s2.error == 'boom'", true, false},
		{"! (env == 'dev') && count > 2", true, false},
		{"env == 'dev' || count == 3", true, false},
		{"env == 'dev' && count == 3", false, false},
		{"env == 'prod' || missing == 'x'", true, false},
		{"env == 'dev' && missing == 'x'", false, false},
		{"true && truth && !false", true, false},
		{"!(zero) && !empty && !'false' && !'0' && !'no'", true, false},
		{"name && truth && count && 'quoted' && 1", true, false},
		{"false || 0 || '' || no", false, false},
		{"!steps.s2.exit_code", true, false},
		{"spaced > 4", true, false},
		{"steps.s1.output > 5", false, true},
		{"missing == 'x'", false, true},
		{"steps.nope.status == 'x'", false, true},
		{"steps.s1.bogus == 'x'", false, true},
		{"foo.bar == 'x'", false, true},
		{"params.env.extra == 'x'", false, true},
		{"steps.s1 == 'x'", false, true},
		{"'a\\'b' == 'a\\'b'", true, false},
		{"\"a\\\"b\" == 'a\"b'", true, false},
		{"'a\\\\b' == 'a\\\\b'", true, false},
		{"-1 < 0", true, false},
		{"2.5 > 2", true, false},
		{"5 <= 5 && 6 >= 6", true, false},
	}
	for _, tc := range cases {
		e, err := ParseCondition(tc.src)
		if err != nil {
			t.Fatalf("ParseCondition(%q): %v", tc.src, err)
		}
		got, err := EvaluateCondition(e, params, steps)
		if tc.bad {
			if err == nil {
				t.Errorf("condition %q: expected error, got %v", tc.src, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("condition %q: %v", tc.src, err)
			continue
		}
		if got != tc.want {
			t.Errorf("condition %q = %v, want %v", tc.src, got, tc.want)
		}
	}
	if ok, err := EvaluateCondition(nil, nil, nil); err != nil || !ok {
		t.Fatalf("nil condition = %v, %v", ok, err)
	}
}

func TestParseConditionErrors(t *testing.T) {
	for _, src := range []string{
		"==",
		"env ==",
		"(env == 'prod'",
		"env == )",
		"!",
		"env 'prod'",
		"@bad",
		`'unterminated`,
		"env = 'prod'",
		"1 < 2 == true",
		"()",
		"'a' == 'b' &&",
	} {
		if _, err := ParseCondition(src); err == nil {
			t.Errorf("ParseCondition(%q) succeeded, want error", src)
		}
	}
}

func TestConditionNumericAndUnknownOperatorBranches(t *testing.T) {
	ec := &evalContext{params: map[string]string{"env": "prod"}, steps: map[string]StepResult{}}
	if _, err := (binExpr{op: "+=", l: litExpr{v: value{s: "a"}}, r: litExpr{v: value{s: "b"}}}).eval(ec); err == nil {
		t.Fatal("unknown operator must error")
	}
	bad := refExpr{path: "missing"}
	if _, err := (binExpr{op: "&&", l: bad, r: litExpr{v: value{b: true, isBool: true}}}).eval(ec); err == nil {
		t.Fatal("left eval error must propagate")
	}
	if _, err := (binExpr{op: "&&", l: litExpr{v: value{b: true, isBool: true}}, r: bad}).eval(ec); err == nil {
		t.Fatal("right eval error must propagate")
	}
	if _, err := (binExpr{op: "||", l: bad, r: litExpr{v: value{b: true, isBool: true}}}).eval(ec); err == nil {
		t.Fatal("left or eval error must propagate")
	}
	if _, err := (binExpr{op: "||", l: litExpr{v: value{b: false, isBool: true}}, r: bad}).eval(ec); err == nil {
		t.Fatal("right or eval error must propagate")
	}
	if _, err := (notExpr{x: bad}).eval(ec); err == nil {
		t.Fatal("not eval error must propagate")
	}
	// Extra tokens after a comparison are rejected by ParseCondition.
	if _, err := ParseCondition("params.env == 'prod' params.env"); err == nil {
		t.Fatal("trailing token must error")
	}
}
