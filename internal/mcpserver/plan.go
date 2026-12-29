package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// ToolPlan is the change plan tool (Q97, Q150).
const ToolPlan = "mssh_plan"

// planCatalog contributes mssh_plan: one frozen plan is created, queried,
// executed and cancelled through the same plan id.
func planCatalog(c map[string]toolDef) {
	schema := NewSchema("Change plans (Q97, Q131, Q150). create previews and freezes an operation into a plan and requests an approval; get/list "+
		"query the same plan; apply executes the frozen plan after re-checking revision, policy and approval; cancel stops it. "+
		"Execution and cancellation settle to a single terminal state; expired, foreign or already finished plans are rejected.").
		Prop("action", "string", "create, get, list, apply or cancel", "create", "get", "list", "apply", "cancel").
		Prop("kind", "string", "create: operation kind (sync)", "sync").
		Prop("plan_id", "string", "get/apply/cancel: plan id returned by create").
		Prop("host", "string", "sync: source host (omit or local for this machine)").
		Prop("user", "string", "sync: source ssh user override").
		Prop("port", "integer", "sync: source ssh port override").
		Prop("path", "string", "sync: source path").
		Prop("to_host", "string", "sync: destination host (omit or local for this machine)").
		Prop("to_user", "string", "sync: destination ssh user override").
		Prop("to_port", "integer", "sync: destination ssh port override").
		Prop("to_path", "string", "sync: destination path").
		Prop("include", "array", "sync: path globs to include").
		Prop("exclude", "array", "sync: path globs to exclude").
		Prop("recursive", "boolean", "sync: descend into subdirectories").
		Prop("delete", "boolean", "sync: mirror mode, delete destination-only entries").
		Prop("preserve_mode", "boolean", "sync: copy source permission bits").
		Prop("preserve_time", "boolean", "sync: copy source modification time").
		Prop("max_bytes", "integer", "sync: maximum total transfer size").
		Prop("symlinks", "string", "sync: skip (default), reject or follow", "skip", "reject", "follow").
		Require("action").Build()
	c[ToolPlan] = toolDef{
		name:    ToolPlan,
		desc:    "Create, query, execute or cancel a frozen change plan. Execution requires the approval bound to the plan content hash.",
		schema:  schema,
		handler: (*Server).toolPlan,
	}
}

type planToolArgs struct {
	Action       string   `json:"action"`
	Kind         string   `json:"kind"`
	PlanID       string   `json:"plan_id"`
	Host         string   `json:"host"`
	User         string   `json:"user"`
	Port         int      `json:"port"`
	Path         string   `json:"path"`
	ToHost       string   `json:"to_host"`
	ToUser       string   `json:"to_user"`
	ToPort       int      `json:"to_port"`
	ToPath       string   `json:"to_path"`
	Include      []string `json:"include"`
	Exclude      []string `json:"exclude"`
	Recursive    bool     `json:"recursive"`
	Delete       bool     `json:"delete"`
	PreserveMode bool     `json:"preserve_mode"`
	PreserveTime bool     `json:"preserve_time"`
	MaxBytes     int64    `json:"max_bytes"`
	Symlinks     string   `json:"symlinks"`
}

func (s *Server) toolPlan(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in planToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolPlan, err)
	}
	switch in.Action {
	case "create":
		kind := in.Kind
		if kind == "" {
			kind = "sync"
		}
		if kind != "sync" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unsupported plan kind; use sync")
		}
		if strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "sync plan requires path and to_path")
		}
		req := wire.PlanCreateRequest{
			Kind: "sync",
			Sync: &wire.SyncRequest{
				Source:      wire.FileTarget{Host: in.Host, User: in.User, Port: in.Port, Path: in.Path},
				Destination: wire.FileTarget{Host: in.ToHost, User: in.ToUser, Port: in.ToPort, Path: in.ToPath},
				Include:     in.Include, Exclude: in.Exclude, Recursive: in.Recursive, Delete: in.Delete,
				PreserveMode: in.PreserveMode, PreserveTime: in.PreserveTime, MaxBytes: in.MaxBytes, Symlinks: in.Symlinks,
			},
		}
		return toolResult(s.backend.PlanCreate(ctx, req))
	case "get":
		if strings.TrimSpace(in.PlanID) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "get requires plan_id")
		}
		return toolResult(s.backend.PlanGet(ctx, in.PlanID))
	case "list":
		return toolResult(s.backend.PlanList(ctx))
	case "apply":
		if strings.TrimSpace(in.PlanID) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "apply requires plan_id")
		}
		return toolResult(s.backend.PlanApply(ctx, in.PlanID))
	case "cancel":
		if strings.TrimSpace(in.PlanID) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "cancel requires plan_id")
		}
		return toolResult(s.backend.PlanCancel(ctx, in.PlanID))
	default:
		return nil, nil, errcode.New(errcode.CodeInvalidArgument, "action must be create, get, list, apply or cancel")
	}
}
