package termx

import (
	"regexp"
	"strings"
)

// childSetpgidNoise matches the cosmetic job-control diagnostic bash (notably
// the system bash 3.2 on macOS) can print when its fork-time setpgid races
// with the parent's. The child prints it before exec or redirection, so it
// lands in front of the probe's real output even though the final process
// group is correct.
var childSetpgidNoise = regexp.MustCompile(`^[^\s:]+: child setpgid \([0-9]+ to [0-9]+\): Operation not permitted$`)

// stripChildSetpgidNoise removes setpgid diagnostic lines from a command
// response. The child prints the diagnostic whenever bash forks a job under
// job control, so it may lead the response or sit between output lines.
// Only exact, complete matching lines are dropped; anything else is left
// untouched so command data is never rewritten.
func stripChildSetpgidNoise(out string) string {
	if !strings.Contains(out, "child setpgid (") {
		return out
	}
	var b strings.Builder
	b.Grow(len(out))
	changed := false
	rest := out
	for len(rest) > 0 {
		line, tail, ok := strings.Cut(rest, "\n")
		if !ok {
			// Keep a final unterminated line as-is.
			b.WriteString(rest)
			break
		}
		if childSetpgidNoise.MatchString(strings.TrimSuffix(line, "\r")) {
			changed = true
			rest = tail
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
		rest = tail
	}
	if !changed {
		return out
	}
	return b.String()
}

// stripChildSetpgidNoiseLines removes every complete setpgid diagnostic line
// from a strictly parsed probe response. A compound identity probe runs more
// than one child command, so the diagnostic can appear between real output
// lines as well as in front of them.
func stripChildSetpgidNoiseLines(out string) string {
	var b strings.Builder
	for {
		line, rest, ok := strings.Cut(out, "\n")
		if !ok {
			b.WriteString(out)
			return b.String()
		}
		if !childSetpgidNoise.MatchString(strings.TrimSuffix(line, "\r")) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		out = rest
	}
}
