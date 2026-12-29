package app

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/policy"
	"mssh/internal/transfer"
)

// TransferBatchRequest copies one source to many destinations (fan-out) or
// many source files into one destination directory (fan-in) over the daemon
// relay (Q89). Exactly one side must contain a single target; many-to-many is
// intentionally rejected rather than expanded into a cross product.
type TransferBatchRequest struct {
	Sources      []Target `json:"sources"`
	Destinations []Target `json:"destinations"`
	Overwrite    bool     `json:"overwrite,omitempty"`
	PreserveMode bool     `json:"preserve_mode,omitempty"`
	PreserveTime bool     `json:"preserve_time,omitempty"`
	MaxBytes     int64    `json:"max_bytes,omitempty"`
	RateLimit    int64    `json:"rate_limit,omitempty"`
	Resume       bool     `json:"resume,omitempty"`
	Retry        int      `json:"retry,omitempty"`
	Async        bool     `json:"async,omitempty"`
	Label        string   `json:"label,omitempty"`
	ApprovalID   string   `json:"approval_id,omitempty"`
}

// TransferBatchItem is the outcome for one resolved source/destination pair.
type TransferBatchItem struct {
	Source      Target          `json:"source"`
	Destination Target          `json:"destination"`
	Result      transfer.Result `json:"result"`
}

// TransferBatchResult is the synchronous item list or the asynchronous job.
type TransferBatchResult struct {
	Items []TransferBatchItem `json:"items"`
	Job   *transfer.Job       `json:"job,omitempty"`
}

type transferBatchPair struct {
	src Target
	dst Target
}

// buildBatchPairs validates the request and resolves every destination path
// before any remote connection is opened. Fan-in destinations are always
// joined with the source base name; duplicate names are rejected.
func buildBatchPairs(req TransferBatchRequest) ([]transferBatchPair, bool, error) {
	if len(req.Sources) == 0 || len(req.Destinations) == 0 {
		return nil, false, errcode.New(errcode.CodeInvalidArgument, "batch copy requires at least one source and one destination")
	}
	if len(req.Sources) > 1 && len(req.Destinations) > 1 {
		return nil, false, errcode.New(errcode.CodeInvalidArgument, "batch copy accepts one-to-many or many-to-one targets, not many-to-many")
	}
	if len(req.Destinations) == 1 && len(req.Sources) > 1 {
		dstDir := req.Destinations[0]
		if strings.TrimSpace(dstDir.Path) == "" {
			return nil, false, errcode.New(errcode.CodeInvalidArgument, "destination path is required")
		}
		names := make(map[string]bool, len(req.Sources))
		pairs := make([]transferBatchPair, 0, len(req.Sources))
		for _, src := range req.Sources {
			if strings.TrimSpace(src.Path) == "" {
				return nil, false, errcode.New(errcode.CodeInvalidArgument, "source path is required")
			}
			base := path.Base(path.Clean(src.Path))
			if base == "" || base == "." || base == "/" {
				return nil, false, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("source path %q has no file name", src.Path))
			}
			if names[base] {
				return nil, false, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("many-to-one sources share the destination file name %q", base))
			}
			names[base] = true
			dst := dstDir
			dst.Path = path.Join(dstDir.Path, base)
			pairs = append(pairs, transferBatchPair{src: src, dst: dst})
		}
		return pairs, true, nil
	}
	// One source to one or many destinations: each destination is the full
	// destination file path.
	src := req.Sources[0]
	if strings.TrimSpace(src.Path) == "" {
		return nil, false, errcode.New(errcode.CodeInvalidArgument, "source path is required")
	}
	seen := make(map[Target]bool, len(req.Destinations))
	pairs := make([]transferBatchPair, 0, len(req.Destinations))
	for _, dst := range req.Destinations {
		if strings.TrimSpace(dst.Path) == "" {
			return nil, false, errcode.New(errcode.CodeInvalidArgument, "destination path is required")
		}
		if seen[dst] {
			return nil, false, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("duplicate destination target %q", dst.Path))
		}
		seen[dst] = true
		pairs = append(pairs, transferBatchPair{src: src, dst: dst})
	}
	return pairs, false, nil
}

// TransferBatch copies one file to many targets or many files into one
// directory, streaming through the daemon. Every resolved target is
// authorised before any data moves.
func (f *Files) TransferBatch(ctx context.Context, client policy.ClientInfo, req TransferBatchRequest) (TransferBatchResult, error) {
	client = f.clientOf(ctx, client)
	pairs, fanIn, err := buildBatchPairs(req)
	if err != nil {
		return TransferBatchResult{}, err
	}
	// Authorise every unique source and resolved destination before opening
	// any connection, including each fan-in file path rather than only the
	// destination directory.
	seen := make(map[Target]bool, len(pairs)*2)
	for _, pair := range pairs {
		for _, t := range []Target{pair.src, pair.dst} {
			if seen[t] {
				continue
			}
			seen[t] = true
			if err := f.authorize(ctx, client, policy.ActionFileTransfer, t, map[string]string{"operation": "transfer-copy-batch"}, req.ApprovalID); err != nil {
				return TransferBatchResult{}, classifyFileError(err)
			}
		}
	}
	opt := f.transferBatchOpts(req)
	var destDir *Target
	if fanIn {
		destDir = &req.Destinations[0]
	}
	if req.Async {
		job, err := f.transferBatchAsync(ctx, req, pairs, destDir, opt)
		if err != nil {
			return TransferBatchResult{}, err
		}
		return TransferBatchResult{Job: &job}, nil
	}
	items, err := f.runBatch(ctx, pairs, destDir, opt, nil)
	if err != nil {
		return TransferBatchResult{}, classifyFileError(err)
	}
	return TransferBatchResult{Items: items}, nil
}

func (f *Files) transferBatchOpts(req TransferBatchRequest) transfer.Options {
	settings := f.settings()
	maxBytes := req.MaxBytes
	if maxBytes <= 0 {
		maxBytes = settings.MaxTransferBytes
	}
	rate := req.RateLimit
	if rate <= 0 {
		rate = settings.RateLimit
	}
	opt := transfer.Options{
		MaxBytes: maxBytes, RateLimit: rate, Overwrite: req.Overwrite,
		PreserveMode: req.PreserveMode, PreserveTime: req.PreserveTime,
		Resume: req.Resume, Retry: req.Retry,
	}
	if req.Async {
		opt.Resume = true
	}
	return opt
}

func (f *Files) transferBatchAsync(ctx context.Context, req TransferBatchRequest, pairs []transferBatchPair, destDir *Target, opt transfer.Options) (transfer.Job, error) {
	label := req.Label
	if label == "" {
		label = "batch copy"
	}
	return f.a.jobs.Submit(transfer.JobSpec{
		Owner:       transfer.Owner(ctx),
		Kind:        "copy_batch",
		Label:       label,
		Source:      batchDescriptor(pairs, true),
		Destination: batchDescriptor(pairs, false),
		Resumable:   true,
		Run: func(jctx context.Context, progress func(copied, total int64)) (transfer.Result, error) {
			items, err := f.runBatch(jctx, pairs, destDir, opt, progress)
			if err != nil {
				return transfer.Result{}, classifyFileError(err)
			}
			out := transfer.Result{SourcePath: batchDescriptor(pairs, true), DestPath: batchDescriptor(pairs, false)}
			for _, item := range items {
				out.Bytes += item.Result.Bytes
				out.Overwritten = out.Overwritten || item.Result.Overwritten
			}
			if len(items) == 1 {
				out.SHA256 = items[0].Result.SHA256
			}
			return out, nil
		},
	})
}

func batchDescriptor(pairs []transferBatchPair, source bool) string {
	if len(pairs) == 1 {
		if source {
			return describeTarget(pairs[0].src)
		}
		return describeTarget(pairs[0].dst)
	}
	if source {
		return describeTarget(pairs[0].src) + " (x" + strconv.Itoa(len(pairs)) + ")"
	}
	return describeTarget(pairs[0].dst) + " -> " + describeTarget(pairs[len(pairs)-1].dst)
}

func (f *Files) checkBatchDestDir(ctx context.Context, dir Target) error {
	return f.openNoAuth(ctx, dir, func(fs files.FS, _ string) error {
		st, err := fs.Stat(ctx, dir.Path, true)
		if err != nil {
			return err
		}
		if st.Kind != files.KindDir {
			return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("many-to-one destination %q must be a directory", dir.Path))
		}
		return nil
	})
}

func (f *Files) batchTotal(ctx context.Context, pairs []transferBatchPair) (int64, error) {
	var total int64
	for _, pair := range pairs {
		if err := f.openNoAuth(ctx, pair.src, func(src files.FS, _ string) error {
			st, err := src.Stat(ctx, pair.src.Path, true)
			if err != nil {
				return err
			}
			if st.Kind == files.KindDir {
				return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("batch copy source %q is a directory; use sync for directories", pair.src.Path))
			}
			total += st.Size
			return nil
		}); err != nil {
			return 0, err
		}
	}
	return total, nil
}

// runBatch copies pairs sequentially, stopping at the first failure. When
// progress is non-nil it receives cumulative (copied, total) bytes.
func (f *Files) runBatch(ctx context.Context, pairs []transferBatchPair, destDir *Target, opt transfer.Options, progress func(copied, total int64)) ([]TransferBatchItem, error) {
	if destDir != nil {
		if err := f.checkBatchDestDir(ctx, *destDir); err != nil {
			return nil, err
		}
	}
	var total int64
	if progress != nil {
		var err error
		total, err = f.batchTotal(ctx, pairs)
		if err != nil {
			return nil, err
		}
		progress(0, total)
	}
	items := make([]TransferBatchItem, 0, len(pairs))
	var done int64
	for _, pair := range pairs {
		if err := ctx.Err(); err != nil {
			return items, err
		}
		var res transfer.Result
		err := f.openNoAuth(ctx, pair.src, func(src files.FS, _ string) error {
			st, err := src.Stat(ctx, pair.src.Path, true)
			if err != nil {
				return err
			}
			if st.Kind == files.KindDir {
				return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("batch copy source %q is a directory; use sync for directories", pair.src.Path))
			}
			return f.openNoAuth(ctx, pair.dst, func(dst files.FS, _ string) error {
				itemOpt := opt
				if progress != nil {
					itemOpt.Progress = func(copied int64) { progress(done+copied, total) }
				}
				r, err := transfer.Copy(ctx, src, pair.src.Path, dst, pair.dst.Path, itemOpt)
				if err != nil {
					return err
				}
				res = r
				return nil
			})
		})
		if err != nil {
			return items, err
		}
		done += res.Bytes
		items = append(items, TransferBatchItem{Source: pair.src, Destination: pair.dst, Result: res})
	}
	if progress != nil {
		progress(done, total)
	}
	return items, nil
}
