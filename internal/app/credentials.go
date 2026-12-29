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
	changes, changeErr := credentialChangesFor(a.vault)
	if changeErr != nil {
		return changeErr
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
		err = changes.remove(ctx, r, p.Passphrase, count > 0)
		if errors.Is(err, vault.ErrReferenced) {
			return errcode.New(errcode.CodeFileConflict, fmt.Sprintf("credential in use by %d reference(s) in active configuration", count))
		}
	case "add":
		err = changes.add(ctx, r, p.Secret, p.Passphrase)
	case "rotate":
		err = changes.rotate(ctx, r, p.Secret, p.Passphrase)
	default:
		return errcode.ErrInvalidArgument
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errKeychainPassphraseNotAccepted):
		return errcode.New(errcode.CodeInvalidArgument, "the system keychain does not accept a vault passphrase")
	case errors.Is(err, vault.ErrOperatorCancelled):
		return errcode.New(errcode.CodePermissionDenied, "operator verification cancelled")
	case errors.Is(err, vault.ErrOperatorUnavailable):
		return errcode.New(errcode.CodeUnavailable, "operator verification unavailable")
	case errors.Is(err, vault.ErrOperatorFailed):
		return errcode.New(errcode.CodeAuthFailed, "operator verification failed")
	case errors.Is(err, vault.ErrInvalidOperator):
		return errcode.ErrInvalidArgument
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

// errKeychainPassphraseNotAccepted rejects a vault passphrase supplied for a
// system-keychain change. The system keychain has no master passphrase: the
// operating system verifies the operator, so a non-empty value is not proof
// of identity and must not be silently ignored.
var errKeychainPassphraseNotAccepted = errors.New("app: system keychain changes do not accept a vault passphrase")

// credentialChanges is the verified change surface shared by the file store
// and the system keychain (Q143).
type credentialChanges interface {
	add(ctx context.Context, ref vault.Ref, secret, pass []byte) error
	rotate(ctx context.Context, ref vault.Ref, secret, pass []byte) error
	remove(ctx context.Context, ref vault.Ref, pass []byte, inUse bool) error
}

// credentialChangesFor selects the change adapter for the active store.
func credentialChangesFor(store credVault) (credentialChanges, error) {
	switch s := store.(type) {
	case *vault.FileStore:
		return fileCredentialChanges{s}, nil
	case *vault.KeychainStore:
		return keychainCredentialChanges{s}, nil
	default:
		return nil, errcode.New(errcode.CodeUnavailable, "credential management requires the file vault or the system keychain")
	}
}

type fileCredentialChanges struct{ store *vault.FileStore }

func (c fileCredentialChanges) add(ctx context.Context, ref vault.Ref, secret, pass []byte) error {
	return c.store.Add(ctx, ref, secret, pass)
}
func (c fileCredentialChanges) rotate(ctx context.Context, ref vault.Ref, secret, pass []byte) error {
	return c.store.Rotate(ctx, ref, secret, pass)
}
func (c fileCredentialChanges) remove(ctx context.Context, ref vault.Ref, pass []byte, inUse bool) error {
	return c.store.Remove(ctx, ref, pass, inUse)
}

type keychainCredentialChanges struct{ store *vault.KeychainStore }

func (c keychainCredentialChanges) add(ctx context.Context, ref vault.Ref, secret, pass []byte) error {
	if len(pass) != 0 {
		return errKeychainPassphraseNotAccepted
	}
	return c.store.Add(ctx, ref, secret)
}
func (c keychainCredentialChanges) rotate(ctx context.Context, ref vault.Ref, secret, pass []byte) error {
	if len(pass) != 0 {
		return errKeychainPassphraseNotAccepted
	}
	return c.store.Rotate(ctx, ref, secret)
}
func (c keychainCredentialChanges) remove(ctx context.Context, ref vault.Ref, pass []byte, inUse bool) error {
	if len(pass) != 0 {
		return errKeychainPassphraseNotAccepted
	}
	return c.store.Remove(ctx, ref, inUse)
}

// CredentialBackend reports the credential store in use: "system" for the
// operating system keychain, "file" for the encrypted file store and "" for
// an unknown store.
func (a *App) CredentialBackend() string {
	switch a.vault.(type) {
	case *vault.FileStore:
		return "file"
	case *vault.KeychainStore:
		return "system"
	default:
		return ""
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
