// Package quickcmd implements parameter validation and rendering for
// parameterised quick commands and login-profile templates (Q44, Q53).
package quickcmd

import (
	"errors"
	"regexp"
	"strconv"
	"strings"

	"mssh/internal/config"
	"mssh/internal/errcode"
)

// HostExists reports whether a host parameter names a configured target.
// When nil, host parameters are only checked for syntax.
type HostExists func(name string) bool

// ResolveParams validates the supplied values against the parameter
// declarations, applies defaults and returns the effective values. Error
// messages never contain parameter values (they may be secret references).
func ResolveParams(defs []config.CommandParam, values map[string]string, hostExists HostExists) (map[string]string, error) {
	out := make(map[string]string, len(defs))
	declared := make(map[string]bool, len(defs))
	for _, p := range defs {
		declared[p.Name] = true
	}
	for name := range values {
		if !declared[name] {
			return nil, errcode.New(errcode.CodeInvalidArgument, "unknown parameter "+name)
		}
	}
	for _, d := range defs {
		v, ok := values[d.Name]
		if !ok || v == "" {
			if d.Default != "" {
				v = d.Default
				ok = true
			}
		}
		if !ok || v == "" {
			if d.Required {
				return nil, errcode.New(errcode.CodeInvalidArgument, "missing required parameter "+d.Name)
			}
			continue
		}
		typ := d.Type
		if typ == "" {
			typ = config.ParamString
		}
		if err := validateValue(d, typ, v, hostExists); err != nil {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "invalid parameter "+d.Name, err)
		}
		out[d.Name] = v
	}
	return out, nil
}

func validateValue(d config.CommandParam, typ, v string, hostExists HostExists) error {
	if strings.ContainsAny(v, "\x00") {
		return errors.New("value contains a NUL byte")
	}
	switch typ {
	case config.ParamInt:
		if _, err := strconv.ParseInt(v, 10, 64); err != nil {
			return errors.New("value must be an integer")
		}
	case config.ParamBool:
		switch strings.ToLower(v) {
		case "true", "false", "1", "0", "yes", "no":
		default:
			return errors.New("value must be a boolean")
		}
	case config.ParamEnum:
		found := false
		for _, a := range d.Allowed {
			if a == v {
				found = true
				break
			}
		}
		if !found {
			return errors.New("value is not one of the allowed values")
		}
	case config.ParamPath:
		if strings.ContainsAny(v, "\r\n") {
			return errors.New("path must be a single line")
		}
	case config.ParamHost:
		if strings.ContainsAny(v, " \t\r\n") {
			return errors.New("host must not contain whitespace")
		}
		if hostExists != nil && !hostExists(v) {
			return errors.New("host is not a configured target")
		}
	case config.ParamSecret:
		if !referenceName.MatchString(v) {
			return errors.New("value must be a credential reference name, not a secret")
		}
	case config.ParamString:
		if strings.ContainsAny(v, "\r\n") {
			return errors.New("value must be a single line")
		}
	default:
		return errors.New("unsupported parameter type")
	}
	if d.Pattern != "" {
		re, err := regexp.Compile(d.Pattern)
		if err != nil {
			return errors.New("parameter pattern is invalid")
		}
		if !re.MatchString(v) {
			return errors.New("value does not match the required pattern")
		}
	}
	return nil
}

var (
	placeholder   = regexp.MustCompile(`\{\{\s*([A-Za-z0-9_.-]+)\s*\}\}`)
	referenceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// RenderCommand substitutes parameters into a shell command template. Every
// value is shell-quoted; secret parameters are rejected because shell
// commands must never carry secrets (Q44).
func RenderCommand(cmd config.QuickCommand, values map[string]string, hostExists HostExists) (string, error) {
	resolved, err := ResolveParams(cmd.Params, values, hostExists)
	if err != nil {
		return "", err
	}
	types := map[string]string{}
	for _, p := range cmd.Params {
		types[p.Name] = p.Type
	}
	var missing string
	out := placeholder.ReplaceAllStringFunc(cmd.Command, func(m string) string {
		name := placeholder.FindStringSubmatch(m)[1]
		v, ok := resolved[name]
		if !ok {
			if missing == "" {
				missing = name
			}
			return m
		}
		if types[name] == config.ParamSecret {
			missing = "__secret__:" + name
			return m
		}
		return ShellQuote(v)
	})
	if missing != "" {
		if strings.HasPrefix(missing, "__secret__:") {
			return "", errcode.New(errcode.CodeInvalidArgument, "secret parameters cannot be interpolated into shell commands; use a login template")
		}
		return "", errcode.New(errcode.CodeInvalidArgument, "command template references unknown parameter "+missing)
	}
	return out, nil
}

// ShellQuote single-quotes a value for a POSIX shell.
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// InstantiateProfile renders parameter placeholders in a login profile
// template (Q44). Secret parameters are credential references: in a
// Credential field they expand to the credential name, in Send they expand
// to "${credential:<name>}" so the login engine resolves them under policy;
// they are rejected in every other field. Plain parameters must not contain
// "${" so they cannot smuggle credential references.
func InstantiateProfile(template config.LoginProfile, defs []config.CommandParam, values map[string]string, hostExists HostExists) (config.LoginProfile, error) {
	resolved, err := ResolveParams(defs, values, hostExists)
	if err != nil {
		return config.LoginProfile{}, err
	}
	types := map[string]string{}
	for _, p := range defs {
		types[p.Name] = p.Type
	}
	var firstErr error
	sub := func(field, text string, allowSecret bool) string {
		return placeholder.ReplaceAllStringFunc(text, func(m string) string {
			name := placeholder.FindStringSubmatch(m)[1]
			v, ok := resolved[name]
			if !ok {
				if firstErr == nil {
					firstErr = errcode.New(errcode.CodeInvalidArgument, "login template references unknown parameter "+name)
				}
				return m
			}
			if types[name] == config.ParamSecret {
				if !allowSecret {
					if firstErr == nil {
						firstErr = errcode.New(errcode.CodeInvalidArgument, "secret parameter "+name+" is not allowed in field "+field)
					}
					return m
				}
				if field == "send" {
					return "${credential:" + v + "}"
				}
				return v
			}
			if strings.Contains(v, "${") {
				if firstErr == nil {
					firstErr = errcode.New(errcode.CodeInvalidArgument, "parameter "+name+" must not contain credential references")
				}
				return m
			}
			return v
		})
	}
	out := config.LoginProfile{Name: template.Name}
	for _, s := range template.Init {
		out.Init = append(out.Init, sub("init", s, false))
	}
	for _, s := range template.FailOn {
		out.FailOn = append(out.FailOn, sub("fail_on", s, false))
	}
	for _, st := range template.Steps {
		ns := st
		ns.User = sub("user", st.User, false)
		ns.Host = sub("host", st.Host, false)
		ns.Expect = sub("expect", st.Expect, false)
		ns.Profile = sub("profile", st.Profile, false)
		if st.Credential != "" {
			ns.Credential = sub("credential", st.Credential, true)
		}
		if st.Send != "" {
			ns.Send = sub("send", st.Send, true)
		}
		ns.Branches = nil
		for _, b := range st.Branches {
			nb := b
			nb.Match = sub("branch.match", b.Match, false)
			nb.Fail = sub("branch.fail", b.Fail, false)
			if b.Credential != "" {
				nb.Credential = sub("branch.credential", b.Credential, true)
			}
			if b.Send != "" {
				nb.Send = sub("send", b.Send, true)
			}
			ns.Branches = append(ns.Branches, nb)
		}
		out.Steps = append(out.Steps, ns)
	}
	if firstErr != nil {
		return config.LoginProfile{}, firstErr
	}
	return out, nil
}

// TargetAllowed checks a quick command's target constraints: when the command
// declares allowed hosts and/or groups, the resolved host must match one of
// them.
func TargetAllowed(cmd config.QuickCommand, host string, groups []string) error {
	if len(cmd.Targets) == 0 && len(cmd.Groups) == 0 {
		return nil
	}
	for _, t := range cmd.Targets {
		if t == host {
			return nil
		}
	}
	for _, g := range cmd.Groups {
		for _, hg := range groups {
			if hg == g {
				return nil
			}
		}
	}
	return errcode.New(errcode.CodePermissionDenied, "quick command "+cmd.Name+" is not allowed on target "+host)
}
