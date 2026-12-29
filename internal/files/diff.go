package files

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// DiffText produces a unified-style line diff with context lines (Q93).
func DiffText(before, after string, context int) string {
	if before == after {
		return ""
	}
	a := splitLines(before)
	b := splitLines(after)
	ops := diffOps(a, b)
	if len(ops) == 0 {
		return ""
	}
	if context < 0 {
		context = 0
	}
	var sb strings.Builder
	// Group changes into hunks with context.
	i := 0
	for i < len(ops) {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i
		// Extend hunk across nearby changes separated by <= 2*context equal lines.
		equal := 0
		for end < len(ops) {
			if ops[end].kind == ' ' {
				equal++
				if equal > context*2 {
					break
				}
			} else {
				equal = 0
			}
			end++
		}
		// Trim trailing context beyond context lines.
		trailing := 0
		for end-1 > i && ops[end-1].kind == ' ' && trailing < context {
			trailing++
		}
		hunkEnd := end
		if trailing > 0 {
			// keep exactly context lines after last change
			lastChange := end - 1
			for lastChange > i && ops[lastChange].kind == ' ' {
				lastChange--
			}
			hunkEnd = lastChange + 1 + context
			if hunkEnd > len(ops) {
				hunkEnd = len(ops)
			}
		}
		hunk := ops[start:hunkEnd]
		oldStart, newStart, oldCount, newCount := hunkRange(ops, start, hunkEnd)
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		for _, op := range hunk {
			sb.WriteByte(op.kind)
			sb.WriteString(op.line)
			sb.WriteByte('\n')
		}
		i = hunkEnd
	}
	return sb.String()
}

type diffOp struct {
	kind byte // ' ', '-', '+'
	line string
}

func hunkRange(ops []diffOp, start, end int) (oldStart, newStart, oldCount, newCount int) {
	oldLine, newLine := 1, 1
	for i := 0; i < start; i++ {
		switch ops[i].kind {
		case ' ':
			oldLine++
			newLine++
		case '-':
			oldLine++
		case '+':
			newLine++
		}
	}
	oldStart, newStart = oldLine, newLine
	for i := start; i < end; i++ {
		switch ops[i].kind {
		case ' ':
			oldCount++
			newCount++
		case '-':
			oldCount++
		case '+':
			newCount++
		}
	}
	if oldCount == 0 {
		oldStart = oldLine - 1
	}
	if newCount == 0 {
		newStart = newLine - 1
	}
	return
}

// diffOps computes an LCS-based line edit script.
func diffOps(a, b []string) []diffOp {
	n, m := len(a), len(b)
	// Guard against pathological sizes: fall back to whole-file replacement.
	if n*m > 4_000_000 {
		ops := make([]diffOp, 0, n+m)
		for _, l := range a {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range b {
			ops = append(ops, diffOp{'+', l})
		}
		return ops
	}
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{'-', a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{'+', b[j]})
	}
	return ops
}

// secretKey reports whether a structured path names sensitive data whose
// values must be masked in diffs and previews (Q93).
func secretKey(path string) bool {
	lower := strings.ToLower(path)
	for _, word := range []string{"password", "passwd", "passphrase", "secret", "token", "private_key", "privatekey", "apikey", "api_key", "credential", "auth_key"} {
		if strings.Contains(lower, word) {
			return true
		}
	}
	return false
}

// parseStructured decodes a JSON or YAML document into generic Go values.
func parseStructured(format string, data []byte) (any, bool) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, true
	}
	switch format {
	case "json":
		var v any
		if err := json.Unmarshal(data, &v); err != nil {
			return nil, false
		}
		return v, true
	case "yaml":
		var v any
		if err := yaml.Unmarshal(data, &v); err != nil {
			return nil, false
		}
		// yaml.v3 decodes nested maps as map[string]any when keys are strings.
		return v, true
	}
	return nil, false
}

// StructuredChanges lists semantic differences between two versions of a
// JSON or YAML document, masking sensitive values regardless of whether
// they changed (Q81/Q93). Non-structured formats return nil.
func StructuredChanges(before, after []byte, p string) []StructuredChange {
	format := DetectFormat(p)
	if format != "json" && format != "yaml" {
		return nil
	}
	bv, ok1 := parseStructured(format, before)
	av, ok2 := parseStructured(format, after)
	if !ok1 || !ok2 {
		return nil
	}
	var out []StructuredChange
	diffValues("", bv, av, &out)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func diffValues(path string, before, after any, out *[]StructuredChange) {
	bm, bok := before.(map[string]any)
	am, aok := after.(map[string]any)
	if bok && aok {
		keys := map[string]bool{}
		for k := range bm {
			keys[k] = true
		}
		for k := range am {
			keys[k] = true
		}
		for k := range keys {
			child := k
			if path != "" {
				child = path + "." + k
			}
			bvv, bpresent := bm[k]
			avv, apresent := am[k]
			switch {
			case !bpresent:
				*out = append(*out, change(child, "added", nil, avv))
			case !apresent:
				*out = append(*out, change(child, "removed", bvv, nil))
			default:
				diffValues(child, bvv, avv, out)
			}
		}
		return
	}
	bs, bok2 := before.([]any)
	as, aok2 := after.([]any)
	if bok2 && aok2 {
		max := len(bs)
		if len(as) > max {
			max = len(as)
		}
		for i := 0; i < max; i++ {
			child := fmt.Sprintf("%s[%d]", path, i)
			switch {
			case i >= len(bs):
				*out = append(*out, change(child, "added", nil, as[i]))
			case i >= len(as):
				*out = append(*out, change(child, "removed", bs[i], nil))
			default:
				diffValues(child, bs[i], as[i], out)
			}
		}
		return
	}
	if fmt.Sprint(before) != fmt.Sprint(after) {
		*out = append(*out, change(path, "changed", before, after))
	}
}

func change(path, kind string, before, after any) StructuredChange {
	if secretKey(path) {
		if before != nil {
			before = "[redacted]"
		}
		if after != nil {
			after = "[redacted]"
		}
	}
	if before != nil || after != nil {
		if kind == "added" {
			before = nil
		}
		if kind == "removed" {
			after = nil
		}
	}
	return StructuredChange{Path: path, Kind: kind, Before: before, After: after}
}
