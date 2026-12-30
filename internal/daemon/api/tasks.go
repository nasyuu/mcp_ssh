package api

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"mssh/internal/app"
	"mssh/internal/errcode"
	"mssh/internal/policy"
	"mssh/internal/task"
	"mssh/internal/transfer"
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
	s.route("task.get", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			TaskID string `json:"task_id"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.taskGetFor(ctx, p.TaskID, who)
	})
	s.route("task.list", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TaskFilter](raw)
		if err != nil {
			return nil, err
		}
		return s.taskList(ctx, who, p), nil
	})
	s.route("task.output", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[taskOutputParams](raw)
		if err != nil {
			return nil, err
		}
		return s.taskOutput(ctx, who, p)
	})
	s.route("task.cancel", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.CancelRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.taskCancel(ctx, who, p)
	})
	s.route("task.input", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[wire.TaskInputRequest](raw)
		if err != nil {
			return nil, err
		}
		return s.taskInput(ctx, who, p)
	})
	s.route("task.wait", false, func(ctx context.Context, who policy.ClientInfo, raw json.RawMessage) (any, error) {
		p, err := decode[struct {
			TaskID         string `json:"task_id"`
			TimeoutSeconds int    `json:"timeout_seconds"`
		}](raw)
		if err != nil {
			return nil, err
		}
		return s.taskWait(ctx, who, p.TaskID, p.TimeoutSeconds)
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

func (s *API) taskInput(ctx context.Context, who policy.ClientInfo, req wire.TaskInputRequest) (*wire.TaskInfo, error) {
	if req.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	if req.Input == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "input is required")
	}
	if eng := s.a.Tasks(); eng != nil {
		if t, ok := eng.Get(task.ID(req.TaskID)); ok && !canAccessTask(t, who) {
			return nil, errcode.New(errcode.CodePermissionDenied, "task "+req.TaskID+" belongs to another client")
		}
		if err := eng.Input(ctx, task.ID(req.TaskID), req.Input, req.Secret); err == nil {
			return s.taskGetFor(ctx, req.TaskID, who)
		} else if !errors.Is(err, task.ErrNotFound) {
			if errors.Is(err, task.ErrInvalidState) || errors.Is(err, task.ErrInvalidSpec) {
				return nil, errcode.Wrap(errcode.CodeInvalidArgument, "task "+req.TaskID+" does not accept input", err)
			}
			return nil, err
		}
	}
	if _, ok, err := s.transferJobForTask(ctx, req.TaskID); err != nil {
		return nil, err
	} else if ok {
		// Transfer jobs have no interactive input; say so instead of
		// reporting "not found" for a task the caller can inspect.
		return nil, errcode.New(errcode.CodeInvalidArgument, "task "+req.TaskID+" does not accept input")
	}
	return nil, notFound("task " + req.TaskID + " not found")
}

func canAccessTask(t task.Task, who policy.ClientInfo) bool {
	if who.Human {
		return true
	}
	return t.Client == who.Name || (who.ID != "" && t.Client == who.ID)
}

func (s *API) taskGetFor(ctx context.Context, id string, who policy.ClientInfo) (*wire.TaskInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	if eng := s.a.Tasks(); eng != nil {
		if t, ok := eng.Get(task.ID(id)); ok {
			if !canAccessTask(t, who) {
				return nil, errcode.New(errcode.CodePermissionDenied, "task "+id+" belongs to another client")
			}
			info := taskInfo(t)
			return &info, nil
		}
	}
	if job, ok, err := s.transferJobForTask(ctx, id); err != nil {
		return nil, err
	} else if ok {
		return transferTaskInfo(job, who.Name), nil
	}
	return nil, notFound("task " + id + " not found")
}

func (s *API) taskList(ctx context.Context, who policy.ClientInfo, f wire.TaskFilter) []wire.TaskInfo {
	out := []wire.TaskInfo{}
	if eng := s.a.Tasks(); eng != nil {
		tasks := eng.List(task.Filter{Client: f.Client, Target: f.Target, Status: task.Status(f.Status)})
		for _, t := range tasks {
			if !canAccessTask(t, who) {
				continue
			}
			out = append(out, taskInfo(t))
		}
	}
	for _, job := range s.a.TransferJobs("") {
		if !job.OwnedBy(ctx) || (f.Client != "" && f.Client != who.Name) {
			continue
		}
		// Transfer jobs are not bound to a host target and use the unified
		// task status vocabulary (completed maps to succeeded).
		info := transferTaskInfo(job, who.Name)
		if f.Target != "" || (f.Status != "" && f.Status != info.Status) {
			continue
		}
		out = append(out, *info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *API) taskOutput(ctx context.Context, who policy.ClientInfo, p taskOutputParams) (*wire.TaskOutput, error) {
	if p.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	if eng := s.a.Tasks(); eng != nil {
		if t, ok := eng.Get(task.ID(p.TaskID)); ok && !canAccessTask(t, who) {
			return nil, errcode.New(errcode.CodePermissionDenied, "task "+p.TaskID+" belongs to another client")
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
			if !errors.Is(err, task.ErrNotFound) {
				return nil, err
			}
		} else {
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
	}
	if job, ok, err := s.transferJobForTask(ctx, p.TaskID); err != nil {
		return nil, err
	} else if ok {
		return transferTaskOutput(job), nil
	}
	return nil, notFound("task " + p.TaskID + " not found")
}

func (s *API) taskCancel(ctx context.Context, who policy.ClientInfo, req wire.CancelRequest) (*wire.TaskInfo, error) {
	if req.TaskID == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	mode := req.Mode
	if mode == "" {
		mode = task.ModeInterrupt
	}
	if eng := s.a.Tasks(); eng != nil {
		if t, ok := eng.Get(task.ID(req.TaskID)); ok && !canAccessTask(t, who) {
			return nil, errcode.New(errcode.CodePermissionDenied, "task "+req.TaskID+" belongs to another client")
		}
		t, err := eng.Cancel(ctx, task.ID(req.TaskID), mode)
		if err == nil {
			info := taskInfo(t)
			return &info, nil
		}
		if !errors.Is(err, task.ErrNotFound) {
			if errors.Is(err, task.ErrNotCancellable) {
				return nil, errcode.Wrap(errcode.CodeInvalidArgument, "task "+req.TaskID+" is already terminal", err)
			}
			return nil, err
		}
	}
	job, ok, err := s.transferJobForTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notFound("task " + req.TaskID + " not found")
	}
	switch mode {
	case task.ModeInterrupt, task.ModeTerminate, task.ModeKill:
	case task.ModeDetach:
		return nil, errcode.New(errcode.CodeCapabilityUnavailable, "transfer task "+req.TaskID+" does not support cancel mode detach")
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "cancel mode must be interrupt, terminate, kill or detach")
	}
	switch job.Status {
	case transfer.StatusCompleted, transfer.StatusFailed, transfer.StatusCancelled:
		return nil, errcode.New(errcode.CodeInvalidArgument, "task "+req.TaskID+" is already terminal")
	}
	updated, err := s.a.CancelTransferJob(req.TaskID)
	if err != nil {
		if errcode.Code(err) == errcode.CodeNotFound {
			return nil, notFound("task " + req.TaskID + " not found")
		}
		if errcode.Code(err) == errcode.CodeInvalidArgument {
			return nil, errcode.New(errcode.CodeInvalidArgument, "task "+req.TaskID+" is already terminal")
		}
		return nil, err
	}
	return transferTaskInfo(updated, who.Name), nil
}

func (s *API) taskWait(ctx context.Context, who policy.ClientInfo, id string, timeoutSeconds int) (*wire.TaskInfo, error) {
	if id == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "task_id is required")
	}
	if timeoutSeconds <= 0 {
		timeoutSeconds = 30
	}
	wctx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSeconds)*time.Second)
	defer cancel()
	if eng := s.a.Tasks(); eng != nil {
		if t, ok := eng.Get(task.ID(id)); ok && !canAccessTask(t, who) {
			return nil, errcode.New(errcode.CodePermissionDenied, "task "+id+" belongs to another client")
		}
		t, err := eng.Wait(wctx, task.ID(id))
		if err == nil {
			info := taskInfo(t)
			return &info, nil
		}
		if !errors.Is(err, task.ErrNotFound) && errcode.Code(err) != errcode.CodeNotFound {
			if errors.Is(err, context.DeadlineExceeded) {
				if cur, ok := eng.Get(task.ID(id)); ok {
					info := taskInfo(cur)
					return &info, nil
				}
			}
			return nil, err
		}
	}
	job, ok, err := s.transferJobForTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, notFound("task " + id + " not found")
	}
	_ = job
	cur, werr := s.a.WaitTransferJob(wctx, id)
	if werr != nil {
		if errors.Is(werr, context.DeadlineExceeded) {
			return transferTaskInfo(cur, who.Name), nil
		}
		if errcode.Code(werr) == errcode.CodeNotFound {
			return nil, notFound("task " + id + " not found")
		}
		return nil, werr
	}
	return transferTaskInfo(cur, who.Name), nil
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
