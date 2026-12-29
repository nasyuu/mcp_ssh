package app

import (
	"context"
	"errors"

	"mssh/internal/audit"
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
	if !p.ValidBinding() || len(p.Secret) == 0 || len(p.Secret) > 65536 {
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
