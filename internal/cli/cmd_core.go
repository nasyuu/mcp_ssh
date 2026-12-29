package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

func (e *env) withBackend(fn func(b wire.Backend) error) error {
	b, closeFn, err := e.backendFor()
	if err != nil {
		return err
	}
	defer closeFn()
	return fn(b)
}

func (e *env) registerCommands(root *cobra.Command) {
	root.AddCommand(e.newConnectCmd())
	root.AddCommand(e.newExecCmd())
	root.AddCommand(e.newShellCmd())
	root.AddCommand(e.newHostCmd())
	root.AddCommand(e.newCredentialCmd())
	root.AddCommand(e.newSessionCmd())
	root.AddCommand(e.newTaskCmd())
	root.AddCommand(e.newApprovalCmd())
	root.AddCommand(e.newClientCmd())
	root.AddCommand(e.newFileCmd())
	e.addTransferCommands(root)
	root.AddCommand(e.newPlanCmd())
	e.addOpsCommands(root)
	root.AddCommand(e.newAuditCmd())
	root.AddCommand(e.newShareCmd())
	root.AddCommand(e.newCompletionCmd(root))
	root.AddCommand(e.newTUICmd())
	root.AddCommand(e.newREPLCmd())
	e.addReleaseCommands(root)
}

func (e *env) newConnectCmd() *cobra.Command {
	var user, profile, credential, name, purpose, tmux, approval string
	var port, ttl int
	var jump []string
	var pinned, nonInteractive bool
	cmd := &cobra.Command{
		Use:   "connect <spec>",
		Short: "Open a session to a host (explicit form; also `mssh <host>`)",
		Args:  cobra.ExactArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			return e.completeHosts(args, toComplete)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.ConnectRequest{
				Spec: args[0], User: user, Port: port, Jump: jump, Name: name, Purpose: purpose,
				LoginProfile: profile, Credential: credential, Tmux: tmux, Pinned: pinned, TTLSeconds: ttl, ApprovalID: approval,
			}
			var out *wire.SessionInfo
			err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.Connect(cmd.Context(), req)
				return err
			})
			if err != nil {
				return err
			}
			return e.render(out, "id", "name", "host", "user", "status", "client", "control", "created_at")
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&user, "user", "", "remote user")
	fs.IntVar(&port, "port", 0, "SSH port")
	fs.StringSliceVar(&jump, "jump", nil, "jump hosts")
	_ = cmd.RegisterFlagCompletionFunc("user", e.completeUsers)
	fs.StringVar(&profile, "profile", "", "login profile")
	fs.StringVar(&credential, "credential", "", "credential reference")
	fs.StringVar(&name, "name", "", "session name")
	fs.StringVar(&purpose, "purpose", "", "session purpose")
	fs.StringVar(&tmux, "tmux", "", "tmux session name inside the remote shell")
	fs.BoolVar(&pinned, "pinned", false, "pin the session")
	fs.IntVar(&ttl, "ttl", 0, "session idle TTL in seconds")
	fs.StringVar(&approval, "approval", "", "approval id for a pending request")
	fs.BoolVar(&nonInteractive, "non-interactive", false, "do not attach a terminal")
	return cmd
}

func (e *env) newExecCmd() *cobra.Command {
	var user, mode, cwd, session, approval, idempotency, encoding, shell string
	var inputPattern, completePattern string
	var port int
	var jump, envs []string
	var timeoutSec int
	var wait time.Duration
	var nonInteractive, program, pty, readStdin, interactive bool
	cmd := &cobra.Command{
		Use:   "exec <target> [command...]",
		Short: "Run a command on a host (exec channel) or in a session shell",
		Args:  cobra.MinimumNArgs(1),
		ValidArgsFunction: func(_ *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
			if len(args) == 0 {
				return e.completeHosts(args, toComplete)
			}
			return nil, cobra.ShellCompDirectiveNoFileComp
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.ExecRequest{
				Mode: mode, Cwd: cwd, Session: session, Target: args[0],
				ApprovalID: approval, Idempotency: idempotency, Timeout: timeoutSec,
				InputPattern: inputPattern, CompletePattern: completePattern, Interactive: interactive,
			}
			if session != "" {
				req.Session = session
				req.Target = ""
				req.Command = strings.Join(args, " ")
			} else if len(args) > 1 {
				if program {
					req.Program = args[1:]
				} else {
					req.Command = strings.Join(args[1:], " ")
				}
			} else {
				return errcode.New(errcode.CodeInvalidArgument, "a command is required")
			}
			envMap, envErr := parseKeyValues(envs)
			if envErr != nil {
				return errcode.Wrap(errcode.CodeInvalidArgument, "invalid --env entry", envErr)
			}
			req.Env = envMap
			req.Encoding, req.Shell, req.PTY, req.User = encoding, shell, pty, user
			if readStdin {
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return errcode.Wrap(errcode.CodeInvalidArgument, "read stdin", err)
				}
				req.Stdin = string(data)
			}
			if port != 0 || len(jump) > 0 {
				return errcode.New(errcode.CodeInvalidArgument, "mssh exec does not accept --port or --jump; configure the target host or open a session with mssh connect")
			}
			if req.Mode == "" {
				req.Mode = "sync"
			}
			if req.Mode == "auto" && wait == 0 {
				wait = 30 * time.Second
			}
			ctx := cmd.Context()
			if wait > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, wait)
				defer cancel()
			}
			var task *wire.TaskInfo
			err := e.withBackend(func(b wire.Backend) error {
				var err error
				task, err = b.Exec(ctx, req)
				if err != nil {
					return err
				}
				if (task.Status == "running" || task.Status == "queued" || task.Status == "pending") && wait > 0 {
					if done, werr := b.TaskWait(ctx, task.ID, wait); werr == nil && done != nil {
						task = done
					} else if werr != nil && errcode.Code(werr) != errcode.CodeCommandTimeout {
						return werr
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			if err := e.printTaskOutput(cmd.Context(), task); err != nil {
				return err
			}
			return e.taskResult(task)
		},
	}
	fs := cmd.Flags()
	fs.StringVar(&user, "user", "", "remote user")
	fs.IntVar(&port, "port", 0, "SSH port")
	fs.StringSliceVar(&jump, "jump", nil, "jump hosts")
	fs.StringVar(&mode, "mode", "sync", "execution mode: sync, async, auto")
	fs.StringVar(&cwd, "cwd", "", "working directory")
	fs.DurationVar(&wait, "wait", 0, "bounded wait in auto/sync mode (e.g. 30s)")
	fs.IntVar(&timeoutSec, "timeout", 0, "remote command timeout in seconds")
	fs.StringVar(&inputPattern, "input-pattern", "", "regexp on output that marks waiting_input")
	fs.StringVar(&completePattern, "complete-pattern", "", "fallback regexp on output that marks success")
	fs.BoolVar(&interactive, "interactive", false, "allow input while the command is running")
	fs.StringVar(&session, "session", "", "run inside an existing session shell instead of a target")
	fs.StringVar(&approval, "approval", "", "approval id for a pending request")
	fs.StringVar(&idempotency, "idempotency", "", "idempotency key")
	fs.StringSliceVar(&envs, "env", nil, "environment overrides KEY=VALUE")
	fs.StringVar(&encoding, "encoding", "", "text encoding of stdin and output")
	fs.StringVar(&shell, "shell", "", "shell used to interpret the command text")
	fs.BoolVar(&pty, "pty", false, "request a pseudo-terminal for the command")
	fs.BoolVar(&readStdin, "stdin", false, "read standard input and send it to the command")
	fs.BoolVar(&program, "argv", false, "treat the command arguments as an argv vector")
	fs.BoolVar(&nonInteractive, "non-interactive", false, "never wait for a human")
	return cmd
}

// printTaskOutput renders a task. For text/quiet it writes the raw output to
// stdout and prints the remote exit code separately so it never becomes the
// CLI exit code (Q167).
func (e *env) printTaskOutput(ctx context.Context, t *wire.TaskInfo) error {
	if t == nil {
		return nil
	}
	switch e.g.output {
	case "text", "quiet":
		var out *wire.TaskOutput
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			out, err = b.TaskOutput(ctx, t.ID, wire.OutputSpec{Mode: "full"})
			return err
		}); err != nil {
			return err
		}
		if len(out.Bytes) > 0 {
			if _, err := e.stdout.Write(out.Bytes); err != nil {
				return err
			}
			if out.Bytes[len(out.Bytes)-1] != '\n' {
				_, _ = e.stdout.Write([]byte("\n"))
			}
		}
		if e.g.output != "quiet" {
			if t.ExitCode != nil {
				_, _ = fmt.Fprintf(e.stderr, "remote exit code: %d (task %s, status %s)\n", *t.ExitCode, t.ID, t.Status)
			} else {
				_, _ = fmt.Fprintf(e.stderr, "task %s: %s\n", t.ID, t.Status)
			}
		}
		return nil
	}
	return e.render(t, "id", "status", "exit_code", "remote_state", "command", "error")
}

func (e *env) newShellCmd() *cobra.Command {
	var profile, credential, name, tmux string
	var port int
	var jump []string
	cmd := &cobra.Command{
		Use:   "shell <target>",
		Short: "Open a session and attach an interactive terminal",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var sess *wire.SessionInfo
			err := e.withBackend(func(b wire.Backend) error {
				var err error
				sess, err = b.Connect(cmd.Context(), wire.ConnectRequest{
					Spec: args[0], Port: port, Jump: jump, Name: name, LoginProfile: profile, Credential: credential, Tmux: tmux,
				})
				return err
			})
			if err != nil {
				return err
			}
			return e.attach(cmd.Context(), sess.ID)
		},
	}
	fs := cmd.Flags()
	fs.IntVar(&port, "port", 0, "SSH port")
	fs.StringSliceVar(&jump, "jump", nil, "jump hosts")
	fs.StringVar(&profile, "profile", "", "login profile")
	fs.StringVar(&credential, "credential", "", "credential reference")
	fs.StringVar(&name, "name", "", "session name")
	fs.StringVar(&tmux, "tmux", "", "tmux session name")
	return cmd
}

func (e *env) newHostCmd() *cobra.Command {
	c := &cobra.Command{Use: "host", Short: "Inspect or change registered hosts"}
	c.AddCommand(e.hostChangeCmds()...)
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List hosts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.HostInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.HostList(cmd.Context())
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "name", "address", "port", "user", "groups", "login_profile")
		},
	})
	return c
}

func (e *env) newCredentialCmd() *cobra.Command {
	c := &cobra.Command{Use: "credential", Short: "Manage credentials and inspect references"}
	c.AddCommand(e.credentialChange("add"), e.credentialChange("rotate"), e.credentialChange("delete"))
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List stored credentials (metadata only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.CredentialInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.CredentialList(cmd.Context())
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "name", "kind", "target", "user", "stage", "updated_at")
		},
	})
	return c
}

func (e *env) newSessionCmd() *cobra.Command {
	c := &cobra.Command{Use: "session", Short: "Manage sessions, terminal control and handover"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List sessions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.SessionInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.SessionList(cmd.Context(), wire.SessionFilter{})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "name", "host", "user", "status", "client", "control", "created_at")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:               "show <id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Show one session in detail",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.SessionInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.SessionGet(cmd.Context(), args[0])
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "name", "host", "user", "status", "client", "control", "control_human", "pending_control", "tmux_session")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:               "close <id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Close a session",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := e.withBackend(func(b wire.Backend) error { return b.SessionClose(cmd.Context(), args[0]) }); err != nil {
				return err
			}
			return e.render(map[string]string{"closed": args[0]}, "closed")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:               "release <id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Release write control of a session (hand back to waiting client)",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.SessionInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.SessionRelease(cmd.Context(), args[0])
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "control", "control_human", "client", "can_write")
		},
	})
	c.AddCommand(e.newSessionLayerCmd("enter", false))
	c.AddCommand(e.newSessionLayerCmd("exit", true))
	c.AddCommand(e.newHandoverCmd())
	c.AddCommand(e.newWatchCmd())
	return c
}

func (e *env) newSessionLayerCmd(_ string, exit bool) *cobra.Command {
	var kind, user, credential string
	use := "enter <id>"
	short := "Enter a privileged login layer (su/sudo)"
	if exit {
		use = "exit <id>"
		short = "Leave the current privileged layer"
	}
	cmd := &cobra.Command{
		Use:               use,
		Short:             short,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: e.completeSessionArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.SessionInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				if exit {
					out, err = b.SessionExit(cmd.Context(), args[0])
				} else {
					out, err = b.SessionEnter(cmd.Context(), wire.EnterRequest{SessionID: args[0], Kind: kind, User: user, Credential: credential})
				}
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "user", "layers", "control")
		},
	}
	if !exit {
		fs := cmd.Flags()
		fs.StringVar(&kind, "kind", "su", "layer kind: su or sudo")
		fs.StringVar(&user, "as", "", "target user")
		fs.StringVar(&credential, "credential", "", "credential reference")
		_ = cmd.MarkFlagRequired("as")
	}
	return cmd
}

func (e *env) newHandoverCmd() *cobra.Command {
	c := &cobra.Command{Use: "handover", Short: "Request, inspect and cancel session control handover"}
	var reason string
	var force bool
	req := &cobra.Command{
		Use:               "request <session-id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Request write control of a session",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			mode := "queue"
			if force {
				mode = "force"
			}
			var out *wire.ControlRequestInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.HandoverRequest(cmd.Context(), wire.HandoverRequest{SessionID: args[0], Reason: reason, Mode: mode})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "session", "requester", "status", "mode", "created_at")
		},
	}
	req.Flags().StringVar(&reason, "reason", "", "reason for the request")
	req.Flags().BoolVar(&force, "force", false, "request an immediate forced takeover (human clients only)")
	req.Flags().StringVar(&reason, "note", "", "reason for the request")
	c.AddCommand(req)
	c.AddCommand(&cobra.Command{
		Use:               "status <session-id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Show control requests for a session",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out []wire.ControlRequestInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.HandoverStatus(cmd.Context(), args[0])
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "session", "requester", "status", "mode", "created_at")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "cancel <request-id>",
		Short: "Cancel a pending handover request",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := e.withBackend(func(b wire.Backend) error { return b.HandoverCancel(cmd.Context(), args[0]) }); err != nil {
				return err
			}
			return e.render(map[string]string{"cancelled": args[0]}, "cancelled")
		},
	})
	return c
}

func (e *env) newTaskCmd() *cobra.Command {
	c := &cobra.Command{Use: "task", Short: "Inspect, wait for and cancel tasks"}
	var client, target, status string
	list := &cobra.Command{
		Use:   "list",
		Short: "List tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.TaskInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskList(cmd.Context(), wire.TaskFilter{Client: client, Target: target, Status: status})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "exit_code", "target", "session", "command", "created_at")
		},
	}
	list.Flags().StringVar(&client, "client", "", "filter by client")
	list.Flags().StringVar(&target, "target", "", "filter by target")
	list.Flags().StringVar(&status, "status", "", "filter by status")
	c.AddCommand(list)
	c.AddCommand(&cobra.Command{
		Use:               "show <id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Show one task",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.TaskInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskGet(cmd.Context(), args[0])
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "exit_code", "remote_state", "target", "session", "command", "error")
		},
	})
	var mode, filter string
	var lines int
	var maxBytes int64
	var cursor uint64
	outCmd := &cobra.Command{
		Use:   "output <id>",
		Short: "Read task output",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			spec := wire.OutputSpec{Mode: mode, Lines: lines, Filter: filter, Cursor: cursor, MaxBytes: int(maxBytes)}
			var out *wire.TaskOutput
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskOutput(cmd.Context(), args[0], spec)
				return err
			}); err != nil {
				return err
			}
			switch e.g.output {
			case "json", "jsonl", "yaml":
				return e.render(out)
			default:
				if _, err := e.stdout.Write(out.Bytes); err != nil {
					return err
				}
				if len(out.Bytes) > 0 && out.Bytes[len(out.Bytes)-1] != '\n' {
					_, _ = e.stdout.Write([]byte("\n"))
				}
				if e.g.output != "quiet" {
					_, _ = fmt.Fprintf(e.stderr, "cursor: %d done: %v truncated: %v\n", out.NextCursor, out.Done, out.Truncated)
				}
				return nil
			}
		},
	}
	ofs := outCmd.Flags()
	ofs.StringVar(&mode, "mode", "full", "output slice: full, head, tail, head_tail, range, filter, since, reference")
	ofs.IntVar(&lines, "lines", 0, "number of lines")
	ofs.StringVar(&filter, "filter", "", "substring filter")
	ofs.Uint64Var(&cursor, "cursor", 0, "start cursor")
	ofs.Int64Var(&maxBytes, "max-bytes", 0, "maximum bytes")
	c.AddCommand(outCmd)
	var cancelMode string
	constraint := &cobra.Command{
		Use:   "cancel <id>",
		Short: "Interrupt, terminate or detach a task",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.TaskInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskCancel(cmd.Context(), wire.CancelRequest{TaskID: args[0], Mode: cancelMode})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "exit_code", "error")
		},
	}
	constraint.Flags().StringVar(&cancelMode, "mode", "interrupt", "interrupt, terminate, kill or detach")
	c.AddCommand(constraint)
	var inputSecret bool
	inputCmd := &cobra.Command{
		Use:   "input <id> [text]",
		Short: "Send input to a task waiting for interactive input",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := ""
			if len(args) == 2 {
				text = args[1]
			} else {
				data, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return errcode.Wrap(errcode.CodeInvalidArgument, "read input", err)
				}
				text = string(data)
			}
			var out *wire.TaskInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskInput(cmd.Context(), wire.TaskInputRequest{TaskID: args[0], Input: text, Secret: inputSecret})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "remote_state", "completed_by")
		},
	}
	inputCmd.Flags().BoolVar(&inputSecret, "secret", false, "redact the input from task output")
	c.AddCommand(inputCmd)
	var wait time.Duration
	waitCmd := &cobra.Command{
		Use:   "wait <id>",
		Short: "Bounded wait for a task to reach a terminal state",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if wait <= 0 {
				wait = 30 * time.Second
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), wait)
			defer cancel()
			var out *wire.TaskInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TaskWait(ctx, args[0], wait)
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "status", "exit_code", "error")
		},
	}
	waitCmd.Flags().DurationVar(&wait, "timeout", 30*time.Second, "bounded wait")
	c.AddCommand(waitCmd)
	return c
}

func (e *env) newApprovalCmd() *cobra.Command {
	c := &cobra.Command{Use: "approval", Short: "List, inspect and decide approval requests"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List approvals",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.ApprovalInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.ApprovalList(cmd.Context())
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "requester", "action", "subject", "status", "expires_at")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:               "show <id>",
		ValidArgsFunction: e.completeSessionArg,
		Short:             "Show one approval",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.ApprovalInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.ApprovalGet(cmd.Context(), args[0])
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "requester", "action", "subject", "reason", "status", "approver", "decision_reason")
		},
	})
	for verb, short := range map[string]string{
		"approve": "Approve a pending request",
		"deny":    "Deny a pending request",
		"revoke":  "Revoke a pending or approved request",
		"cancel":  "Cancel your own pending request",
	} {
		var reason string
		cmd := &cobra.Command{
			Use:   verb + " <id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				rc, closeFn, err := e.rawClient()
				if err != nil {
					return err
				}
				defer closeFn()
				method := "approval." + verb
				params := map[string]any{"id": args[0]}
				if verb != "cancel" {
					params["reason"] = reason
				}
				if verb == "approve" || verb == "deny" {
					method = "approval.decide"
					params["approve"] = verb == "approve"
				}
				var out wire.ApprovalInfo
				if err := rc.Call(cmd.Context(), method, params, &out); err != nil {
					return err
				}
				return e.render(&out, "id", "status", "approver", "decision_reason")
			},
		}
		if verb != "cancel" {
			cmd.Flags().StringVar(&reason, "reason", "", "decision reason")
			cmd.Flags().StringVar(&reason, "note", "", "decision reason")
		}
		c.AddCommand(cmd)
	}
	return c
}

func (e *env) newClientCmd() *cobra.Command {
	c := &cobra.Command{Use: "client", Short: "Inspect and revoke registered clients"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List registered clients",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			rc, closeFn, err := e.rawClient()
			if err != nil {
				return err
			}
			defer closeFn()
			var out []map[string]any
			if err := rc.Call(cmd.Context(), "client.list", nil, &out); err != nil {
				return err
			}
			return e.render(out, "id", "name", "kind", "human", "revoked_at")
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "revoke <id>",
		Short: "Revoke a client registration and close its sessions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, closeFn, err := e.rawClient()
			if err != nil {
				return err
			}
			defer closeFn()
			if err := rc.Call(cmd.Context(), "client.revoke", map[string]any{"id": args[0]}, nil); err != nil {
				return err
			}
			return e.render(map[string]string{"revoked": args[0]}, "revoked")
		},
	})
	var pauseReason string
	pauseCmd := &cobra.Command{
		Use:   "pause <client>",
		Short: "Pause a client's queued tasks and reject new work and input (human only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, closeFn, err := e.rawClient()
			if err != nil {
				return err
			}
			defer closeFn()
			var out map[string]any
			if err := rc.Call(cmd.Context(), "client.pause", map[string]any{"client": args[0], "reason": pauseReason}, &out); err != nil {
				return err
			}
			return e.render(out, "client", "paused", "changed", "reason")
		},
	}
	pauseCmd.Flags().StringVar(&pauseReason, "reason", "", "reason shown on paused tasks")
	c.AddCommand(pauseCmd)
	c.AddCommand(&cobra.Command{
		Use:   "resume <client>",
		Short: "Resume a paused client and requeue its paused tasks (human only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			rc, closeFn, err := e.rawClient()
			if err != nil {
				return err
			}
			defer closeFn()
			var out map[string]any
			if err := rc.Call(cmd.Context(), "client.resume", map[string]any{"client": args[0]}, &out); err != nil {
				return err
			}
			return e.render(out, "client", "resumed", "paused", "changed")
		},
	})
	return c
}

func (e *env) newWatchCmd() *cobra.Command {
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "watch <session-id>",
		Short: "Stream a session's terminal output to stdout (read-only unless you hold control)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}
			var since uint64
			for {
				var screen *wire.TerminalScreen
				err := e.withBackend(func(b wire.Backend) error {
					var err error
					screen, err = b.Terminal(ctx, wire.TerminalRequest{SessionID: args[0], Since: since})
					return err
				})
				if err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
				if len(screen.Bytes) > 0 {
					if _, err := e.stdout.Write(screen.Bytes); err != nil {
						return err
					}
					since = screen.Cursor
				}
				info, gerr := e.sessionStatus(ctx, args[0])
				if gerr != nil || info == "" || info == "closed" {
					return nil
				}
				select {
				case <-ctx.Done():
					return nil
				case <-time.After(150 * time.Millisecond):
				}
			}
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "stop watching after this duration")
	return cmd
}

func (e *env) sessionStatus(ctx context.Context, id string) (string, error) {
	var status string
	err := e.withBackend(func(b wire.Backend) error {
		s, err := b.SessionGet(ctx, id)
		if err != nil {
			return err
		}
		status = s.Status
		return nil
	})
	return status, err
}

var _ = os.Stdin
