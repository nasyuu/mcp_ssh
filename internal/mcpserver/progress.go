package mcpserver

import (
	"context"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/wire"
)

// progressCtxKey carries the caller's progress token so long-running tool
// handlers can emit notifications/progress while they wait (Q158). Clients
// that send no progress token simply receive the final result.
type progressCtxKey struct{}

// progressEmitter sends progress notifications for one tool call.
type progressEmitter struct {
	session *mcp.ServerSession
	token   any
}

func withProgress(ctx context.Context, session *mcp.ServerSession, token any) context.Context {
	if session == nil || token == nil {
		return ctx
	}
	return context.WithValue(ctx, progressCtxKey{}, &progressEmitter{session: session, token: token})
}

func progressFrom(ctx context.Context) *progressEmitter {
	p, _ := ctx.Value(progressCtxKey{}).(*progressEmitter)
	if p == nil || p.token == nil {
		return nil
	}
	return p
}

// notify emits one progress notification. Failures are ignored: progress is
// advisory and the final tool result remains authoritative.
func (p *progressEmitter) notify(ctx context.Context, progress, total float64, message string) {
	if p == nil {
		return
	}
	nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_ = p.session.NotifyProgress(nctx, &mcp.ProgressNotificationParams{
		ProgressToken: p.token,
		Progress:      progress,
		Total:         total,
		Message:       message,
	})
}

// taskTerminal reports whether a task status is final.
func taskTerminal(status string) bool {
	switch status {
	case "succeeded", "failed", "cancelled", "timed_out", "denied", "unknown":
		return true
	}
	return false
}

// waitTask waits for a task to finish while emitting progress notifications
// when the caller supplied a progress token. Without a token this is one
// backend wait call; with a token, the wait is split into one-second slices
// so a client can observe liveness before the task finishes (Q158).
func (s *Server) waitTask(ctx context.Context, id string, timeout time.Duration) (*wire.TaskInfo, map[string]any, error) {
	pe := progressFrom(ctx)
	if pe == nil || timeout <= time.Second {
		info, err := s.backend.TaskWait(ctx, id, timeout)
		if err != nil {
			return nil, nil, err
		}
		return info, taskMeta(info), nil
	}
	start := time.Now()
	var last *wire.TaskInfo
	for {
		remaining := timeout - time.Since(start)
		if remaining <= 0 {
			break
		}
		chunk := time.Second
		if remaining < chunk {
			chunk = remaining
		}
		t0 := time.Now()
		info, err := s.backend.TaskWait(ctx, id, chunk)
		if err != nil {
			return nil, nil, err
		}
		last = info
		if taskTerminal(info.Status) {
			return info, taskMeta(info), nil
		}
		if spent := time.Since(t0); spent < chunk/2 {
			select {
			case <-ctx.Done():
				return nil, nil, ctx.Err()
			case <-time.After(chunk/2 - spent):
			}
		}
		pe.notify(ctx, time.Since(start).Seconds(), timeout.Seconds(), "task "+info.Status)
	}
	if last != nil {
		return last, taskMeta(last), nil
	}
	info, err := s.backend.TaskWait(ctx, id, 0)
	if err != nil {
		return nil, nil, err
	}
	return info, taskMeta(info), nil
}
