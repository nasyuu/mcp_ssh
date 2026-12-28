package shellparse

import (
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// envBuiltins change shell state only when given arguments.
var envBuiltins = map[string]bool{
	"export": true, "declare": true, "local": true, "readonly": true, "typeset": true, "nameref": true,
	"set": true, "unset": true, "alias": true, "unalias": true, "trap": true, "shopt": true, "umask": true,
	"ulimit": true, "enable": true, "fc": true, "hash": true, "history": true,
}

// maxNestedDepth bounds recursion into embedded shell text (sh -c, eval, -c).
const maxNestedDepth = 16

// build records one simple command and merges any shell text nested in it.
func (an *analyzer) build(u *unwrapped, raw string, c ctx, exp bool) {
	cmd := Command{
		Name: u.name, Argv: u.argv, Raw: raw, Expansion: exp || c.expansion,
		Sudo: u.sudo, Su: u.su, Wrappers: u.wrappers, Env: u.assign,
		nested: c.nested, chain: c.chain, compound: c.compound, background: c.background,
	}
	type part struct {
		risk   Risk
		reason string
	}
	var parts []part
	if u.name != "" {
		risk, reason := classify(u.name, u.argv)
		parts = append(parts, part{risk, reason})
	}
	if u.sudo != nil {
		parts = append(parts, part{RiskHigh, ReasonPrivilegeEscalation})
		if u.sudo.Edit {
			parts = append(parts, part{RiskMedium, ReasonFileMutation})
		}
	}
	if u.su != nil {
		parts = append(parts, part{RiskHigh, ReasonPrivilegeEscalation})
	}
	if len(u.assign) > 0 {
		parts = append(parts, part{RiskMedium, ReasonEnvAssignment})
	}
	if len(parts) == 0 {
		parts = append(parts, part{RiskLow, ""})
	}
	best := parts[0]
	for _, p := range parts {
		an.raise(p.risk, p.reason)
		if p.risk.rank() > best.risk.rank() {
			best = p
		}
	}
	cmd.Risk = best.risk
	an.setLevel(&cmd)
	an.add(cmd)
	for _, inner := range u.inner {
		if strings.TrimSpace(inner.src) == "" {
			continue
		}
		an.merge(an.nested(inner))
		an.flush()
	}
}

// nested parses shell text embedded in an argument. The embedded text is as
// untrusted as the outer command and is analysed with the same rules.
func (an *analyzer) nested(inner nestedCmd) *Analysis {
	if an.depth+1 > maxNestedDepth {
		return &Analysis{Risk: RiskCritical, Reasons: []string{ReasonUnparsed}, Unparsed: true}
	}
	src := inner.src
	an2 := newAnalyzer(src)
	an2.depth = an.depth + 1
	p := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := p.Parse(strings.NewReader(src), "nested command")
	if err != nil {
		return unparsedAnalysis(src)
	}
	an2.walkStmts(file.Stmts, ctx{nested: !inner.inert, compound: !inner.inert})
	if len(file.Stmts) > 1 {
		an2.a.Lists += len(file.Stmts) - 1
	}
	return an2.finish()
}

// merge folds a nested analysis into this one.
func (an *analyzer) merge(na *Analysis) {
	if na == nil {
		return
	}
	for _, r := range na.Reasons {
		an.raise(na.Risk, r)
	}
	if na.Unparsed {
		an.a.Unparsed = true
		an.raise(RiskCritical, ReasonUnparsed)
	}
	an.a.Commands = append(an.a.Commands, na.Commands...)
	an.a.Pipelines += na.Pipelines
	an.a.Lists += na.Lists
	an.a.Subshells += na.Subshells
	an.a.Heredocs += na.Heredocs
	an.a.Redirects = append(an.a.Redirects, na.Redirects...)
	an.a.Functions += na.Functions
	an.a.Control = an.a.Control || na.Control
	an.a.Background = an.a.Background || na.Background
}

func (an *analyzer) flush() {
	for len(an.deferred) > 0 {
		pending := an.deferred
		an.deferred = nil
		for _, f := range pending {
			f()
		}
	}
}

// setLevel derives the shell level of one command from its structure and risk.
func (an *analyzer) setLevel(cmd *Command) {
	level := LevelL1
	if cmd.chain || cmd.nonReadRedir {
		level = LevelL2
	}
	if cmd.Expansion || cmd.compound || cmd.heredoc || cmd.background || cmd.nested ||
		cmd.Sudo != nil || cmd.Su != nil {
		level = LevelL3
	}
	cmd.Level = raiseLevel(level, cmd.Risk)
}

// finish finalises the analysis.
func (an *analyzer) finish() *Analysis {
	an.flush()
	a := an.a
	if a.Unparsed {
		a.Risk = RiskCritical
		a.Reasons = []string{ReasonUnparsed}
	}
	return &a
}

func redirectOp(op syntax.RedirOperator) string {
	switch op {
	case syntax.RdrOut, syntax.RdrClob, syntax.RdrAll, syntax.RdrAllClob:
		return "out"
	case syntax.AppOut, syntax.AppClob, syntax.AppAll, syntax.AppAllClob:
		return "append"
	case syntax.RdrIn:
		return "in"
	case syntax.RdrInOut:
		return "both"
	case syntax.DplIn:
		return "fdin"
	case syntax.DplOut:
		return "fdout"
	case syntax.Hdoc, syntax.DashHdoc:
		return "heredoc"
	case syntax.WordHdoc:
		return "herestring"
	}
	return "out"
}

func defaultFd(op string) int {
	switch op {
	case "in", "fdin", "heredoc", "herestring":
		return 0
	}
	return 1
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// writeRisk classifies the target of a write redirection.
func writeRisk(target string) (Risk, string, string) {
	p := normalizePath(target)
	if p == "/dev/null" || safeDevices[p] {
		return RiskLow, "", ""
	}
	if strings.HasPrefix(p, "/dev/tcp/") || strings.HasPrefix(p, "/dev/udp/") {
		return RiskHigh, ReasonNetwork, ""
	}
	if isDeviceTarget(p) {
		return RiskCritical, ReasonDeviceWrite, ""
	}
	if isSensitiveEtc(p) {
		return RiskCritical, ReasonDestructive, ""
	}
	if isUnder(p, "/etc", "/boot") {
		return RiskHigh, ReasonSystemConfig, ReasonWriteRedirect
	}
	return RiskHigh, ReasonWriteRedirect, ""
}

// redirectOutcome is the classification of one statement's redirections.
type redirectOutcome struct {
	list      []Redirect
	risk      Risk
	reasons   []string
	heredoc   bool
	nonRead   bool
	expansion bool
}

// redirects renders statement redirections and classifies write targets.
func (an *analyzer) redirects(rs []*syntax.Redirect) redirectOutcome {
	out := redirectOutcome{risk: RiskLow}
	seen := map[string]bool{}
	add := func(risk Risk, reason string) {
		if reason == "" || seen[reason] {
			return
		}
		seen[reason] = true
		an.raise(risk, reason)
		if risk.rank() > out.risk.rank() {
			out.risk = risk
		}
		out.reasons = append(out.reasons, reason)
	}
	for _, r := range rs {
		op := redirectOp(r.Op)
		target := ""
		if r.Word != nil {
			w := an.word(r.Word)
			target, out.expansion = w.text, out.expansion || w.expansion
		}
		if r.Hdoc != nil {
			hw := an.word(r.Hdoc)
			out.expansion = out.expansion || hw.expansion
		}
		if op == "fdout" && target != "-" && !isNumber(target) {
			// bash treats ">&file" as a plain write to the file.
			op = "out"
		}
		fd := defaultFd(op)
		if r.N != nil {
			if n, err := strconv.Atoi(r.N.Value); err == nil {
				fd = n
			} else {
				fd = -1
			}
		}
		out.list = append(out.list, Redirect{Op: op, Target: target, Fd: fd})
		switch op {
		case "heredoc":
			an.a.Heredocs++
			out.heredoc = true
			out.nonRead = true
			an.raise(RiskHigh, ReasonHeredoc)
		case "in", "fdin":
			// reading is always allowed, except closing a descriptor
			if target == "-" {
				out.nonRead = true
			}
		default:
			out.nonRead = true
		}
		if op == "out" || op == "append" || op == "both" {
			wr, wreason, extra := writeRisk(target)
			add(wr, wreason)
			add(RiskHigh, extra)
		}
	}
	return out
}
