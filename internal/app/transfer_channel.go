package app

import (
	"context"
	"fmt"
	"strings"

	"mssh/internal/config"
	"mssh/internal/connect"
	"mssh/internal/container"
	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/host"
	"mssh/internal/policy"
	"mssh/internal/scp"
	"mssh/internal/sshx"
	"mssh/internal/transfer"
)

// TransferChannelSCP selects the legacy SCP file data channel (Q85). It is
// only available for synchronous copies between host or local endpoints.
const TransferChannelSCP = "scp"

type transferChannelKey struct{}

// withTransferChannel marks a transfer context with an explicit channel. The
// channel never changes authorisation: roots, policy decisions and the
// per-hop route check are resolved exactly as for the automatic channel.
func withTransferChannel(ctx context.Context, channel string) context.Context {
	return context.WithValue(ctx, transferChannelKey{}, channel)
}

func transferChannelOf(ctx context.Context) string {
	ch, _ := ctx.Value(transferChannelKey{}).(string)
	return ch
}

// validateTransferProtocol checks the requested channel before anything is
// dialled. SCP cannot offer resume, partial limits, asynchronous jobs or
// session/container/pod targets, so those combinations are refused up front
// instead of silently degrading (Q85, Q87).
func validateTransferProtocol(req TransferCopyRequest) error {
	switch strings.ToLower(strings.TrimSpace(req.Protocol)) {
	case "", "auto":
		return nil
	case TransferChannelDirect:
		if req.Resume {
			return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not support resume")
		}
		if req.Retry != 0 {
			return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not retry or replay a failed or disconnected transfer")
		}
		if req.Async {
			return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not support asynchronous jobs")
		}
		if req.MaxBytes > 0 {
			return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not support partial transfers")
		}
		for _, t := range []Target{req.Source, req.Destination} {
			if t.local() {
				return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer requires two remote hosts")
			}
			if t.Session != "" {
				return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not support session-scoped targets")
			}
			if t.Container != "" || t.Pod != "" {
				return errcode.New(errcode.CodeCapabilityUnavailable, "direct transfer does not support container or pod targets")
			}
		}
		return nil
	case TransferChannelSCP:
		if req.Resume {
			return errcode.New(errcode.CodeCapabilityUnavailable, "scp does not support resume")
		}
		if req.Async {
			return errcode.New(errcode.CodeCapabilityUnavailable, "scp does not support asynchronous jobs")
		}
		if req.MaxBytes > 0 {
			return errcode.New(errcode.CodeCapabilityUnavailable, "scp does not support partial transfers")
		}
		for _, t := range []Target{req.Source, req.Destination} {
			if t.Session != "" {
				return errcode.New(errcode.CodeCapabilityUnavailable, "scp does not support session-scoped targets")
			}
			if t.Container != "" || t.Pod != "" {
				return errcode.New(errcode.CodeCapabilityUnavailable, "scp does not support container or pod targets")
			}
		}
		return nil
	default:
		return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("unknown transfer protocol %q", req.Protocol))
	}
}

// newExecFS builds the exec-stream filesystem over a held connection.
func newExecFS(conn *connect.Connection, settings config.FileSettings) *files.ExecFS {
	execCall := func(ctx context.Context, script string, args []string, stdin []byte) ([]byte, []byte, int, error) {
		argv := append([]string{"sh", "-c", script, "mssh"}, args...)
		res, xerr := conn.Exec(ctx, container.Quote(argv), nil, sshx.WithInput(stdin))
		if xerr != nil {
			return nil, nil, -1, errcode.Wrap(errcode.CodeCapabilityUnavailable, "remote exec stream unavailable", xerr)
		}
		if res.StdoutTruncated || res.StderrTruncated {
			return nil, nil, -1, errcode.New(errcode.CodeUnavailable, "remote exec stream output exceeded the bounded buffer")
		}
		code := -1
		if res.ExitCode != nil {
			code = *res.ExitCode
		}
		return []byte(res.Stdout), []byte(res.Stderr), code, nil
	}
	return files.NewExec(execCall, settings.RemoteRoots, nil)
}

// probeTransferCommand checks on the already-authorised final hop that the
// executable a selected channel relies on exists. A missing tool stops the
// transfer with an explicit capability error before any data moves.
func probeTransferCommand(ctx context.Context, conn *connect.Connection, resolved *host.Target, name string) error {
	res, err := conn.Exec(ctx, "command -v "+name, nil)
	if err == nil && res.ExitCode != nil && *res.ExitCode == 0 && strings.TrimSpace(res.Stdout) != "" {
		return nil
	}
	return errcode.Wrap(errcode.CodeCapabilityUnavailable,
		fmt.Sprintf("%s is not available at hop %d (%s)", name, len(conn.Path), resolved.Name), err)
}

// openSCPChannel serves a transfer endpoint with metadata on the exec-stream
// filesystem and file data on SCP sessions of the same connection.
func (f *Files) openSCPChannel(ctx context.Context, conn *connect.Connection, resolved *host.Target, fn func(files.FS, string) error) error {
	if err := probeTransferCommand(ctx, conn, resolved, "scp"); err != nil {
		return err
	}
	fsys := newExecFS(conn, f.settings())
	if fsys == nil {
		return errcode.New(errcode.CodeCapabilityUnavailable, "remote host does not offer the SCP channel")
	}
	defer func() { _ = fsys.Close() }()
	return classifyFileError(fn(scp.NewFS(fsys, scp.NewSSHRunner(conn.Conn.NewSession)), resolved.Name))
}

// transferSCP copies one file over explicitly selected SCP sessions (Q85).
// The copy runs synchronously: SCP sessions cannot be paused or resumed and
// are not handed to the asynchronous job manager.
func (f *Files) transferSCP(ctx context.Context, client policy.ClientInfo, req TransferCopyRequest) (TransferResult, error) {
	opt := f.transferOpts(req)
	// The connection outlives a cancelled copy just long enough to remove the
	// staged file (Q87): sshx closes its transport when the dial context ends,
	// so the channel opens under a detached context while the copy itself
	// still observes the caller's deadline and cancellation.
	connCtx, cancelConn := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelConn()
	opCtx := withTransferChannel(connCtx, TransferChannelSCP)
	var res transfer.Result
	err := f.open(opCtx, client, req.Source, policy.ActionFileTransfer, "transfer-source", req.ApprovalID, func(src files.FS, _ string) error {
		return f.open(opCtx, client, req.Destination, policy.ActionFileTransfer, "transfer-destination", req.ApprovalID, func(dst files.FS, _ string) error {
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
