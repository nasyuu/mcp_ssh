package main

import (
	"encoding/json"
	"encoding/xml"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeGo writes a shell script that emits the given test2json lines and exits
// with the given code, then returns its path.
func fakeGo(t *testing.T, exitCode int, lines string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is POSIX-only")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "go")
	body := "#!/bin/sh\ncat <<'EOF'\n" + lines + "\nEOF\nexit " + itoa(exitCode) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return script
}

func itoa(n int) string {
	if n < 0 {
		return "-" + itoa(-n)
	}
	if n < 10 {
		return string(rune('0' + n))
	}
	return itoa(n/10) + string(rune('0'+n%10))
}

func TestCoverageSelectSuites(t *testing.T) {
	all, err := selectSuites("")
	if err != nil || len(all) != len(suites) {
		t.Fatalf("empty spec = %v, %v", all, err)
	}
	all, err = selectSuites("all")
	if err != nil || len(all) != len(suites) {
		t.Fatalf("all spec = %v, %v", all, err)
	}
	sel, err := selectSuites(" ssh , ,mcp, ssh ")
	if err != nil || len(sel) != 2 || sel[0].Name != "ssh" || sel[1].Name != "mcp" {
		t.Fatalf("selected = %+v, %v", sel, err)
	}
	if _, err := selectSuites("bogus"); err == nil || !strings.Contains(err.Error(), `unknown suite "bogus"`) {
		t.Fatalf("unknown suite err = %v", err)
	}
	if _, err := selectSuites(" , "); err == nil {
		t.Fatal("empty selection should error")
	}
	// The performance suite is marked as a benchmark suite.
	perf, err := selectSuites("performance")
	if err != nil || len(perf) != 1 || !perf[0].Bench {
		t.Fatalf("performance = %+v, %v", perf, err)
	}
}

func TestCoverageAppendUniqueAndSummarize(t *testing.T) {
	list := appendUnique(nil, "a")
	list = appendUnique(list, "b")
	list = appendUnique(list, "a")
	if len(list) != 2 || list[0] != "a" || list[1] != "b" {
		t.Fatalf("appendUnique = %v", list)
	}
	rep := Report{
		Unverified: []UnverifiedItem{{Q: "Q1"}},
		Suites: []SuiteResult{
			{Name: "a", Status: "PASS", Passed: 2, Skipped: 1},
			{Name: "b", Status: "FAIL", Passed: 1, Failed: 2},
			{Name: "c", Status: "SKIP", Skipped: 3},
			{Name: "d", Status: "NOT RUN", Passed: 4},
		},
	}
	summarize(&rep)
	if rep.Summary.Suites != 4 || rep.Summary.Passed != 1 || rep.Summary.Failed != 1 || rep.Summary.Skipped != 1 ||
		rep.Summary.Tests != 13 || rep.Summary.TestPassed != 7 || rep.Summary.TestFailed != 2 ||
		rep.Summary.TestSkip != 4 || rep.Summary.Unverified != 1 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
}

func TestCoverageRunSuitePassAndBenchmarks(t *testing.T) {
	lines := strings.Join([]string{
		`{"Action":"run","Package":"pkg/a","Test":"TestOne"}`,
		`{"Action":"output","Package":"pkg/a","Test":"TestOne","Output":"=== RUN   TestOne\n"}`,
		`{"Action":"pass","Package":"pkg/a","Test":"TestOne","Elapsed":0.01}`,
		`{"Action":"skip","Package":"pkg/a","Test":"TestSkip","Elapsed":0.02}`,
		`{"Action":"output","Package":"pkg/a","Output":"BenchmarkFoo-8   100   1.2 ns/op\n"}`,
		`{"Action":"pass","Package":"pkg/a","Test":"BenchmarkFoo","Elapsed":0.03}`,
		`{"Action":"output","Package":"pkg/a","Output":"not json"}`,
		`{"Action":"pass","Package":"pkg/a"}`,
	}, "\n")
	goBin := fakeGo(t, 0, lines)
	res := runSuite(goBin, Suite{Name: "s", Packages: []string{"./a", "./b"}}, false)
	if res.Status != "PASS" || res.ExitCode != 0 || res.Passed != 2 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("result = %+v", res)
	}
	if len(res.Benchmarks) != 1 || !strings.Contains(res.Benchmarks[0], "ns/op") {
		t.Fatalf("benchmarks = %v", res.Benchmarks)
	}
	if len(res.Tests) != 3 || res.Tests[0].Name != "BenchmarkFoo" || res.Tests[0].Output != "benchmark executed" {
		t.Fatalf("tests = %+v", res.Tests)
	}
	if len(res.Packages) != 2 || res.Packages[0] != "./a" || res.Name != "s" {
		t.Fatalf("suite metadata = %+v", res)
	}
}

func TestCoverageRunSuiteFailuresAndSkip(t *testing.T) {
	// Failing test plus package-level failure without a test.
	lines := strings.Join([]string{
		`{"Action":"fail","Package":"pkg/a","Test":"TestBad","Elapsed":0.1}`,
		`{"Action":"fail","Package":"pkg/b"}`,
		`{"Action":"output","Package":"pkg/b","Output":"build failed\n"}`,
	}, "\n")
	res := runSuite(fakeGo(t, 1, lines), Suite{Name: "fail", Packages: []string{"./a"}}, true)
	if res.Status != "FAIL" || res.Failed != 2 || res.ExitCode != 1 || !strings.Contains(res.Reason, "failing test") {
		t.Fatalf("fail result = %+v", res)
	}
	foundPkg := false
	for _, tc := range res.Tests {
		if tc.Package == "pkg/b" && tc.Name == "<package>" && tc.Action == "fail" && tc.Output == "package test binary failed" {
			foundPkg = true
		}
	}
	if !foundPkg {
		t.Fatalf("missing package failure test: %+v", res.Tests)
	}

	// Build failure event.
	buildRes := runSuite(fakeGo(t, 1, `{"Action":"build-fail","Package":"pkg/c"}`+"\n"), Suite{Name: "build"}, false)
	if buildRes.Status != "FAIL" || buildRes.Failed != 1 || buildRes.Tests[len(buildRes.Tests)-1].Output != "package build failed" {
		t.Fatalf("build-fail result = %+v", buildRes)
	}

	// Non-zero exit without any failure event adds a command pseudo-test.
	cmdRes := runSuite(fakeGo(t, 3, `{"Action":"pass","Package":"p","Test":"TestOK"}`+"\n"), Suite{Name: "cmd"}, false)
	if cmdRes.Status != "FAIL" || cmdRes.Failed != 1 || cmdRes.ExitCode != 3 {
		t.Fatalf("command failure = %+v", cmdRes)
	}
	if cmdRes.Tests[len(cmdRes.Tests)-1].Name != "<command>" {
		t.Fatalf("command pseudo-test missing: %+v", cmdRes.Tests)
	}

	// No tests executed -> SKIP.
	skipRes := runSuite(fakeGo(t, 0, `{"Action":"start","Package":"pkg/s"}`+"\n"), Suite{Name: "skip"}, false)
	if skipRes.Status != "SKIP" || skipRes.Reason != "no tests or benchmarks executed" || skipRes.ExitCode != 0 {
		t.Fatalf("skip result = %+v", skipRes)
	}

	// Missing go binary -> exit code -1 and FAIL.
	missing := runSuite(filepath.Join(t.TempDir(), "does-not-exist"), Suite{Name: "missing"}, false)
	if missing.Status != "FAIL" || missing.ExitCode != -1 || missing.Reason == "" {
		t.Fatalf("missing binary = %+v", missing)
	}

	// Benchmark suite passes benchmark flags and keeps benchmark output.
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args.txt")
	script := filepath.Join(dir, "go")
	body := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + argsFile + "\necho '{\"Action\":\"output\",\"Package\":\"p\",\"Output\":\"BenchmarkBar 10 5 MB/s\"}'\necho '{\"Action\":\"pass\",\"Package\":\"p\",\"Test\":\"BenchmarkBar\"}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	benchRes := runSuite(script, Suite{Name: "perf", Packages: []string{"./p"}, Bench: true}, false)
	if benchRes.Status != "PASS" || len(benchRes.Benchmarks) != 1 || benchRes.Passed != 1 {
		t.Fatalf("bench result = %+v", benchRes)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	joined := string(args)
	for _, want := range []string{"test", "-json", "-count=1", "-run", "^$", "-bench", ".", "-benchmem", "-benchtime=100x", "./p"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("benchmark args missing %q: %q", want, joined)
		}
	}
}

func TestCoverageReportWriters(t *testing.T) {
	dir := t.TempDir()
	rep := Report{
		GeneratedAt: "2026-01-02T03:04:05Z",
		Commit:      "abc123",
		Branch:      "main",
		Dirty:       true,
		GoVersion:   "go1.25",
		Platform:    "linux/amd64",
		Command:     "mssh-acceptance -suite all",
		Suites: []SuiteResult{
			{
				Name: "ssh", Status: "PASS", Packages: []string{"./internal/sshx"}, Duration: 1.5,
				Passed: 1, Failed: 0, Skipped: 0,
				Tests: []TestCase{{Package: "p", Name: "TestOK", Action: "pass", Elapsed: 0.25}},
			},
			{
				Name: "k8s", Status: "FAIL", Duration: 2.25, Reason: "one | bad\nreason",
				Failed: 1, Benchmarks: []string{"BenchmarkX 1 2 ns/op"},
				Tests: []TestCase{{Package: "q", Name: "TestBad", Action: "fail", Elapsed: 0.5, Output: "boom"}},
			},
			{Name: "mcp", Status: "SKIP", Reason: "not run"},
		},
		Unverified: []UnverifiedItem{{Q: "Q205", Item: "item|name", Reason: "why\nnot"}},
	}
	summarize(&rep)

	jsonPath := filepath.Join(dir, "acceptance.json")
	if err := writeJSON(jsonPath, rep); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Report
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Summary.Suites != 3 || decoded.Summary.Passed != 1 || decoded.Summary.Failed != 1 || decoded.Summary.Skipped != 1 {
		t.Fatalf("decoded summary = %+v", decoded.Summary)
	}

	mdPath := filepath.Join(dir, "acceptance.md")
	if err := writeMarkdown(mdPath, rep); err != nil {
		t.Fatal(err)
	}
	md, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(md)
	for _, want := range []string{
		"含未提交修改", "abc123", "## k8s 基准输出", "BenchmarkX 1 2 ns/op",
		"## k8s 失败用例", "`q` TestBad boom", "one \\| bad reason", "item\\|name", "why not",
		"环境限制未验证项（UNVERIFIED）",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("markdown missing %q:\n%s", want, text)
		}
	}

	xmlPath := filepath.Join(dir, "acceptance.xml")
	if err := writeJUnit(xmlPath, rep); err != nil {
		t.Fatal(err)
	}
	xmlRaw, err := os.ReadFile(xmlPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc junitSuites
	if err := xml.Unmarshal(xmlRaw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Tests != 4 || doc.Failures != 1 || doc.Skipped != 2 || len(doc.Suites) != 4 {
		t.Fatalf("junit doc = %+v", doc)
	}
	// The failing suite has one failing test; the skipped suite becomes a
	// skipped pseudo-case; unverified items are skipped, never passed.
	var sawUnverified, sawSkipSuite bool
	for _, s := range doc.Suites {
		for _, c := range s.Cases {
			if c.Failure != nil && c.Name == "TestBad" && c.Failure.Message == "test failed" && c.Failure.Text == "boom" {
				sawUnverified = true
			}
			if s.Name == "mcp" && c.Name == "<suite>" && c.Skipped != nil && c.Skipped.Message == "not run" {
				sawSkipSuite = true
			}
		}
		if s.Name == "unverified" && len(s.Cases) == 1 && s.Cases[0].Skipped != nil && s.Cases[0].Name == "UNVERIFIED: item|name" {
			if !strings.Contains(s.Cases[0].ClassName, "Q205") {
				t.Fatalf("unverified case = %+v", s.Cases[0])
			}
		}
	}
	if !sawUnverified || !sawSkipSuite {
		t.Fatalf("junit assertions failed: fail=%v skip=%v", sawUnverified, sawSkipSuite)
	}

	// Write failures surface as errors.
	missing := filepath.Join(dir, "missing", "out.json")
	if err := writeJSON(missing, rep); err == nil {
		t.Fatal("writeJSON to missing directory succeeded")
	}
	if err := writeMarkdown(missing, rep); err == nil {
		t.Fatal("writeMarkdown to missing directory succeeded")
	}
	if err := writeJUnit(missing, rep); err == nil {
		t.Fatal("writeJUnit to missing directory succeeded")
	}
}

func TestCoverageMarkdownCleanAndJUnitSuiteFailure(t *testing.T) {
	if dirtyText(true) != "含未提交修改" || dirtyText(false) != "干净" {
		t.Fatalf("dirtyText wrong")
	}
	if mdEsc("a|b\nc") != "a\\|b c" {
		t.Fatalf("mdEsc = %q", mdEsc("a|b\nc"))
	}
	dir := t.TempDir()
	// FAIL suite with no failing test case gets a synthetic <suite> failure.
	rep := Report{
		GeneratedAt: "t", Suites: []SuiteResult{{Name: "s", Status: "FAIL", Reason: "suite exploded"}},
	}
	path := filepath.Join(dir, "out.xml")
	if err := writeJUnit(path, rep); err != nil {
		t.Fatal(err)
	}
	var doc junitSuites
	raw, _ := os.ReadFile(path)
	if err := xml.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Failures != 1 || doc.Tests != 1 || len(doc.Suites) != 2 || doc.Suites[0].Cases[0].Name != "<suite>" {
		t.Fatalf("suite failure doc = %+v", doc)
	}
}

func TestCoverageIOWriter(t *testing.T) {
	dir := t.TempDir()
	f, err := os.Create(filepath.Join(dir, "out.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	quiet := ioWriter{verbose: false, w: f}
	n, err := quiet.Write([]byte("ignored"))
	if err != nil || n != len("ignored") {
		t.Fatalf("quiet write = %d, %v", n, err)
	}
	verbose := ioWriter{verbose: true, w: f}
	if _, err := verbose.Write([]byte("kept")); err != nil {
		t.Fatal(err)
	}
	_ = f.Sync()
	data, err := os.ReadFile(filepath.Join(dir, "out.txt"))
	if err != nil || string(data) != "kept" {
		t.Fatalf("file content = %q, %v", data, err)
	}
}

func TestRunSuiteDoesNotPassWhenAllTestsSkipped(t *testing.T) {
	lines := `{"Action":"skip","Package":"p","Test":"TestUnavailable"}` + "\n" +
		`{"Action":"pass","Package":"p"}` + "\n"
	res := runSuite(fakeGo(t, 0, lines), Suite{Name: "security"}, false)
	if res.Status != "SKIP" || res.Passed != 0 || res.Skipped != 1 {
		t.Fatalf("all-skipped suite must not pass: %+v", res)
	}
}

func TestRunSuiteRequiresActualBenchmarkForPerformance(t *testing.T) {
	lines := `{"Action":"pass","Package":"p","Test":"TestUnrelated"}` + "\n"
	res := runSuite(fakeGo(t, 0, lines), Suite{Name: "performance", Bench: true}, false)
	if res.Status != "SKIP" || len(res.Benchmarks) != 0 {
		t.Fatalf("performance suite without measurements must not pass: %+v", res)
	}
}
