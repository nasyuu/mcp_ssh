package shellparse

import (
	"regexp"
	"strconv"
	"strings"
)

// secretKeyWords are the words of argument names whose value is masked.
var secretKeyWords = map[string]bool{
	"password": true, "passwd": true, "pwd": true, "token": true, "secret": true, "key": true,
	"apikey": true, "credential": true, "credentials": true, "creds": true, "privatekey": true,
	"accesskey": true, "clientsecret": true, "passphrase": true,
}

// secretFlags take the secret as the following argument.
var secretFlags = map[string]bool{
	"-p": true, "--password": true, "--passwd": true, "--token": true, "--secret": true, "--key": true,
	"--api-key": true, "--apikey": true, "--passphrase": true, "--http-password": true,
	"--proxy-password": true, "--ftp-password": true, "--oauth-token": true,
}

// attachedPasswordFlags is the short option carrying an attached password.
var attachedPasswordFlags = map[string]bool{
	"mysql": true, "mysqldump": true, "mysqladmin": true, "mysqlimport": true, "mysqlshow": true,
	"mariadb": true, "mariadb-dump": true, "sshpass": true,
}

var (
	reJWT        = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}`)
	reKnownToken = regexp.MustCompile(`\b(?:sk|pk|ghp|gho|ghu|ghs|ghr|xox[baprs]|AKIA|ASIA|AIza)[A-Za-z0-9_\-]{12,}\b`)
	reLongHex    = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	rePEM        = regexp.MustCompile(`-----BEGIN [A-Z ]+-----`)
	reURLCreds   = regexp.MustCompile(`(://[^/\s:@]+:)([^@\s]+)@`)
)

// maskPlaceholder replaces every masked value.
const maskPlaceholder = "***"

// secretKeyName reports whether an argument name denotes a secret.
func secretKeyName(k string) bool {
	k = strings.TrimLeft(k, "-")
	k = strings.ToLower(k)
	start := 0
	for i := 0; i <= len(k); i++ {
		if i == len(k) || !isAlnum(k[i]) {
			if secretKeyWords[k[start:i]] {
				return true
			}
			start = i + 1
		}
	}
	return false
}

// isAlnum reports whether c is a lowercase ASCII letter or digit.
func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}

// maskPatterns masks values that look like credentials regardless of context.
func maskPatterns(s string) string {
	s = rePEM.ReplaceAllString(s, maskPlaceholder)
	s = reJWT.ReplaceAllString(s, maskPlaceholder)
	s = reKnownToken.ReplaceAllString(s, maskPlaceholder)
	s = reLongHex.ReplaceAllString(s, maskPlaceholder)
	s = reURLCreds.ReplaceAllString(s, "$1"+maskPlaceholder+"@")
	return s
}

// masker masks the arguments of one command.
type masker struct {
	name string
	prev string
}

func (m *masker) arg(tok string) string {
	cur := tok
	defer func() { m.prev = cur }()
	if tok == "" {
		return tok
	}
	userpass := m.name == "curl" || m.name == "wget"
	if secretFlags[strings.ToLower(cur)] || cur == "-u" && userpass {
		return tok
	}
	if m.prev == "-u" && userpass {
		if u, p, ok := strings.Cut(cur, ":"); ok && p != "" {
			return u + ":" + maskPlaceholder
		}
	}
	if m.prev != "" && secretFlags[strings.ToLower(m.prev)] {
		return maskPlaceholder
	}
	if attachedPasswordFlags[m.name] && strings.HasPrefix(cur, "-p") && len(cur) > 2 {
		return "-p" + maskPlaceholder
	}
	if userpass && strings.Contains(cur, ":") &&
		!strings.Contains(cur, "://") && !strings.HasPrefix(cur, "-") {
		if u, p, ok := strings.Cut(cur, ":"); ok && p != "" {
			return u + ":" + maskPlaceholder
		}
	}
	if k, v, ok := strings.Cut(cur, "="); ok && v != "" {
		if secretKeyName(k) {
			return k + "=" + maskPlaceholder
		}
	}
	if strings.HasPrefix(cur, "-") && secretKeyName(cur) {
		return cur
	}
	return maskPatterns(cur)
}

// maskText masks secrets in free text such as unparsed input.
func maskText(s string) string {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return maskPatterns(s)
	}
	m := &masker{}
	for i, f := range fields {
		fields[i] = m.arg(f)
	}
	return strings.Join(fields, " ")
}

// renderCommand renders one command for the summary with secrets masked.
func renderCommand(c *Command) string {
	parts := make([]string, 0, 8)
	for _, w := range c.Wrappers {
		parts = append(parts, maskPatterns(w))
	}
	m := &masker{name: c.Name}
	if c.Sudo != nil {
		parts = append(parts, "sudo")
		if c.Sudo.Edit {
			parts = append(parts, "-e")
		}
		if c.Sudo.User != "" {
			parts = append(parts, "-u", m.arg(c.Sudo.User))
		}
		if c.Sudo.Interactive {
			parts = append(parts, "-i")
		}
		if c.Sudo.NonInteractive {
			parts = append(parts, "-n")
		}
	}
	if c.Su != nil {
		parts = append(parts, "su")
		if c.Su.Login {
			parts = append(parts, "-")
		}
		if c.Su.User != "" {
			parts = append(parts, m.arg(c.Su.User))
		}
	}
	if c.Name != "" {
		parts = append(parts, m.arg(c.Name))
		for _, a := range c.Argv {
			parts = append(parts, m.arg(a))
		}
	}
	for _, r := range c.Redirects {
		parts = append(parts, renderRedirect(r))
	}
	return strings.Join(parts, " ")
}

// renderRedirect renders one redirection without the heredoc body.
func renderRedirect(r Redirect) string {
	sym := map[string]string{
		"in": "<", "out": ">", "append": ">>", "both": "<>", "fdin": "<&", "fdout": ">&",
		"heredoc": "<<", "herestring": "<<<",
	}[r.Op]
	var b strings.Builder
	if r.Fd != defaultFd(r.Op) && r.Fd >= 0 {
		b.WriteString(strconv.Itoa(r.Fd))
	}
	b.WriteString(sym)
	if r.Target != "" {
		if r.Op != "heredoc" && r.Op != "fdout" && r.Op != "fdin" {
			b.WriteByte(' ')
		}
		b.WriteString(r.Target)
	}
	return b.String()
}
