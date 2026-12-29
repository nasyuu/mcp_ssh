package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// transferCatalog contributes the transfer/sync tool to the catalog (Phase 08).
func transferCatalog(c map[string]toolDef) {
	schema := NewSchema("File transfer and directory synchronisation between local and configured hosts: "+
		"copy, pack, extract, sync, sync_preview, sync_execute, jobs, job_get, job_pause, job_resume, job_cancel. "+
		"Transfers stream through the daemon. Synchronisation is one-way and does not delete destination files unless delete is true.").
		Prop("action", "string", "copy, copy_batch, pack, extract, sync, sync_preview, sync_execute, jobs, job_get, job_pause, job_resume or job_cancel",
			"copy", "copy_batch", "pack", "extract", "sync", "sync_preview", "sync_execute", "jobs", "job_get", "job_pause", "job_resume", "job_cancel").
		Prop("session", "string", "copy: source SSH session with control lease and registered host").
		Prop("to_session", "string", "copy: destination SSH session with control lease and registered to_host").
		Prop("host", "string", "source host (omit or local for this machine)").
		Prop("user", "string", "source ssh user override (explicit; never silently elevated)").
		Prop("port", "integer", "source ssh port override").
		Prop("pod", "string", "source: Kubernetes Pod filesystem (Q92)").
		Prop("namespace", "string", "source pod namespace").
		Prop("context", "string", "source pod kubeconfig context").
		Prop("kubeconfig", "string", "source pod kubeconfig file").
		Prop("container", "string", "source: container filesystem, or container inside the Pod").
		Prop("runtime", "string", "source container runtime (docker, podman, nerdctl)").
		Prop("path", "string", "source path; for pack the archive path; for extract the archive path").
		Prop("to_host", "string", "destination host (omit or local for this machine)").
		Prop("to_user", "string", "destination ssh user override").
		Prop("to_port", "integer", "destination ssh port override").
		Prop("to_pod", "string", "destination: Kubernetes Pod filesystem (Q92)").
		Prop("to_namespace", "string", "destination pod namespace").
		Prop("to_context", "string", "destination pod kubeconfig context").
		Prop("to_kubeconfig", "string", "destination pod kubeconfig file").
		Prop("to_container", "string", "destination: container filesystem, or container inside the Pod").
		Prop("to_runtime", "string", "destination container runtime (docker, podman, nerdctl)").
		Prop("to_path", "string", "destination path (file for copy, directory for extract/sync)").
		Prop("sources", "array", "pack: source paths on the source host").
		Prop("source_targets", "array", "copy_batch: source target objects (host, user, port, path, pod, namespace, context, kubeconfig, container, runtime, session); omit to use the top-level source fields").
		Prop("destinations", "array", "copy_batch: destination target objects with the same fields; omit to use the top-level destination fields").
		Prop("format", "string", "pack: tar, tar.gz, tar.bz2, tar.xz, zip or 7z (7z extraction only)").
		Prop("overwrite", "boolean", "replace existing destinations").
		Prop("preserve_mode", "boolean", "copy the source permission bits").
		Prop("preserve_time", "boolean", "copy the source modification time").
		Prop("protocol", "string", "copy: auto (default, SFTP then exec stream), scp, or direct (separately approved host-to-host copy without the daemon relay); sync: auto/native (built-in mirror) or rsync (same-host incremental)").
		Prop("resume", "boolean", "copy: continue from a verified partial file").
		Prop("retry", "integer", "copy: additional attempts after transient failures").
		Prop("rate_limit", "integer", "copy: bytes per second limit (0 = unlimited)").
		Prop("max_bytes", "integer", "maximum transfer or archive size").
		Prop("async", "boolean", "run the operation as a tracked background job").
		Prop("label", "string", "optional job label").
		Prop("include", "array", "sync: path globs to include").
		Prop("exclude", "array", "sync: path globs to exclude").
		Prop("recursive", "boolean", "sync: descend into subdirectories").
		Prop("delete", "boolean", "sync: mirror mode, delete destination-only entries").
		Prop("dry_run", "boolean", "sync: preview only").
		Prop("symlinks", "string", "sync: skip (default), reject or follow", "skip", "reject", "follow").
		Prop("strip_components", "integer", "extract: leading path components to strip").
		Prop("id", "string", "job id for job_get/pause/resume/cancel").
		Prop("status", "string", "jobs: filter by status (pending, running, paused, completed, failed, cancelled)").
		Prop("plan", "any", "sync_execute: plan object returned by sync_preview").
		Prop("approval_id", "string", "approval id returned by a previous approval_required error").
		Require("action").Build()
	props := schema["properties"].(map[string]any)
	delete(props, "plan")
	props["plan"] = map[string]any{"type": "object", "description": "sync_execute: plan object returned by sync_preview"}
	props["source_targets"] = map[string]any{"type": "array", "description": "copy_batch: source target objects", "items": map[string]any{"type": "object"}}
	props["destinations"] = map[string]any{"type": "array", "description": "copy_batch: destination target objects", "items": map[string]any{"type": "object"}}
	c[ToolTransfer] = toolDef{
		name:    ToolTransfer,
		desc:    "Transfer files between hosts (copy/pack/extract), track asynchronous jobs, and preview/execute one-way directory synchronisation.",
		schema:  schema,
		handler: (*Server).toolTransfer,
	}
}

type fileTargetArg struct {
	Host       string `json:"host"`
	User       string `json:"user"`
	Port       int    `json:"port"`
	Path       string `json:"path"`
	Pod        string `json:"pod"`
	Namespace  string `json:"namespace"`
	Context    string `json:"context"`
	Kubeconfig string `json:"kubeconfig"`
	Container  string `json:"container"`
	Runtime    string `json:"runtime"`
	Session    string `json:"session"`
}

func (a fileTargetArg) toWire() wire.FileTarget {
	return wire.FileTarget{
		Host: a.Host, User: a.User, Port: a.Port, Path: a.Path, Pod: a.Pod,
		Namespace: a.Namespace, Context: a.Context, Kubeconfig: a.Kubeconfig,
		Container: a.Container, Runtime: a.Runtime, Session: a.Session,
	}
}

type transferToolArgs struct {
	Session         string          `json:"session"`
	ToSession       string          `json:"to_session"`
	Action          string          `json:"action"`
	Host            string          `json:"host"`
	User            string          `json:"user"`
	Port            int             `json:"port"`
	Pod             string          `json:"pod"`
	Namespace       string          `json:"namespace"`
	Context         string          `json:"context"`
	Kubeconfig      string          `json:"kubeconfig"`
	Container       string          `json:"container"`
	Runtime         string          `json:"runtime"`
	Path            string          `json:"path"`
	ToHost          string          `json:"to_host"`
	ToUser          string          `json:"to_user"`
	ToPort          int             `json:"to_port"`
	ToPod           string          `json:"to_pod"`
	ToNamespace     string          `json:"to_namespace"`
	ToContext       string          `json:"to_context"`
	ToKubeconfig    string          `json:"to_kubeconfig"`
	ToContainer     string          `json:"to_container"`
	ToRuntime       string          `json:"to_runtime"`
	ToPath          string          `json:"to_path"`
	Sources         []string        `json:"sources"`
	SourceTargets   []fileTargetArg `json:"source_targets"`
	Destinations    []fileTargetArg `json:"destinations"`
	Format          string          `json:"format"`
	Overwrite       bool            `json:"overwrite"`
	PreserveMode    bool            `json:"preserve_mode"`
	PreserveTime    bool            `json:"preserve_time"`
	Protocol        string          `json:"protocol"`
	Resume          bool            `json:"resume"`
	Retry           int             `json:"retry"`
	RateLimit       int64           `json:"rate_limit"`
	MaxBytes        int64           `json:"max_bytes"`
	Async           bool            `json:"async"`
	Label           string          `json:"label"`
	Include         []string        `json:"include"`
	Exclude         []string        `json:"exclude"`
	Recursive       bool            `json:"recursive"`
	Delete          bool            `json:"delete"`
	DryRun          bool            `json:"dry_run"`
	Symlinks        string          `json:"symlinks"`
	StripComponents int             `json:"strip_components"`
	ID              string          `json:"id"`
	Status          string          `json:"status"`
	Plan            json.RawMessage `json:"plan"`
	ApprovalID      string          `json:"approval_id"`
}

func (s *Server) toolTransfer(ctx context.Context, args map[string]json.RawMessage) (any, map[string]any, error) {
	var in transferToolArgs
	if err := parse(args, &in); err != nil {
		return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, ToolTransfer, err)
	}
	src := wire.FileTarget{Session: in.Session,
		Host: in.Host, User: in.User, Port: in.Port, Path: in.Path,
		Pod: in.Pod, Namespace: in.Namespace, Context: in.Context, Kubeconfig: in.Kubeconfig,
		Container: in.Container, Runtime: in.Runtime,
	}
	dst := wire.FileTarget{Session: in.ToSession,
		Host: in.ToHost, User: in.ToUser, Port: in.ToPort, Path: in.ToPath,
		Pod: in.ToPod, Namespace: in.ToNamespace, Context: in.ToContext, Kubeconfig: in.ToKubeconfig,
		Container: in.ToContainer, Runtime: in.ToRuntime,
	}
	for key, t := range map[string]wire.FileTarget{"session": src, "to_session": dst} {
		if _, ok := args[key]; ok && (in.Action != "copy" || !validSessionTarget(t, true)) {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "invalid session transfer target")
		}
	}
	switch in.Action {
	case "copy":
		if strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "copy requires path and to_path")
		}
		return toolResult(s.backend.TransferCopy(ctx, wire.TransferCopyRequest{
			Source: src, Destination: dst, Overwrite: in.Overwrite, PreserveMode: in.PreserveMode,
			PreserveTime: in.PreserveTime, Protocol: in.Protocol, MaxBytes: in.MaxBytes, RateLimit: in.RateLimit,
			Resume: in.Resume, Retry: in.Retry, Async: in.Async, Label: in.Label, ApprovalID: in.ApprovalID,
		}))
	case "copy_batch":
		batch := wire.TransferBatchRequest{
			Overwrite: in.Overwrite, PreserveMode: in.PreserveMode, PreserveTime: in.PreserveTime,
			MaxBytes: in.MaxBytes, RateLimit: in.RateLimit, Resume: in.Resume, Retry: in.Retry,
			Async: in.Async, Label: in.Label, ApprovalID: in.ApprovalID,
		}
		if len(in.SourceTargets) == 0 {
			batch.Sources = []wire.FileTarget{src}
		} else {
			for _, t := range in.SourceTargets {
				batch.Sources = append(batch.Sources, t.toWire())
			}
		}
		if len(in.Destinations) == 0 {
			batch.Destinations = []wire.FileTarget{dst}
		} else {
			for _, t := range in.Destinations {
				batch.Destinations = append(batch.Destinations, t.toWire())
			}
		}
		return toolResult(s.backend.TransferBatch(ctx, batch))
	case "pack":
		if strings.TrimSpace(in.Path) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "pack requires path (archive path)")
		}
		archive := src
		var sources []wire.FileTarget
		for _, p := range in.Sources {
			t := src
			t.Path = p
			sources = append(sources, t)
		}
		if len(sources) == 0 {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "pack requires at least one source path in sources")
		}
		return toolResult(s.backend.TransferPack(ctx, wire.TransferPackRequest{
			Sources: sources, Archive: archive, Format: in.Format, Overwrite: in.Overwrite,
			Async: in.Async, Label: in.Label, ApprovalID: in.ApprovalID,
		}))
	case "extract":
		if strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "extract requires path (archive) and to_path (destination)")
		}
		return toolResult(s.backend.TransferExtract(ctx, wire.TransferExtractRequest{
			Archive: src, Destination: dst, Overwrite: in.Overwrite, Strip: in.StripComponents,
			MaxBytes: in.MaxBytes, Async: in.Async, Label: in.Label, ApprovalID: in.ApprovalID,
		}))
	case "sync", "sync_preview":
		if strings.TrimSpace(in.Path) == "" || strings.TrimSpace(in.ToPath) == "" {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "sync requires path and to_path")
		}
		req := wire.SyncRequest{
			Source: src, Destination: dst, Include: in.Include, Exclude: in.Exclude,
			Recursive: in.Recursive, Delete: in.Delete, DryRun: in.DryRun || in.Action == "sync_preview",
			PreserveMode: in.PreserveMode, PreserveTime: in.PreserveTime, MaxBytes: in.MaxBytes,
			Symlinks: in.Symlinks, Protocol: in.Protocol, ApprovalID: in.ApprovalID,
		}
		if in.Action == "sync_preview" {
			return toolResult(s.backend.SyncPreview(ctx, req))
		}
		return toolResult(s.backend.SyncApply(ctx, req))
	case "sync_execute":
		if len(in.Plan) == 0 {
			return nil, nil, errcode.New(errcode.CodeInvalidArgument, "sync_execute requires plan")
		}
		var plan wire.SyncPlan
		if err := json.Unmarshal(in.Plan, &plan); err != nil {
			return nil, nil, errcode.Wrap(errcode.CodeInvalidArgument, "plan", err)
		}
		return toolResult(s.backend.SyncExecute(ctx, plan))
	case "jobs":
		return toolResult(s.backend.TransferJobs(ctx, in.Status))
	case "job_get":
		return toolResult(s.backend.TransferJob(ctx, in.ID))
	case "job_pause":
		return toolResult(s.backend.TransferJobPause(ctx, in.ID))
	case "job_resume":
		return toolResult(s.backend.TransferJobResume(ctx, in.ID))
	case "job_cancel":
		return toolResult(s.backend.TransferJobCancel(ctx, in.ID))
	}
	return nil, nil, errcode.New(errcode.CodeInvalidArgument, "unknown transfer action "+in.Action)
}
