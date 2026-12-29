package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/mirror"
	"mssh/internal/policy"
	"mssh/internal/session"
	"mssh/internal/transfer"
)

// TransferCopyRequest copies one file between local and remote targets.
type TransferCopyRequest struct {
	Source       Target `json:"source"`
	Destination  Target `json:"destination"`
	Overwrite    bool   `json:"overwrite,omitempty"`
	PreserveMode bool   `json:"preserve_mode,omitempty"`
	PreserveTime bool   `json:"preserve_time,omitempty"`
	// Protocol selects the file data channel: "" or "auto" keeps SFTP with
	// the exec-stream fallback (Q85), "scp" uses legacy SCP sessions (Q85),
	// "direct" copies between two remote hosts without the daemon relay (Q89).
	Protocol   string `json:"protocol,omitempty"`
	MaxBytes   int64  `json:"max_bytes,omitempty"`
	RateLimit  int64  `json:"rate_limit,omitempty"`
	Resume     bool   `json:"resume,omitempty"`
	Retry      int    `json:"retry,omitempty"`
	Async      bool   `json:"async,omitempty"`
	Label      string `json:"label,omitempty"`
	ApprovalID string `json:"approval_id,omitempty"`
}

// TransferPackRequest creates an archive from one or more sources.
type TransferPackRequest struct {
	Sources    []Target `json:"sources"`
	Archive    Target   `json:"archive"`
	Format     string   `json:"format,omitempty"`
	Overwrite  bool     `json:"overwrite,omitempty"`
	Async      bool     `json:"async,omitempty"`
	Label      string   `json:"label,omitempty"`
	ApprovalID string   `json:"approval_id,omitempty"`
}

// TransferExtractRequest extracts an archive into a destination directory.
type TransferExtractRequest struct {
	Archive     Target `json:"archive"`
	Destination Target `json:"destination"`
	Overwrite   bool   `json:"overwrite,omitempty"`
	Strip       int    `json:"strip_components,omitempty"`
	MaxBytes    int64  `json:"max_bytes,omitempty"`
	Async       bool   `json:"async,omitempty"`
	Label       string `json:"label,omitempty"`
	ApprovalID  string `json:"approval_id,omitempty"`
}

// TransferResult is the outcome of a synchronous transfer.
type TransferResult struct {
	Result transfer.Result `json:"result"`
	Job    *transfer.Job   `json:"job,omitempty"`
}

// SyncRequest synchronises a directory tree from Source to Destination.
type SyncRequest struct {
	Source       Target   `json:"source"`
	Destination  Target   `json:"destination"`
	Include      []string `json:"include,omitempty"`
	Exclude      []string `json:"exclude,omitempty"`
	Recursive    bool     `json:"recursive,omitempty"`
	Delete       bool     `json:"delete,omitempty"`
	DryRun       bool     `json:"dry_run,omitempty"`
	PreserveMode bool     `json:"preserve_mode,omitempty"`
	PreserveTime bool     `json:"preserve_time,omitempty"`
	MaxBytes     int64    `json:"max_bytes,omitempty"`
	Symlinks     string   `json:"symlinks,omitempty"`
	Protocol     string   `json:"protocol,omitempty"`
	ApprovalID   string   `json:"approval_id,omitempty"`
}

// SyncPlan is a previewed synchronisation (Q97) that can be approved and
// executed later; execution re-validates that the trees did not change.
type SyncPlan struct {
	Source      Target          `json:"source"`
	Destination Target          `json:"destination"`
	Changes     []mirror.Change `json:"changes"`
	Options     mirror.Options  `json:"options"`
	Protocol    string          `json:"protocol,omitempty"`
}

// TransferJobs returns asynchronous jobs, optionally filtered by status.
func (a *App) TransferJobs(status string) []transfer.Job {
	if a.jobs == nil {
		return nil
	}
	return a.jobs.List(transfer.JobStatus(status))
}

// TransferJob returns one job snapshot.
func (a *App) TransferJob(id string) (transfer.Job, error) {
	if a.jobs == nil {
		return transfer.Job{}, errcode.New(errcode.CodeUnavailable, "transfer jobs are not available")
	}
	job, err := a.jobs.Get(id)
	if err != nil {
		return transfer.Job{}, classifyJobError(err)
	}
	return job, nil
}

// PauseTransferJob pauses a running job.
func (a *App) PauseTransferJob(id string) (transfer.Job, error) {
	if a.jobs == nil {
		return transfer.Job{}, errcode.New(errcode.CodeUnavailable, "transfer jobs are not available")
	}
	job, err := a.jobs.Pause(id)
	if err != nil {
		return transfer.Job{}, classifyJobError(err)
	}
	return job, nil
}

// ResumeTransferJob resumes a paused or failed job.
func (a *App) ResumeTransferJob(id string) (transfer.Job, error) {
	if a.jobs == nil {
		return transfer.Job{}, errcode.New(errcode.CodeUnavailable, "transfer jobs are not available")
	}
	job, err := a.jobs.Resume(id)
	if err != nil {
		return transfer.Job{}, classifyJobError(err)
	}
	return job, nil
}

// CancelTransferJob cancels a job.
func (a *App) CancelTransferJob(id string) (transfer.Job, error) {
	if a.jobs == nil {
		return transfer.Job{}, errcode.New(errcode.CodeUnavailable, "transfer jobs are not available")
	}
	job, err := a.jobs.Cancel(id)
	if err != nil {
		return transfer.Job{}, classifyJobError(err)
	}
	return job, nil
}

// WaitTransferJob blocks until the job stops at a terminal or paused state,
// the context ends, or the job does not exist. Context errors are preserved
// so a bounded generic task wait can tell a timeout from a job failure.
func (a *App) WaitTransferJob(ctx context.Context, id string) (transfer.Job, error) {
	if a.jobs == nil {
		return transfer.Job{}, errcode.New(errcode.CodeUnavailable, "transfer jobs are not available")
	}
	job, err := a.jobs.Wait(ctx, id)
	if err == nil {
		return job, nil
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return job, err
	}
	return transfer.Job{}, classifyJobError(err)
}

func classifyJobError(err error) error {
	if errors.Is(err, transfer.ErrJobNotFound) {
		return errcode.Wrap(errcode.CodeNotFound, "transfer job not found", err)
	}
	if code := errcode.Code(err); code != "" {
		return err
	}
	return errcode.Wrap(errcode.CodeInvalidArgument, err.Error(), err)
}

func (f *Files) transferOpts(req TransferCopyRequest) transfer.Options {
	settings := f.settings()
	maxBytes := req.MaxBytes
	if maxBytes <= 0 || (settings.MaxTransferBytes > 0 && maxBytes > settings.MaxTransferBytes) {
		maxBytes = settings.MaxTransferBytes
	}
	rate := req.RateLimit
	if rate <= 0 {
		rate = settings.RateLimit
	}
	opt := transfer.Options{
		MaxBytes:     maxBytes,
		RateLimit:    rate,
		Overwrite:    req.Overwrite,
		PreserveMode: req.PreserveMode,
		PreserveTime: req.PreserveTime,
		Resume:       req.Resume,
		Retry:        req.Retry,
	}
	if req.Async {
		opt.Resume = true // partial files let a paused async job resume
	}
	return opt
}

// sessionSource carries the original session epoch to the publication step.
type sessionSource struct {
	files.FS
	check func() error
}

type checkedDestination struct {
	files.FS
	check func() error
}

// layerResumePreparer binds a partial file's size before an append; both the
// login-layer SFTP filesystem and the switched-layer filesystem implement it.
type layerResumePreparer interface {
	PrepareResume(ctx context.Context, p string, offset int64) error
}

// PrepareResume preserves the session destination's staging checks through the source guard.
func (d checkedDestination) PrepareResume(ctx context.Context, p string, offset int64) error {
	if remote, ok := d.FS.(layerResumePreparer); ok {
		return remote.PrepareResume(ctx, p, offset)
	}
	return nil
}

func (d checkedDestination) Rename(ctx context.Context, src, dst string) error {
	if err := d.check(); err != nil {
		return err
	}
	return d.FS.Rename(ctx, src, dst)
}

// TransferCopy copies one file between targets over the daemon relay (Q89).
func (f *Files) TransferCopy(ctx context.Context, client policy.ClientInfo, req TransferCopyRequest) (TransferResult, error) {
	client = f.clientOf(ctx, client)
	if err := validateTransferProtocol(req); err != nil {
		return TransferResult{}, err
	}
	if req.Protocol == TransferChannelSCP {
		return f.transferSCP(ctx, client, req)
	}
	if req.Protocol == TransferChannelDirect {
		res, err := f.transferDirect(ctx, client, req)
		if err != nil {
			return TransferResult{}, classifyFileError(err)
		}
		return res, nil
	}
	if req.Async {
		return f.transferCopyAsync(ctx, client, req)
	}
	if (req.Source.Session != "" || req.Destination.Session != "") && req.Resume {
		return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "session resume unavailable")
	}
	opt := f.transferOpts(req)
	var res transfer.Result
	err := f.open(ctx, client, req.Source, policy.ActionFileTransfer, "transfer-source", req.ApprovalID, func(src files.FS, _ string) error {
		return f.open(ctx, client, req.Destination, policy.ActionFileTransfer, "transfer-destination", req.ApprovalID, func(dst files.FS, _ string) error {
			if source, ok := src.(sessionSource); ok {
				dst = checkedDestination{FS: dst, check: source.check}
			}
			r, cerr := transfer.Copy(ctx, src, req.Source.Path, dst, req.Destination.Path, opt)
			if cerr != nil {
				return cerr
			}
			res = r
			return nil
		})
	})
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	return TransferResult{Result: res}, nil
}

// pinTransferLease prevents a resumed job borrowing a newly acquired lease.
func (f *Files) pinTransferLease(t Target, client policy.ClientInfo) (func() error, error) {
	if err := t.checkSession(true); err != nil {
		return nil, err
	}
	s, err := f.a.Sessions().Get(session.ID(t.Session))
	if err != nil {
		return nil, err
	}
	return s.PinLoginLease(client)
}

func (f *Files) transferCopyAsync(ctx context.Context, client policy.ClientInfo, req TransferCopyRequest) (TransferResult, error) {
	opt := f.transferOpts(req)
	var checks []func() error
	if req.Source.Session != "" || req.Destination.Session != "" {
		for _, endpoint := range []Target{req.Source, req.Destination} {
			if endpoint.Session == "" {
				if !endpoint.local() || endpoint.Container != "" || endpoint.Pod != "" {
					return TransferResult{}, errcode.New(errcode.CodeCapabilityUnavailable, "session jobs require local or session endpoints")
				}
				continue
			}
			check, err := f.pinTransferLease(endpoint, client)
			if err != nil {
				return TransferResult{}, err
			}
			checks = append(checks, check)
		}
		opt.IsolateResume()
		if !req.PreserveMode {
			opt.Mode = 0600
		}
	}
	pinned := func() error {
		for _, check := range checks {
			if err := check(); err != nil {
				return err
			}
		}
		return nil
	}
	// Revalidate session endpoints and local policy at every start or resume.
	open := func(c context.Context, t Target, source, submit bool, fn func(files.FS, string) error) error {
		if len(checks) == 0 {
			if !submit {
				return f.openNoAuth(c, t, fn)
			}
			return f.open(c, client, t, policy.ActionFileTransfer, "transfer-copy", req.ApprovalID, fn)
		}
		if err := pinned(); err != nil {
			return err
		}
		op := "transfer-destination"
		if source {
			op = "transfer-source"
		}
		return f.open(c, client, t, policy.ActionFileTransfer, op, req.ApprovalID, func(fs files.FS, name string) error {
			if err := pinned(); err != nil {
				return err
			}
			return fn(fs, name)
		})
	}
	noop := func(files.FS, string) error { return nil }
	if err := open(ctx, req.Source, true, true, noop); err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	if err := open(ctx, req.Destination, false, true, noop); err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	var cleanup func() error
	if len(checks) > 0 {
		cleanup = func() error {
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return open(cleanupCtx, req.Destination, false, false, func(dst files.FS, _ string) error {
				return opt.DiscardPartial(cleanupCtx, dst, req.Destination.Path)
			})
		}
	}
	job, err := f.a.jobs.Submit(transfer.JobSpec{
		Cleanup:     cleanup,
		Owner:       transfer.Owner(ctx),
		Kind:        "copy",
		Label:       req.Label,
		Source:      describeTarget(req.Source),
		Destination: describeTarget(req.Destination),
		Resumable:   true,
		Run: func(jctx context.Context, progress func(copied, total int64)) (transfer.Result, error) {
			var res transfer.Result
			jopt := opt
			jopt.Progress = func(copied int64) { progress(copied, 0) }
			err := open(jctx, req.Source, true, false, func(src files.FS, _ string) error {
				if entry, serr := src.Stat(jctx, req.Source.Path, true); serr == nil {
					progress(0, entry.Size)
					jopt.Progress = func(copied int64) { progress(copied, entry.Size) }
				}
				return open(jctx, req.Destination, false, false, func(dst files.FS, _ string) error {
					if source, ok := src.(sessionSource); ok {
						dst = checkedDestination{FS: dst, check: source.check}
					}
					r, cerr := transfer.Copy(jctx, src, req.Source.Path, dst, req.Destination.Path, jopt)
					if cerr != nil {
						return cerr
					}
					res = r
					return nil
				})
			})
			if err != nil {
				return transfer.Result{}, classifyFileError(err)
			}
			return res, nil
		},
	})
	if err != nil {
		return TransferResult{}, classifyJobError(err)
	}
	return TransferResult{Job: &job}, nil
}

func describeTarget(t Target) string {
	host := t.Host
	if host == "" || host == "local" || host == "localhost" {
		host = "local"
	}
	return host + ":" + t.Path
}

// TransferPack creates an archive (Q95) on the archive target's filesystem.
func (f *Files) TransferPack(ctx context.Context, client policy.ClientInfo, req TransferPackRequest) (TransferResult, error) {
	client = f.clientOf(ctx, client)
	if len(req.Sources) == 0 {
		return TransferResult{}, errcode.New(errcode.CodeInvalidArgument, "at least one source is required")
	}
	settings := f.settings()
	format := req.Format
	if format == "" {
		format = transfer.FormatFromName(req.Archive.Path)
	}
	if req.Async {
		return f.transferPackAsync(ctx, client, req)
	}
	opt := transfer.ArchiveOptions{Format: format, MaxBytes: settings.MaxTransferBytes, Overwrite: req.Overwrite}
	for _, src := range req.Sources {
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, src, map[string]string{"operation": "transfer-pack"}, req.ApprovalID); err != nil {
			return TransferResult{}, err
		}
	}
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, req.Archive, map[string]string{"operation": "transfer-pack"}, req.ApprovalID); err != nil {
		return TransferResult{}, err
	}
	var res transfer.Result
	err := f.packNested(ctx, req, opt, &res)
	if err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	return TransferResult{Result: res}, nil
}

// packNested opens the archive destination, then every source, nested so all
// filesystems stay open during Pack.
func (f *Files) packNested(ctx context.Context, req TransferPackRequest, opt transfer.ArchiveOptions, res *transfer.Result) error {
	sources := make([]transfer.ArchiveSource, len(req.Sources))
	var openChain func(i int, archiveFS files.FS) error
	openChain = func(i int, archiveFS files.FS) error {
		if i == len(req.Sources) {
			items := make([]transfer.ArchiveSource, 0, len(sources))
			items = append(items, sources...)
			r, err := transfer.Pack(ctx, archiveFS, req.Archive.Path, items, opt)
			if err != nil {
				return err
			}
			*res = r
			return nil
		}
		src := req.Sources[i]
		return f.openNoAuth(ctx, src, func(fs files.FS, _ string) error {
			sources[i] = transfer.ArchiveSource{FS: fs, Path: src.Path, Name: src.nameOrPath()}
			return openChain(i+1, archiveFS)
		})
	}
	return f.openNoAuth(ctx, req.Archive, func(archiveFS files.FS, _ string) error {
		return openChain(0, archiveFS)
	})
}

func (t Target) nameOrPath() string {
	if t.Path == "" {
		return ""
	}
	return path.Base(t.Path)
}

func (f *Files) transferPackAsync(ctx context.Context, client policy.ClientInfo, req TransferPackRequest) (TransferResult, error) {
	// Authorise before accepting the job.
	for _, src := range req.Sources {
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, src, map[string]string{"operation": "transfer-pack"}, req.ApprovalID); err != nil {
			return TransferResult{}, err
		}
	}
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, req.Archive, map[string]string{"operation": "transfer-pack"}, req.ApprovalID); err != nil {
		return TransferResult{}, err
	}
	settings := f.settings()
	format := req.Format
	if format == "" {
		format = transfer.FormatFromName(req.Archive.Path)
	}
	opt := transfer.ArchiveOptions{Format: format, MaxBytes: settings.MaxTransferBytes, Overwrite: req.Overwrite}
	job, err := f.a.jobs.Submit(transfer.JobSpec{
		Owner:       transfer.Owner(ctx),
		Kind:        "pack",
		Label:       req.Label,
		Source:      fmt.Sprintf("%d source(s)", len(req.Sources)),
		Destination: describeTarget(req.Archive),
		Resumable:   false,
		Run: func(jctx context.Context, progress func(copied, total int64)) (transfer.Result, error) {
			var res transfer.Result
			err := f.packNested(jctx, req, opt, &res)
			if err != nil {
				return transfer.Result{}, err
			}
			progress(res.Bytes, res.Bytes)
			return res, nil
		},
	})
	if err != nil {
		return TransferResult{}, classifyJobError(err)
	}
	return TransferResult{Job: &job}, nil
}

// TransferExtract extracts an archive (Q95) into the destination directory.
func (f *Files) TransferExtract(ctx context.Context, client policy.ClientInfo, req TransferExtractRequest) (TransferResult, error) {
	client = f.clientOf(ctx, client)
	settings := f.settings()
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = settings.MaxTransferBytes
	}
	extract := func(fctx context.Context) error {
		if err := f.authorize(fctx, client, policy.ActionFileTransfer, req.Archive, map[string]string{"operation": "transfer-extract"}, req.ApprovalID); err != nil {
			return err
		}
		if err := f.authorize(fctx, client, policy.ActionFileTransfer, req.Destination, map[string]string{"operation": "transfer-extract"}, req.ApprovalID); err != nil {
			return err
		}
		return f.openNoAuth(fctx, req.Archive, func(srcFS files.FS, _ string) error {
			return f.openNoAuth(fctx, req.Destination, func(dstFS files.FS, _ string) error {
				_, err := transfer.Extract(fctx, srcFS, req.Archive.Path, dstFS, req.Destination.Path, transfer.ExtractOptions{
					MaxBytes:        maxBytes,
					Overwrite:       req.Overwrite,
					StripComponents: req.Strip,
				})
				return err
			})
		})
	}
	if req.Async {
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, req.Archive, map[string]string{"operation": "transfer-extract"}, req.ApprovalID); err != nil {
			return TransferResult{}, err
		}
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, req.Destination, map[string]string{"operation": "transfer-extract"}, req.ApprovalID); err != nil {
			return TransferResult{}, err
		}
		job, err := f.a.jobs.Submit(transfer.JobSpec{
			Owner:       transfer.Owner(ctx),
			Kind:        "extract",
			Label:       req.Label,
			Source:      describeTarget(req.Archive),
			Destination: describeTarget(req.Destination),
			Resumable:   false,
			Run: func(jctx context.Context, _ func(copied, total int64)) (transfer.Result, error) {
				if err := extract(jctx); err != nil {
					return transfer.Result{}, err
				}
				return transfer.Result{SourcePath: req.Archive.Path, DestPath: req.Destination.Path}, nil
			},
		})
		if err != nil {
			return TransferResult{}, classifyJobError(err)
		}
		return TransferResult{Job: &job}, nil
	}
	if err := extract(ctx); err != nil {
		return TransferResult{}, classifyFileError(err)
	}
	return TransferResult{Result: transfer.Result{SourcePath: req.Archive.Path, DestPath: req.Destination.Path}}, nil
}

func (f *Files) mirrorOptions(req SyncRequest) mirror.Options {
	opt := mirror.Options{
		Include:      req.Include,
		Exclude:      req.Exclude,
		Recursive:    req.Recursive,
		Delete:       req.Delete,
		DryRun:       req.DryRun,
		PreserveMode: req.PreserveMode,
		PreserveTime: req.PreserveTime,
		MaxBytes:     req.MaxBytes,
		Symlinks:     req.Symlinks,
	}
	if opt.MaxBytes <= 0 {
		opt.MaxBytes = f.settings().MaxTransferBytes
	}
	return opt
}

// SyncCompare returns the changes needed to make the destination match the
// source, without writing (Q94).
func (f *Files) SyncCompare(ctx context.Context, client policy.ClientInfo, req SyncRequest) ([]mirror.Change, error) {
	client = f.clientOf(ctx, client)
	channel, err := syncChannel(req.Protocol)
	if err != nil {
		return nil, err
	}
	if channel == TransferChannelRsync {
		return f.syncCompareRsync(ctx, client, req)
	}
	opt := f.mirrorOptions(req)
	opt.DryRun = true
	var changes []mirror.Change
	err = f.withTwo(ctx, client, req.Source, req.Destination, "sync-compare", req.ApprovalID, func(src, dst files.FS) error {
		var cerr error
		changes, cerr = mirror.Compare(ctx, src, req.Source.Path, dst, req.Destination.Path, opt)
		return cerr
	})
	if err != nil {
		return nil, classifyFileError(err)
	}
	return changes, nil
}

// SyncPreview produces an executable plan without writing anything (Q97).
func (f *Files) SyncPreview(ctx context.Context, client policy.ClientInfo, req SyncRequest) (SyncPlan, error) {
	client = f.clientOf(ctx, client)
	channel, err := syncChannel(req.Protocol)
	if err != nil {
		return SyncPlan{}, err
	}
	if channel == TransferChannelRsync {
		return f.syncPreviewRsync(ctx, client, req)
	}
	opt := f.mirrorOptions(req)
	opt.DryRun = true
	var plan SyncPlan
	err = f.withTwo(ctx, client, req.Source, req.Destination, "sync-preview", req.ApprovalID, func(src, dst files.FS) error {
		p, perr := mirror.Preview(ctx, src, req.Source.Path, dst, req.Destination.Path, opt)
		if perr != nil {
			return perr
		}
		plan = SyncPlan{Source: req.Source, Destination: req.Destination, Changes: p.Changes, Options: p.Options}
		return nil
	})
	if err != nil {
		return SyncPlan{}, classifyFileError(err)
	}
	return plan, nil
}

// SyncApply computes and applies changes. Without Delete the destination
// keeps extra files; there is no automatic bidirectional mode.
func (f *Files) SyncApply(ctx context.Context, client policy.ClientInfo, req SyncRequest) (mirror.Summary, error) {
	client = f.clientOf(ctx, client)
	channel, err := syncChannel(req.Protocol)
	if err != nil {
		return mirror.Summary{}, err
	}
	if channel == TransferChannelRsync {
		return f.syncApplyRsync(ctx, client, req)
	}
	opt := f.mirrorOptions(req)
	var sum mirror.Summary
	err = f.withTwo(ctx, client, req.Source, req.Destination, "sync-apply", req.ApprovalID, func(src, dst files.FS) error {
		s, serr := mirror.Apply(ctx, src, req.Source.Path, dst, req.Destination.Path, opt)
		sum = s
		return serr
	})
	if err != nil {
		return mirror.Summary{}, classifyFileError(err)
	}
	return sum, nil
}

// SyncExecute re-validates a previously previewed plan and applies it. If
// the trees changed since the preview, FILE_CONFLICT is returned and a new
// preview/approval is required (Q97).
func (f *Files) SyncExecute(ctx context.Context, client policy.ClientInfo, plan SyncPlan, approvalID string) (mirror.Summary, error) {
	client = f.clientOf(ctx, client)
	channel, err := syncChannel(plan.Protocol)
	if err != nil {
		return mirror.Summary{}, err
	}
	if channel == TransferChannelRsync {
		return f.syncExecuteRsync(ctx, client, plan, approvalID)
	}
	opt := plan.Options
	opt.DryRun = false
	var sum mirror.Summary
	err = f.withTwo(ctx, client, plan.Source, plan.Destination, "sync-execute", approvalID, func(src, dst files.FS) error {
		s, serr := mirror.Execute(ctx, mirror.Plan{Changes: plan.Changes, Options: opt}, src, plan.Source.Path, dst, plan.Destination.Path)
		sum = s
		return serr
	})
	if err != nil {
		if errors.Is(err, mirror.ErrStalePlan) {
			return mirror.Summary{}, errcode.Wrap(errcode.CodeFileConflict, "source or destination changed since the plan was produced; produce a new plan", err)
		}
		return mirror.Summary{}, classifyFileError(err)
	}
	return sum, nil
}

// withTwo opens both the source and destination filesystems after
// authorising file.transfer on each.
func (f *Files) withTwo(ctx context.Context, client policy.ClientInfo, srcT, dstT Target, op, approvalID string, fn func(src, dst files.FS) error) error {
	if strings.TrimSpace(srcT.Path) == "" || strings.TrimSpace(dstT.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "source and destination paths are required")
	}
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, srcT, map[string]string{"operation": op}, approvalID); err != nil {
		return err
	}
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, dstT, map[string]string{"operation": op}, approvalID); err != nil {
		return err
	}
	return f.openNoAuth(ctx, srcT, func(src files.FS, _ string) error {
		return f.openNoAuth(ctx, dstT, func(dst files.FS, _ string) error {
			return fn(src, dst)
		})
	})
}
