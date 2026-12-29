package shellparse

import "strings"

// maxUnwrapDepth bounds how many wrapper commands (sudo, env, timeout, ...)
// are peeled off one command line.
const maxUnwrapDepth = 8

// nestedCmd is shell text embedded in an argument (bash -c, eval, trap, su -c).
type nestedCmd struct {
	lang  string // "" for plain shell text, otherwise the interpreter name
	src   string
	inert bool // defined but not executed now (an alias body)
}

// unwrapped is a simple command after prefix wrappers and assignments are
// peeled off.
type unwrapped struct {
	name     string
	argv     []string
	wrappers []string // rendered prefixes in order, e.g. "timeout 5", "env FOO=1"
	env      []string // NAME=value prefixes given to the command
	assign   []string // shell-level NAME=value prefixes (FOO=1 cmd, sudo FOO=1 cmd)
	sudo     *Sudo
	sudoAt   int // index of the first word after sudo's own options
	su       *Su
	inner    []nestedCmd
}

var shellNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "ksh93": true,
	"mksh": true, "ash": true, "csh": true, "tcsh": true, "fish": true,
}

// unwrap peels leading assignments and wrapper commands. It never resolves
// expansions: a wrapper word that uses one stops the unwrapping.
func unwrap(ws []wordInfo) *unwrapped {
	u := unwrapInner(ws)
	if u.sudo != nil && u.sudo.Args == nil {
		args := ws[u.sudoAt:]
		for len(args) > 0 && isAssignment(args[0].text) {
			args = args[1:]
		}
		u.sudo.Args = texts(args)
	}
	return u
}

func unwrapInner(ws []wordInfo) *unwrapped {
	u := &unwrapped{}
	i := takeAssignments(ws, 0, u)
	for depth := 0; i < len(ws) && depth < maxUnwrapDepth && !ws[i].expansion; depth++ {
		name := ws[i].text
		switch {
		case name == "sudo" || name == "sudoedit":
			i = takeSudo(ws, i, u)
			u.sudoAt = i
		case name == "su":
			i = takeSu(ws, i, u)
		case name == "env":
			i = takeEnv(ws, i, u)
			if i >= len(ws) || ws[i].expansion {
				// bare env prints the environment
				u.name = name
				u.argv = texts(ws[i:])
				return u
			}
		case name == "nice":
			i = takeNice(ws, i, u)
		case name == "timeout":
			i = takeTimeout(ws, i, u)
		case name == "flock":
			i = takeFlock(ws, i, u)
		case name == "taskset":
			i = takeTaskset(ws, i, u)
		case name == "ionice":
			i = takeIonice(ws, i, u)
		case name == "command":
			u.wrappers = append(u.wrappers, name)
			i++
			for i < len(ws) && !ws[i].expansion &&
				(ws[i].text == "-p" || ws[i].text == "-v" || ws[i].text == "-V" || ws[i].text == "--") {
				i++
			}
			if i >= len(ws) {
				u.name = name
				return u
			}
		case name == "exec" || name == "builtin" || name == "nohup" || name == "setsid":
			u.wrappers = append(u.wrappers, name)
			i++
		case name == "busybox" && i+1 < len(ws) && !ws[i+1].expansion && shellNames[ws[i+1].text]:
			u.wrappers = append(u.wrappers, name)
			i++
		case shellNames[name]:
			inner, next := takeShell(ws, i)
			if inner.src == "" {
				// The shell runs a script or reads stdin: it stays the command.
				u.name = name
				u.argv = texts(ws[next:])
				return u
			}
			// "sh -c text" is the shell running text: the shell stays the
			// command and the text is analysed as nested.
			u.inner = append(u.inner, inner)
			u.name = name
			u.argv = texts(ws[i+1 : next])
			if next < len(ws) {
				u.argv = append(u.argv, texts(ws[next:])...)
			}
			return u
		case name == "eval":
			u.wrappers = append(u.wrappers, name)
			i++
			u.inner = append(u.inner, nestedCmd{src: strings.Join(texts(ws[i:]), " ")})
			u.name = name
			u.argv = texts(ws[i:])
			return u
		case name == "trap":
			u.wrappers = append(u.wrappers, name)
			i++
			if i < len(ws) && !ws[i].expansion && !strings.HasPrefix(ws[i].text, "-") {
				u.inner = append(u.inner, nestedCmd{src: ws[i].text})
			}
			u.name = name
			u.argv = texts(ws[i:])
			return u
		case name == "alias":
			u.wrappers = append(u.wrappers, name)
			i++
			for _, w := range ws[i:] {
				if k := strings.IndexByte(w.text, '='); k > 0 {
					u.inner = append(u.inner, nestedCmd{src: w.text[k+1:], inert: true})
				}
			}
			u.name = name
			u.argv = texts(ws[i:])
			return u
		default:
			u.name = name
			u.argv = texts(ws[i+1:])
			return u
		}
		i = takeAssignments(ws, i, u)
	}
	if i < len(ws) {
		u.name = ws[i].text
		u.argv = texts(ws[i+1:])
	}
	return u
}

func texts(ws []wordInfo) []string {
	out := make([]string, 0, len(ws))
	for _, w := range ws {
		out = append(out, w.text)
	}
	return out
}

func isAssignment(s string) bool {
	if s == "" || !isNameStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '=':
			return true
		case !isNameChar(c):
			return false
		}
	}
	return false
}

// isNameStart reports whether c may start a shell variable name.
func isNameStart(c byte) bool {
	return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// isNameChar reports whether c may continue a shell variable name.
func isNameChar(c byte) bool {
	return isNameStart(c) || c >= '0' && c <= '9'
}

func takeAssignments(ws []wordInfo, i int, u *unwrapped) int {
	for i < len(ws) && !ws[i].expansion && isAssignment(ws[i].text) {
		u.assign = append(u.assign, ws[i].text)
		i++
	}
	return i
}

func splitLong(t string) (name, val string, hasVal bool) {
	t = strings.TrimPrefix(t, "--")
	if k := strings.IndexByte(t, '='); k >= 0 {
		return t[:k], t[k+1:], true
	}
	return t, "", false
}

// longValue consumes the value word of a long option when it is separate.
func longValue(ws []wordInfo, j int, hasVal bool) int {
	if !hasVal && j+1 < len(ws) && !ws[j+1].expansion {
		return j + 1
	}
	return j
}

// shortValue returns the value of the short option at body[k]: the rest of the
// cluster, or the next word (j is advanced to that word).
func shortValue(ws []wordInfo, j, k int, body string) (int, string) {
	if rest := body[k+1:]; rest != "" {
		return j, rest
	}
	if j+1 < len(ws) && !ws[j+1].expansion {
		return j + 1, ws[j+1].text
	}
	return j, ""
}

func takeSudo(ws []wordInfo, i int, u *unwrapped) int {
	s := &Sudo{}
	if ws[i].text == "sudoedit" {
		s.Edit = true
	}
	u.sudo = s
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		if isAssignment(t) {
			u.assign = append(u.assign, t)
			j++
			continue
		}
		if strings.HasPrefix(t, "--") {
			name, val, hasVal := splitLong(t)
			switch name {
			case "login", "shell":
				s.Interactive = true
			case "non-interactive":
				s.NonInteractive = true
			case "edit":
				s.Edit = true
			case "user", "group", "close-from", "chdir", "prompt", "command-timeout", "role",
				"type", "other-user", "host", "chroot", "askpass-type":
				j = longValue(ws, j, hasVal)
				if name == "user" {
					s.User = val
					if !hasVal && j < len(ws) {
						s.User = ws[j].text
					}
				}
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			c := body[k]
			switch {
			case strings.IndexByte("ugCDpTrtUhRA", c) >= 0:
				next, val := shortValue(ws, j, k, body)
				j = next
				if c == 'u' {
					s.User = val
				}
				j++
				continue Options
			case c == 'i' || c == 's':
				s.Interactive = true
			case c == 'n':
				s.NonInteractive = true
			case c == 'e':
				s.Edit = true
			}
		}
		j++
	}
	return j
}

func takeSu(ws []wordInfo, i int, u *unwrapped) int {
	s := &Su{}
	u.su = s
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			if s.User != "" {
				break
			}
			s.User = t
			j++
			continue
		}
		if t == "-" {
			s.Login = true
			j++
			continue
		}
		if strings.HasPrefix(t, "--") {
			name, val, hasVal := splitLong(t)
			switch name {
			case "login":
				s.Login = true
			case "command", "session-command":
				j = longValue(ws, j, hasVal)
				if val == "" && j < len(ws) && !ws[j].expansion {
					val = ws[j].text
				}
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
				}
			case "shell", "group", "supp-group", "whitelist-environment":
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			switch body[k] {
			case 'l':
				s.Login = true
			case 'c':
				next, val := shortValue(ws, j, k, body)
				j = next
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
				}
				j++
				continue Options
			case 's', 'g', 'G', 'w':
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			case 'm', 'p', 'P', 'f', 'q':
				// flags without values
			}
		}
		j++
	}
	return j
}

func takeEnv(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		if strings.HasPrefix(t, "--") {
			name, val, hasVal := splitLong(t)
			switch name {
			case "unset", "chdir":
				j = longValue(ws, j, hasVal)
			case "split-string":
				j = longValue(ws, j, hasVal)
				if val == "" && j < len(ws) && !ws[j].expansion {
					val = ws[j].text
				}
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
				}
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			switch c := body[k]; c {
			case 'u', 'C':
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			case 'S':
				next, val := shortValue(ws, j, k, body)
				j = next
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
				}
				j++
				continue Options
			}
		}
		j++
	}
	return takeEnvTail(ws, j, u)
}

// takeEnv peels env options; assignments after env belong to the child
// process, not to the shell.
func takeEnvTail(ws []wordInfo, j int, u *unwrapped) int {
	for j < len(ws) && !ws[j].expansion && isAssignment(ws[j].text) {
		u.env = append(u.env, ws[j].text)
		j++
	}
	return j
}

func takeNice(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
	for j < len(ws) && !ws[j].expansion && strings.HasPrefix(ws[j].text, "-") && ws[j].text != "--" {
		if strings.HasPrefix(ws[j].text, "--adjustment=") {
			j++
			continue
		}
		if k := strings.IndexByte(ws[j].text[1:], 'n'); k >= 0 && !strings.HasPrefix(ws[j].text, "--") {
			next, _ := shortValue(ws, j, k, ws[j].text[1:])
			j = next + 1
			continue
		}
		j++
	}
	j = takeEnvTail(ws, j, u)
	return j
}

func takeTimeout(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		if strings.HasPrefix(t, "--") {
			name, _, hasVal := splitLong(t)
			if name == "signal" || name == "kill-after" {
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			if body[k] == 's' || body[k] == 'k' {
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			}
		}
		j++
	}
	// The first positional word is the duration.
	if j < len(ws) && !ws[j].expansion && !isAssignment(ws[j].text) {
		j++
	}
	return takeAssignments(ws, j, u)
}

func takeFlock(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
	inner := false
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		if strings.HasPrefix(t, "--") {
			name, val, hasVal := splitLong(t)
			switch name {
			case "command":
				j = longValue(ws, j, hasVal)
				if val == "" && j < len(ws) && !ws[j].expansion {
					val = ws[j].text
				}
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
					inner = true
				}
			case "timeout", "conflict-exit-code":
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			switch c := body[k]; c {
			case 'c':
				next, val := shortValue(ws, j, k, body)
				j = next
				if val != "" {
					u.inner = append(u.inner, nestedCmd{src: val})
					inner = true
				}
				j++
				continue Options
			case 'w', 'E':
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			}
		}
		j++
	}
	// The lock file is the first positional word unless -c supplied the command.
	if !inner && j < len(ws) && !ws[j].expansion && !isAssignment(ws[j].text) {
		j++
	}
	return takeAssignments(ws, j, u)
}

func takeTaskset(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if !strings.HasPrefix(t, "-") {
			break
		}
		if t == "--" {
			j++
			break
		}
		if strings.HasPrefix(t, "--") {
			name, _, hasVal := splitLong(t)
			if name == "pid" {
				break
			}
			if name == "cpu-list" {
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		if strings.ContainsRune(t[1:], 'p') {
			break
		}
		j++
	}
	return j
}

func takeIonice(ws []wordInfo, i int, u *unwrapped) int {
	u.wrappers = append(u.wrappers, ws[i].text)
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if !strings.HasPrefix(t, "-") {
			break
		}
		body := t[1:]
		if strings.HasPrefix(t, "--") {
			name, _, hasVal := splitLong(t)
			if name == "class" || name == "class-data" {
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		for k := 0; k < len(body); k++ {
			switch body[k] {
			case 'c', 'n':
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			case 'p':
				break Options
			}
		}
		j++
	}
	return j
}

func takeShell(ws []wordInfo, i int) (nestedCmd, int) {
	j := i + 1
Options:
	for j < len(ws) && !ws[j].expansion {
		t := ws[j].text
		if t == "--" {
			j++
			break
		}
		if !strings.HasPrefix(t, "-") {
			break
		}
		if strings.HasPrefix(t, "--") {
			name, _, hasVal := splitLong(t)
			switch name {
			case "rcfile", "init-file":
				// Only these long options take a separate value word.
				// The boolean --noprofile/--norc/--posix flags must not
				// swallow the following -c flag or script path.
				j = longValue(ws, j, hasVal)
			}
			j++
			continue
		}
		body := t[1:]
		for k := 0; k < len(body); k++ {
			switch c := body[k]; c {
			case 'c':
				j, val := shortValue(ws, j, k, body)
				j++
				return nestedCmd{lang: ws[i].text, src: val}, j
			case 'o', 'O':
				j, _ = shortValue(ws, j, k, body)
				j++
				continue Options
			}
		}
		j++
	}
	return nestedCmd{}, j
}
