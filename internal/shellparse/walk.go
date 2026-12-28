package shellparse

import (
	"mvdan.cc/sh/v3/syntax"
)

// ctx is the structural position of the statement being walked.
type ctx struct {
	nested     bool // inside command substitution, eval, -c text
	chain      bool // part of a pipeline or list
	compound   bool // inside a subshell, function or control structure
	expansion  bool // an enclosing construct (case selector) expanded
	background bool
	wrappers   []string // keyword wrappers such as time
}

// analyzer walks one parsed script.
type analyzer struct {
	src      string
	a        Analysis
	depth    int
	deferred []func()
}

func newAnalyzer(src string) *analyzer {
	return &analyzer{src: src, a: Analysis{Risk: RiskLow}}
}

func (an *analyzer) raise(risk Risk, reason string) {
	if reason != "" {
		found := false
		for _, r := range an.a.Reasons {
			if r == reason {
				found = true
				break
			}
		}
		if !found {
			an.a.Reasons = append(an.a.Reasons, reason)
		}
	}
	if risk.rank() > an.a.Risk.rank() {
		an.a.Risk = risk
	}
}

func (an *analyzer) unsupported() {
	an.a.Unparsed = true
	an.raise(RiskCritical, ReasonUnparsed)
}

func (an *analyzer) add(cmd Command) {
	an.a.Commands = append(an.a.Commands, cmd)
}

// raw returns the source text of a statement.
func (an *analyzer) raw(s *syntax.Stmt) string {
	start, end := int(s.Position.Offset()), int(s.End().Offset())
	if start < 0 || end < start || end > len(an.src) {
		return ""
	}
	return an.src[start:end]
}

func (an *analyzer) walkStmts(stmts []*syntax.Stmt, c ctx) {
	for _, s := range stmts {
		an.walkStmt(s, c)
	}
}

// walkBody walks the statements of a group, counting the implicit lists.
func (an *analyzer) walkBody(stmts []*syntax.Stmt, c ctx) {
	if len(stmts) > 1 {
		an.a.Lists += len(stmts) - 1
		c.chain = true
	}
	an.walkStmts(stmts, c)
}

func (an *analyzer) walkStmt(s *syntax.Stmt, c ctx) {
	if s == nil {
		return
	}
	mark := len(an.a.Commands)
	sc := c
	if s.Background {
		sc.background = true
		an.a.Background = true
		an.raise(RiskHigh, ReasonBackground)
	}
	if s.Negated {
		sc.chain = true
	}
	ro := an.redirects(s.Redirs)
	an.a.Redirects = append(an.a.Redirects, ro.list...)

	switch cmd := s.Cmd.(type) {
	case nil:
		an.build(&unwrapped{}, an.raw(s), sc, false)
	case *syntax.CallExpr:
		an.call(cmd, s, sc)
	case *syntax.BinaryCmd:
		an.binary(cmd, sc)
	case *syntax.Subshell:
		an.a.Subshells++
		bc := sc
		bc.compound = true
		an.walkBody(cmd.Stmts, bc)
	case *syntax.Block:
		bc := sc
		bc.chain = true
		an.walkBody(cmd.Stmts, bc)
	case *syntax.IfClause:
		an.a.Control = true
		an.raise(RiskHigh, ReasonControlStructure)
		an.walkIf(cmd, sc)
	case *syntax.WhileClause:
		an.a.Control = true
		an.raise(RiskHigh, ReasonControlStructure)
		an.walkStmts(cmd.Cond, sc)
		an.walkBody(cmd.Do, sc)
	case *syntax.ForClause:
		an.a.Control = true
		an.raise(RiskHigh, ReasonControlStructure)
		fc := sc
		if it, ok := cmd.Loop.(*syntax.WordIter); ok {
			for _, w := range it.Items {
				if wi := an.word(w); wi.expansion {
					fc.expansion = true
				}
			}
		}
		an.walkBody(cmd.Do, fc)
	case *syntax.CaseClause:
		an.a.Control = true
		an.raise(RiskHigh, ReasonControlStructure)
		cc := sc
		if sel := an.word(cmd.Word); sel.expansion {
			cc.expansion = true
		}
		for _, item := range cmd.Items {
			for _, p := range item.Patterns {
				an.word(p)
			}
			an.walkStmts(item.Stmts, cc)
		}
	case *syntax.FuncDecl:
		an.funcDecl(cmd, sc)
	case *syntax.DeclClause:
		an.decl(cmd, s, sc)
	case *syntax.TimeClause:
		tc := sc
		tc.wrappers = append(append([]string{}, sc.wrappers...), "time")
		an.walkStmt(cmd.Stmt, tc)
	case *syntax.CoprocClause:
		an.a.Subshells++
		cc := sc
		cc.compound = true
		cc.chain = true
		an.walkStmt(cmd.Stmt, cc)
	case *syntax.ArithmCmd, *syntax.TestClause:
		// arithmetic and [[ ]] tests run no external command
	case *syntax.LetClause:
		an.build(&unwrapped{name: "let"}, an.raw(s), sc, false)
	default:
		an.unsupported()
	}

	for i := mark; i < len(an.a.Commands); i++ {
		cmd := &an.a.Commands[i]
		cmd.Redirects = append(cmd.Redirects, ro.list...)
		cmd.heredoc = cmd.heredoc || ro.heredoc
		cmd.nonReadRedir = cmd.nonReadRedir || ro.nonRead
		cmd.Expansion = cmd.Expansion || ro.expansion
		an.setLevel(cmd)
	}
	an.flush()
}

func (an *analyzer) walkIf(b *syntax.IfClause, c ctx) {
	for b != nil {
		an.walkStmts(b.Cond, c)
		an.walkBody(b.Then, c)
		b = b.Else
	}
}

func (an *analyzer) binary(b *syntax.BinaryCmd, c ctx) {
	bc := c
	bc.chain = true
	mark := len(an.a.Commands)
	if b.Op == syntax.Pipe || b.Op == syntax.PipeAll {
		if !c.chain {
			an.a.Pipelines++
		}
		an.walkStmt(b.X, bc)
		an.join(mark, "|")
		an.walkStmt(b.Y, bc)
		an.mixed(mark, ReasonPipe)
		return
	}
	an.a.Lists++
	an.walkStmt(b.X, bc)
	joiner := "&&"
	if b.Op == syntax.OrStmt {
		joiner = "||"
	}
	an.join(mark, joiner)
	an.walkStmt(b.Y, bc)
	an.mixed(mark, ReasonList)
}

// join remembers how a statement connects to the next one so that the
// summary can render the structure.
func (an *analyzer) join(mark int, joiner string) {
	if n := len(an.a.Commands); n > mark {
		an.a.Commands[n-1].Join = joiner
	}
}

// mixed applies the pipe/list rule: a pipeline or list is only as safe as its
// least safe member.
func (an *analyzer) mixed(mark int, reason string) {
	for _, cmd := range an.a.Commands[mark:] {
		if cmd.Risk.rank() > RiskLow.rank() {
			an.raise(RiskHigh, reason)
			return
		}
	}
}

func (an *analyzer) funcDecl(f *syntax.FuncDecl, c ctx) {
	an.a.Functions++
	name := ""
	if f.Name != nil {
		name = f.Name.Value
	}
	mark := len(an.a.Commands)
	bc := c
	bc.compound = true
	an.walkStmt(f.Body, bc)
	if name == "" {
		return
	}
	for _, cmd := range an.a.Commands[mark:] {
		if cmd.Name == name {
			an.raise(RiskCritical, ReasonForkBomb)
			return
		}
	}
}

func (an *analyzer) decl(d *syntax.DeclClause, s *syntax.Stmt, c ctx) {
	u := &unwrapped{}
	if d.Variant != nil {
		u.name = d.Variant.Value
	}
	for _, a := range d.Args {
		t, _ := an.assignText(a)
		u.argv = append(u.argv, t)
	}
	an.build(u, an.raw(s), c, false)
}

// call analyses a simple command.
func (an *analyzer) call(call *syntax.CallExpr, s *syntax.Stmt, c ctx) {
	exp := c.expansion
	ws := make([]wordInfo, 0, len(call.Args))
	for _, w := range call.Args {
		wi := an.word(w)
		ws = append(ws, wi)
		exp = exp || wi.expansion
	}
	u := unwrap(ws)
	for _, a := range call.Assigns {
		if a == nil {
			continue
		}
		text, e := an.assignText(a)
		if e {
			exp = true
		}
		u.assign = append(u.assign, text)
	}
	u.wrappers = append(append([]string{}, c.wrappers...), u.wrappers...)
	an.build(u, an.raw(s), c, exp)
}
