package app

import (
	"strings"

	"mssh/internal/policy"
	"mssh/internal/shellparse"
	"mssh/internal/task"
)

// commandAnalysis is what the application learned about a task's command
// before asking the policy engine.
type commandAnalysis struct {
	Level    policy.ShellLevel
	Priv     policy.Privilege
	HighRisk bool
	Summary  string
}

const maxSummaryRunes = 120

// analyzeSpec classifies a task command. Shell commands are parsed
// (Q127): the shell level, any privilege escalation and the highest risk
// decide how the request is authorised. Program invocations (argv) are
// structured by construction; only a sudo/su wrapper is unwrapped so the
// escalation is still authorised.
func analyzeSpec(spec task.Spec) commandAnalysis {
	out := commandAnalysis{Level: policy.L1}
	if spec.Command != "" || len(spec.Argv) == 0 {
		an := shellparse.Parse(spec.Command)
		out.Level = shellLevel(an)
		out.Priv, out.HighRisk = escalation(an)
		out.Summary = truncateRunes(an.Summary(), maxSummaryRunes)
		return out
	}
	argv := spec.Argv
	// Unwrap one level of privilege wrapper: sudo [-u user] cmd..., su [user] -c cmd.
	switch argv[0] {
	case "sudo":
		out.Priv = policy.PrivilegeSudo
		for i := 1; i < len(argv); i++ {
			if argv[i] == "-u" && i+1 < len(argv) {
				i++
				if argv[i] == "root" {
					out.Priv = policy.PrivilegeRoot
				}
				continue
			}
			if strings.HasPrefix(argv[i], "-") || argv[i] == "--" {
				continue
			}
			argv = argv[i:]
			goto named
		}
		out.Priv = policy.PrivilegeRoot // bare sudo: root shell
		out.Summary = "sudo (interactive)"
	case "su":
		out.Priv = policy.PrivilegeSu
		if len(argv) > 1 && !strings.HasPrefix(argv[1], "-") {
			if argv[1] == "root" {
				out.Priv = policy.PrivilegeRoot
			}
		} else {
			out.Priv = policy.PrivilegeRoot
		}
		out.Summary = "su (interactive)"
	default:
		goto named
	}
	return out
named:
	if len(argv) > 0 {
		an := shellparse.AnalyzeProgram(argv[0], argv[1:])
		out.Level = shellLevel(an)
		priv, high := escalation(an)
		if priv != "" {
			out.Priv = priv
		}
		out.HighRisk = high
		out.Summary = truncateRunes(strings.Join(argv, " "), maxSummaryRunes)
	}
	return out
}

// shellLevel maps the parser's level onto the policy vocabulary.
func shellLevel(an *shellparse.Analysis) policy.ShellLevel {
	switch an.Level() {
	case shellparse.LevelL1:
		return policy.L1
	case shellparse.LevelL2:
		return policy.L2
	default:
		return policy.L3
	}
}

// escalation reports the strongest privilege change and whether any
// command carries a critical risk.
func escalation(an *shellparse.Analysis) (policy.Privilege, bool) {
	var priv policy.Privilege
	high := an.Risk == shellparse.RiskCritical
	for _, c := range an.Commands {
		if c.Sudo != nil {
			switch {
			case len(c.Sudo.Args) == 0:
				// sudo without a command starts a root shell.
				priv = policy.PrivilegeRoot
			case c.Sudo.User == "" || c.Sudo.User == "root":
				priv = policy.PrivilegeRoot
			default:
				priv = policy.PrivilegeSudo
			}
		}
		if c.Su != nil {
			if c.Su.User == "" || c.Su.User == "root" || c.Su.Login {
				priv = policy.PrivilegeRoot
			} else if priv != policy.PrivilegeRoot {
				priv = policy.PrivilegeSu
			}
		}
		if c.Risk == shellparse.RiskCritical {
			high = true
		}
	}
	return priv, high
}

func truncateRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
