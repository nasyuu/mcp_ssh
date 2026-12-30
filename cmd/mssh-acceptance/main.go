// Command mssh-acceptance runs the Phase 14 acceptance suites and writes
// Markdown, JSON and JUnit XML reports. It never reports a missing or
// environment-limited check as PASS: environment-limited checks are listed
// under "unverified" and emitted as skipped JUnit test cases.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

// Suite maps a product area to the Go packages that exercise it.
type Suite struct {
	Name     string
	Packages []string
	Bench    bool
}

var suites = []Suite{
	{Name: "ssh", Packages: []string{"./internal/sshx", "./internal/sshtest", "./internal/connect", "./internal/connpool", "./internal/login", "./internal/host", "./internal/cred", "./internal/lease", "./internal/peercred"}},
	{Name: "session", Packages: []string{"./internal/session", "./internal/termx", "./internal/encoding", "./internal/task", "./internal/executor", "./internal/shellparse", "./internal/repl", "./internal/tui", "./internal/cli"}},
	{Name: "transfer", Packages: []string{"./internal/files", "./internal/transfer", "./internal/mirror", "./internal/app", "./internal/daemon/api", "./internal/daemonclient"}},
	{Name: "log", Packages: []string{"./internal/logsource", "./internal/logwatch", "./internal/inspect", "./internal/diagnosis", "./internal/capture", "./internal/simulator", "./internal/redact", "./internal/app"}},
	{Name: "container", Packages: []string{"./internal/container", "./internal/app", "./internal/daemon/api", "./internal/daemonclient", "./internal/mcpserver", "./internal/cli"}},
	{Name: "k8s", Packages: []string{"./internal/cluster", "./internal/forward", "./internal/app", "./internal/daemon/api", "./internal/daemonclient", "./internal/mcpserver", "./internal/cli"}},
	{Name: "mcp", Packages: []string{"./internal/mcpserver", "./internal/mcpconfig", "./internal/skills", "./internal/daemonclient", "./internal/daemon/api", "./internal/doctor", "./internal/wire"}},
	{Name: "security", Packages: []string{"./internal/policy", "./internal/approval", "./internal/cred", "./internal/vault", "./internal/redact", "./internal/audit", "./internal/share", "./internal/config", "./internal/daemon/api", "./internal/mcpserver", "./internal/cli"}},
	{Name: "performance", Packages: []string{"./internal/bench", "./internal/task", "./internal/files", "./internal/transfer", "./internal/logsource"}, Bench: true},
}

// UnverifiedItem records a required acceptance item that cannot be executed in
// this isolated development environment. It is deliberately never counted as
// passed.
type UnverifiedItem struct {
	Q      string `json:"q"`
	Item   string `json:"item"`
	Reason string `json:"reason"`
}

var unverified = []UnverifiedItem{
	{Q: "Q204", Item: "模块化容器与轻量 K8s 集成环境", Reason: "仓库尚无 docker-compose/kind/k3d/minikube 可启停集成夹具"},
	{Q: "Q205", Item: "远端 Linux/Windows 原生运行与多 Shell 矩阵", Reason: "本机为 macOS 隔离夹具；未接入真实 Linux/Windows 主机与多 Shell 目标"},
	{Q: "Q205", Item: "Docker/Podman/containerd 原生守护进程与真实运行时", Reason: "容器测试使用隔离假 Runner/CLI；未接入真实 daemon"},
	{Q: "Q209", Item: "真实 Kubernetes/Helm/Kustomize 集群部署失败与回滚", Reason: "使用隔离假 kubectl/helm 夹具；未接入真实集群"},
	{Q: "Q212", Item: "RC 连续 72 小时稳定性与资源趋势", Reason: "72 小时连续运行超出本次开发会话时长；仅提供可重复的短期压测入口"},
	{Q: "Q213", Item: "Daemon 资源、冷启动与本地 MCP P95 延迟校准", Reason: "当前仅有微基准与 CLI version 启动采样，缺少 Daemon/会话/MCP 延迟全套校准"},
	{Q: "Q214", Item: "千级主机与多客户端混合并发基准", Reason: "当前仅本地 20 路监听短测，缺少 1,000 主机/50 同连/100 Shell 等混合压力基准"},
	{Q: "Q215", Item: "20GB 文件/日志、10,000 文件目录与百万记录大数据量", Reason: "隔离环境磁盘与时长限制；仅执行小规模基准与限额测试"},
	{Q: "Q216", Item: "六客户端原生兼容矩阵", Reason: "仅测试配置生成与标准 MCP 客户端接入；未逐一安装运行六种客户端"},
	{Q: "Q217", Item: "至少 50 条自然语言 Agent 评测用例", Reason: "未配置固定模型版本与付费模型调用；不伪造模型评测通过"},
	{Q: "Q218", Item: "预设/输出模式/上下文消耗对比评测", Reason: "依赖 Q217 的模型评测环境"},
	{Q: "Q219", Item: "系统钥匙串（macOS/Linux/Windows 原生钥匙串）", Reason: "仅验证文件凭据库与模拟钥匙串接口"},
	{Q: "Q220", Item: "真实平台用户级服务注册、正式签名私钥与在线升级服务器", Reason: "本机无真实服务管理器权限与正式签名/发布基础设施"},
	{Q: "Q199", Item: "四平台原生编译器与多 Shell 实测", Reason: "完成六目标交叉编译与隔离测试；未在六平台真机原生运行"},
}

type TestCase struct {
	Package string  `json:"package"`
	Name    string  `json:"name"`
	Action  string  `json:"action"`
	Elapsed float64 `json:"elapsed,omitempty"`
	Output  string  `json:"output,omitempty"`
}

type SuiteResult struct {
	Name       string     `json:"name"`
	Packages   []string   `json:"packages"`
	Status     string     `json:"status"` // PASS, FAIL, SKIP, NOT RUN
	Reason     string     `json:"reason,omitempty"`
	Duration   float64    `json:"duration_seconds"`
	ExitCode   int        `json:"exit_code"`
	Passed     int        `json:"passed"`
	Failed     int        `json:"failed"`
	Skipped    int        `json:"skipped"`
	Benchmarks []string   `json:"benchmarks,omitempty"`
	Tests      []TestCase `json:"tests"`
}

type Summary struct {
	Suites        int `json:"suites"`
	Passed        int `json:"passed_suites"`
	Failed        int `json:"failed_suites"`
	Skipped       int `json:"skipped_suites"`
	Tests         int `json:"tests"`
	TestPassed    int `json:"tests_passed"`
	TestFailed    int `json:"tests_failed"`
	TestSkip      int `json:"tests_skipped"`
	UniqueTests   int `json:"unique_tests"`
	UniquePassed  int `json:"unique_passed"`
	UniqueFailed  int `json:"unique_failed"`
	UniqueSkipped int `json:"unique_skipped"`
	Unverified    int `json:"unverified_items"`
}

type Report struct {
	GeneratedAt string           `json:"generated_at"`
	Commit      string           `json:"commit,omitempty"`
	Branch      string           `json:"branch,omitempty"`
	Dirty       bool             `json:"dirty"`
	GoVersion   string           `json:"go_version"`
	Platform    string           `json:"platform"`
	Command     string           `json:"command"`
	Suites      []SuiteResult    `json:"suites"`
	Unverified  []UnverifiedItem `json:"unverified"`
	Summary     Summary          `json:"summary"`
}

type event struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Elapsed float64 `json:"Elapsed"`
	Output  string  `json:"Output"`
}

func main() {
	suiteFlag := flag.String("suite", "all", "comma-separated suites: all, ssh, session, transfer, log, container, k8s, mcp, security, performance")
	outDir := flag.String("out", "docs/reports/phase-14/acceptance", "output directory")
	goBin := flag.String("go", "go", "go binary")
	verbose := flag.Bool("v", false, "stream go test output to stderr")
	flag.Parse()

	selected, err := selectSuites(*suiteFlag)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mssh-acceptance:", err)
		os.Exit(2)
	}
	rep := Report{
		GeneratedAt: time.Now().Format(time.RFC3339),
		GoVersion:   runtime.Version(),
		Platform:    runtime.GOOS + "/" + runtime.GOARCH,
		Command:     "mssh-acceptance -suite " + *suiteFlag,
		Unverified:  unverified,
	}
	rep.Commit, rep.Branch, rep.Dirty = gitInfo()

	for _, s := range selected {
		fmt.Fprintf(os.Stderr, "== acceptance suite %s ==\n", s.Name)
		res := runSuite(*goBin, s, *verbose)
		rep.Suites = append(rep.Suites, res)
		fmt.Fprintf(os.Stderr, "   %s: passed=%d failed=%d skipped=%d (%.2fs) %s\n", res.Status, res.Passed, res.Failed, res.Skipped, res.Duration, res.Reason)
	}
	summarize(&rep)

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		fatal(err)
	}
	if err := writeJSON(filepath.Join(*outDir, "acceptance.json"), rep); err != nil {
		fatal(err)
	}
	if err := writeMarkdown(filepath.Join(*outDir, "acceptance.md"), rep); err != nil {
		fatal(err)
	}
	if err := writeJUnit(filepath.Join(*outDir, "acceptance.xml"), rep); err != nil {
		fatal(err)
	}
	fmt.Fprintf(os.Stderr, "evidence written to %s (acceptance.md, acceptance.json, acceptance.xml)\n", *outDir)
	if rep.Summary.Failed > 0 || rep.Summary.Skipped > 0 || rep.Summary.Passed == 0 {
		os.Exit(1)
	}
}

func selectSuites(spec string) ([]Suite, error) {
	if strings.TrimSpace(spec) == "" || spec == "all" {
		return suites, nil
	}
	byName := map[string]Suite{}
	for _, s := range suites {
		byName[s.Name] = s
	}
	var out []Suite
	seen := map[string]bool{}
	for _, raw := range strings.Split(spec, ",") {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		s, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("unknown suite %q", name)
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no suites selected")
	}
	return out, nil
}

func runSuite(goBin string, s Suite, verbose bool) SuiteResult {
	res := SuiteResult{Name: s.Name, Packages: append([]string(nil), s.Packages...), Tests: []TestCase{}}
	args := []string{"test", "-json", "-count=1", "-timeout=15m"}
	if s.Bench {
		args = append(args, "-run", "^$", "-bench", ".", "-benchmem", "-benchtime=100x")
	}
	args = append(args, s.Packages...)
	start := time.Now()
	cmd := exec.Command(goBin, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = ioWriter{verbose: verbose, w: os.Stderr}
	runErr := cmd.Run()
	res.Duration = time.Since(start).Seconds()
	if runErr != nil {
		if ee, ok := runErr.(*exec.ExitError); ok {
			res.ExitCode = ee.ExitCode()
		} else {
			res.ExitCode = -1
			res.Reason = runErr.Error()
		}
	}
	// Parse test2json events. Package-level failure without a test is kept as
	// its own failed pseudo-test so it cannot be mistaken for a pass.
	tests := map[string]*TestCase{}
	var order []string
	packageFailed := map[string]string{}
	sc := bufio.NewScanner(&buf)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		var ev event
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.Action == "output" && strings.HasPrefix(strings.TrimSpace(ev.Output), "Benchmark") {
			txt := strings.TrimSpace(ev.Output)
			if strings.Contains(txt, "ns/op") || strings.Contains(txt, "MB/s") {
				res.Benchmarks = appendUnique(res.Benchmarks, txt)
			}
			continue
		}
		if ev.Test == "" {
			switch ev.Action {
			case "fail":
				packageFailed[ev.Package] = "package test binary failed"
			case "build-fail":
				packageFailed[ev.Package] = "package build failed"
			}
			continue
		}
		if ev.Action != "pass" && ev.Action != "fail" && ev.Action != "skip" {
			continue
		}
		key := ev.Package + "\x00" + ev.Test
		tc, ok := tests[key]
		if !ok {
			tc = &TestCase{Package: ev.Package, Name: ev.Test}
			tests[key] = tc
			order = append(order, key)
		}
		tc.Action = ev.Action
		tc.Elapsed = ev.Elapsed
		if strings.HasPrefix(ev.Test, "Benchmark") {
			tc.Output = "benchmark executed"
		}
	}
	if serr := sc.Err(); serr != nil {
		res.Failed++
		res.Tests = append(res.Tests, TestCase{Name: "<scanner>", Action: "fail", Output: "go test JSON stream truncated: " + serr.Error()})
	}
	for _, key := range order {
		tc := tests[key]
		res.Tests = append(res.Tests, *tc)
		switch tc.Action {
		case "pass":
			res.Passed++
		case "fail":
			res.Failed++
		case "skip":
			res.Skipped++
		}
	}
	for pkg, reason := range packageFailed {
		res.Failed++
		res.Tests = append(res.Tests, TestCase{Package: pkg, Name: "<package>", Action: "fail", Output: reason})
	}
	sort.SliceStable(res.Tests, func(i, j int) bool {
		if res.Tests[i].Package != res.Tests[j].Package {
			return res.Tests[i].Package < res.Tests[j].Package
		}
		return res.Tests[i].Name < res.Tests[j].Name
	})
	// The JSON stream is authoritative for build/test failures; a non-zero
	// exit without a recorded failure is still a failure.
	if res.ExitCode != 0 && res.Failed == 0 {
		res.Failed++
		res.Tests = append(res.Tests, TestCase{Name: "<command>", Action: "fail", Output: fmt.Sprintf("go test exited with %d", res.ExitCode)})
	}
	switch {
	case res.Failed > 0 || (res.ExitCode != 0 && res.ExitCode != -1):
		res.Status = "FAIL"
		if res.Reason == "" {
			res.Reason = fmt.Sprintf("%d failing test(s)", res.Failed)
		}
	case res.ExitCode == -1:
		res.Status = "FAIL"
	case s.Bench && len(res.Benchmarks) == 0:
		res.Status = "SKIP"
		res.Reason = "no benchmark measurements produced"
	case res.Passed == 0 && len(res.Benchmarks) == 0:
		res.Status = "SKIP"
		res.Reason = "no tests or benchmarks executed"
		if res.Skipped > 0 {
			res.Reason = "all tests skipped"
		}
	default:
		res.Status = "PASS"
	}
	return res
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if x == v {
			return list
		}
	}
	return append(list, v)
}

func summarize(rep *Report) {
	s := Summary{Suites: len(rep.Suites), Unverified: len(rep.Unverified)}
	uniq := map[string]string{}
	for _, sr := range rep.Suites {
		switch sr.Status {
		case "PASS":
			s.Passed++
		case "FAIL":
			s.Failed++
		case "SKIP":
			s.Skipped++
		}
		s.Tests += sr.Passed + sr.Failed + sr.Skipped
		s.TestPassed += sr.Passed
		s.TestFailed += sr.Failed
		s.TestSkip += sr.Skipped
		for _, tc := range sr.Tests {
			k := tc.Package + "\x00" + tc.Name
			// Sticky fail ensures a failure in any suite is preserved in unique summary.
			if prev, ok := uniq[k]; !ok || tc.Action == "fail" || (prev == "skip" && tc.Action == "pass") {
				uniq[k] = tc.Action
			}
		}
	}
	s.UniqueTests = len(uniq)
	for _, act := range uniq {
		switch act {
		case "pass":
			s.UniquePassed++
		case "fail":
			s.UniqueFailed++
		case "skip":
			s.UniqueSkipped++
		}
	}
	rep.Summary = s
}

func gitInfo() (commit, branch string, dirty bool) {
	out, err := exec.Command("git", "rev-parse", "HEAD").Output()
	if err == nil {
		commit = strings.TrimSpace(string(out))
	}
	out, err = exec.Command("git", "branch", "--show-current").Output()
	if err == nil {
		branch = strings.TrimSpace(string(out))
	}
	out, err = exec.Command("git", "status", "--porcelain").Output()
	if err == nil {
		for _, line := range strings.Split(string(out), "\n") {
			line = strings.TrimSpace(line)
			if line != "" && !strings.HasPrefix(line, "?? docs/reports/phase-14/") {
				dirty = true
			}
		}
	}
	return
}

func writeJSON(path string, rep Report) error {
	data, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func writeMarkdown(path string, rep Report) error {
	var b strings.Builder
	fmt.Fprintf(&b, "# Phase 14 验收执行报告（开发自测）\n\n")
	fmt.Fprintf(&b, "- 生成时间：%s\n- 提交：`%s`（分支 `%s`，工作树%s）\n- 环境：%s，%s\n- 命令：`%s`\n\n", rep.GeneratedAt, rep.Commit, rep.Branch, dirtyText(rep.Dirty), rep.Platform, rep.GoVersion, rep.Command)
	fmt.Fprintf(&b, "## 汇总\n\n| 套件 | 状态 | 通过 | 失败 | 跳过 | 耗时(s) | 说明 |\n|---|---|---|---|---|---|---|\n")
	for _, sr := range rep.Suites {
		fmt.Fprintf(&b, "| %s | %s | %d | %d | %d | %.2f | %s |\n", sr.Name, sr.Status, sr.Passed, sr.Failed, sr.Skipped, sr.Duration, mdEsc(sr.Reason))
	}
	fmt.Fprintf(&b, "\n- 套件：%d，通过 %d，失败 %d，跳过 %d\n- 套件累计用例：%d（通过 %d，失败 %d，跳过 %d）\n- 去重唯一用例：%d（通过 %d，失败 %d，跳过 %d）\n- 环境限制未验证项：%d（不计入通过）\n\n", rep.Summary.Suites, rep.Summary.Passed, rep.Summary.Failed, rep.Summary.Skipped, rep.Summary.Tests, rep.Summary.TestPassed, rep.Summary.TestFailed, rep.Summary.TestSkip, rep.Summary.UniqueTests, rep.Summary.UniquePassed, rep.Summary.UniqueFailed, rep.Summary.UniqueSkipped, rep.Summary.Unverified)
	for _, sr := range rep.Suites {
		if len(sr.Benchmarks) > 0 {
			fmt.Fprintf(&b, "## %s 基准输出\n\n```\n%s\n```\n\n", sr.Name, strings.Join(sr.Benchmarks, "\n"))
		}
		var fails []TestCase
		for _, tc := range sr.Tests {
			if tc.Action == "fail" {
				fails = append(fails, tc)
			}
		}
		if len(fails) > 0 {
			fmt.Fprintf(&b, "## %s 失败用例\n\n", sr.Name)
			for _, tc := range fails {
				fmt.Fprintf(&b, "- `%s` %s %s\n", tc.Package, tc.Name, tc.Output)
			}
			b.WriteString("\n")
		}
	}
	fmt.Fprintf(&b, "## 环境限制未验证项（UNVERIFIED）\n\n| Q | 项目 | 原因 |\n|---|---|---|\n")
	for _, u := range rep.Unverified {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", u.Q, mdEsc(u.Item), mdEsc(u.Reason))
	}
	fmt.Fprintf(&b, "\n> 本报告是开发者自测证据，最终验收结论由独立验收 Agent 复跑后填写。\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func dirtyText(d bool) string {
	if d {
		return "含未提交修改"
	}
	return "干净"
}

func mdEsc(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ")
}

// JUnit XML structures.
type junitSuites struct {
	XMLName  xml.Name     `xml:"testsuites"`
	Name     string       `xml:"name,attr"`
	Tests    int          `xml:"tests,attr"`
	Failures int          `xml:"failures,attr"`
	Skipped  int          `xml:"skipped,attr"`
	Time     string       `xml:"time,attr"`
	Suites   []junitSuite `xml:"testsuite"`
}
type junitSuite struct {
	Name      string      `xml:"name,attr"`
	Tests     int         `xml:"tests,attr"`
	Failures  int         `xml:"failures,attr"`
	Skipped   int         `xml:"skipped,attr"`
	Errors    int         `xml:"errors,attr"`
	Timestamp string      `xml:"timestamp,attr"`
	Time      string      `xml:"time,attr"`
	Cases     []junitCase `xml:"testcase"`
}
type junitCase struct {
	ClassName string     `xml:"classname,attr"`
	Name      string     `xml:"name,attr"`
	Time      string     `xml:"time,attr,omitempty"`
	Failure   *junitText `xml:"failure,omitempty"`
	Skipped   *junitSkip `xml:"skipped,omitempty"`
	Output    string     `xml:"system-out,omitempty"`
}
type junitText struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr"`
	Text    string `xml:",chardata"`
}
type junitSkip struct {
	Message string `xml:"message,attr"`
}

func writeJUnit(path string, rep Report) error {
	doc := junitSuites{Name: "mssh-phase-14-acceptance"}
	totalTime := 0.0
	for _, sr := range rep.Suites {
		js := junitSuite{Name: sr.Name, Timestamp: rep.GeneratedAt, Time: fmt.Sprintf("%.3f", sr.Duration)}
		for _, tc := range sr.Tests {
			c := junitCase{ClassName: tc.Package, Name: tc.Name, Time: fmt.Sprintf("%.3f", tc.Elapsed), Output: tc.Output}
			switch tc.Action {
			case "fail":
				js.Failures++
				c.Failure = &junitText{Message: "test failed", Type: "FAIL", Text: tc.Output}
			case "skip":
				js.Skipped++
				c.Skipped = &junitSkip{Message: "test skipped"}
			}
			js.Tests++
			js.Cases = append(js.Cases, c)
		}
		if sr.Status == "FAIL" && js.Failures == 0 {
			js.Failures++
			js.Tests++
			js.Cases = append(js.Cases, junitCase{ClassName: sr.Name, Name: "<suite>", Failure: &junitText{Message: sr.Reason, Type: "FAIL", Text: sr.Reason}})
		}
		if sr.Status == "SKIP" {
			js.Skipped++
			js.Tests++
			js.Cases = append(js.Cases, junitCase{ClassName: sr.Name, Name: "<suite>", Skipped: &junitSkip{Message: sr.Reason}})
		}
		doc.Tests += js.Tests
		doc.Failures += js.Failures
		doc.Skipped += js.Skipped
		totalTime += sr.Duration
		doc.Suites = append(doc.Suites, js)
	}
	// Environment-limited items are emitted as skipped cases, never as passed.
	unv := junitSuite{Name: "unverified", Timestamp: rep.GeneratedAt, Time: "0"}
	for _, u := range rep.Unverified {
		unv.Tests++
		unv.Skipped++
		doc.Tests++
		doc.Skipped++
		unv.Cases = append(unv.Cases, junitCase{ClassName: u.Q, Name: "UNVERIFIED: " + u.Item, Skipped: &junitSkip{Message: u.Reason}})
	}
	doc.Suites = append(doc.Suites, unv)
	doc.Time = fmt.Sprintf("%.3f", totalTime)
	data, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append([]byte(xml.Header), append(data, '\n')...), 0o644)
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "mssh-acceptance:", err)
	os.Exit(2)
}

// ioWriter passes through go test stderr when -v is set.
type ioWriter struct {
	verbose bool
	w       *os.File
}

func (w ioWriter) Write(p []byte) (int, error) {
	if w.verbose {
		return w.w.Write(p)
	}
	return len(p), nil
}
