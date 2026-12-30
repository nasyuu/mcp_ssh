// Package policy decides whether a client may perform an action
// (Q123–Q128, Q139, Q143). Decisions combine the operating mode's
// baseline with the configured ALLOW/ASK/DENY rules: DENY wins, ASK
// converts ALLOW, and anything unmatched falls back to the mode
// baseline. Remote text is never treated as a human instruction.
package policy

import (
	"fmt"
	"path"
	"path/filepath"
	"strings"
	"time"

	"mssh/internal/config"
)

// Effect is the outcome of a decision.
type Effect string

// Effects of a decision, most to least permissive.
const (
	Allow Effect = "allow"
	Ask   Effect = "ask"
	Deny  Effect = "deny"
)

// ShellLevel is the kind of shell access requested (Q126).
type ShellLevel string

// Shell access levels.
const (
	L1 ShellLevel = "L1" // structured tools only
	L2 ShellLevel = "L2" // parameterised templates
	L3 ShellLevel = "L3" // general shell
)

// Privilege marks escalation requests that need separate authorisation (Q128).
type Privilege string

// Privilege levels requested in addition to the action.
const (
	NoPrivilege   Privilege = ""
	PrivilegeSu   Privilege = "su"
	PrivilegeSudo Privilege = "sudo"
	PrivilegeRoot Privilege = "root"
)

// Action vocabulary: domain.verb. Each action has a baseline per mode.
const (
	ActionHostRead        = "host.read"
	ActionHostWrite       = "host.write"
	ActionHostDelete      = "host.delete"
	ActionSessionOpen     = "session.open"
	ActionSessionObserve  = "session.observe"
	ActionSessionWrite    = "session.write"
	ActionSessionTakeover = "session.takeover"
	ActionTaskExec        = "task.exec"
	ActionFileRead        = "file.read"
	ActionFileWrite       = "file.write"
	ActionFileDelete      = "file.delete"
	ActionFileTransfer    = "file.transfer"
	// ActionDirectTransfer authorises a host-to-host copy that bypasses the
	// daemon relay (Q89). It is separate from file.transfer so the baseline can
	// require an independent approval for each endpoint.
	ActionDirectTransfer       = "file.direct_transfer"
	ActionServiceRead          = "service.read"
	ActionServiceRestart       = "service.restart"
	ActionDeploy               = "deploy.run"
	ActionSystemChange         = "system.change"
	ActionLogRead              = "log.read"
	ActionCaptureExport        = "capture.export"
	ActionContainerExec        = "container.exec"
	ActionContainerRead        = "container.read"
	ActionContainerWrite       = "container.write"
	ActionContainerNativeRead  = "container_native.read"
	ActionContainerNativeWrite = "container_native.write"
	ActionContainerPrivileged  = "container.privileged"
	ActionImageRead            = "image.read"
	ActionImageWrite           = "image.write"
	ActionComposeRead          = "compose.read"
	ActionComposeWrite         = "compose.write"
	ActionK8sRead              = "k8s.read"
	ActionK8sWrite             = "k8s.write"
	ActionK8sExec              = "k8s.exec"
	ActionTunnelOpen           = "tunnel.open"
	ActionTunnelRemote         = "tunnel.remote"
	ActionTunnelSOCKS5         = "tunnel.socks5"
	ActionPlanExecute          = "plan.execute"
	ActionWorkflowRun          = "workflow.run"
	ActionCommandRun           = "command.run"
	ActionPrivilegeSu          = "privilege.su"
	ActionPrivilegeSudo        = "privilege.sudo"
	ActionPrivilegeRoot        = "privilege.root"
	ActionApprovalDecide       = "approval.decide"
	ActionTrustManage          = "trust.manage"
	ActionClientManage         = "client.manage"
	ActionCredentialManage     = "credential.manage"
	ActionPolicyManage         = "policy.manage"
	ActionAuditExport          = "audit.export"
	ActionAuditQuery           = "audit.query"
)

// Actions lists every known action.
var Actions = []string{
	ActionHostRead, ActionHostWrite, ActionHostDelete,
	ActionSessionOpen, ActionSessionObserve, ActionSessionWrite, ActionSessionTakeover,
	ActionTaskExec, ActionFileRead, ActionFileWrite, ActionFileDelete, ActionFileTransfer, ActionDirectTransfer,
	ActionServiceRead, ActionServiceRestart, ActionDeploy, ActionSystemChange,
	ActionLogRead, ActionCaptureExport, ActionContainerExec,
	ActionContainerRead, ActionContainerWrite,
	ActionContainerNativeRead, ActionContainerNativeWrite, ActionContainerPrivileged,
	ActionImageRead, ActionImageWrite, ActionComposeRead, ActionComposeWrite,
	ActionK8sRead, ActionK8sWrite, ActionK8sExec,
	ActionTunnelOpen, ActionTunnelRemote, ActionTunnelSOCKS5, ActionPlanExecute, ActionWorkflowRun, ActionCommandRun,
	ActionPrivilegeSu, ActionPrivilegeSudo, ActionPrivilegeRoot,
	ActionApprovalDecide, ActionTrustManage, ActionClientManage, ActionCredentialManage, ActionPolicyManage, ActionAuditExport, ActionAuditQuery,
}

// humanOnly actions may only be requested by a verified person (Q143).
var humanOnly = map[string]bool{
	ActionApprovalDecide: true, ActionTrustManage: true, ActionClientManage: true,
	ActionCredentialManage: true, ActionPolicyManage: true, ActionAuditExport: true,
}

// baseline is the per-mode matrix from docs/architecture/security-model.md.
// A missing entry means deny.
type baseline map[config.Mode]Effect

// asksFor is the baseline for actions that need a human approval in
// debug and operations mode and are refused elsewhere.
func asksFor() baseline {
	return baseline{config.ModeDebug: Ask, config.ModeOperations: Ask}
}

var baselines = map[string]baseline{
	// Structured queries are read-only in every mode (custom needs rules).
	ActionHostRead:       allAllow(),
	ActionFileRead:       allAllow(),
	ActionLogRead:        allAllow(),
	ActionServiceRead:    allAllow(),
	ActionK8sRead:        allAllow(),
	ActionContainerRead:  allAllow(),
	ActionContainerWrite: modeMap(config.ModeDebug, Ask, config.ModeOperations, Allow),
	// The native engine API is an independent capability (Q100, Q140): it
	// has no baseline allow in any mode and requires an explicit rule.
	ActionContainerNativeRead:  {},
	ActionContainerNativeWrite: {},
	ActionImageRead:            allAllow(),
	ActionImageWrite:           asksFor(),
	ActionComposeRead:          allAllow(),
	ActionComposeWrite:         modeMap(config.ModeDebug, Ask, config.ModeOperations, Allow),
	// ActionContainerPrivileged has no baseline rule: privileged containers,
	// sensitive host mounts and secret-like environment variables are denied
	// unless an explicit policy grants container.privileged (Q140).
	ActionContainerPrivileged: {},
	ActionSessionObserve:      allAllow(),
	ActionSessionOpen:         allAllow(),
	ActionTaskExec:            allAllow(), // structured level-1 execution; L2/L3 handled separately
	ActionFileTransfer:        modeMap(config.ModeDebug, Allow, config.ModeOperations, Allow),
	ActionDirectTransfer:      asksFor(),
	ActionSessionWrite:        modeMap(config.ModeDebug, Allow, config.ModeOperations, Allow),
	ActionFileWrite:           modeMap(config.ModeDebug, Allow, config.ModeOperations, Allow),
	ActionServiceRestart:      modeMap(config.ModeDebug, Ask, config.ModeOperations, Allow),
	ActionContainerExec:       modeMap(config.ModeDebug, Ask, config.ModeOperations, Allow),
	ActionCaptureExport:       modeMap(config.ModeDebug, Allow, config.ModeOperations, Allow),
	ActionFileDelete:          modeMap(config.ModeDebug, Ask),
	// Host write has no baseline grant: it is denied in every mode unless an
	// explicit policy rule allows it (Q10). The empty baseline keeps the
	// action known to the rule evaluator without widening the default.
	ActionHostWrite:        {},
	ActionHostDelete:       modeMap(config.ModeDebug, Ask),
	ActionDeploy:           asksFor(),
	ActionSystemChange:     modeMap(config.ModeDebug, Deny, config.ModeOperations, Ask),
	ActionK8sWrite:         asksFor(),
	ActionK8sExec:          modeMap(config.ModeDebug, Ask, config.ModeOperations, Allow),
	ActionTunnelOpen:       asksFor(),
	ActionTunnelRemote:     asksFor(),
	ActionTunnelSOCKS5:     asksFor(),
	ActionPlanExecute:      asksFor(),
	ActionWorkflowRun:      asksFor(),
	ActionCommandRun:       asksFor(),
	ActionSessionTakeover:  asksFor(),
	ActionPrivilegeSu:      asksFor(),
	ActionPrivilegeSudo:    asksFor(),
	ActionPrivilegeRoot:    asksFor(),
	ActionApprovalDecide:   asksFor(),
	ActionTrustManage:      asksFor(),
	ActionClientManage:     asksFor(),
	ActionCredentialManage: modeMap(config.ModeDebug, Allow, config.ModeOperations, Allow),
	ActionPolicyManage:     asksFor(),
	ActionAuditExport:      asksFor(),
	ActionAuditQuery:       allAllow(),
}

// all grants e in every mode except custom, where only explicit rules apply.
// allAllow grants the action in every predefined mode (custom needs a rule).
func allAllow() baseline {
	return baseline{config.ModeReadonly: Allow, config.ModeDebug: Allow, config.ModeOperations: Allow, config.ModeAutomation: Allow}
}

// modeMap builds a baseline that denies readonly/automation/custom and uses
// the per-mode entries given (defaults to deny).
func modeMap(pairs ...any) baseline {
	b := baseline{}
	for i := 0; i+1 < len(pairs); i += 2 {
		b[pairs[i].(config.Mode)] = pairs[i+1].(Effect)
	}
	return b
}

// ClientInfo describes the requester.
type ClientInfo struct {
	ID    string // authenticated registration, distinct from the display name
	Kind  string // mcp | cli | tui | repl | daemon
	Name  string
	Human bool // a verified human is operating this client (Q143)
}

// Principal identifies an authenticated caller or a local in-process client.
func (c ClientInfo) Principal() string {
	if c.ID != "" {
		return c.ID
	}
	return c.Name
}

// HostInfo describes the target as resolved by the daemon (not as claimed).
type HostInfo struct {
	Name    string
	Groups  []string
	Address string
}

// Request is one authorisation question.
type Request struct {
	Action     string
	Shell      ShellLevel // for task.exec / session.write
	Privilege  Privilege  // escalation marker
	Client     ClientInfo
	Host       HostInfo
	Identity   string // remote user the action would run as
	Credential string // credential reference used
	Resource   string // file path, service unit, ...
	// UntrustedInput marks requests derived from remote text; they can
	// never approve, trust or release credentials (Q139).
	UntrustedInput bool
	// HighRisk marks requests whose command analysis found a critical risk
	// (for example recursive deletion of system directories). Such
	// requests are never allowed unconditionally: the best outcome is an
	// approvable ASK (Q127).
	HighRisk bool
}

// Decision is the answer with its reasons.
type Decision struct {
	Effect     Effect
	Reason     string
	Policy     string // rule that decided, "" for the mode baseline
	Mode       config.Mode
	Approvable bool // a human could approve this action in the current mode
}

// Engine evaluates requests against the configuration.
type Engine struct {
	cfg   config.Config
	rules []compiledRule
	now   func() time.Time
}

type compiledRule struct {
	name   string
	effect Effect
	match  config.Match
	shell  ShellLevel
}

// NewEngine compiles the configured policies. Unknown actions or invalid
// effects are configuration errors.
func NewEngine(cfg config.Config) (*Engine, error) {
	e := &Engine{cfg: cfg, now: time.Now}
	known := map[string]bool{}
	for _, a := range Actions {
		known[a] = true
	}
	for _, p := range cfg.Policies {
		switch Effect(p.Effect) {
		case Allow, Ask, Deny:
		default:
			return nil, fmt.Errorf("policy %q: unknown effect %q", p.Name, p.Effect)
		}
		for _, a := range p.Match.Actions {
			if !known[a] && !strings.HasSuffix(a, "*") {
				return nil, fmt.Errorf("policy %q: unknown action %q", p.Name, a)
			}
		}
		e.rules = append(e.rules, compiledRule{name: p.Name, effect: Effect(p.Effect), match: p.Match, shell: ShellLevel(p.Shell)})
	}
	return e, nil
}

// SetClock overrides the clock (tests).
func (e *Engine) SetClock(now func() time.Time) { e.now = now }

// Decide evaluates a request.
func (e *Engine) Decide(req Request) Decision {
	return e.requireApprovalForHighRisk(req, e.decide(req))
}

func (e *Engine) decide(req Request) Decision {
	d := Decision{Mode: e.cfg.Mode}
	base := baselines[req.Action]
	if base == nil {
		d.Effect, d.Reason = Deny, fmt.Sprintf("unknown action %q", req.Action)
		return d
	}
	baseEffect := base[e.cfg.Mode]
	if baseEffect == "" {
		baseEffect = Deny
	}
	d.Approvable = base[config.ModeDebug] == Ask || base[config.ModeOperations] == Ask

	// Remote text never approves, trusts or releases (Q139); management
	// actions need a verified human (Q143).
	if humanOnly[req.Action] {
		switch {
		case req.UntrustedInput:
			d.Effect, d.Reason = Deny, "remote text cannot authorise "+req.Action
			return d
		case !req.Client.Human:
			d.Effect, d.Reason = Deny, req.Action+" requires a verified human operator"
			return d
		}
	}

	// Shell level (Q126): readonly issues no shell; L3 needs approval in debug.
	// Enforce the configured security.allow_shell ceiling before mode rules.
	if req.Action == ActionTaskExec || req.Action == ActionSessionWrite {
		if req.Shell != "" && e.cfg.Security.AllowShell != "" && shellRank(req.Shell) > shellRank(ShellLevel(e.cfg.Security.AllowShell)) {
			d.Effect, d.Reason = Deny, fmt.Sprintf("shell level %s exceeds security.allow_shell (%s)", req.Shell, e.cfg.Security.AllowShell)
			return d
		}
		lvl := shellPolicy(e.cfg.Mode, req.Shell)
		if lvl == Deny {
			d.Effect, d.Reason = Deny, fmt.Sprintf("shell level %s is not available in %s mode", req.Shell, e.cfg.Mode)
			return d
		}
		if lvl == Ask && baseEffect == Allow {
			baseEffect = Ask
		}
	}
	// Escalation is a separate authorisation (Q128).
	privilegeAsk := false
	switch req.Privilege {
	case PrivilegeSu, PrivilegeSudo:
		switch e.cfg.Mode {
		case config.ModeDebug, config.ModeOperations:
			baseEffect, d.Approvable, privilegeAsk = Ask, true, true
		default:
			d.Effect, d.Reason = Deny, string(req.Privilege)+" is not available in "+string(e.cfg.Mode)+" mode"
			return d
		}
	case PrivilegeRoot:
		switch e.cfg.Mode {
		case config.ModeDebug, config.ModeOperations:
			baseEffect, d.Approvable, privilegeAsk = Ask, true, true
		case config.ModeAutomation:
			d.Effect, d.Reason = Deny, "root shell requires a human-approved rule"
			return d
		default:
			d.Effect, d.Reason = Deny, "root shell is not available in "+string(e.cfg.Mode)+" mode"
			return d
		}
	}

	// Rules: DENY > ASK > ALLOW over all matching rules.
	var (
		best   Effect
		policy string
	)
	for _, r := range e.rules {
		if !r.matches(req, e.now()) {
			continue
		}
		switch r.effect {
		case Deny:
			d.Effect, d.Reason, d.Policy = Deny, "denied by rule "+r.name, r.name
			return d
		case Ask:
			if best != Ask {
				best, policy = Ask, r.name
			}
		case Allow:
			if best == "" {
				best, policy = Allow, r.name
			}
		}
	}
	if best != "" {
		if best == Allow && privilegeAsk && !isPrivilegeAction(req.Action) {
			// A generic action allow rule cannot downgrade an explicit
			// privilege-escalation approval requirement (Q124/Q128).
			d.Effect, d.Policy = Ask, policy
			d.Reason = fmt.Sprintf("privilege %s requires approval (rule %s cannot bypass escalation)", req.Privilege, policy)
			d.Approvable = true
			return d
		}
		d.Effect, d.Policy = best, policy
		d.Reason = fmt.Sprintf("%s by rule %s", best, policy)
		if best == Ask {
			d.Approvable = true
		}
		if best == Allow && baseEffect == Ask {
			// A rule cannot turn an approval-requiring baseline into an
			// unconditional allow unless it is an explicit allow for this
			// exact action; the operator's rule is that explicit consent.
			d.Approvable = false
		}
		return d
	}
	d.Effect = baseEffect
	d.Reason = fmt.Sprintf("%s baseline for %s", e.cfg.Mode, req.Action)
	return d
}

// requireApprovalForHighRisk downgrades an unconditional allow to an
// approvable ask when the request carries a critical risk.
func (e *Engine) requireApprovalForHighRisk(req Request, d Decision) Decision {
	if !req.HighRisk || d.Effect != Allow {
		return d
	}
	d.Effect = Ask
	d.Approvable = true
	d.Reason += "; high-risk command requires approval"
	return d
}

// shellPolicy returns the effect for a shell level in a mode.
func shellPolicy(mode config.Mode, lvl ShellLevel) Effect {
	switch mode {
	case config.ModeReadonly:
		if lvl == "" || lvl == L1 {
			return Allow
		}
		return Deny
	case config.ModeDebug:
		switch lvl {
		case "", L1, L2:
			return Allow
		case L3:
			return Ask
		}
	case config.ModeOperations:
		switch lvl {
		case "", L1, L2, L3:
			return Allow
		}
	}
	return Deny
}

func (r compiledRule) matches(req Request, now time.Time) bool {
	m := r.match
	if len(m.Clients) > 0 && !matchAny(m.Clients, req.Client.Name) {
		return false
	}
	if len(m.Kinds) > 0 && !matchAny(m.Kinds, req.Client.Kind) {
		return false
	}
	if len(m.Identities) > 0 && !matchAny(m.Identities, req.Identity) {
		return false
	}
	if len(m.Hosts) > 0 && !matchAny(m.Hosts, req.Host.Name) {
		return false
	}
	if len(m.Groups) > 0 && !matchAny(m.Groups, req.Host.Groups...) {
		return false
	}
	if len(m.Actions) > 0 && !matchAny(m.Actions, req.Action) {
		return false
	}
	if len(m.Resources) > 0 && !matchResources(m.Resources, req.Resource) {
		return false
	}
	if len(m.Credentials) > 0 && !matchAny(m.Credentials, req.Credential) {
		return false
	}
	if m.Time != nil && !timeWindow(m.Time, now) {
		return false
	}
	if r.shell != "" && req.Shell != "" && shellRank(req.Shell) > shellRank(r.shell) {
		return false
	}
	return true
}

func isPrivilegeAction(action string) bool {
	return action == ActionPrivilegeSu || action == ActionPrivilegeSudo || action == ActionPrivilegeRoot
}

func shellRank(l ShellLevel) int {
	switch l {
	case L1:
		return 1
	case L2:
		return 2
	case L3:
		return 3
	}
	return 0
}

func matchResources(patterns []string, value string) bool {
	if value == "" {
		return false
	}
	v := value
	if strings.HasPrefix(v, "/") {
		v = path.Clean(v)
	}
	for _, p := range patterns {
		cp := p
		if strings.HasPrefix(cp, "/") {
			cp = path.Clean(cp)
			// Directory wildcard "/dir/*" matches both direct entries and nested paths (SEC-9).
			if strings.HasSuffix(cp, "/*") {
				prefix := strings.TrimSuffix(cp, "*")
				if strings.HasPrefix(v, prefix) || v == strings.TrimSuffix(prefix, "/") {
					return true
				}
			}
		}
		if ok, _ := filepath.Match(cp, v); ok {
			return true
		}
	}
	return false
}

func matchAny(patterns []string, values ...string) bool {
	for _, p := range patterns {
		for _, v := range values {
			if ok, _ := filepath.Match(p, v); ok {
				return true
			}
		}
	}
	return false
}

// timeWindow interprets a TimeWindow in its own timezone; days are mon..sun.
func timeWindow(w *config.TimeWindow, now time.Time) bool {
	if w.From == "" || w.To == "" {
		return true
	}
	tz := time.Local
	if w.Timezone != "" {
		var err error
		tz, err = time.LoadLocation(w.Timezone)
		if err != nil {
			return false
		}
	}
	local := now.In(tz)
	cur := local.Hour()*60 + local.Minute()
	from := parseHM(w.From)
	to := parseHM(w.To)
	if from < 0 || to < 0 {
		return false
	}
	inWindow := from <= cur && cur < to
	if from > to { // window wraps midnight
		inWindow = cur >= from || cur < to
	}
	if !inWindow {
		return false
	}
	if len(w.Days) > 0 {
		day := strings.ToLower(local.Format("Mon"))
		return matchAny(w.Days, day)
	}
	return true
}

func parseHM(s string) int {
	var h, m int
	if _, err := fmt.Sscanf(s, "%d:%d", &h, &m); err != nil {
		return -1
	}
	if h < 0 || h > 23 || m < 0 || m > 59 {
		return -1
	}
	return h*60 + m
}
