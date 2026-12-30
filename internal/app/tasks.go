package app

import (
	"context"
	"io"
	"sync"

	"mssh/internal/audit"
	"mssh/internal/connect"
	"mssh/internal/errcode"
	"mssh/internal/executor"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/task"
)

// TaskAction is the policy action every task submission is authorised with.
const TaskAction = policy.ActionTaskExec

// TaskExecutor routes tasks to the exec executor (a channel per task on a
// pooled transport) or to a persistent session's shell. It always reads the
// application's current services, which are rebound on configuration reload.
type TaskExecutor struct {
	app *App

	exec  *executor.Exec
	shell *executor.Shell

	mu      sync.Mutex
	clients map[string]policy.ClientInfo
}

// RegisterClient remembers the identity behind a client name so executors,
// which only see the task's client name, can act on its behalf.
func (x *TaskExecutor) RegisterClient(c policy.ClientInfo) {
	x.mu.Lock()
	x.clients[c.Name] = c
	x.mu.Unlock()
}

// client resolves a client name; a name registered by a human session and
// an agent with the same name resolves to the most recent registration.
func (x *TaskExecutor) client(name string) (policy.ClientInfo, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	c, ok := x.clients[name]
	return c, ok
}

// NewTaskExecutor returns the router for app. The two concrete executors
// are created once so their in-flight bookkeeping is shared by Exec and
// Interrupt; they reach the application's current services through
// DialTask and SessionShell.
func NewTaskExecutor(app *App) *TaskExecutor {
	return &TaskExecutor{
		app:     app,
		exec:    executor.NewExec(app.DialTask),
		shell:   executor.NewShell(app.SessionShell),
		clients: map[string]policy.ClientInfo{},
	}
}

// Backend implements task.Executor: the router accepts every backend it can
// serve.
func (x *TaskExecutor) Backend() task.Backend { return task.BackendMulti }

// Exec implements task.Executor.
func (x *TaskExecutor) Exec(ctx context.Context, spec task.Spec) (task.Result, error) {
	ctx = x.bind(ctx)
	switch spec.Backend {
	case task.BackendShell:
		return x.shell.Exec(ctx, spec)
	case task.BackendTransfer:
		return task.Result{}, errcode.New(errcode.CodeCapabilityUnavailable, "transfer tasks are not available yet")
	default:
		return x.exec.Exec(ctx, spec)
	}
}

// ExecStream implements task.Streamer: output becomes readable while the
// task is running.
func (x *TaskExecutor) ExecStream(ctx context.Context, spec task.Spec, out io.Writer) (task.Result, error) {
	ctx = x.bind(ctx)
	switch spec.Backend {
	case task.BackendShell:
		return x.shell.ExecStream(ctx, spec, out)
	case task.BackendTransfer:
		return task.Result{}, errcode.New(errcode.CodeCapabilityUnavailable, "transfer tasks are not available yet")
	default:
		return x.exec.ExecStream(ctx, spec, out)
	}
}

// bind re-attaches the submitting client: the engine runs the task from its
// own context, while dialling and session access are authorised per client.
func (x *TaskExecutor) bind(ctx context.Context) context.Context {
	if id, ok := task.IDFromContext(ctx); ok {
		if eng := x.app.Tasks(); eng != nil {
			if t, ok := eng.Get(id); ok {
				if c, ok := x.client(t.Client); ok {
					ctx = WithClient(ctx, c)
				}
			}
		}
	}
	return ctx
}

// SendInput implements task.Inputter: route the input to the executor
// that owns the in-flight task.
func (x *TaskExecutor) SendInput(id task.ID, b []byte, secret bool) error {
	eng := x.app.Tasks()
	if eng == nil {
		return errcode.Wrap(errcode.CodeInvalidArgument, "task engine is unavailable", task.ErrInvalidState)
	}
	t, ok := eng.Get(id)
	if !ok {
		return task.ErrNotFound
	}
	if t.Spec.Session != "" || t.Spec.Backend == task.BackendShell {
		return x.shell.SendInput(id, b, secret)
	}
	return x.exec.SendInput(id, b, secret)
}

// SendSecret implements task.SecretInputter.
func (x *TaskExecutor) SendSecret(id task.ID, b []byte) error {
	return x.SendInput(id, b, true)
}

// Interrupt implements task.Executor.
func (x *TaskExecutor) Interrupt(id task.ID, mode string) (bool, error) {
	// The exec and shell executors each only know their own in-flight
	// tasks; ask both (an unknown id is a no-op) and let the one that
	// owns the id answer.
	shellConfirmed, shellErr := x.shell.Interrupt(id, mode)
	execConfirmed, execErr := x.exec.Interrupt(id, mode)
	if shellErr != nil {
		return shellConfirmed, shellErr
	}
	if execErr != nil {
		return execConfirmed, execErr
	}
	return shellConfirmed || execConfirmed, nil
}

// Tasks returns the application's task engine.
func (a *App) Tasks() *task.Engine {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tasks
}

// TaskRequest is a task submission together with the approval that may
// authorise it.
type TaskRequest struct {
	task.Request
	// ApprovalID references an approval granted for this submission.
	ApprovalID string
}

// SubmitTask authorises and records a task submission. The caller's policy
// decision is taken before the task engine sees the request; an ASK decision
// queues an approval and returns ApprovalRequiredError unless the request
// carries a matching ApprovalID.
func (a *App) SubmitTask(ctx context.Context, client policy.ClientInfo, req TaskRequest) (*task.Task, error) {
	a.mu.RLock()
	hosts, engine, taskExec := a.hosts, a.tasks, a.taskExec
	a.mu.RUnlock()
	if hosts == nil || engine == nil {
		return nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	spec := req.Spec
	if spec.Target == "" && spec.Session != "" {
		s, err := a.Sessions().Get(session.ID(spec.Session))
		if err != nil {
			return nil, errcode.Wrap(errcode.CodeSessionExpired, "unknown session "+spec.Session, err)
		}
		if !taskClientMatches(s.Client(), client) {
			return nil, errcode.New(errcode.CodePermissionDenied, "session "+spec.Session+" is owned by another client")
		}
		spec.Target = s.Snapshot().Host
	}
	if spec.Target == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task target is required")
	}
	target, err := hosts.Resolve(spec.Target, host.Call{User: spec.User})
	if err != nil {
		return nil, connect.ClassifyTargetError(err)
	}
	if a.creds.Locked() {
		return nil, errcode.New(errcode.CodeCredentialLocked, "credential store is locked")
	}
	an := analyzeSpec(spec)
	if _, err := a.Authorize(ctx, policy.Request{
		Action:    TaskAction,
		Client:    client,
		Host:      policy.HostInfo{Name: target.Name, Groups: target.Groups, Address: target.Address},
		Identity:  target.Params.User,
		Shell:     an.Level,
		Privilege: an.Priv,
		HighRisk:  an.HighRisk,
	}, Subject{Action: TaskAction, Target: target.Name, User: target.Params.User, Detail: map[string]string{"command": an.Summary}}, AuthorizeOptions{ApprovalID: req.ApprovalID, Reason: "task"}); err != nil {
		return nil, err
	}
	req.Spec = spec
	req.Client = client.Name
	if req.Domain == "" {
		req.Domain = client.Principal() + "\x00" + string(spec.Backend) + "\x00" + target.Name
	}
	req.Approved = true
	taskExec.RegisterClient(client)
	ctx = WithClient(ctx, client)
	t, err := engine.Submit(ctx, req.Request)
	if err != nil {
		return nil, err
	}
	if err := a.Audit().Log(ctx, audit.Record{
		Class:      audit.ClassOps,
		Actor:      audit.Actor{ClientID: client.Name, ClientKind: client.Kind},
		Action:     TaskAction,
		Target:     target.Name,
		RemoteUser: target.Params.User,
		Decision:   "allow",
		Result:     "task " + string(t.ID) + " submitted",
		TaskID:     string(t.ID),
	}); err != nil {
		a.log.Warn("audit log failed", "error", err)
	}
	return t, nil
}

// DialTask resolves a target and opens (or reuses) a connection for an exec
// task on behalf of the client bound to ctx.
func (a *App) DialTask(ctx context.Context, target, user string) (executor.ExecConn, func(), error) {
	client, ok := ClientFromContext(ctx)
	if !ok {
		return nil, nil, errcode.New(errcode.CodePermissionDenied, "no client on context")
	}
	a.mu.RLock()
	hosts, conn := a.hosts, a.connect
	a.mu.RUnlock()
	if hosts == nil || conn == nil {
		return nil, nil, errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	call := host.Call{User: user}
	if _, err := hosts.Resolve(target, call); err != nil {
		return nil, nil, connect.ClassifyTargetError(err)
	}
	c, err := conn.Dial(ctx, target, call, client)
	if err != nil {
		return nil, nil, err
	}
	return c, func() { _ = c.Release() }, nil
}

// SessionShell returns the shell of a session for a shell task. Only the
// session's owner may run tasks in it.
func (a *App) SessionShell(ctx context.Context, id string) (executor.ShellHandle, error) {
	client, ok := ClientFromContext(ctx)
	if !ok {
		return nil, errcode.New(errcode.CodePermissionDenied, "no client on context")
	}
	s, err := a.Sessions().Get(session.ID(id))
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeSessionExpired, "unknown session "+id, err)
	}
	if !taskClientMatches(s.Client(), client) {
		return nil, errcode.New(errcode.CodePermissionDenied, "session "+id+" is owned by another client")
	}
	return executor.SessionShell{S: s}, nil
}

func taskClientMatches(owner, caller policy.ClientInfo) bool {
	return owner.Name == caller.Name && owner.Kind == caller.Kind
}

// taskCommandSummary keeps a short, secret-free description of the task for
// audit and approval subjects.

var _ task.Executor = (*TaskExecutor)(nil)
