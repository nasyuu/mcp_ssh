package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"mssh/internal/audit"
	"mssh/internal/config"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/vault"
)

// ChangeCredential authenticates a local operator before any change.
func (a *App) ChangeCredential(ctx context.Context, who policy.ClientInfo, op string, p cred.ChangeRequest) (err error) {
	r := p.Ref
	defer func() {
		result := "ok"
		if err != nil {
			result = "error"
		}
		a.logRecord(ctx, audit.Record{Class: audit.ClassSecurity, Actor: actorOf(who), Time: a.now(), Action: "credential." + op, Target: r.Target, RemoteUser: r.User, Result: result})
	}()
	if !who.Human || who.Kind != "cli" {
		return errcode.ErrPermissionDenied
	}
	if !p.ValidBinding() || len(p.Secret) > 65536 || (op == "delete" && (!p.Confirm || len(p.Secret) != 0)) || (op != "delete" && len(p.Secret) == 0) {
		return errcode.ErrInvalidArgument
	}
	if a.creds.CheckLock() != nil || a.Locked() {
		return errcode.ErrCredentialLocked
	}
	store, ok := a.vault.(*vault.FileStore)
	if !ok {
		return errcode.New(errcode.CodeUnavailable, "credential management requires the file vault")
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	h, ok := a.hosts.Get(r.Target)
	if !ok || (r.Stage == "ssh" && h.User != "" && h.User != r.User) {
		return errcode.ErrPermissionDenied
	}
	req := policy.Request{Action: policy.ActionHostRead, Client: who, Host: policy.HostInfo{Name: h.Name, Address: h.Address, Groups: a.hosts.GroupsFor(h.Name)}, Identity: h.User}
	if a.engine.Decide(req).Effect != policy.Allow {
		return errcode.ErrPermissionDenied
	}
	req.Action = policy.ActionCredentialManage
	req.Identity = r.User
	req.Credential = string(r.Kind) + ":" + r.Name
	req.Resource = r.Stage
	if a.engine.Decide(req).Effect != policy.Allow {
		return errcode.ErrPermissionDenied
	}
	switch op {
	case "delete":
		count := credentialUses(a.snap.Config, r.Name)
		err = store.Remove(ctx, r, p.Passphrase, count > 0)
		if errors.Is(err, vault.ErrReferenced) {
			return errcode.New(errcode.CodeFileConflict, fmt.Sprintf("credential in use by %d reference(s) in active configuration", count))
		}
	case "add":
		err = store.Add(ctx, r, p.Secret, p.Passphrase)
	case "rotate":
		err = store.Rotate(ctx, r, p.Secret, p.Passphrase)
	default:
		return errcode.ErrInvalidArgument
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrNotFound):
		return errcode.New(errcode.CodeNotFound, "credential not found")
	case errors.Is(err, vault.ErrUnbound):
		return errcode.ErrPermissionDenied
	case errors.Is(err, vault.ErrExists):
		return errcode.New(errcode.CodeFileConflict, "credential already exists")
	case errors.Is(err, vault.ErrWrongPassphrase):
		return errcode.ErrAuthFailed
	case errors.Is(err, vault.ErrLocked):
		return errcode.ErrCredentialLocked
	case errors.Is(err, vault.ErrInvalidRef):
		return errcode.ErrInvalidArgument
	default:
		return errcode.New(errcode.CodeInternal, "credential change failed")
	}
}

// Count references conservatively by name because login templates omit kind.
func credentialUses(cfg *config.Config, name string) int {
	marker := "${credential:" + name + "}"
	n := 0
	count := func(field string) {
		if field == name {
			n++
		} else {
			n += strings.Count(field, marker)
		}
	}
	for _, h := range cfg.Hosts {
		c := h.Credentials
		for _, v := range []string{c.Password, c.PrivateKey, c.KeyPassphrase, c.Agent, c.Certificate, c.Interactive, c.MFA} {
			count(v)
		}
	}
	for _, profile := range cfg.LoginProfiles {
		for _, step := range profile.Steps {
			count(step.Credential)
			n += strings.Count(step.Send, marker)
			for _, branch := range step.Branches {
				count(branch.Credential)
				n += strings.Count(branch.Send, marker)
			}
		}
	}
	return n
}
