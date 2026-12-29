package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"mssh/internal/wire"
)

// Tasks extension (Q157). Clients that do not understand the extension keep
// polling task ids through mssh_task; clients that do can negotiate it from
// the server capabilities and use the custom tasks/* methods below. The
// extension is read-through: every request goes to the same daemon backend,
// so permissions and redaction are identical to the tool path.
const (
	methodTasksGet    = "tasks/get"
	methodTasksList   = "tasks/list"
	methodTasksCancel = "tasks/cancel"
	methodTasksResult = "tasks/result"
)

type tasksGetParams struct {
	mcp.ParamsBase
	TaskID string `json:"taskId"`
}

type tasksListParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type tasksCancelParams struct {
	mcp.ParamsBase
	TaskID string `json:"taskId"`
}

type tasksResultParams struct {
	mcp.ParamsBase
	TaskID string `json:"taskId"`
}

// taskView is the MCP Tasks representation of one daemon task.
type taskView struct {
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	StatusMessage string `json:"statusMessage,omitempty"`
	CreatedAt     string `json:"createdAt,omitempty"`
	LastUpdatedAt string `json:"lastUpdatedAt,omitempty"`
	RemoteState   string `json:"remoteState,omitempty"`
	ExitCode      *int   `json:"exitCode,omitempty"`
	TTL           int64  `json:"ttl,omitempty"`
	PollInterval  int    `json:"pollInterval,omitempty"`
}

type taskEnvelope struct {
	mcp.ResultBase
	Task *taskView `json:"task"`
}

type tasksListResult struct {
	mcp.ResultBase
	Tasks      []*taskView `json:"tasks"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

type taskResultOutput struct {
	TaskID    string `json:"taskId"`
	Output    string `json:"output"`
	Cursor    uint64 `json:"cursor"`
	Truncated bool   `json:"truncated"`
	Done      bool   `json:"done"`
}

type tasksResultEnvelope struct {
	mcp.ResultBase
	Task   *taskView        `json:"task"`
	Output taskResultOutput `json:"output"`
}

// extTaskStatus maps daemon task statuses onto the MCP Tasks vocabulary.
func extTaskStatus(status string) string {
	switch status {
	case "succeeded":
		return "completed"
	case "cancelled":
		return "cancelled"
	case "failed", "timed_out", "denied", "unknown":
		return "failed"
	case "waiting_input":
		return "input_required"
	default:
		return "working"
	}
}

func taskViewOf(info *wire.TaskInfo) *taskView {
	if info == nil {
		return nil
	}
	v := &taskView{
		TaskID:        info.ID,
		Status:        extTaskStatus(info.Status),
		StatusMessage: info.Error,
		RemoteState:   info.RemoteState,
		ExitCode:      info.ExitCode,
		PollInterval:  500,
	}
	if v.StatusMessage == "" && info.RemoteState != "" {
		v.StatusMessage = "remote state: " + info.RemoteState
	}
	if !info.CreatedAt.IsZero() {
		v.CreatedAt = info.CreatedAt.UTC().Format(time.RFC3339Nano)
	}
	last := info.CreatedAt
	if info.StartedAt != nil && !info.StartedAt.IsZero() {
		last = *info.StartedAt
	}
	if info.FinishedAt != nil && !info.FinishedAt.IsZero() {
		last = *info.FinishedAt
	}
	if !last.IsZero() {
		v.LastUpdatedAt = last.UTC().Format(time.RFC3339Nano)
	}
	return v
}

func (s *Server) registerTasksExtension() {
	// Best-effort registration: the SDK rejects shadowing standard methods,
	// which would indicate a future SDK that ships native Tasks support.
	_ = mcp.AddReceivingCustomMethod(s.mcp, methodTasksGet, func(ctx context.Context, _ *mcp.ServerSession, params *tasksGetParams) (*taskEnvelope, error) {
		if params.TaskID == "" {
			return nil, fmt.Errorf("taskId is required")
		}
		info, err := s.backend.TaskGet(ctx, params.TaskID)
		if err != nil {
			return nil, err
		}
		return &taskEnvelope{Task: taskViewOf(info)}, nil
	})
	_ = mcp.AddReceivingCustomMethod(s.mcp, methodTasksList, func(ctx context.Context, _ *mcp.ServerSession, params *tasksListParams) (*tasksListResult, error) {
		offset := 0
		if params.Cursor != "" {
			n, err := strconv.Atoi(params.Cursor)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid cursor %q", params.Cursor)
			}
			offset = n
		}
		limit := params.Limit
		if limit <= 0 {
			limit = 20
		}
		if limit > 100 {
			limit = 100
		}
		list, err := s.backend.TaskList(ctx, wire.TaskFilter{})
		if err != nil {
			return nil, err
		}
		sort.SliceStable(list, func(i, j int) bool {
			if !list[i].CreatedAt.Equal(list[j].CreatedAt) {
				return list[i].CreatedAt.Before(list[j].CreatedAt)
			}
			return list[i].ID < list[j].ID
		})
		out := &tasksListResult{Tasks: []*taskView{}}
		if offset > len(list) {
			offset = len(list)
		}
		end := offset + limit
		if end > len(list) {
			end = len(list)
		}
		for i := offset; i < end; i++ {
			out.Tasks = append(out.Tasks, taskViewOf(&list[i]))
		}
		if end < len(list) {
			out.NextCursor = strconv.Itoa(end)
		}
		return out, nil
	})
	_ = mcp.AddReceivingCustomMethod(s.mcp, methodTasksCancel, func(ctx context.Context, _ *mcp.ServerSession, params *tasksCancelParams) (*taskEnvelope, error) {
		if params.TaskID == "" {
			return nil, fmt.Errorf("taskId is required")
		}
		info, err := s.backend.TaskCancel(ctx, wire.CancelRequest{TaskID: params.TaskID, Mode: "interrupt"})
		if err != nil {
			return nil, err
		}
		return &taskEnvelope{Task: taskViewOf(info)}, nil
	})
	_ = mcp.AddReceivingCustomMethod(s.mcp, methodTasksResult, func(ctx context.Context, _ *mcp.ServerSession, params *tasksResultParams) (*tasksResultEnvelope, error) {
		if params.TaskID == "" {
			return nil, fmt.Errorf("taskId is required")
		}
		info, err := s.backend.TaskGet(ctx, params.TaskID)
		if err != nil {
			return nil, err
		}
		if !taskTerminal(info.Status) {
			return nil, fmt.Errorf("task %s is still %s", params.TaskID, info.Status)
		}
		out, err := s.backend.TaskOutput(ctx, params.TaskID, wire.OutputSpec{Mode: "tail", Lines: 500})
		if err != nil {
			return nil, err
		}
		return &tasksResultEnvelope{
			Task: taskViewOf(info),
			Output: taskResultOutput{
				TaskID:    params.TaskID,
				Output:    string(out.Bytes),
				Cursor:    out.NextCursor,
				Truncated: out.Truncated,
				Done:      out.Done,
			},
		}, nil
	})
}
