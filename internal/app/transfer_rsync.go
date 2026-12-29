package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/mirror"
	"mssh/internal/policy"
	"mssh/internal/rsync"
	"mssh/internal/sshx"
)

// TransferChannelRsync selects the rsync binary as the incremental sync
// channel (Q85, Q94). It only runs when both endpoints are local or on the
// same authorised SSH target; cross-host sync stays on the relayed channels.
const TransferChannelRsync = "rsync"

// syncChannel resolves the sync protocol name. Empty, auto and native use the
// built-in mirror engine so existing behaviour and plans are unchanged.
func syncChannel(protocol string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", "auto", "native":
		return "native", nil
	case TransferChannelRsync:
		return TransferChannelRsync, nil
	default:
		return "", errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unknown sync protocol %q", protocol))
	}
}

func (f *Files) syncCompareRsync(ctx context.Context, client policy.ClientInfo, req SyncRequest) ([]mirror.Change, error) {
	opt := f.mirrorOptions(req)
	opt.DryRun = true
	var changes []mirror.Change
	err := f.withRsync(ctx, client, req, "sync-compare", req.ApprovalID, func(ctx context.Context, runner rsync.Runner, src, dst string) error {
		var cerr error
		changes, cerr = rsync.Compare(ctx, runner, src, dst, opt)
		return cerr
	})
	if err != nil {
		return nil, classifyFileError(err)
	}
	return changes, nil
}

func (f *Files) syncPreviewRsync(ctx context.Context, client policy.ClientInfo, req SyncRequest) (SyncPlan, error) {
	opt := f.mirrorOptions(req)
	opt.DryRun = true
	var plan SyncPlan
	err := f.withRsync(ctx, client, req, "sync-preview", req.ApprovalID, func(ctx context.Context, runner rsync.Runner, src, dst string) error {
		p, perr := rsync.Preview(ctx, runner, src, dst, opt)
		if perr != nil {
			return perr
		}
		plan = SyncPlan{Source: req.Source, Destination: req.Destination, Changes: p.Changes, Options: opt, Protocol: TransferChannelRsync}
		return nil
	})
	if err != nil {
		return SyncPlan{}, classifyFileError(err)
	}
	return plan, nil
}

func (f *Files) syncApplyRsync(ctx context.Context, client policy.ClientInfo, req SyncRequest) (mirror.Summary, error) {
	opt := f.mirrorOptions(req)
	var sum mirror.Summary
	err := f.withRsync(ctx, client, req, "sync-apply", req.ApprovalID, func(ctx context.Context, runner rsync.Runner, src, dst string) error {
		s, serr := rsync.Apply(ctx, runner, src, dst, opt)
		sum = s
		return serr
	})
	if err != nil {
		return mirror.Summary{}, classifyFileError(err)
	}
	return sum, nil
}

func (f *Files) syncExecuteRsync(ctx context.Context, client policy.ClientInfo, plan SyncPlan, approvalID string) (mirror.Summary, error) {
	req := SyncRequest{Source: plan.Source, Destination: plan.Destination, Protocol: plan.Protocol}
	var sum mirror.Summary
	err := f.withRsync(ctx, client, req, "sync-execute", approvalID, func(ctx context.Context, runner rsync.Runner, src, dst string) error {
		s, serr := rsync.Execute(ctx, runner, rsync.Plan{Source: src, Destination: dst, Changes: plan.Changes, Options: plan.Options}, src, dst)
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

// withRsync authorises both endpoints and hands the engine a runner plus the
// resolved real paths. The same checks as the relayed channels apply: policy
// on each endpoint, every hop's identity and route, configured roots, and the
// absence of session, container and pod targets.
func (f *Files) withRsync(ctx context.Context, client policy.ClientInfo, req SyncRequest, op, approvalID string, fn func(ctx context.Context, runner rsync.Runner, src, dst string) error) error {
	client = f.clientOf(ctx, client)
	srcT, dstT := req.Source, req.Destination
	if strings.TrimSpace(srcT.Path) == "" || strings.TrimSpace(dstT.Path) == "" {
		return errcode.New(errcode.CodeInvalidArgument, "source and destination paths are required")
	}
	for _, t := range []Target{srcT, dstT} {
		if t.Session != "" || t.Container != "" || t.Pod != "" {
			return errcode.New(errcode.CodeCapabilityUnavailable, "rsync supports local and SSH host paths only; session, container and pod targets use the relayed channels")
		}
	}
	opt := f.mirrorOptions(req)
	if _, _, err := rsync.Prepare(srcT.Path, dstT.Path, opt); err != nil {
		return err
	}
	srcLocal, dstLocal := srcT.local(), dstT.local()
	if srcLocal != dstLocal {
		return errcode.New(errcode.CodeCapabilityUnavailable, "rsync channel requires both endpoints on the same host; cross-host transfers use the relayed SFTP/exec channels")
	}
	if srcLocal {
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, srcT, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
		if err := f.authorize(ctx, client, policy.ActionFileTransfer, dstT, map[string]string{"operation": op}, approvalID); err != nil {
			return err
		}
		settings := f.settings()
		home, _ := os.UserHomeDir()
		local, err := files.NewLocal(settings.LocalRoots, home)
		if err != nil {
			return errcode.Wrap(errcode.CodeUnavailable, "open local filesystem", err)
		}
		defer func() { _ = local.Close() }()
		srcReal, err := resolveSyncPath(ctx, local, srcT.Path)
		if err != nil {
			return classifyFileError(err)
		}
		dstReal, err := resolveSyncPath(ctx, local, dstT.Path)
		if err != nil {
			return classifyFileError(err)
		}
		return classifyFileError(fn(ctx, &rsync.LocalRunner{}, srcReal, dstReal))
	}
	hosts := f.a.Hosts()
	if hosts == nil {
		return errcode.New(errcode.CodeUnavailable, "services not ready")
	}
	srcResolved, err := hosts.Resolve(srcT.Host, host.Call{User: srcT.User, Port: srcT.Port})
	if err != nil {
		return classifyFileTargetError(err)
	}
	dstResolved, err := hosts.Resolve(dstT.Host, host.Call{User: dstT.User, Port: dstT.Port})
	if err != nil {
		return classifyFileTargetError(err)
	}
	if srcResolved.Name != dstResolved.Name || srcT.User != dstT.User || srcT.Port != dstT.Port {
		return errcode.New(errcode.CodeCapabilityUnavailable, "rsync channel requires both endpoints on the same host; cross-host transfers use the relayed SFTP/exec channels")
	}
	srcT.Host = srcResolved.Name
	dstT.Host = srcResolved.Name
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, srcT, map[string]string{"operation": op}, approvalID); err != nil {
		return err
	}
	if err := f.authorize(ctx, client, policy.ActionFileTransfer, dstT, map[string]string{"operation": op}, approvalID); err != nil {
		return err
	}
	if err := f.authorizeTransferHops(ctx, client, srcResolved); err != nil {
		return err
	}
	conn, err := f.a.Connect().Dial(ctx, srcResolved.Name, host.Call{User: srcT.User, Port: srcT.Port}, policy.ClientInfo{})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Release() }()
	if err := verifyTransferRoute(conn, srcResolved); err != nil {
		return err
	}
	if err := probeTransferCommand(ctx, conn, srcResolved, "rsync"); err != nil {
		return err
	}
	execFS := newExecFS(conn, f.settings())
	if execFS == nil {
		return errcode.New(errcode.CodeCapabilityUnavailable, "remote host does not offer an exec stream for rsync")
	}
	defer func() { _ = execFS.Close() }()
	srcReal, err := resolveSyncPath(ctx, execFS, srcT.Path)
	if err != nil {
		return classifyFileError(err)
	}
	dstReal, err := resolveSyncPath(ctx, execFS, dstT.Path)
	if err != nil {
		return classifyFileError(err)
	}
	return classifyFileError(fn(ctx, &remoteRsyncRunner{conn: conn}, srcReal, dstReal))
}

// resolveSyncPath resolves an existing path through the filesystem's root
// checks. A destination that does not exist yet is acceptable when its parent
// directory resolves inside the configured roots.
func resolveSyncPath(ctx context.Context, fsys files.FS, p string) (string, error) {
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		return "", errcode.New(errcode.CodeInvalidArgument, "path must be absolute")
	}
	real, err := fsys.RealPath(ctx, cleaned)
	if err == nil {
		return real, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	base := path.Base(cleaned)
	if base == "/" || base == "." || base == ".." {
		return "", err
	}
	realParent, perr := fsys.RealPath(ctx, path.Dir(cleaned))
	if perr != nil {
		return "", perr
	}
	return path.Join(realParent, base), nil
}

// remoteRsyncRunner executes rsync on the already-authorised final hop over
// the SSH exec stream of the same connection. Arguments are quoted once for
// the remote shell; no local shell is involved and no credential is copied.
type remoteRsyncRunner struct {
	conn *connect.Connection
}

func (r *remoteRsyncRunner) Run(ctx context.Context, argv []string, stdin io.Reader) ([]byte, []byte, int, error) {
	var input []byte
	if stdin != nil {
		var err error
		input, err = io.ReadAll(stdin)
		if err != nil {
			return nil, nil, -1, err
		}
	}
	command := append([]string{"sh", "-c", `exec rsync "$@"`, "mssh"}, argv...)
	res, err := r.conn.Exec(ctx, container.Quote(command), nil, sshx.WithInput(input))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, nil, -1, ctxErr
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, nil, -1, err
		}
		return nil, nil, -1, errcode.Wrap(errcode.CodeUnavailable, "rsync exec stream failed", err)
	}
	if res.StdoutTruncated || res.StderrTruncated {
		return []byte(res.Stdout), []byte(res.Stderr), -1, errcode.New(errcode.CodeUnavailable, "rsync output exceeded the bounded buffer")
	}
	code := -1
	if res.ExitCode != nil {
		code = *res.ExitCode
	}
	return []byte(res.Stdout), []byte(res.Stderr), code, nil
}
