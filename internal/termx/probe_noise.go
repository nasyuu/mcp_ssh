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

// stripChildSetpgidNoise removes leading setpgid diagnostics from a strictly
// parsed probe response. Only leading complete matching lines are dropped;
// anything else is left untouched so protocol data is never rewritten.
func stripChildSetpgidNoise(out string) string {
	for {
		line, rest, ok := strings.Cut(out, "\n")
		if !ok {
			return out
		}
		if !childSetpgidNoise.MatchString(strings.TrimSuffix(line, "\r")) {
			return out
		}
		out = rest
	}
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
