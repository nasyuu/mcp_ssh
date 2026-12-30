package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/cred"
	"mssh/internal/errcode"
	"mssh/internal/event"
	"mssh/internal/host"
	"mssh/internal/login"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/termx"
	"mssh/internal/vault"
)

// SessionRequest describes a session the caller wants to open.
type SessionRequest struct {
	// Spec is the target: host name, alias, IP/CIDR match, user@ip.
	Spec string
	Call host.Call
	// Client identifies the caller for policy and ownership.
	Client policy.ClientInfo
	// Name, Purpose and Tags are recorded with the session.
	Name    string
	Purpose string
	Tags    map[string]string
	Pinned  bool
	// TTL is the authorisation deadline; 0 means no deadline.
	TTL      time.Duration
	Encoding string
	Tmux     string
	// LoginProfile names a configured profile whose steps run after the
	// base login.
	LoginProfile string
	// Login is an already instantiated profile (Q44 quick-command
	// templates); it takes precedence over LoginProfile.
	Login *config.LoginProfile
	// ApprovalID references an earlier approval of session.open.
	ApprovalID string
}

// NewSession authorises and opens a persistent shell session (Q20, Q22).
// The policy decision precedes any credential resolution; a locked
// credential store refuses the request before a connection is attempted.
func (a *App) NewSession(ctx context.Context, req SessionRequest) (*session.Session, error) {
	a.mu.RLock()
	hosts, cfg, sessions := a.hosts, a.snap.Config, a.sessions
	a.mu.RUnlock()
	if hosts == nil || sessions == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	target, err := hosts.Resolve(req.Spec, req.Call)
	if err != nil {
		return nil, connect.ClassifyTargetError(err)
	}
	if a.creds.Locked() {
		return nil, errcode.New(errcode.CodeCredentialLocked, "credential store is locked")
	}
	auth, err := a.Authorize(ctx, policy.Request{
		Action:   policy.ActionSessionOpen,
		Client:   req.Client,
		Host:     policy.HostInfo{Name: target.Name, Groups: target.Groups, Address: target.Address},
		Identity: target.Params.User,
		Shell:    policy.L1,
	}, Subject{Action: policy.ActionSessionOpen, Target: target.Name, User: target.Params.User, Detail: map[string]string{"address": target.Address}}, AuthorizeOptions{ApprovalID: req.ApprovalID, Reason: req.Purpose})
	if err != nil {
		return nil, err
	}
	_ = auth

	var profile *config.LoginProfile
	if req.Login != nil {
		profile = req.Login
	} else if req.LoginProfile != "" {
		for i := range cfg.LoginProfiles {
			if cfg.LoginProfiles[i].Name == req.LoginProfile {
				profile = &cfg.LoginProfiles[i]
				break
			}
		}
		if profile == nil {
			return nil, errcode.New(errcode.CodeInvalidArgument, "unknown login profile "+req.LoginProfile)
		}
	}
	open := session.OpenRequest{
		Spec:       req.Spec,
		Call:       req.Call,
		Client:     req.Client.Name,
		ClientInfo: req.Client,
		Name:       req.Name,
		Purpose:    req.Purpose,
		Tags:       req.Tags,
		Pinned:     req.Pinned,
		TTL:        req.TTL,
		Encoding:   req.Encoding,
		Tmux:       req.Tmux,
	}
	if profile != nil {
		// Privileged steps of a configured login profile are authorised
		// with the session (Q128): the operator confirms the profile once.
		if err := a.authorizeProfile(ctx, req.Client, target, *profile); err != nil {
			return nil, err
		}
		open.Prepare = a.loginPrepare(*profile)
	}
	ctx = WithClient(ctx, req.Client)
	// The connection layer re-checks policy for session.open; the grant
	// tells it the decision has already been made (and paid for).
	ctx = GrantContext(ctx, policy.Request{Action: policy.ActionSessionOpen, Client: req.Client}, Subject{Target: target.Name})
	s, err := sessions.Open(ctx, open)
	if err != nil {
		return nil, err
	}
	_, _ = a.events.Publish(ctx, "session:"+string(s.ID), event.KindSessionConnected, event.Origin{TargetID: s.Snapshot().Host}, map[string]any{"session": string(s.ID), "status": string(session.StatusReady)})
	return s, nil
}

// loginPrepare builds the PrepareFunc that runs a login profile on the
// fresh shell. Every credential used by a step is resolved for the session's
// target and the step's stage, and privileged steps pass the privilege
// approver before anything is sent (Q128).
func (a *App) loginPrepare(p config.LoginProfile) session.PrepareFunc {
	return func(ctx context.Context, sh *termx.Shell, target host.Target) ([]session.Layer, error) {
		state, err := login.Run(ctx, sh, login.Options{
			Target:           target,
			Profile:          &p,
			Secrets:          a.creds,
			ApprovePrivilege: a.privilegeApprover(target),
			StepTimeout:      defaultLoginStepTimeout,
			Now:              a.now,
			Logger:           a.log,
		})
		if err != nil {
			return nil, classifyLoginError(err)
		}
		layers := make([]session.Layer, 0, len(state.Layers))
		for _, l := range state.Layers {
			if l.Index == 0 {
				continue // the base layer is recorded by the manager
			}
			layers = append(layers, session.Layer{Index: l.Index, Kind: l.Kind, User: l.User, Host: l.Host, Cwd: l.Cwd, IdentityKnown: l.IdentityKnown, VerifiedAt: l.VerifiedAt})
		}
		return layers, nil
	}
}

// authorizeProfile authorises the identity changes a login profile will
// perform before the session is opened.
func (a *App) authorizeProfile(ctx context.Context, client policy.ClientInfo, target *host.Target, p config.LoginProfile) error {
	for _, step := range p.Steps {
		if step.Action != "su" && step.Action != "sudo" {
			continue
		}
		action, kind := policy.ActionPrivilegeSu, policy.PrivilegeSu
		if step.Action == "sudo" {
			action, kind = policy.ActionPrivilegeSudo, policy.PrivilegeSudo
			if step.User == "root" {
				action, kind = policy.ActionPrivilegeRoot, policy.PrivilegeRoot
			}
		}
		pr := policy.Request{Action: action, Privilege: kind, Identity: step.User, Client: client, Host: policy.HostInfo{Name: target.Name, Groups: target.Groups, Address: target.Address}, Shell: policy.L2}
		if _, err := a.Authorize(ctx, pr, Subject{Action: action, Target: target.Name, User: step.User, Detail: map[string]string{"profile": p.Name}}, AuthorizeOptions{Reason: "login profile " + p.Name + " switches to " + step.User}); err != nil {
			return err
		}
	}
	return nil
}

// defaultLoginStepTimeout bounds a login step without an explicit timeout.
const defaultLoginStepTimeout = 30 * time.Second

func (a *App) privilegeApprover(target host.Target) login.PrivilegeApprover {
	return func(ctx context.Context, pr login.PrivilegeRequest) (time.Time, error) {
		action := policy.ActionPrivilegeSu
		kind := policy.PrivilegeSu
		switch pr.Kind {
		case "sudo":
			action, kind = policy.ActionPrivilegeSudo, policy.PrivilegeSudo
		case "root":
			action, kind = policy.ActionPrivilegeRoot, policy.PrivilegeRoot
		}
		a.mu.RLock()
		engine := a.engine
		a.mu.RUnlock()
		// The client identity is attached by the session manager when the
		// request is about a live session; during the initial login the
		// session is not registered yet, so the request carries the
		// opener's identity from the context.
		client, _ := ctx.Value(clientKey{}).(policy.ClientInfo)
		prReq := policy.Request{Action: action, Privilege: kind, Identity: pr.User, Client: client, Host: policy.HostInfo{Name: target.Name, Groups: target.Groups, Address: target.Address}, Shell: policy.L2}
		if engine != nil {
			dec := engine.Decide(prReq)
			switch dec.Effect {
			case policy.Deny:
				return time.Time{}, errcode.New(errcode.CodePermissionDenied, dec.Reason)
			case policy.Allow:
				return time.Time{}, nil
			case policy.Ask:
				// The profile was authorised as a whole before the session
				// was opened (authorizeProfile); the step itself is only
				// checked for DENY here.
				return time.Time{}, nil
			}
		}
		return time.Time{}, errcode.New(errcode.CodePermissionDenied, "privilege change not authorised")
	}
}

// clientKey carries the opener's identity through the login context.
type clientKey struct{}

// WithClient attaches the client identity to a context used for login
// preparation.
func WithClient(ctx context.Context, c policy.ClientInfo) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// classifyLoginError maps login failures to stable error codes.
func classifyLoginError(err error) error {
	switch {
	case errors.Is(err, login.ErrVerificationFailed):
		return errcode.Wrap(errcode.CodeAuthFailed, "login verification failed", err)
	case errors.Is(err, login.ErrManualRequired):
		return errcode.Wrap(errcode.CodeHumanRequired, "login needs a human", err)
	case errors.Is(err, login.ErrCancelled):
		return errcode.Wrap(errcode.CodeUnavailable, "login cancelled", err)
	case errors.Is(err, login.ErrFailCondition):
		return errcode.Wrap(errcode.CodeConnectionFailed, "login fail condition matched", err)
	case errors.Is(err, login.ErrPrivilegeDenied):
		return errcode.New(errcode.CodePermissionDenied, "privilege change denied")
	case errors.Is(err, login.ErrStepFailed):
		return errcode.Wrap(errcode.CodeConnectionFailed, "login step failed", err)
	case errors.Is(err, vault.ErrLocked), errors.Is(err, vault.ErrWrongPassphrase):
		return errcode.Wrap(errcode.CodeCredentialLocked, "credential store is locked", err)
	case errors.Is(err, cred.ErrLockedIdle), errors.Is(err, cred.ErrUnattended):
		return errcode.Wrap(errcode.CodeCredentialLocked, "credential store is locked", err)
	default:
		return err
	}
}

// NormalizeSpec trims a target spec and rejects empty values.
func NormalizeSpec(spec string) (string, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return "", errcode.New(errcode.CodeInvalidArgument, "target is required")
	}
	return s, nil
}

// ClientFromContext returns the client bound to ctx by WithClient.
func ClientFromContext(ctx context.Context) (policy.ClientInfo, bool) {
	c, ok := ctx.Value(clientKey{}).(policy.ClientInfo)
	return c, ok
}
