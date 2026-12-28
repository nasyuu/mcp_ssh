// Package shellparse turns untrusted shell command text into structure and a
// risk classification (MSSH Q127: parse arguments, pipes, lists and
// redirections; anything that cannot be fully understood is unknown risk and
// must be approved or denied).
//
// The parser (mvdan.cc/sh/v3, bash dialect) is treated as a lexer of shapes,
// never as a source of truth: every construct the walker does not understand
// marks the whole analysis as Unparsed, which fails closed to RiskCritical.
// Remote text is never trusted: no expansions are performed, no tilde or
// glob is resolved, no environment is consulted.
//
// Parse is safe for concurrent use; each call builds its own parser.
package shellparse

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Risk classifies a parsed command. Higher values are more dangerous.
type Risk string

// Risk levels from read-only to destructive.
const (
	// RiskLow marks read-only commands with literal arguments.
	RiskLow Risk = "low"
	// RiskMedium marks file mutation, environment changes and unknown commands.
	RiskMedium Risk = "medium"
	// RiskHigh marks commands that need approval: network, privilege, side effects.
	RiskHigh Risk = "high"
	// RiskCritical marks destructive, power, device or account operations.
	RiskCritical Risk = "critical"
)

func (r Risk) rank() int {
	switch r {
	case RiskLow:
		return 0
	case RiskMedium:
		return 1
	case RiskHigh:
		return 2
	case RiskCritical:
		return 3
	}
	return 4
}

// Shell levels (Q126). LevelL1 is a single simple command with literal
// arguments; LevelL2 is compound but fully literal; LevelL3 is everything that
// involves expansions, substitution, functions, control structures, privilege
// wrappers or unparsed input. Levels never sit below the risk floor: a
// Medium command is at least L2 and a High or Critical command is L3, so a
// consumer that only looks at the level still fails closed.
const (
	LevelL1 = "L1"
	LevelL2 = "L2"
	LevelL3 = "L3"
)

// Stable reason identifiers reported in Analysis.Reasons.
const (
	ReasonUnparsed            = "unparsed"
	ReasonDestructive         = "destructive-command"
	ReasonPowerControl        = "power-control"
	ReasonDeviceWrite         = "device-write"
	ReasonForkBomb            = "fork-bomb"
	ReasonAccountManagement   = "account-management"
	ReasonPrivilegeEscalation = "privilege-escalation"
	ReasonPipe                = "pipe"
	ReasonList                = "list"
	ReasonWriteRedirect       = "write-redirect"
	ReasonSystemConfig        = "system-config"
	ReasonNetwork             = "network"
	ReasonServiceControl      = "service-control"
	ReasonProcessControl      = "process-control"
	ReasonContainerControl    = "container-control"
	ReasonContainerExec       = "container-exec"
	ReasonK8sWrite            = "k8s-write"
	ReasonVCSWrite            = "vcs-write"
	ReasonPackageManager      = "package-manager"
	ReasonBuild               = "build"
	ReasonExtract             = "extract"
	ReasonInterpreter         = "interpreter"
	ReasonSystemChange        = "system-change"
	ReasonHeredoc             = "heredoc"
	ReasonCommandSubstitution = "command-substitution"
	ReasonBackground          = "background"
	ReasonControlStructure    = "control-structure"
	ReasonUnknownCommand      = "unknown-command"
	ReasonFileMutation        = "file-mutation"
	ReasonEnvAssignment       = "env-assignment"
)

// Sudo describes a command executed through sudo.
type Sudo struct {
	User           string   // -u user; empty for root
	Args           []string // command and arguments run under sudo; nil for a login shell
	Interactive    bool     // -i
	NonInteractive bool     // -n
	Edit           bool     // -e / sudoedit
}

// Su describes a shell or command started through su.
type Su struct {
	User  string // target user; empty for root
	Login bool   // - / -l / --login
}

// Redirect is one redirection attached to a simple command.
type Redirect struct {
	Op     string // "in","out","append","both","fdin","fdout","fdappend","heredoc","herestring"
	Target string // literal target word (file name, fd number, heredoc delimiter)
	Fd     int    // file descriptor the redirection applies to; -1 when it is {varname}
}

// Command is one simple command in source order.
type Command struct {
	Name      string   // first word after env assignments and wrappers; "" when unparsed or absent
	Argv      []string // literal arguments (words containing expansions keep their source text)
	Raw       string   // original text of the simple command
	Expansion bool     // any word uses $var, $(...), `...`, ${...}, ~, glob or brace expansion
	Sudo      *Sudo    // non-nil when the command runs under sudo
	Su        *Su      // non-nil when su is used
	Level     string   // "L1", "L2" or "L3"
	Risk      Risk     // risk of this command on its own

	Wrappers  []string   // unwrapped prefix commands with their options, e.g. "timeout 5", "env FOO=1"
	Env       []string   // NAME=value assignments attached to the command, e.g. "FOO=1 ls"
	Redirects []Redirect // redirections attached to this statement
	Join      string     // separator to the next command: "", ";", "&&", "||" or "|"

	nested       bool // came from a nested parse (sh -c, eval, trap, su -c)
	chain        bool // part of a pipeline, list, block or negation
	compound     bool // inside a subshell, function, control structure or wrapper
	heredoc      bool
	background   bool
	nonReadRedir bool
}

// Analysis is the result of parsing shell text or a program invocation.
type Analysis struct {
	Commands   []Command // every simple command in source order
	Pipelines  int
	Lists      int // && ; || sequences
	Subshells  int
	Background bool
	Heredocs   int
	Redirects  []Redirect
	Functions  int  // function definitions
	Control    bool // if/for/while/until/case/select
	Risk       Risk
	Reasons    []string // stable identifiers, see Reason*
	Unparsed   bool     // parser error or unsupported construct

	src string
}

// Parse analyses shell command text. It never returns nil and never panics; on
// a parse error the result is Unparsed=true, Risk=RiskCritical and
// Reasons=["unparsed"]. Empty or comment-only input yields a low-risk, empty
// analysis.
func Parse(src string) (a *Analysis) {
	defer func() {
		if p := recover(); p != nil {
			a = unparsedAnalysis(src)
		}
	}()
	return parse(src)
}

// AnalyzeProgram analyses a program invocation with literal argv (Q37 program
// mode). Arguments are never interpreted as shell; the command name is still
// classified by the risk tables. An empty program name fails closed to
// RiskCritical.
func AnalyzeProgram(name string, argv []string) *Analysis {
	an := newAnalyzer("")
	copied := make([]string, len(argv))
	copy(copied, argv)
	u := &unwrapped{name: name, argv: copied}
	if name != "" && shellNames[name] {
		ws := make([]wordInfo, len(copied)+1)
		ws[0] = wordInfo{text: name}
		for i, a := range copied {
			ws[i+1] = wordInfo{text: a}
		}
		if inner, _ := takeShell(ws, 0); inner.src != "" {
			u.inner = append(u.inner, inner)
		}
	}
	raw := make([]string, 0, len(copied)+1)
	if name != "" {
		raw = append(raw, quoteArg(name))
	}
	for _, a := range copied {
		raw = append(raw, quoteArg(a))
	}
	an.build(u, strings.Join(raw, " "), ctx{}, false)
	a := an.finish()
	if name == "" {
		// nothing can be executed; fail closed
		a.Risk = RiskCritical
		a.Reasons = []string{ReasonUnparsed}
		a.Unparsed = true
		for i := range a.Commands {
			a.Commands[i].Risk = RiskCritical
			a.Commands[i].Level = LevelL3
		}
	}
	return a
}

// Level returns the overall shell level: the highest command level raised to
// the risk floor (Medium -> L2, High or Critical -> L3).
func (a *Analysis) Level() string {
	if a.Unparsed {
		return LevelL3
	}
	level := LevelL1
	for i := range a.Commands {
		if a.Commands[i].Level == LevelL3 || (a.Commands[i].Level == LevelL2 && level == LevelL1) {
			level = a.Commands[i].Level
		}
	}
	return raiseLevel(level, a.Risk)
}

// HasReason reports whether the analysis carries the given reason identifier.
func (a *Analysis) HasReason(reason string) bool {
	for _, r := range a.Reasons {
		if r == reason {
			return true
		}
	}
	return false
}

// Summary returns a one-line human summary with secrets masked (see mask.go).
func (a *Analysis) Summary() string {
	return a.summary()
}

func parse(src string) *Analysis {
	an := newAnalyzer(src)
	p := syntax.NewParser(syntax.Variant(syntax.LangBash))
	file, err := p.Parse(strings.NewReader(src), "command")
	if err != nil {
		return unparsedAnalysis(src)
	}
	an.walkBody(file.Stmts, ctx{})
	return an.finish()
}

func unparsedAnalysis(src string) *Analysis {
	return &Analysis{
		Risk:     RiskCritical,
		Reasons:  []string{ReasonUnparsed},
		Unparsed: true,
		src:      src,
	}
}

func raiseLevel(level string, risk Risk) string {
	if risk.rank() >= RiskHigh.rank() {
		return LevelL3
	}
	if risk.rank() >= RiskMedium.rank() && level == LevelL1 {
		return LevelL2
	}
	return level
}
