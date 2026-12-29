package app

// Host change preview and apply (Q7–Q9, Q10, Q150).
//
// The managed host catalog lives in <data-dir>/hosts/managed.yaml as a regular
// "hosts:" document, so it is loaded by the same config stack as every other
// section file. A change is computed against one configuration revision,
// bound to an approval through its content digest, and applied to that file
// only when nothing changed since approval. Hosts defined in any other source
// are never modified here; they are reported as conflicts instead.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	"mssh/internal/approval"
	"mssh/internal/audit"
	"mssh/internal/changeplan"
	"mssh/internal/config"
	"mssh/internal/errcode"
	hostregistry "mssh/internal/host"
	"mssh/internal/policy"
)

// Host change request kinds.
const (
	HostKindImport = "import"
	HostKindAdd    = "add"
	HostKindUpdate = "update"
	HostKindDelete = "delete"
)

// Host change actions reported in a preview.
const (
	HostChangeActionAdd    = "add"
	HostChangeActionUpdate = "update"
	HostChangeActionDelete = "delete"
)

const hostChangeApprovalAction = "host.change"

// HostChangeRequest is the user intent for one preview or apply call.
type HostChangeRequest struct {
	Kind       string        `json:"kind"`
	Host       config.Host   `json:"host,omitempty"`
	Hosts      []config.Host `json:"hosts,omitempty"`
	Name       string        `json:"name,omitempty"`
	ApprovalID string        `json:"approval_id,omitempty"`
}

// HostFieldChange is one differing field between two versions of a host.
type HostFieldChange struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

// HostChange describes a planned add, update or delete of one host.
type HostChange struct {
	Name   string            `json:"name"`
	Action string            `json:"action"`
	Before *config.Host      `json:"before,omitempty"`
	After  *config.Host      `json:"after,omitempty"`
	Fields []HostFieldChange `json:"fields,omitempty"`
}

// HostConflict reports a host that a managed change refuses to touch.
type HostConflict struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// HostChangePreview is the diff, conflict list and approval binding for a
// host change. Applied is true only on the result of an applied change.
type HostChangePreview struct {
	Kind       string         `json:"kind"`
	Revision   string         `json:"revision"`
	Hash       string         `json:"hash"`
	ApprovalID string         `json:"approval_id,omitempty"`
	Changes    []HostChange   `json:"changes,omitempty"`
	Conflicts  []HostConflict `json:"conflicts,omitempty"`
	Added      int            `json:"added"`
	Updated    int            `json:"updated"`
	Unchanged  int            `json:"unchanged"`
	Deleted    int            `json:"deleted"`
	Applied    bool           `json:"applied"`
}

type hostChangeDoc struct {
	Hosts []config.Host `yaml:"hosts"`
}

type hostChangeEntry struct {
	action string
	host   config.Host
}

// hostChangeBinding is the canonical content bound to an approval.
type hostChangeBinding struct {
	Kind     string       `json:"kind"`
	Revision string       `json:"revision"`
	Before   string       `json:"before"`
	After    string       `json:"after"`
	Changes  []HostChange `json:"changes"`
}

func (b hostChangeBinding) digest() string {
	data, _ := json.Marshal(b)
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (b hostChangeBinding) subject() string {
	data, _ := json.Marshal(struct {
		Kind      string         `json:"kind"`
		Revision  string         `json:"revision"`
		Hash      string         `json:"hash"`
		Changes   []HostChange   `json:"changes"`
		Conflicts []HostConflict `json:"conflicts,omitempty"`
	}{Kind: b.Kind, Revision: b.Revision, Hash: b.digest(), Changes: b.Changes})
	return string(data)
}

type hostChangeState struct {
	binding  hostChangeBinding
	preview  HostChangePreview
	before   []byte
	after    []byte
	exists   bool
	revision string
}

func (a *App) managedHostsPath() string {
	return filepath.Join(a.opts.DataDir, "hosts", "managed.yaml")
}

func readHostChangeDoc(path string) ([]config.Host, []byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, false, nil
		}
		return nil, nil, false, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var doc hostChangeDoc
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return nil, data, true, err
	}
	return doc.Hosts, data, true, nil
}

// prepareHostChange validates the request shape and turns it into entries.
func prepareHostChange(req HostChangeRequest) ([]hostChangeEntry, error) {
	invalid := func(format string, args ...any) error {
		return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf(format, args...))
	}
	entry := func(_ string, h config.Host) error {
		if strings.TrimSpace(h.Name) == "" {
			return invalid("host name is required")
		}
		return nil
	}
	switch req.Kind {
	case HostKindImport:
		if len(req.Hosts) == 0 {
			return nil, invalid("import requires at least one host")
		}
		seen := map[string]bool{}
		entries := make([]hostChangeEntry, 0, len(req.Hosts))
		for _, h := range req.Hosts {
			if err := entry(HostChangeActionAdd, h); err != nil {
				return nil, err
			}
			if seen[h.Name] {
				return nil, invalid("duplicate host name %q in import", h.Name)
			}
			seen[h.Name] = true
			entries = append(entries, hostChangeEntry{action: HostChangeActionAdd, host: h})
		}
		return entries, nil
	case HostKindAdd:
		if err := entry(HostChangeActionAdd, req.Host); err != nil {
			return nil, err
		}
		return []hostChangeEntry{{action: HostChangeActionAdd, host: req.Host}}, nil
	case HostKindUpdate:
		if err := entry(HostChangeActionUpdate, req.Host); err != nil {
			return nil, err
		}
		return []hostChangeEntry{{action: HostChangeActionUpdate, host: req.Host}}, nil
	case HostKindDelete:
		if strings.TrimSpace(req.Name) == "" {
			return nil, invalid("host name is required for delete")
		}
		return []hostChangeEntry{{action: HostChangeActionDelete}}, nil
	default:
		return nil, invalid("unknown host change kind %q", req.Kind)
	}
}

func hostJSONMap(h config.Host) map[string]any {
	data, _ := json.Marshal(h)
	out := map[string]any{}
	_ = json.Unmarshal(data, &out)
	return out
}

func hostFieldString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	data, _ := json.Marshal(v)
	return string(data)
}

func hostFieldDiff(before, after config.Host) []HostFieldChange {
	b := hostJSONMap(before)
	af := hostJSONMap(after)
	keys := map[string]bool{}
	for k := range b {
		keys[k] = true
	}
	for k := range af {
		keys[k] = true
	}
	ordered := make([]string, 0, len(keys))
	for k := range keys {
		ordered = append(ordered, k)
	}
	sort.Strings(ordered)
	var fields []HostFieldChange
	for _, k := range ordered {
		if reflect.DeepEqual(b[k], af[k]) {
			continue
		}
		fields = append(fields, HostFieldChange{Field: k, Before: hostFieldString(b[k]), After: hostFieldString(af[k])})
	}
	return fields
}

func readOtherSourceHosts(sources []config.Source, managedPath string) map[string]bool {
	names := map[string]bool{}
	for _, src := range sources {
		if src.Path == "" {
			continue
		}
		if filepath.Clean(src.Path) == managedPath {
			continue
		}
		data, err := os.ReadFile(src.Path)
		if err != nil {
			continue
		}
		var doc hostChangeDoc
		if err := yaml.Unmarshal(data, &doc); err != nil {
			continue
		}
		for _, h := range doc.Hosts {
			if h.Name != "" {
				names[h.Name] = true
			}
		}
	}
	return names
}

func (a *App) computeHostChange(req HostChangeRequest) (*hostChangeState, error) {
	entries, err := prepareHostChange(req)
	if err != nil {
		return nil, err
	}
	a.mu.RLock()
	snap := a.snap
	a.mu.RUnlock()
	cfg := *snap.Config
	cfg.Hosts = append([]config.Host(nil), snap.Config.Hosts...)
	managedPath := filepath.Clean(a.managedHostsPath())
	managed, beforeBytes, exists, err := readHostChangeDoc(managedPath)
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeConfigInvalid, "read managed host catalog", err)
	}
	external := readOtherSourceHosts(snap.Sources, managedPath)
	managedByName := make(map[string]config.Host, len(managed))
	for _, h := range managed {
		managedByName[h.Name] = h
	}
	currentByName := make(map[string]config.Host, len(cfg.Hosts))
	for _, h := range cfg.Hosts {
		currentByName[h.Name] = h
	}

	// Validate requested hosts with the rest of the configuration as context.
	for _, e := range entries {
		if e.action == HostChangeActionDelete {
			continue
		}
		testCfg := *snap.Config
		testCfg.Hosts = append([]config.Host(nil), snap.Config.Hosts...)
		replaced := false
		for i := range testCfg.Hosts {
			if testCfg.Hosts[i].Name == e.host.Name {
				testCfg.Hosts[i] = e.host
				replaced = true
				break
			}
		}
		if !replaced {
			testCfg.Hosts = append(testCfg.Hosts, e.host)
		}
		if err := config.Validate(testCfg, "hosts"); err != nil {
			return nil, errcode.Wrap(errcode.CodeConfigInvalid, "invalid host definition", err)
		}
		if _, err := hostregistry.New(testCfg); err != nil {
			return nil, errcode.Wrap(errcode.CodeConfigInvalid, "invalid host definition", err)
		}
	}

	var changes []HostChange
	var conflicts []HostConflict
	counts := map[string]int{}
	for _, e := range entries {
		name := e.host.Name
		if e.action == HostChangeActionDelete {
			name = req.Name
		}
		cur, curExists := currentByName[name]
		_, owned := managedByName[name]
		conflict := func(reason string) {
			conflicts = append(conflicts, HostConflict{Name: name, Reason: reason})
		}
		switch e.action {
		case HostChangeActionAdd:
			if curExists {
				if req.Kind != HostKindImport {
					conflict("host already exists")
					continue
				}
				if !owned || external[name] {
					conflict("host is defined outside the managed catalog")
					continue
				}
				before := cur
				after := e.host
				fields := hostFieldDiff(before, after)
				if len(fields) == 0 {
					counts["unchanged"]++
					continue
				}
				changes = append(changes, HostChange{Name: name, Action: HostChangeActionUpdate, Before: &before, After: &after, Fields: fields})
				counts[HostChangeActionUpdate]++
				continue
			}
			h := e.host
			changes = append(changes, HostChange{Name: name, Action: HostChangeActionAdd, After: &h})
			counts[HostChangeActionAdd]++
		case HostChangeActionUpdate:
			if !curExists {
				return nil, errcode.New(errcode.CodeHostNotFound, fmt.Sprintf("host %q was not found", name))
			}
			if !owned || external[name] {
				conflict("host is defined outside the managed catalog")
				continue
			}
			before := cur
			after := e.host
			fields := hostFieldDiff(before, after)
			if len(fields) == 0 {
				counts["unchanged"]++
				continue
			}
			changes = append(changes, HostChange{Name: name, Action: HostChangeActionUpdate, Before: &before, After: &after, Fields: fields})
			counts[HostChangeActionUpdate]++
		case HostChangeActionDelete:
			if !curExists {
				return nil, errcode.New(errcode.CodeHostNotFound, fmt.Sprintf("host %q was not found", name))
			}
			if !owned || external[name] {
				conflict("host is defined outside the managed catalog")
				continue
			}
			before := cur
			changes = append(changes, HostChange{Name: name, Action: HostChangeActionDelete, Before: &before})
			counts[HostChangeActionDelete]++
		}
	}

	// Build the candidate managed catalog and full configuration.
	newManaged := make([]config.Host, len(managed))
	copy(newManaged, managed)
	candCfg := *snap.Config
	candCfg.Hosts = append([]config.Host(nil), snap.Config.Hosts...)
	for _, ch := range changes {
		switch ch.Action {
		case HostChangeActionAdd:
			newManaged = append(newManaged, *ch.After)
			candCfg.Hosts = append(candCfg.Hosts, *ch.After)
		case HostChangeActionUpdate:
			for i := range newManaged {
				if newManaged[i].Name == ch.Name {
					newManaged[i] = *ch.After
					break
				}
			}
			for i := range candCfg.Hosts {
				if candCfg.Hosts[i].Name == ch.Name {
					candCfg.Hosts[i] = *ch.After
					break
				}
			}
		case HostChangeActionDelete:
			kept := newManaged[:0]
			for _, h := range newManaged {
				if h.Name != ch.Name {
					kept = append(kept, h)
				}
			}
			newManaged = kept
			keptCfg := candCfg.Hosts[:0]
			for _, h := range candCfg.Hosts {
				if h.Name != ch.Name {
					keptCfg = append(keptCfg, h)
				}
			}
			candCfg.Hosts = keptCfg
		}
	}
	if len(conflicts) == 0 && len(changes) > 0 {
		if err := config.Validate(candCfg, "hosts"); err != nil {
			return nil, errcode.Wrap(errcode.CodeConfigInvalid, "resulting configuration is invalid", err)
		}
		if _, err := hostregistry.New(candCfg); err != nil {
			return nil, errcode.Wrap(errcode.CodeConfigInvalid, "resulting host definitions are invalid", err)
		}
	}
	if newManaged == nil {
		newManaged = []config.Host{}
	}
	docBytes, err := yaml.Marshal(hostChangeDoc{Hosts: newManaged})
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "encode managed host catalog", err)
	}
	afterBytes := append([]byte("# Managed by mssh host changes. Preview and approve changes; do not edit while a change is pending.\n"), docBytes...)

	binding := hostChangeBinding{
		Kind:     req.Kind,
		Revision: snap.Revision,
		Before:   sha256Hex(beforeBytes),
		After:    sha256Hex(afterBytes),
		Changes:  changes,
	}
	preview := HostChangePreview{
		Kind:      req.Kind,
		Revision:  snap.Revision,
		Hash:      binding.digest(),
		Changes:   changes,
		Conflicts: conflicts,
		Added:     counts[HostChangeActionAdd],
		Updated:   counts[HostChangeActionUpdate],
		Unchanged: counts["unchanged"],
		Deleted:   counts[HostChangeActionDelete],
	}
	return &hostChangeState{
		binding:  binding,
		preview:  preview,
		before:   beforeBytes,
		after:    afterBytes,
		exists:   exists,
		revision: snap.Revision,
	}, nil
}

func sha256Hex(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func (a *App) hostChangeActionFor(kind string) string {
	if kind == HostKindDelete {
		return policy.ActionHostDelete
	}
	return policy.ActionHostWrite
}

func (a *App) authorizeHostChange(client policy.ClientInfo, kind string) error {
	a.mu.RLock()
	engine := a.engine
	a.mu.RUnlock()
	if engine == nil {
		return errcode.New(errcode.CodePermissionDenied, "policy engine is not available")
	}
	dec := engine.Decide(policy.Request{Action: a.hostChangeActionFor(kind), Client: client})
	if dec.Effect == policy.Deny {
		return errcode.New(errcode.CodePermissionDenied, "host change is denied by policy")
	}
	return nil
}

func (a *App) auditHostChange(ctx context.Context, client policy.ClientInfo, action, target, decision, result string, detail map[string]string, approvalID string) {
	d := make(map[string]string, len(detail)+2)
	for k, v := range detail {
		d[k] = v
	}
	d["kind"] = target
	a.logRecord(ctx, audit.Record{
		Time:       a.now(),
		Class:      audit.ClassSecurity,
		Actor:      actorOf(client),
		Action:     action,
		Target:     target,
		Decision:   decision,
		Result:     result,
		ApprovalID: approvalID,
		Detail:     d,
	})
}

// PreviewHostChange computes the diff for a host change and, when the change
// is applicable, creates the pending human approval that binds its content.
func (a *App) PreviewHostChange(ctx context.Context, client policy.ClientInfo, req HostChangeRequest) (HostChangePreview, error) {
	a.hostChangeMu.Lock()
	defer a.hostChangeMu.Unlock()
	if err := a.authorizeHostChange(client, req.Kind); err != nil {
		a.auditHostChange(ctx, client, "host.preview", req.Kind, "deny", "denied", map[string]string{"reason": "policy"}, "")
		return HostChangePreview{}, err
	}
	if err := a.Reload(ctx); err != nil {
		return HostChangePreview{}, errcode.Wrap(errcode.CodeConfigInvalid, "reload configuration", err)
	}
	state, err := a.computeHostChange(req)
	if err != nil {
		return HostChangePreview{}, err
	}
	p := state.preview
	if len(p.Conflicts) > 0 {
		a.auditHostChange(ctx, client, "host.preview", req.Kind, "deny", "conflict", map[string]string{"reason": "host conflict"}, "")
		return p, nil
	}
	if len(p.Changes) == 0 {
		a.auditHostChange(ctx, client, "host.preview", req.Kind, "allow", "noop", map[string]string{"revision": p.Revision}, "")
		return p, nil
	}
	item, err := a.Approvals().Request(ctx, approval.Request{
		Requester: client.Name,
		Action:    hostChangeApprovalAction,
		Subject:   state.binding.subject(),
		Reason:    "host " + req.Kind,
		Scope:     approval.ScopeOnce,
		PlanHash:  p.Hash,
		TTL:       changeplan.DefaultTTL,
	})
	if err != nil {
		return HostChangePreview{}, errcode.Wrap(errcode.CodePermissionDenied, "host change approval could not be requested", err)
	}
	p.ApprovalID = item.ID
	a.auditHostChange(ctx, client, "host.preview", req.Kind, "ask", "ok", map[string]string{
		"revision": p.Revision, "hash": p.Hash, "added": fmt.Sprint(p.Added), "updated": fmt.Sprint(p.Updated), "deleted": fmt.Sprint(p.Deleted),
	}, item.ID)
	return p, nil
}

// ApplyHostChange executes a host change after a human approved the exact
// content and the configuration revision is still the one that was previewed.
func (a *App) ApplyHostChange(ctx context.Context, client policy.ClientInfo, req HostChangeRequest) (HostChangePreview, error) {
	a.hostChangeMu.Lock()
	defer a.hostChangeMu.Unlock()
	if err := a.authorizeHostChange(client, req.Kind); err != nil {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "deny", "denied", map[string]string{"reason": "policy"}, req.ApprovalID)
		return HostChangePreview{}, err
	}
	if err := a.Reload(ctx); err != nil {
		return HostChangePreview{}, errcode.Wrap(errcode.CodeConfigInvalid, "reload configuration", err)
	}
	state, err := a.computeHostChange(req)
	if err != nil {
		return HostChangePreview{}, err
	}
	p := state.preview
	conflictWith := func(msg, reason, result string) (HostChangePreview, error) {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "allow", result, map[string]string{
			"reason": reason, "revision": p.Revision, "hash": p.Hash,
		}, req.ApprovalID)
		return p, errcode.New(errcode.CodeConfigConflict, msg)
	}
	if len(p.Conflicts) > 0 {
		return conflictWith("host change conflicts with configuration outside the managed catalog", "host conflict", "conflict")
	}
	if len(p.Changes) == 0 {
		return conflictWith("no host changes to apply", "no changes", "conflict")
	}
	if req.ApprovalID == "" {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval missing"}, "")
		return p, errcode.New(errcode.CodeApprovalRequired, "host change requires human approval")
	}
	item, err := a.Approvals().Get(ctx, req.ApprovalID)
	if err != nil {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval not found"}, req.ApprovalID)
		return p, errcode.Wrap(errcode.CodePermissionDenied, "host change approval was not found", err)
	}
	if item.Requester != "" && item.Requester != client.Name {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval belongs to another client"}, item.ID)
		return p, errcode.New(errcode.CodePermissionDenied, "host change approval belongs to another client")
	}
	// Host changes additionally expire an approval once its original time
	// window has passed, even if a human already approved it; the request
	// must be previewed and approved again against fresh content.
	if !item.ExpiresAt.IsZero() && !a.now().Before(item.ExpiresAt) {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval expired"}, item.ID)
		return p, errcode.New(errcode.CodePermissionDenied, "host change approval has expired")
	}
	if item.Pending() {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval pending"}, item.ID)
		return p, &ApprovalRequiredError{ApprovalID: item.ID, Item: item}
	}
	if item.Status != approval.StatusApproved {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval not granted"}, item.ID)
		return p, errcode.New(errcode.CodePermissionDenied, "host change approval was not granted")
	}
	if item.PlanHash != p.Hash {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval does not match current content"}, item.ID)
		return conflictWith("host change approval does not match the current configuration", "approval content mismatch", "conflict")
	}
	if err := a.checkAuditHealth(ctx, audit.Record{
		Time: a.now(), Class: audit.ClassSecurity, Actor: actorOf(client),
		Action: "host.apply", Target: req.Kind, Decision: "allow", Result: "checking",
		ApprovalID: item.ID, Detail: map[string]string{"revision": p.Revision, "hash": p.Hash},
	}); err != nil {
		return p, err
	}
	if _, err := a.Approvals().Consume(ctx, item.ID, p.Hash); err != nil {
		if errors.Is(err, approval.ErrAlreadyUsed) {
			return conflictWith("host change approval has already been used", "approval already used", "conflict")
		}
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "ask", "denied", map[string]string{"reason": "approval not consumable"}, item.ID)
		return p, errcode.Wrap(errcode.CodePermissionDenied, "host change approval is not valid", err)
	}

	// Re-check the revision and the managed file right before replacing it so
	// an external edit between approval and write is never overwritten.
	if err := a.Reload(ctx); err != nil {
		return HostChangePreview{}, errcode.Wrap(errcode.CodeConfigInvalid, "reload configuration", err)
	}
	if a.revision() != state.revision {
		return conflictWith("configuration changed after approval", "configuration revision changed", "conflict")
	}
	managedPath := filepath.Clean(a.managedHostsPath())
	curManaged, curExists, err := readManagedFile(managedPath)
	if err != nil {
		return conflictWith("managed host catalog could not be read", "managed catalog unreadable", "conflict")
	}
	if curExists != state.exists || !bytes.Equal(curManaged, state.before) {
		return conflictWith("managed host catalog changed after approval", "managed catalog changed", "conflict")
	}
	if err := os.MkdirAll(filepath.Dir(managedPath), 0o700); err != nil {
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "allow", "error", map[string]string{"reason": "create managed catalog directory"}, item.ID)
		return p, errcode.Wrap(errcode.CodeConfigInvalid, "create managed host catalog directory", err)
	}
	if err := writeFileAtomic(managedPath, state.after); err != nil {
		_ = os.Remove(managedPath + ".tmp")
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "allow", "error", map[string]string{"reason": "write managed catalog"}, item.ID)
		return p, errcode.Wrap(errcode.CodeConfigInvalid, "write managed host catalog", err)
	}
	if err := a.Reload(ctx); err != nil {
		// Roll back so a failed reload never leaves the host change half applied.
		var restoreErr error
		if state.exists {
			restoreErr = writeFileAtomic(managedPath, state.before)
		} else {
			if rmErr := os.Remove(managedPath); rmErr != nil && !os.IsNotExist(rmErr) {
				restoreErr = rmErr
			}
		}
		_ = a.Reload(ctx)
		a.auditHostChange(ctx, client, "host.apply", req.Kind, "allow", "error", map[string]string{"reason": "reload after write"}, item.ID)
		if restoreErr != nil {
			return p, errcode.Wrap(errcode.CodeConfigInvalid, "host change reload failed and rollback failed", err)
		}
		return p, errcode.Wrap(errcode.CodeConfigInvalid, "host change reload failed and was rolled back", err)
	}
	applied := p
	applied.Applied = true
	applied.Revision = a.revision()
	a.auditHostChange(ctx, client, "host.apply", req.Kind, "allow", "ok", map[string]string{
		"revision": applied.Revision, "hash": p.Hash,
		"added": fmt.Sprint(p.Added), "updated": fmt.Sprint(p.Updated), "deleted": fmt.Sprint(p.Deleted),
	}, item.ID)
	return applied, nil
}

func readManagedFile(path string) ([]byte, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return data, true, nil
}

func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".managed-*.yaml")
	if err != nil {
		return err
	}
	tmp := f.Name()
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	if err := f.Chmod(0o600); err != nil {
		cleanup()
		return err
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
