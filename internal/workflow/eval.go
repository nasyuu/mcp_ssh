package workflow

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Expr is a compiled workflow condition (Q54): comparisons and boolean logic
// over parameter values and results of earlier steps.
type Expr interface {
	eval(ec *evalContext) (value, error)
}

type value struct {
	s      string
	num    float64
	b      bool
	isNum  bool
	isBool bool
}

type evalContext struct {
	params map[string]string
	steps  map[string]StepResult
}

func (ec *evalContext) lookup(path string) (value, error) {
	if !strings.Contains(path, ".") {
		path = "params." + path
	}
	parts := strings.Split(path, ".")
	if len(parts) < 2 {
		return value{}, fmt.Errorf("unknown value %q", path)
	}
	switch parts[0] {
	case "params":
		if len(parts) != 2 {
			return value{}, fmt.Errorf("unknown value %q", path)
		}
		v, ok := ec.params[parts[1]]
		if !ok {
			return value{}, fmt.Errorf("unknown parameter %q", parts[1])
		}
		return value{s: v}, nil
	case "steps":
		if len(parts) < 3 {
			return value{}, fmt.Errorf("unknown value %q", path)
		}
		st, ok := ec.steps[parts[1]]
		if !ok {
			return value{}, fmt.Errorf("unknown step %q", parts[1])
		}
		switch parts[2] {
		case "status":
			return value{s: st.Status}, nil
		case "exit_code":
			return value{s: strconv.Itoa(st.ExitCode), num: float64(st.ExitCode), isNum: true}, nil
		case "task_id":
			return value{s: st.TaskID}, nil
		case "output":
			return value{s: st.Output}, nil
		case "error":
			return value{s: st.Error}, nil
		default:
			return value{}, fmt.Errorf("unknown step field %q", parts[2])
		}
	default:
		return value{}, fmt.Errorf("unknown value %q", path)
	}
}

type litExpr struct{ v value }

func (e litExpr) eval(*evalContext) (value, error) { return e.v, nil }

type refExpr struct{ path string }

func (e refExpr) eval(ec *evalContext) (value, error) { return ec.lookup(e.path) }

type notExpr struct{ x Expr }

func (e notExpr) eval(ec *evalContext) (value, error) {
	v, err := e.x.eval(ec)
	if err != nil {
		return value{}, err
	}
	return value{b: !truthy(v), isBool: true}, nil
}

type binExpr struct {
	op string
	l  Expr
	r  Expr
}

func (e binExpr) eval(ec *evalContext) (value, error) {
	l, err := e.l.eval(ec)
	if err != nil {
		return value{}, err
	}
	if e.op == "&&" {
		if !truthy(l) {
			return value{b: false, isBool: true}, nil
		}
		r, err := e.r.eval(ec)
		if err != nil {
			return value{}, err
		}
		return value{b: truthy(r), isBool: true}, nil
	}
	if e.op == "||" {
		if truthy(l) {
			return value{b: true, isBool: true}, nil
		}
		r, err := e.r.eval(ec)
		if err != nil {
			return value{}, err
		}
		return value{b: truthy(r), isBool: true}, nil
	}
	r, err := e.r.eval(ec)
	if err != nil {
		return value{}, err
	}
	switch e.op {
	case "==", "!=":
		eq := equal(l, r)
		if e.op == "!=" {
			eq = !eq
		}
		return value{b: eq, isBool: true}, nil
	case ">", "<", ">=", "<=":
		c, ok := compare(l, r)
		if !ok {
			return value{}, fmt.Errorf("cannot compare %q and %q", l.s, r.s)
		}
		var res bool
		switch e.op {
		case ">":
			res = c > 0
		case "<":
			res = c < 0
		case ">=":
			res = c >= 0
		case "<=":
			res = c <= 0
		}
		return value{b: res, isBool: true}, nil
	}
	return value{}, fmt.Errorf("unknown operator %q", e.op)
}

func truthy(v value) bool {
	if v.isBool {
		return v.b
	}
	if v.isNum {
		return v.num != 0
	}
	switch strings.ToLower(v.s) {
	case "", "false", "0", "no":
		return false
	}
	return true
}

func equal(a, b value) bool {
	if a.isBool || b.isBool {
		return truthy(a) == truthy(b)
	}
	if a.isNum || b.isNum {
		if c, ok := compare(a, b); ok {
			return c == 0
		}
	}
	return a.s == b.s
}

func compare(a, b value) (int, bool) {
	var f, g float64
	var ok bool
	if f, ok = numOf(a); !ok {
		return 0, false
	}
	if g, ok = numOf(b); !ok {
		return 0, false
	}
	switch {
	case f < g:
		return -1, true
	case f > g:
		return 1, true
	default:
		return 0, true
	}
}

func numOf(v value) (float64, bool) {
	if v.isNum {
		return v.num, true
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(v.s), 64)
	return f, err == nil
}

// --- parser ---------------------------------------------------------------

type token struct {
	kind string // ref, string, number, op, (, )
	text string
}

var tokenRe = regexp.MustCompile(`^\s*(==|!=|>=|<=|&&|\|\||[<>()!]|'(?:[^'\\]|\\.)*'|"(?:[^"\\]|\\.)*"|[-]?[0-9]+(?:\.[0-9]+)?|[A-Za-z_][A-Za-z0-9_.-]*)`)

func tokenize(src string) ([]token, error) {
	var out []token
	rest := src
	for {
		rest = strings.TrimSpace(rest)
		if rest == "" {
			break
		}
		m := tokenRe.FindStringSubmatch(rest)
		if m == nil {
			return nil, fmt.Errorf("unexpected input at %q", rest)
		}
		tok := m[1]
		trimmed := strings.TrimLeft(rest, " \t\r\n")
		rest = trimmed[len(tok):]
		t := token{text: tok}
		switch {
		case tok == "(" || tok == ")" || tok == "!" || tok == "&&" || tok == "||" || tok == "==" || tok == "!=" || tok == "<" || tok == ">" || tok == ">=" || tok == "<=":
			t.kind = "op"
		case strings.HasPrefix(tok, "'") || strings.HasPrefix(tok, `"`):
			t.kind = "string"
		case tok[0] == '-' || (tok[0] >= '0' && tok[0] <= '9'):
			t.kind = "number"
		case tok == "true" || tok == "false":
			t.kind = "bool"
		default:
			t.kind = "ref"
		}
		out = append(out, t)
	}
	return out, nil
}

type parser struct {
	toks []token
	pos  int
}

func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.toks) {
		return token{}, false
	}
	return p.toks[p.pos], true
}

func (p *parser) next() {
	p.pos++
}

// ParseCondition compiles a workflow condition expression.
func ParseCondition(src string) (Expr, error) {
	src = strings.TrimSpace(src)
	if src == "" {
		return nil, nil
	}
	toks, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	e, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected token %q", p.toks[p.pos].text)
	}
	return e, nil
}

func (p *parser) parseOr() (Expr, error) {
	l, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "op" || t.text != "||" {
			return l, nil
		}
		p.next()
		r, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l = binExpr{op: "||", l: l, r: r}
	}
}

func (p *parser) parseAnd() (Expr, error) {
	l, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for {
		t, ok := p.peek()
		if !ok || t.kind != "op" || t.text != "&&" {
			return l, nil
		}
		p.next()
		r, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		l = binExpr{op: "&&", l: l, r: r}
	}
}

func (p *parser) parseNot() (Expr, error) {
	t, ok := p.peek()
	if ok && t.kind == "op" && t.text == "!" {
		p.next()
		x, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return notExpr{x: x}, nil
	}
	return p.parseCompare()
}

func (p *parser) parseCompare() (Expr, error) {
	l, err := p.parsePrimary()
	if err != nil {
		return nil, err
	}
	t, ok := p.peek()
	if !ok || t.kind != "op" {
		return l, nil
	}
	switch t.text {
	case "==", "!=", "<", ">", "<=", ">=":
		p.next()
		r, err := p.parsePrimary()
		if err != nil {
			return nil, err
		}
		return binExpr{op: t.text, l: l, r: r}, nil
	}
	return l, nil
}

func (p *parser) parsePrimary() (Expr, error) {
	t, ok := p.peek()
	if !ok {
		return nil, fmt.Errorf("unexpected end of condition")
	}
	switch t.kind {
	case "string":
		p.next()
		inner := t.text[1 : len(t.text)-1]
		inner = strings.ReplaceAll(inner, `\'`, `'`)
		inner = strings.ReplaceAll(inner, `\"`, `"`)
		inner = strings.ReplaceAll(inner, `\\`, `\`)
		return litExpr{v: value{s: inner}}, nil
	case "number":
		p.next()
		f, err := strconv.ParseFloat(t.text, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid number %q", t.text)
		}
		return litExpr{v: value{s: t.text, num: f, isNum: true}}, nil
	case "bool":
		p.next()
		return litExpr{v: value{s: t.text, b: t.text == "true", isBool: true}}, nil
	case "ref":
		p.next()
		return refExpr{path: t.text}, nil
	case "op":
		if t.text == "(" {
			p.next()
			e, err := p.parseOr()
			if err != nil {
				return nil, err
			}
			closing, ok := p.peek()
			if !ok || closing.text != ")" {
				return nil, fmt.Errorf("missing closing parenthesis")
			}
			p.next()
			return e, nil
		}
	}
	return nil, fmt.Errorf("unexpected token %q", t.text)
}

// EvaluateCondition evaluates a compiled condition against the context.
func EvaluateCondition(e Expr, params map[string]string, steps map[string]StepResult) (bool, error) {
	if e == nil {
		return true, nil
	}
	v, err := e.eval(&evalContext{params: params, steps: steps})
	if err != nil {
		return false, err
	}
	return truthy(v), nil
}
