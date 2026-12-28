package shellparse

import (
	"strings"
	"unicode/utf8"
)

// summaryMaxRunes bounds the length of a summary line.
const summaryMaxRunes = 400

// summary renders the analysis as one line with secrets masked.
func (a *Analysis) summary() string {
	if a.Unparsed {
		return truncateRunes("unparsed shell input (requires review): "+maskText(a.src), 160)
	}
	if len(a.Commands) == 0 {
		return "empty command"
	}
	var b strings.Builder
	b.WriteString(a.Level())
	b.WriteByte(' ')
	b.WriteString(string(a.Risk))
	if len(a.Reasons) > 0 {
		b.WriteString(" [")
		b.WriteString(strings.Join(a.Reasons, ", "))
		b.WriteByte(']')
	}
	b.WriteString(": ")
	summaryCommands(&b, a.Commands)
	return truncateRunes(b.String(), summaryMaxRunes)
}

func summaryCommands(b *strings.Builder, cmds []Command) {
	for i := range cmds {
		if i > 0 {
			switch cmds[i-1].Join {
			case "|", "&&", "||":
				b.WriteByte(' ')
				b.WriteString(cmds[i-1].Join)
				b.WriteByte(' ')
			default:
				b.WriteByte(';')
				b.WriteByte(' ')
			}
		}
		if cmds[i].nested {
			b.WriteString("[nested: ")
			b.WriteString(renderCommand(&cmds[i]))
			b.WriteByte(']')
			continue
		}
		b.WriteString(renderCommand(&cmds[i]))
	}
}

// truncateRunes shortens s to at most n runes, ending with an ellipsis.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n-1]) + "…"
}

// quoteArg renders a program argument as shell text for Raw fields.
func quoteArg(s string) string {
	if s == "" {
		return "''"
	}
	safe := true
	for _, c := range s {
		if c <= ' ' || c >= utf8.RuneSelf || strings.ContainsRune(`"'`+"\\|$&;<>(){}[]*?#", c) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
