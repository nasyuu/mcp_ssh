// Package simulator provides replayable simulated products for integration
// testing: requests that emit correlated multi-node logs, exceptions,
// configuration snapshots and interactive installs (Q203).
//
// The simulator never touches the network or a real host; everything lives
// under a directory chosen by the caller.
package simulator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// InstallStep is one prompt of the simulated interactive installer.
type InstallStep struct {
	Prompt string `json:"prompt"`
	Expect string `json:"expect,omitempty"`
	Secret bool   `json:"secret,omitempty"`
	Reject string `json:"reject_message,omitempty"`
}

// Scenario describes a simulated product.
type Scenario struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Nodes       []string          `json:"nodes,omitempty"`
	Config      map[string]string `json:"config,omitempty"`
	// Failures maps a path to the failure kind returned for requests to it:
	// "timeout", "exception" or "http500". Absent paths succeed.
	Failures map[string]string `json:"failures,omitempty"`
	// Secrets are synthetic credential values written into config so tests
	// can prove bundles stay redacted.
	Secrets  map[string]string `json:"secrets,omitempty"`
	Install  []InstallStep     `json:"install,omitempty"`
	Products []string          `json:"products,omitempty"`
}

// Builtin returns a named built-in scenario.
func Builtin(name string) (*Scenario, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", "order-service":
		return &Scenario{
			Name:        "order-service",
			Description: "Two-node order service with correlated JSON logs; requests to /orders/fail emit a DB timeout and a Java-style stack trace.",
			Nodes:       []string{"web-1", "db-1"},
			Config: map[string]string{
				"web-1/config.yaml": "mode: operations\nretries: 3\nlog_format: jsonl\n",
				"db-1/config.yaml":  "engine: postgres\npool: 8\n",
			},
			Failures: map[string]string{"/orders/fail": "timeout", "/orders/boom": "exception"},
			Secrets:  map[string]string{"db_password": "SIM-DB-SECRET-4d21"},
			Install: []InstallStep{
				{Prompt: "Install directory [/opt/order]: ", Expect: `^/.*`, Reject: "path must be absolute"},
				{Prompt: "Admin password: ", Expect: `.{8,}`, Secret: true, Reject: "password must be at least 8 characters"},
				{Prompt: "Start service now? [yes/no]: ", Expect: `^(yes|no)$`, Reject: "answer yes or no"},
			},
		}, nil
	case "interactive-install":
		return &Scenario{
			Name:        "interactive-install",
			Description: "Interactive installer replay with validation, secret input and a generated install log.",
			Install: []InstallStep{
				{Prompt: "Database host [127.0.0.1]: ", Expect: `^[A-Za-z0-9.-]+$`, Reject: "invalid host"},
				{Prompt: "Database password: ", Expect: `.{6,}`, Secret: true, Reject: "password too short"},
				{Prompt: "Confirm install? [yes/no]: ", Expect: `^(yes|no)$`, Reject: "answer yes or no"},
			},
			Config: map[string]string{"install.ini": "mode=simulation\n"},
		}, nil
	}
	return nil, fmt.Errorf("unknown scenario %q", name)
}

// LoadScenario reads a scenario JSON file.
func LoadScenario(path string) (*Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var sc Scenario
	if err := json.Unmarshal(data, &sc); err != nil {
		return nil, fmt.Errorf("invalid scenario: %w", err)
	}
	if strings.TrimSpace(sc.Name) == "" {
		return nil, errors.New("scenario name is required")
	}
	return &sc, nil
}

// Request is a request replayed against the simulated product.
type Request struct {
	Method    string        `json:"method,omitempty"`
	Path      string        `json:"path"`
	User      string        `json:"user,omitempty"`
	SessionID string        `json:"session_id,omitempty"`
	OrderID   string        `json:"order_id,omitempty"`
	Latency   time.Duration `json:"latency,omitempty"`
	Count     int           `json:"count,omitempty"` // repeats (default 1)
}

// Response describes the simulated response and the log correlation IDs.
type Response struct {
	Method    string        `json:"method"`
	Path      string        `json:"path"`
	Status    int           `json:"status"`
	Body      string        `json:"body,omitempty"`
	TraceID   string        `json:"trace_id"`
	SpanID    string        `json:"span_id"`
	RequestID string        `json:"request_id"`
	SessionID string        `json:"session_id,omitempty"`
	OrderID   string        `json:"order_id,omitempty"`
	Latency   time.Duration `json:"latency"`
	Logs      []string      `json:"logs,omitempty"`
}

// ExceptionResult describes a generated exception.
type ExceptionResult struct {
	TraceID   string `json:"trace_id"`
	RequestID string `json:"request_id"`
	Kind      string `json:"kind"`
	Logged    string `json:"logged"`
}

// InstallResult describes an installer replay.
type InstallResult struct {
	Completed bool     `json:"completed"`
	Answered  int      `json:"answered"`
	LogPath   string   `json:"log_path"`
	State     string   `json:"state"`
	Answers   []string `json:"-"` // never serialized; may contain secrets
}

// Script is a replayable sequence of actions.
type Script struct {
	Requests   []Request  `json:"requests,omitempty"`
	Exceptions []string   `json:"exceptions,omitempty"`
	Installs   [][]string `json:"installs,omitempty"`
}

// Options configures a Product.
type Options struct {
	// Now overrides the clock (replay determinism is preserved with a fixed clock).
	Now func() time.Time
}

// Product is a materialized scenario under a directory.
type Product struct {
	dir       string
	sc        Scenario
	mu        sync.Mutex
	now       func() time.Time
	seq       int
	requests  []Response
	state     map[string]any
	installed bool
}

// Materialize writes the scenario's configuration and log files under dir.
func Materialize(dir string, sc Scenario, opts Options) (*Product, error) {
	if strings.TrimSpace(sc.Name) == "" {
		sc.Name = "simulated"
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return nil, err
	}
	p := &Product{dir: abs, sc: sc, now: opts.Now, state: map[string]any{}}
	if len(sc.Nodes) == 0 {
		sc.Nodes = []string{"web-1"}
		p.sc.Nodes = sc.Nodes
	}
	for _, node := range sc.Nodes {
		for _, f := range []string{"app.log", "access.log", "error.log"} {
			rel := filepath.Join(node, f)
			if err := os.MkdirAll(filepath.Join(abs, node), 0o700); err != nil {
				return nil, err
			}
			if err := os.WriteFile(filepath.Join(abs, rel), nil, 0o600); err != nil {
				return nil, err
			}
		}
	}
	if len(sc.Nodes) > 1 {
		// secondary nodes receive a database log (db.log) instead of app logs
		for _, node := range sc.Nodes[1:] {
			if err := os.WriteFile(filepath.Join(abs, node, "db.log"), nil, 0o600); err != nil {
				return nil, err
			}
		}
	}
	for rel, content := range sc.Config {
		if err := writeSafe(abs, rel, []byte(content)); err != nil {
			return nil, err
		}
	}
	// Synthetic secrets live in a config file so redaction can be verified.
	if len(sc.Secrets) > 0 {
		var b strings.Builder
		for k, v := range sc.Secrets {
			fmt.Fprintf(&b, "%s=%s\n", k, v)
		}
		if err := writeSafe(abs, "secrets.env", []byte(b.String())); err != nil {
			return nil, err
		}
	}
	if len(sc.Install) > 0 {
		if err := os.WriteFile(filepath.Join(abs, "install.log"), nil, 0o600); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Dir returns the product directory.
func (p *Product) Dir() string { return p.dir }

// Scenario returns a copy of the scenario.
func (p *Product) Scenario() Scenario { return p.sc }

// Config reads a config file safely relative to the product directory.
func (p *Product) Config(rel string) (string, error) {
	data, err := readSafe(p.dir, rel)
	return string(data), err
}

// Logs returns the relative paths of every log file.
func (p *Product) Logs() []string {
	var out []string
	for _, node := range p.sc.Nodes {
		for _, f := range []string{"app.log", "access.log", "error.log", "db.log"} {
			rel := filepath.Join(node, f)
			if _, err := os.Stat(filepath.Join(p.dir, rel)); err == nil {
				out = append(out, rel)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(p.dir, "install.log")); err == nil {
		out = append(out, "install.log")
	}
	return out
}

// Requests returns a copy of the responses issued so far.
func (p *Product) Requests() []Response {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Response(nil), p.requests...)
}

// Request replays a request (Count times) and appends correlated log lines.
func (p *Product) Request(ctx context.Context, req Request) ([]Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Path) == "" {
		req.Path = "/"
	}
	if req.Method == "" {
		req.Method = "GET"
	}
	if req.Count <= 0 {
		req.Count = 1
	}
	if req.Count > 1000 {
		return nil, errors.New("simulator: request count exceeds 1000")
	}
	if req.SessionID == "" {
		req.SessionID = "sess-sim"
	}
	var out []Response
	for i := 0; i < req.Count; i++ {
		r, err := p.oneRequest(ctx, req)
		if err != nil {
			return out, err
		}
		out = append(out, r)
	}
	return out, nil
}

func (p *Product) oneRequest(ctx context.Context, req Request) (Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	now := p.now().UTC()
	n := p.seq
	traceID := fmt.Sprintf("trace-%04d", n)
	requestID := fmt.Sprintf("req-%04d", n)
	orderID := req.OrderID
	if orderID == "" {
		orderID = fmt.Sprintf("order-%04d", n)
	}
	latency := req.Latency
	if latency <= 0 {
		latency = 25 * time.Millisecond
	}
	kind := p.sc.Failures[req.Path]
	resp := Response{Method: req.Method, Path: req.Path, TraceID: traceID, SpanID: "http", RequestID: requestID, SessionID: req.SessionID, OrderID: orderID, Latency: latency}
	status := 200
	level := "info"
	body := `{"ok":true}`
	if kind != "" {
		status = 500
		level = "error"
		body = `{"ok":false,"error":"` + kind + `"}`
	}
	resp.Status = status
	resp.Body = body

	web := p.sc.Nodes[0]
	lines := map[string][]string{web + "/access.log": {}, web + "/app.log": {}}
	access := map[string]any{
		"time": now.Format(time.RFC3339Nano), "level": "info", "msg": "http request",
		"method": req.Method, "path": req.Path, "status": status, "user": req.User,
		"trace_id": traceID, "span_id": "http", "request_id": requestID, "session_id": req.SessionID, "order_id": orderID,
	}
	lines[web+"/access.log"] = append(lines[web+"/access.log"], jsonLine(access))
	app := map[string]any{
		"time": now.Add(2 * time.Millisecond).Format(time.RFC3339Nano), "level": level,
		"msg":      fmt.Sprintf("handle %s %s", req.Method, req.Path),
		"trace_id": traceID, "span_id": "app", "parent_span_id": "http", "request_id": requestID, "order_id": orderID,
	}
	lines[web+"/app.log"] = append(lines[web+"/app.log"], jsonLine(app))

	if kind != "" && len(p.sc.Nodes) > 1 {
		db := p.sc.Nodes[1]
		dbEv := map[string]any{
			"time": now.Add(10 * time.Millisecond).Format(time.RFC3339Nano), "level": "error",
			"msg":      "db query timeout after 30ms",
			"trace_id": traceID, "span_id": "db", "parent_span_id": "app", "request_id": requestID, "order_id": orderID,
		}
		if kind == "exception" {
			dbEv["msg"] = "db connection reset"
		}
		lines[db+"/db.log"] = append(lines[db+"/db.log"], jsonLine(dbEv))
		// exception details with the same trace ID in a Java-style stack trace
		stack := time.Now()
		_ = stack
		ts := now.Add(2 * time.Millisecond).Format("2006-01-02 15:04:05.000")
		lines[web+"/error.log"] = append(lines[web+"/error.log"],
			fmt.Sprintf("%s ERROR Order failed trace_id=%s span_id=app request_id=%s", ts, traceID, requestID),
			"java.lang.IllegalStateException: simulated "+kind+" detail",
			"    at com.example.order.OrderService.handle(OrderService.java:42)",
			"    at com.example.order.Api.serve(Api.java:17)")
	}
	for rel, newLines := range lines {
		if len(newLines) == 0 {
			continue
		}
		if err := appendSafe(p.dir, rel, []byte(strings.Join(newLines, "\n")+"\n")); err != nil {
			return resp, err
		}
		resp.Logs = append(resp.Logs, rel)
	}
	p.requests = append(p.requests, resp)
	p.state["last_request"] = traceID
	return resp, nil
}

// Exception writes a new exception with its own trace and request IDs.
func (p *Product) Exception(ctx context.Context, kind string) (ExceptionResult, error) {
	if err := ctx.Err(); err != nil {
		return ExceptionResult{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	now := p.now().UTC()
	n := p.seq
	traceID := fmt.Sprintf("trace-%04d", n)
	requestID := fmt.Sprintf("req-%04d", n)
	web := p.sc.Nodes[0]
	ts := now.Format("2006-01-02 15:04:05.000")
	var block []string
	switch kind {
	case "", "java":
		block = []string{
			fmt.Sprintf("%s ERROR Unhandled exception trace_id=%s span_id=exception request_id=%s", ts, traceID, requestID),
			"java.lang.IllegalStateException: simulated exception " + kind,
			"    at com.example.order.Job.run(Job.java:88)",
		}
	case "python":
		block = []string{
			fmt.Sprintf("%s ERROR Traceback (most recent call last): trace_id=%s request_id=%s", ts, traceID, requestID),
			`  File "worker.py", line 12, in run`,
			"    raise RuntimeError('simulated python failure')",
			"RuntimeError: simulated python failure",
		}
	default:
		block = []string{
			fmt.Sprintf("%s ERROR simulated %s failure trace_id=%s request_id=%s", ts, kind, traceID, requestID),
			"    detail: simulated failure context",
		}
	}
	if err := appendSafe(p.dir, filepath.Join(web, "error.log"), []byte(strings.Join(block, "\n")+"\n")); err != nil {
		return ExceptionResult{}, err
	}
	return ExceptionResult{TraceID: traceID, RequestID: requestID, Kind: kind, Logged: filepath.Join(web, "error.log")}, nil
}

// Install replays the interactive installer: each step writes its prompt,
// validates the corresponding answer and logs the interaction. Secret
// answers are never written to the log. If fewer answers are provided the
// replay fails at that step with InstallResult.Completed false.
func (p *Product) Install(ctx context.Context, answers []string, out io.Writer) (*InstallResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(p.sc.Install) == 0 {
		return nil, errors.New("simulator: scenario has no install steps")
	}
	res := &InstallResult{LogPath: "install.log", State: "failed"}
	var logLines []string
	record := func(ev map[string]any) {
		ev["time"] = p.now().UTC().Format(time.RFC3339Nano)
		logLines = append(logLines, jsonLine(ev))
	}
	record(map[string]any{"event": "start", "steps": len(p.sc.Install)})
	for i, step := range p.sc.Install {
		if out != nil {
			if _, err := io.WriteString(out, step.Prompt); err != nil {
				return nil, err
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if i >= len(answers) {
			record(map[string]any{"event": "missing_answer", "step": i, "prompt": step.Prompt})
			_ = appendSafe(p.dir, "install.log", []byte(strings.Join(logLines, "\n")+"\n"))
			return res, fmt.Errorf("simulator: install step %d needs an answer", i+1)
		}
		answer := answers[i]
		if step.Expect != "" {
			re, err := regexp.Compile(step.Expect)
			if err != nil {
				return nil, fmt.Errorf("simulator: invalid expect pattern: %w", err)
			}
			if !re.MatchString(answer) {
				record(map[string]any{"event": "rejected", "step": i, "prompt": step.Prompt, "message": step.Reject})
				_ = appendSafe(p.dir, "install.log", []byte(strings.Join(logLines, "\n")+"\n"))
				msg := step.Reject
				if msg == "" {
					msg = "answer rejected"
				}
				return res, fmt.Errorf("simulator: install step %d: %s", i+1, msg)
			}
		}
		ev := map[string]any{"event": "answer", "step": i, "prompt": step.Prompt}
		if step.Secret {
			ev["answer"] = "[hidden]"
		} else {
			ev["answer"] = answer
			if out != nil {
				_, _ = io.WriteString(out, answer+"\n")
			}
		}
		record(ev)
		res.Answers = append(res.Answers, answer)
		res.Answered++
	}
	res.Completed = true
	res.State = "installed"
	record(map[string]any{"event": "complete"})
	if err := appendSafe(p.dir, "install.log", []byte(strings.Join(logLines, "\n")+"\n")); err != nil {
		return nil, err
	}
	if err := writeSafe(p.dir, "install.state", []byte("installed\n")); err != nil {
		return nil, err
	}
	// mark config so subsequent captures see the state change
	cfg, _ := p.Config("install.ini")
	cfg += "installed=true\n"
	if err := writeSafe(p.dir, "install.ini", []byte(cfg)); err != nil {
		return nil, err
	}
	return res, nil
}

// Replay executes a scripted sequence of requests, exceptions and installs.
func (p *Product) Replay(ctx context.Context, script Script) ([]Response, error) {
	var out []Response
	for _, req := range script.Requests {
		rs, err := p.Request(ctx, req)
		out = append(out, rs...)
		if err != nil {
			return out, err
		}
	}
	for _, ex := range script.Exceptions {
		if _, err := p.Exception(ctx, ex); err != nil {
			return out, err
		}
	}
	for _, answers := range script.Installs {
		if _, err := p.Install(ctx, answers, io.Discard); err != nil {
			return out, err
		}
	}
	return out, nil
}

func jsonLine(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func writeSafe(root, rel string, data []byte) error {
	clean, err := safeRel(rel)
	if err != nil {
		return err
	}
	full := filepath.Join(root, clean)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	return os.WriteFile(full, data, 0o600)
}

func appendSafe(root, rel string, data []byte) error {
	clean, err := safeRel(rel)
	if err != nil {
		return err
	}
	full := filepath.Join(root, clean)
	if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err
}

func readSafe(root, rel string) ([]byte, error) {
	clean, err := safeRel(rel)
	if err != nil {
		return nil, err
	}
	return os.ReadFile(filepath.Join(root, clean))
}

func safeRel(rel string) (string, error) {
	if rel == "" || filepath.IsAbs(rel) {
		return "", fmt.Errorf("simulator: invalid relative path %q", rel)
	}
	clean := filepath.Clean(rel)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("simulator: path %q escapes the product directory", rel)
	}
	return clean, nil
}
