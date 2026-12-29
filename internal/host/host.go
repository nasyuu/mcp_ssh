// Package host resolves connection targets against the configured estate
// (Q7–Q12, Q228): registered hosts with aliases, CIDR ranges and multi-level
// groups; temporary IP targets that are never registered; inherited
// connection parameters that can only narrow permissions; combined search by
// group, tag and attribute; and a risk classification for host mutations
// made by agents.
package host

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"mssh/internal/config"
)

// Errors returned by Resolve and Apply.
var (
	ErrNotFound           = errors.New("host: target not found")
	ErrAmbiguous          = errors.New("host: target is ambiguous")
	ErrCredentialRequired = errors.New("host: a temporary target requires an explicit credential reference")
	ErrUserRequired       = errors.New("host: a temporary target requires an explicit login user")
	ErrNotAllowed         = errors.New("host: the request would expand permissions")
	ErrApprovalRequired   = errors.New("host: the change requires approval")
	ErrInvalid            = errors.New("host: invalid registry")
)

// Call carries per-request overrides. They have the highest precedence but
// may only narrow what the host and its groups grant (Q9).
type Call struct {
	User         string
	Port         int
	Jump         []string
	LoginProfile string
	Encoding     string
	Timeout      time.Duration
	Shell        string
	Credential   config.CredentialRefs
	Permissions  *config.Permissions
}

// Params is the resolved connection parameter set of a target.
type Params struct {
	Port         int
	User         string
	Jump         []string
	LoginProfile string
	Encoding     string
	Timeout      time.Duration
	Shell        string
	Permissions  config.Permissions
}

// Target is a resolved connection target.
type Target struct {
	Name           string
	Address        string
	Temporary      bool // not registered; derived from an ad-hoc IP (Q7)
	Host           *config.Host
	Params         Params
	CredentialRefs config.CredentialRefs
	Groups         []string // nearest first, including ancestors
	// Hops are the jump hosts in dial order (nearest first, the target
	// itself excluded). Each hop is resolved like a target of its own, so
	// it carries its own user and credential references.
	Hops []*Target
}

// Query selects hosts by combination; every set condition must match.
type Query struct {
	Names      []string
	Groups     []string
	Tags       map[string]string
	Attributes map[string]string
}

// MutationKind classifies a change to the host registry.
type MutationKind string

// Mutation kinds.
const (
	MutationAdd        MutationKind = "add"
	MutationUpdate     MutationKind = "update"
	MutationDelete     MutationKind = "delete"
	MutationDeleteMany MutationKind = "delete_many"
)

// Mutation is a proposed change. Before is the current host (nil for add),
// After the new definition (nil for delete), Count the number of hosts a
// bulk delete would remove.
type Mutation struct {
	Kind     MutationKind
	Before   *config.Host
	After    *config.Host
	Count    int
	Approved bool
}

// Risk reports whether a mutation needs human approval (Q10).
type Risk struct {
	RequiresApproval bool
	Reasons          []string
}

// Registry is an immutable view of the configured hosts and groups.
type Registry struct {
	cfg       config.Config
	hosts     map[string]*config.Host
	byName    map[string]string // name or alias -> host name
	groups    map[string]*config.Group
	ancestors map[string][]string
}

// New builds a registry and checks the group hierarchy.
func New(cfg config.Config) (*Registry, error) {
	r := &Registry{
		cfg:       cfg,
		hosts:     map[string]*config.Host{},
		byName:    map[string]string{},
		groups:    map[string]*config.Group{},
		ancestors: map[string][]string{},
	}
	for i := range cfg.Hosts {
		h := &cfg.Hosts[i]
		if h.Name == "" {
			return nil, fmt.Errorf("%w: host with empty name", ErrInvalid)
		}
		if _, dup := r.hosts[h.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate host %q", ErrInvalid, h.Name)
		}
		r.hosts[h.Name] = h
		r.byName[h.Name] = h.Name
		for _, a := range h.Aliases {
			if other, dup := r.byName[a]; dup && other != h.Name {
				return nil, fmt.Errorf("%w: alias %q used by %q and %q", ErrInvalid, a, other, h.Name)
			}
			r.byName[a] = h.Name
		}
	}
	for i := range cfg.Groups {
		g := &cfg.Groups[i]
		r.groups[g.Name] = g
	}
	for name := range r.groups {
		seen := map[string]bool{}
		var walk func(string) error
		walk = func(g string) error {
			if seen[g] {
				return fmt.Errorf("%w: group cycle at %q", ErrInvalid, g)
			}
			seen[g] = true
			grp, ok := r.groups[g]
			if !ok {
				return fmt.Errorf("%w: unknown group %q", ErrInvalid, g)
			}
			for _, p := range grp.Parents {
				if err := walk(p); err != nil {
					return err
				}
				if !contains(r.ancestors[g], p) {
					r.ancestors[g] = append(r.ancestors[g], p)
				}
				for _, a := range r.ancestors[p] {
					if !contains(r.ancestors[g], a) {
						r.ancestors[g] = append(r.ancestors[g], a)
					}
				}
			}
			delete(seen, g)
			return nil
		}
		if err := walk(name); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// Config returns the registry's configuration snapshot.
func (r *Registry) Config() config.Config { return r.cfg }

// List returns every registered host in configuration order.
func (r *Registry) List() []config.Host { return r.cfg.Hosts }

// Get returns a registered host by name.
func (r *Registry) Get(name string) (config.Host, bool) {
	h, ok := r.hosts[name]
	if !ok {
		return config.Host{}, false
	}
	return *h, true
}

// Ancestors returns the parent groups of a group, nearest first.
func (r *Registry) Ancestors(group string) []string {
	return append([]string(nil), r.ancestors[group]...)
}

// Resolve turns a target specification into a connection target. The spec is
// a host name, an alias, an IP address, optionally prefixed with "user@".
func (r *Registry) Resolve(spec string, call Call) (*Target, error) {
	specUser, rest := splitUser(spec)
	if specUser != "" && call.User != "" && specUser != call.User {
		return nil, fmt.Errorf("%w: user %q in the target conflicts with %q in the request", ErrNotAllowed, specUser, call.User)
	}
	if specUser != "" {
		call.User = specUser
	}
	h, err := r.lookup(rest)
	if err != nil {
		return nil, err
	}
	if h == nil {
		return r.temporary(rest, call)
	}
	return r.registered(h, call)
}

// lookup finds a registered host for a name, alias, address or IP. It returns
// (nil, nil) when the rest is an unregistered IP address.
func (r *Registry) lookup(rest string) (*config.Host, error) {
	if name, ok := r.byName[rest]; ok {
		return r.hosts[name], nil
	}
	ip := net.ParseIP(rest)
	var exact []*config.Host
	type cidrMatch struct {
		h   *config.Host
		len int
	}
	var cidrs []cidrMatch
	for i := range r.cfg.Hosts {
		h := &r.cfg.Hosts[i]
		addr := h.Address
		if ip == nil {
			if strings.EqualFold(addr, rest) {
				exact = append(exact, h)
			}
			continue
		}
		if strings.Contains(addr, "/") {
			_, n, err := net.ParseCIDR(addr)
			if err != nil || !n.Contains(ip) {
				continue
			}
			ones, _ := n.Mask.Size()
			cidrs = append(cidrs, cidrMatch{h: h, len: ones})
			continue
		}
		if a := net.ParseIP(addr); a != nil && a.Equal(ip) {
			exact = append(exact, h)
		}
	}
	switch len(exact) {
	case 1:
		return exact[0], nil
	case 0:
	default:
		var names []string
		for _, h := range exact {
			names = append(names, h.Name)
		}
		sort.Strings(names)
		return nil, fmt.Errorf("%w: %s is registered as %s", ErrAmbiguous, rest, strings.Join(names, ", "))
	}
	if len(cidrs) > 0 {
		sort.Slice(cidrs, func(i, j int) bool { return cidrs[i].len > cidrs[j].len })
		if len(cidrs) > 1 && cidrs[0].len == cidrs[1].len {
			return nil, fmt.Errorf("%w: %s matches equally specific ranges of %s and %s", ErrAmbiguous, rest, cidrs[0].h.Name, cidrs[1].h.Name)
		}
		return cidrs[0].h, nil
	}
	if ip != nil {
		return nil, nil
	}
	return nil, fmt.Errorf("%w: %q", ErrNotFound, rest)
}

// temporary builds an unregistered target for an ad-hoc IP (Q7).
func (r *Registry) temporary(ip string, call Call) (*Target, error) {
	if !hasCredential(call.Credential) {
		return nil, ErrCredentialRequired
	}
	if call.User == "" {
		return nil, ErrUserRequired
	}
	t := &Target{
		Name:           call.User + "@" + ip,
		Address:        ip,
		Temporary:      true,
		Params:         Params{User: call.User, Port: call.Port, Jump: call.Jump, LoginProfile: call.LoginProfile, Encoding: call.Encoding, Timeout: call.Timeout, Shell: call.Shell},
		CredentialRefs: call.Credential,
	}
	if t.Params.Port == 0 {
		t.Params.Port = 22
	}
	return t, nil
}

// registered resolves the parameters of a registered host.
func (r *Registry) registered(h *config.Host, call Call) (*Target, error) {
	p := Params{User: h.User, Port: h.Port, Jump: append([]string(nil), h.Jump...), LoginProfile: h.LoginProfile, Encoding: h.Encoding, Shell: h.Shell}
	if h.Permissions != nil {
		p.Permissions = *h.Permissions
	}
	groups := r.hostGroups(h)
	for _, g := range groups {
		d := r.groups[g].Defaults
		if p.Port == 0 {
			if v, ok := d["port"]; ok {
				n, err := strconv.Atoi(v)
				if err == nil && n > 0 {
					p.Port = n
				}
			}
		}
		if p.User == "" {
			p.User = d["user"]
		}
		if len(p.Jump) == 0 {
			if v, ok := d["jump"]; ok {
				for _, j := range strings.Split(v, ",") {
					if j = strings.TrimSpace(j); j != "" {
						p.Jump = append(p.Jump, j)
					}
				}
			}
		}
		if p.LoginProfile == "" {
			p.LoginProfile = d["login_profile"]
		}
		if p.Encoding == "" {
			p.Encoding = d["encoding"]
		}
		if p.Shell == "" {
			p.Shell = d["shell"]
		}
		if p.Timeout == 0 {
			if v, ok := d["timeout"]; ok {
				if dur, err := time.ParseDuration(v); err == nil {
					p.Timeout = dur
				} else if n, err := strconv.Atoi(v); err == nil {
					p.Timeout = time.Duration(n) * time.Second
				}
			}
		}
		// Group values only narrow permissions (Q9).
		narrowPermission(&p.Permissions, d)
	}
	if p.Port == 0 {
		p.Port = 22
	}
	// Per-call values: highest precedence, never expanding permissions.
	if call.Port > 0 {
		p.Port = call.Port
	}
	if len(call.Jump) > 0 {
		p.Jump = append([]string(nil), call.Jump...)
	}
	if call.LoginProfile != "" {
		p.LoginProfile = call.LoginProfile
	}
	if call.Encoding != "" {
		p.Encoding = call.Encoding
	}
	if call.Shell != "" {
		p.Shell = call.Shell
	}
	if call.Timeout > 0 {
		p.Timeout = call.Timeout
	}
	if call.User != "" {
		if !r.userAllowed(h, call.User) {
			return nil, fmt.Errorf("%w: user %q is not permitted on host %q", ErrNotAllowed, call.User, h.Name)
		}
		p.User = call.User
	}
	if p.User == "" {
		return nil, fmt.Errorf("%w: no login user for %q", ErrNotAllowed, h.Name)
	}
	if call.Permissions != nil {
		if expands(p.Permissions, *call.Permissions) {
			return nil, fmt.Errorf("%w: requested permissions exceed those of host %q", ErrNotAllowed, h.Name)
		}
		narrowPermission(&p.Permissions, permissionMap(*call.Permissions))
	}
	creds := h.Credentials
	if hasCredential(call.Credential) {
		if !subsetCredentials(h.Credentials, call.Credential) {
			return nil, fmt.Errorf("%w: credential reference is not assigned to host %q", ErrNotAllowed, h.Name)
		}
		creds = call.Credential
	}
	hops, err := r.resolveHops(p.Jump, nil)
	if err != nil {
		return nil, err
	}
	return &Target{Name: h.Name, Address: h.Address, Host: h, Params: p, CredentialRefs: creds, Groups: groups, Hops: hops}, nil
}

// MaxJumpDepth bounds the length of a jump chain.
const MaxJumpDepth = 8

// resolveHops resolves a jump chain in dial order. A jump host may name
// further jumps of its own; they are inserted in front of it. The same host
// may not appear twice in one chain.
func (r *Registry) resolveHops(chain []string, seen []string) ([]*Target, error) {
	if len(chain) == 0 {
		return nil, nil
	}
	var out []*Target
	for _, name := range chain {
		if contains(seen, name) {
			return nil, fmt.Errorf("%w: jump chain revisits %q", ErrInvalid, name)
		}
		if len(seen)+len(out) >= MaxJumpDepth {
			return nil, fmt.Errorf("%w: jump chain longer than %d hops", ErrInvalid, MaxJumpDepth)
		}
		h, ok := r.hosts[name]
		if !ok {
			return nil, fmt.Errorf("%w: jump host %q", ErrNotFound, name)
		}
		seen = append(seen, name)
		inner, err := r.resolveHops(h.Jump, seen)
		if err != nil {
			return nil, err
		}
		out = append(out, inner...)
		t, err := r.registered(h, Call{})
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// hostGroups lists the groups of a host, nearest first, then their ancestors.
func (r *Registry) hostGroups(h *config.Host) []string {
	var out []string
	for _, g := range h.Groups {
		if _, ok := r.groups[g]; !ok {
			continue
		}
		if !contains(out, g) {
			out = append(out, g)
		}
		for _, a := range r.ancestors[g] {
			if !contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

func (r *Registry) userAllowed(h *config.Host, user string) bool {
	if user == h.User {
		return true
	}
	for _, u := range h.AllowedUsers {
		if u == user {
			return true
		}
	}
	return false
}

func narrowPermission(p *config.Permissions, values map[string]string) {
	for key, target := range permissionTargets(p) {
		if v, ok := values[key]; ok {
			if b, err := strconv.ParseBool(v); err == nil && !b {
				*target = false
			}
		}
	}
}

func permissionTargets(p *config.Permissions) map[string]*bool {
	return map[string]*bool{"su": &p.Su, "sudo": &p.Sudo, "root": &p.Root, "shell": &p.Shell, "agent_forward": &p.AgentForward}
}

func permissionMap(p config.Permissions) map[string]string {
	m := map[string]string{}
	for key, target := range permissionTargets(&p) {
		m[key] = strconv.FormatBool(*target)
	}
	return m
}

// expands reports whether requested grants anything current lacks.
func expands(current, requested config.Permissions) bool {
	return requested.Su && !current.Su || requested.Sudo && !current.Sudo || requested.Root && !current.Root || requested.Shell && !current.Shell || requested.AgentForward && !current.AgentForward
}

func hasCredential(c config.CredentialRefs) bool {
	return c != (config.CredentialRefs{})
}

func subsetCredentials(host, sub config.CredentialRefs) bool {
	same := func(a, b string) bool { return b == "" || a == b }
	return same(host.Password, sub.Password) && same(host.PrivateKey, sub.PrivateKey) && same(host.KeyPassphrase, sub.KeyPassphrase) && same(host.Agent, sub.Agent) && same(host.Certificate, sub.Certificate) && same(host.Interactive, sub.Interactive) && same(host.MFA, sub.MFA)
}

func splitUser(spec string) (string, string) {
	if i := strings.LastIndex(spec, "@"); i > 0 {
		return spec[:i], spec[i+1:]
	}
	return "", spec
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Find returns the hosts matching every condition of the query. Group
// membership includes ancestors; tags include the tags of the host's groups.
func (r *Registry) Find(q Query) []config.Host {
	var out []config.Host
	for _, h := range r.cfg.Hosts {
		if len(q.Names) > 0 && !contains(q.Names, h.Name) {
			continue
		}
		if len(q.Groups) > 0 && !r.inAnyGroup(&h, q.Groups) {
			continue
		}
		if !subsetMap(q.Tags, r.tagsOf(&h)) {
			continue
		}
		if !subsetMap(q.Attributes, h.Attributes) {
			continue
		}
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (r *Registry) inAnyGroup(h *config.Host, groups []string) bool {
	for _, g := range groups {
		if contains(h.Groups, g) {
			return true
		}
		for _, own := range h.Groups {
			if contains(r.ancestors[own], g) {
				return true
			}
		}
	}
	return false
}

func (r *Registry) tagsOf(h *config.Host) map[string]string {
	tags := map[string]string{}
	for k, v := range h.Tags {
		tags[k] = v
	}
	for _, g := range r.hostGroups(h) {
		for k, v := range r.groups[g].Tags {
			if _, ok := tags[k]; !ok {
				tags[k] = v
			}
		}
	}
	return tags
}

func subsetMap(sub, super map[string]string) bool {
	for k, v := range sub {
		if sv, ok := super[k]; !ok || sv != v {
			return false
		}
	}
	return true
}

// Risk classifies a proposed change (Q10): changing a target, expanding
// privileges or removing several hosts needs approval.
func (r *Registry) Risk(m Mutation) Risk {
	var risk Risk
	reason := func(format string, args ...any) {
		risk.RequiresApproval = true
		risk.Reasons = append(risk.Reasons, fmt.Sprintf(format, args...))
	}
	switch m.Kind {
	case MutationUpdate:
		if m.Before == nil || m.After == nil {
			reason("update needs both the current and the new definition")
			return risk
		}
		b, a := m.Before, m.After
		if b.Name != a.Name {
			reason("host identity renamed from %q to %q", b.Name, a.Name)
		}
		if b.Address != a.Address || !equalStrings(b.Aliases, a.Aliases) {
			reason("target address changed from %q to %q", b.Address, a.Address)
		}
		if b.User != a.User || !equalStrings(b.AllowedUsers, a.AllowedUsers) {
			reason("login identity changed")
		}
		if !equalStrings(b.Jump, a.Jump) {
			reason("access path changed")
		}
		if expands(*permissionsOf(b), *permissionsOf(a)) {
			reason("privileges expanded")
		}
	case MutationAdd:
		if m.After == nil {
			reason("add needs the new definition")
			return risk
		}
		if m.After.User == "root" || m.After.Permissions != nil && (m.After.Permissions.Root || m.After.Permissions.Sudo) {
			reason("new host grants privileged access")
		}
	case MutationDeleteMany:
		if m.Count > 1 {
			reason("bulk delete of %d hosts", m.Count)
		}
	case MutationDelete:
		// A single deletion is judged by the policy engine, not here.
	}
	return risk
}

// Apply applies a mutation to the in-memory registry. A risky mutation must
// carry Approved or it is rejected with ErrApprovalRequired.
func (r *Registry) Apply(m Mutation) error {
	risk := r.Risk(m)
	if risk.RequiresApproval && !m.Approved {
		return fmt.Errorf("%w: %s", ErrApprovalRequired, strings.Join(risk.Reasons, "; "))
	}
	switch m.Kind {
	case MutationAdd:
		if m.After == nil || m.After.Name == "" {
			return fmt.Errorf("%w: add needs a named host", ErrInvalid)
		}
		if _, exists := r.hosts[m.After.Name]; exists {
			return fmt.Errorf("%w: host %q exists", ErrInvalid, m.After.Name)
		}
		r.cfg.Hosts = append(r.cfg.Hosts, *m.After)
	case MutationUpdate:
		if m.After == nil || m.Before == nil {
			return fmt.Errorf("%w: update needs both definitions", ErrInvalid)
		}
		for i := range r.cfg.Hosts {
			if r.cfg.Hosts[i].Name == m.Before.Name {
				r.cfg.Hosts[i] = *m.After
				break
			}
		}
	case MutationDelete:
		if m.Before == nil {
			return fmt.Errorf("%w: delete needs the current definition", ErrInvalid)
		}
		hosts := r.cfg.Hosts[:0]
		for _, h := range r.cfg.Hosts {
			if h.Name != m.Before.Name {
				hosts = append(hosts, h)
			}
		}
		r.cfg.Hosts = hosts
	case MutationDeleteMany:
		return fmt.Errorf("%w: bulk delete is applied one host at a time after approval", ErrInvalid)
	default:
		return fmt.Errorf("%w: unknown mutation kind %q", ErrInvalid, m.Kind)
	}
	nr, err := New(r.cfg)
	if err != nil {
		return err
	}
	*r = *nr
	return nil
}

func permissionsOf(h *config.Host) *config.Permissions {
	if h.Permissions != nil {
		return h.Permissions
	}
	return &config.Permissions{}
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// GroupsFor returns the registered host's direct and inherited memberships,
// including hosts whose connection parameters are not yet complete.
func (r *Registry) GroupsFor(name string) []string {
	if h, ok := r.hosts[name]; ok {
		return r.hostGroups(h)
	}
	return nil
}
