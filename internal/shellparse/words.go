package shellparse

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// wordInfo is a rendered word: its best-effort literal text and whether it
// relies on an expansion that the parser cannot resolve.
type wordInfo struct {
	text      string
	expansion bool
}

// word renders one word. Expansions are kept as source text ($HOME, $(cmd))
// so the policy engine and the audit log can see them; nothing is resolved.
func (an *analyzer) word(w *syntax.Word) wordInfo {
	var b strings.Builder
	info := wordInfo{}
	if w == nil {
		return info
	}
	an.wordParts(w.Parts, &b, &info, false, true)
	info.text = b.String()
	return info
}

func (an *analyzer) wordParts(parts []syntax.WordPart, b *strings.Builder, info *wordInfo, quoted, start bool) {
	for i, p := range parts {
		switch v := p.(type) {
		case *syntax.Lit:
			if quoted {
				b.WriteString(unescapeDouble(v.Value))
			} else {
				an.scanLiteral(v.Value, b, info, start && i == 0)
			}
		case *syntax.SglQuoted:
			b.WriteString(v.Value)
		case *syntax.DblQuoted:
			an.wordParts(v.Parts, b, info, true, false)
		case *syntax.ParamExp:
			info.expansion = true
			b.WriteString("$")
			if !v.Short {
				b.WriteString("{")
			}
			if v.Length {
				b.WriteString("#")
			}
			if v.Param != nil {
				b.WriteString(v.Param.Value)
			} else {
				b.WriteString("?")
			}
			if v.Excl {
				b.WriteString("!")
			}
			if !v.Short {
				b.WriteString("}")
			}
		case *syntax.CmdSubst:
			info.expansion = true
			an.raise(RiskHigh, ReasonCommandSubstitution)
			if v.Backquotes {
				b.WriteString("`…`")
			} else {
				b.WriteString("$(…)")
			}
			sub := v
			an.deferred = append(an.deferred, func() { an.walkStmts(sub.Stmts, ctx{compound: true, nested: true}) })
		case *syntax.ArithmExp:
			info.expansion = true
			b.WriteString("$((…))")
		case *syntax.ProcSubst:
			info.expansion = true
			an.a.Subshells++
			an.raise(RiskHigh, ReasonCommandSubstitution)
			if v.Op == syntax.CmdIn {
				b.WriteString("<(…)")
			} else {
				b.WriteString(">(…)")
			}
			sub := v
			an.deferred = append(an.deferred, func() { an.walkStmts(sub.Stmts, ctx{compound: true, nested: true}) })
		case *syntax.ExtGlob:
			info.expansion = true
			b.WriteString(v.Pattern.Value)
		case *syntax.BraceExp:
			info.expansion = true
			b.WriteString("{…}")
		default:
			an.unsupported()
		}
	}
}

// scanLiteral appends the unescaped value of an unquoted literal and notes
// tilde, glob and brace expansion, which bash performs on unquoted words.
func (an *analyzer) scanLiteral(v string, b *strings.Builder, info *wordInfo, start bool) {
	if start && strings.HasPrefix(v, "~") {
		info.expansion = true
	}
	if hasGlobOrBrace(v) {
		info.expansion = true
	}
	unescapeUnquoted(v, b)
}

func unescapeUnquoted(v string, b *strings.Builder) {
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' {
			if i+1 < len(v) {
				i++
				if v[i] == '\n' {
					continue
				}
				b.WriteByte(v[i])
			}
			continue
		}
		b.WriteByte(v[i])
	}
}

func unescapeDouble(v string) string {
	var b strings.Builder
	for i := 0; i < len(v); i++ {
		if v[i] == '\\' && i+1 < len(v) && strings.IndexByte("$`\"\\\n", v[i+1]) >= 0 {
			i++
			if v[i] == '\n' {
				continue
			}
		}
		b.WriteByte(v[i])
	}
	return b.String()
}

// hasGlobOrBrace reports whether an unquoted literal contains an unescaped
// glob character or a brace expansion ({a,b} or {1..3} without spaces).
func hasGlobOrBrace(v string) bool {
	escaped := false
	brace := -1
	for i := 0; i < len(v); i++ {
		c := v[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		switch c {
		case '*', '?':
			return true
		case '[':
			// a bracket expression needs a closing bracket in the same word
			if strings.IndexByte(v[i+1:], ']') >= 0 {
				return true
			}
		case '{':
			if brace < 0 {
				brace = i
			}
		case '}':
			if brace >= 0 && i > brace+1 && strings.ContainsAny(v[brace+1:i], ",") {
				return true
			}
			if brace >= 0 && strings.Contains(v[brace+1:i], "..") {
				return true
			}
			brace = -1
		case ' ', '\t', '\n':
			brace = -1
		}
	}
	return false
}

// assignText renders NAME=value, NAME=(a b) or a bare NAME.
func (an *analyzer) assignText(a *syntax.Assign) (string, bool) {
	if a == nil || a.Name == nil {
		return "", false
	}
	name := a.Name.Value
	if a.Naked || a.Value == nil && a.Array == nil {
		return name, false
	}
	if a.Array != nil {
		items := make([]string, 0, len(a.Array.Elems))
		exp := false
		for _, e := range a.Array.Elems {
			w := an.word(e.Value)
			exp = exp || w.expansion
			items = append(items, w.text)
		}
		return name + "=(" + strings.Join(items, " ") + ")", exp
	}
	w := an.word(a.Value)
	return name + "=" + w.text, w.expansion
}
