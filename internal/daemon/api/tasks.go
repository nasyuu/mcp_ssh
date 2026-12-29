package api

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/task"
	"mssh/internal/wire"
)

func (s *API) taskRoutes() {
	s.route("task.exec", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.ExecRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.taskExec(ctx, who, p)
	})
	s.route("task.get", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			TaskID string `json:"task_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.taskGet(p.TaskID)
	})
	s.route("task.list", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TaskFilter](raw)
		if err != nil {
			return nil, err
		}
		return s.taskList(p), nil
	})
	s.route("task.output", false, func(_ context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[taskOutputParams](raw)
		if err != nil {
			return nil, err
		}
		return s.taskOutput(p)
	})
	s.route("task.cancel", false, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.CancelRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.taskCancel(ctx, p)
	})
	s.route("task.input", false, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TaskInputRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.taskInput(ctx, p)
	})
	s.route("task.wait", false, func(ctx context.Context, _ policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			TaskID         string `json:"task_id"`
			TimeoutSeconds int    `json:"timeout_seconds"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.taskWait(ctx, p.TaskID, p.TimeoutSeconds)
	})
}

type taskOutputParams struct {
	TaskID string          `json:"task_id"`
	Spec   wire.OutputSpec `json:"spec"`
}

func (s *API) taskExec(ctx context.Context, who policy.ClientInfo, req wire.ExecRequest) (*wire.TaskInfo, error) {
	switch req.Mode {
	case "", "sync", "async", "auto":
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "mode must be sync, async or auto")
	}
	if req.Session != "" && req.Target != "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "session_id and target are mutually exclusive")
	}
	if req.Session == "" && req.Target == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "session_id or target is required")
	}
	if req.Command == "" && len(req.Program) == 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "command or program is required")
	}
	if req.Command != "" && len(req.Program) > 0 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "command and program are mutually exclusive")
	}
	spec := task.Spec{
		Command:         req.Command,
		Argv:            req.Program,
		Cwd:             req.Cwd,
		Env:             req.Env,
		Stdin:           req.Stdin,
		PTY:             req.PTY,
		Encoding:        req.Encoding,
		Shell:           req.Shell,
		User:            req.User,
		Timeout:         time.Duration(req.Timeout) * time.Second,
		InputPattern:    req.InputPattern,
		CompletePattern: req.CompletePattern,
		Interactive:     req.Interactive,
	}
	if req.Session != "" {
		spec.Backend = task.BackendShell
		spec.Session = req.Session
	} else {
		spec.Backend = task.BackendExec
		spec.Target = req.Target
	}
	schedule := task.Schedule(req.Mode)
	t, err := s.a.SubmitTask(ctx, who, app.TaskRequest{
		Request: task.Request{
			Spec:           spec,
			IdempotencyKey: req.Idempotency,
			Schedule:       schedule,
		},
		ApprovalID: req.ApprovalID,
	})
	if err != nil {
		return nil, err
	}
	info := taskInfo(*t)
	return &info, nil
}

func (s *API) taskInput(ctx context.Context, req wire.TaskInputRequest) (*wire.TaskInfo, error) {
	if req.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	if req.Input == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "input is required")
	}
	eng := s.a.Tasks()
	if eng == nil {
		return nil, notFound("task " + req.TaskID + " not found")
	}
	if err := eng.Input(ctx, task.ID(req.TaskID), req.Input, req.Secret); err != nil {
		if errors.Is(err, task.ErrNotFound) {
			return nil, notFound("task " + req.TaskID + " not found")
		}
		if errors.Is(err, task.ErrInvalidState) || errors.Is(err, task.ErrInvalidSpec) {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "task "+req.TaskID+" does not accept input", err)
		}
		return nil, err
	}
	return s.taskGet(req.TaskID)
}

func (s *API) taskGet(id string) (*wire.TaskInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	eng := s.a.Tasks()
	if eng == nil {
		return nil, notFound("task " + id + " not found")
	}
	t, ok := eng.Get(task.ID(id))
	if !ok {
		return nil, notFound("task " + id + " not found")
	}
	info := taskInfo(t)
	return &info, nil
}

func (s *API) taskList(f wire.TaskFilter) []wire.TaskInfo {
	eng := s.a.Tasks()
	if eng == nil {
		return []wire.TaskInfo{}
	}
	tasks := eng.List(task.Filter{Client: f.Client, Target: f.Target, Status: task.Status(f.Status)})
	out := make([]wire.TaskInfo, 0, len(tasks))
	for _, t := range tasks {
		out = append(out, taskInfo(t))
	}
	return out
}

func (s *API) taskOutput(p taskOutputParams) (*wire.TaskOutput, error) {
	if p.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	eng := s.a.Tasks()
	if eng == nil {
		return nil, notFound("task " + p.TaskID + " not found")
	}
	mode := p.Spec.Mode
	if mode == "" {
		mode = task.ViewTail
	}
	view, err := eng.Output(task.ID(p.TaskID), task.ViewSpec{
		Mode:     mode,
		Lines:    p.Spec.Lines,
		Filter:   p.Spec.Filter,
		Cursor:   p.Spec.Cursor,
		MaxBytes: p.Spec.MaxBytes,
	})
	if err != nil {
		if errors.Is(err, task.ErrNotFound) {
			return nil, notFound("task " + p.TaskID + " not found")
		}
		return nil, err
	}
	done := false
	if t, ok := eng.Get(task.ID(p.TaskID)); ok {
		done = t.Status.Terminal()
	}
	bytes := view.Bytes
	if bytes == nil {
		bytes = []byte{}
	}
	return &wire.TaskOutput{
		Bytes:      bytes,
		NextCursor: view.NextCursor,
		Truncated:  view.Truncated,
		Done:       done,
	}, nil
}

func (s *API) taskCancel(ctx context.Context, req wire.CancelRequest) (*wire.TaskInfo, error) {
	if req.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	eng := s.a.Tasks()
	if eng == nil {
		return nil, notFound("task " + req.TaskID + " not found")
	}
	mode := req.Mode
	if mode == "" {
		mode = task.ModeInterrupt
	}
	t, err := eng.Cancel(ctx, task.ID(req.TaskID), mode)
	if err != nil {
		if errors.Is(err, task.ErrNotCancellable) {
			return nil, errcode.Wrap(errcode.CodeInvalidArgument, "task "+req.TaskID+" is already terminal", err)
		}
		if errors.Is(err, task.ErrNotFound) {
			return nil, notFound("task " + req.TaskID + " not found")
		}
		return nil, err
	}
	info := taskInfo(t)
	return &info, nil
}

func (s *API) taskWait(ctx context.Context, id string, timeoutSeconds int) (*wire.TaskInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	eng := s.a.Tasks()
	if eng == nil {
		return nil, notFound("task " + id + " not found")
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 30
	}
	wctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	t, err := eng.Wait(wctx, task.ID(id))
	if err != nil {
		if errors.Is(err, task.ErrNotFound) || errcode.Code(err) == errcode.CodeNotFound {
			return nil, notFound("task " + id + " not found")
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if cur, ok := eng.Get(task.ID(id)); ok {
				info := taskInfo(cur)
				return &info, nil
			}
		}
		return nil, err
	}
	info := taskInfo(t)
	return &info, nil
}

func taskInfo(t task.Task) wire.TaskInfo {
	backend := string(t.Spec.Backend)
	if backend == "" {
		if t.Spec.Session != "" {
			backend = string(task.BackendShell)
		} else {
			backend = string(task.BackendExec)
		}
	}
	info := wire.TaskInfo{
		ID:          string(t.ID),
		Parent:      string(t.Parent),
		Client:      t.Client,
		Session:     t.Spec.Session,
		Target:      t.Spec.Target,
		Command:     t.Spec.Command,
		Program:     t.Spec.Argv,
		Backend:     backend,
		Status:      string(t.Status),
		RemoteState: t.RemoteState,
		CreatedAt:   t.CreatedAt,
		ExitCode:    t.ExitCode,
		Signaled:    t.Signaled,
		Signal:      t.Signal,
		Error:       t.Error,
		Truncated:   t.OutputTruncated,
		OutputBytes: t.OutputBytes,
		Detached:    t.Detached,
		CompletedBy: t.CompletedBy,
	}
	if !t.StartedAt.IsZero() {
		v := t.StartedAt
		info.StartedAt = &v
	}
	if !t.FinishedAt.IsZero() {
		v := t.FinishedAt
		info.FinishedAt = &v
	}
	return info
}
