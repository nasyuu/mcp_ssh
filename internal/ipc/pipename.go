package ipc

import (
	"errors"
	"strings"
)

// pipeNamePrefix is the namespace Windows named pipes live in. A
// ServerOptions.Path may carry it or be a bare name; both resolve to the
// same pipe.
const pipeNamePrefix = `\\.\pipe\`

// pipeNameLabel opens the per-user segment of a pipe name so that two users
// running mssh on one machine never share a pipe.
const pipeNameLabel = "mssh-"

// errBadPipeName reports a ServerOptions.Path that cannot be mapped to a pipe
// name.
var errBadPipeName = errors.New("ipc: pipe name must be a non-empty name without backslashes")

// pipeNameFor maps the configured pipe name to the full pipe path on
// Windows: \\.\pipe\mssh-<sid>-<name>. An optional \\.\pipe\ prefix is
// stripped first and an already namespaced name is left alone, so a bare
// name, a full path and the server's reported address all resolve to the
// same pipe. The SID keeps the pipe private to one user; the ACL built by
// pipeSDDL enforces it.
func pipeNameFor(name, sid string) (string, error) {
	name = strings.TrimPrefix(name, pipeNamePrefix)
	name = strings.TrimPrefix(name, pipeNameLabel+sid+"-")
	if name == "" || strings.Contains(name, `\`) {
		return "", errBadPipeName
	}
	if !validPipeSID(sid) {
		return "", errors.New("ipc: invalid user SID for pipe name")
	}
	return pipeNamePrefix + pipeNameLabel + sid + "-" + name, nil
}

// pipeSDDL returns the security descriptor applied to every server pipe
// instance. It is a protected DACL granting full access to SYSTEM and to the
// current user only: no Administrators group, no Everyone, so other users
// can neither connect to the daemon's pipe nor squat the name.
func pipeSDDL(sid string) string {
	return "D:P(A;;GA;;;SY)(A;;GA;;;" + sid + ")"
}

// validPipeSID accepts the character set SIDs are made of, so a malformed
// sid cannot inject a stray ACE into the SDDL or a path separator into the
// pipe name.
func validPipeSID(sid string) bool {
	if sid == "" {
		return false
	}
	for _, r := range sid {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}
