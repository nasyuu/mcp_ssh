package cli

import (
	"context"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// planColumns is the default table view of a change plan.
var planColumns = []string{"id", "kind", "status", "approval_id", "hash", "revision", "expires_at"}

func (e *env) newPlanCmd() *cobra.Command {
	c := &cobra.Command{Use: "plan", Short: "Create, query, execute or cancel frozen change plans"}

	var kind, source, dest, symlinks string
	var include, exclude []string
	var recursive, del, preserveMode, preserveTime bool
	var maxBytes int64
	create := &cobra.Command{
		Use:   "create",
		Short: "Preview an operation and freeze it into a plan awaiting approval",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if kind == "" {
				kind = "sync"
			}
			if kind != "sync" {
				return errcode.New(errcode.CodeInvalidArgument, "unsupported plan kind; use sync")
			}
			if source == "" || dest == "" {
				return errcode.New(errcode.CodeInvalidArgument, "plan create requires --source and --to")
			}
			req := wire.PlanCreateRequest{
				Kind: "sync",
				Sync: &wire.SyncRequest{
					Source:      splitFileTarget(source, "", 0),
					Destination: splitFileTarget(dest, "", 0),
					Include:     include, Exclude: exclude, Recursive: recursive, Delete: del,
					PreserveMode: preserveMode, PreserveTime: preserveTime, MaxBytes: maxBytes, Symlinks: symlinks,
				},
			}
			var out *wire.PlanInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.PlanCreate(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			return e.render(out, planColumns...)
		},
	}
	create.Flags().StringVar(&kind, "kind", "sync", "plan kind (sync)")
	create.Flags().StringVar(&source, "source", "", "source path or host:path")
	create.Flags().StringVar(&dest, "to", "", "destination path or host:path")
	create.Flags().StringArrayVar(&include, "include", nil, "path globs to include")
	create.Flags().StringArrayVar(&exclude, "exclude", nil, "path globs to exclude")
	create.Flags().BoolVar(&recursive, "recursive", false, "descend into subdirectories")
	create.Flags().BoolVar(&del, "delete", false, "mirror mode: delete destination-only entries")
	create.Flags().BoolVar(&preserveMode, "preserve-mode", false, "copy permission bits")
	create.Flags().BoolVar(&preserveTime, "preserve-time", false, "copy modification time")
	create.Flags().Int64Var(&maxBytes, "max-bytes", 0, "maximum total transfer size")
	create.Flags().StringVar(&symlinks, "symlinks", "", "skip, reject or follow")
	c.AddCommand(create)

	list := &cobra.Command{
		Use:   "list",
		Short: "List change plans owned by this client",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []wire.PlanInfo
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.PlanList(cmd.Context())
				return err
			}); err != nil {
				return err
			}
			return e.render(out, planColumns...)
		},
	}
	c.AddCommand(list)

	idAction := func(use, short string, call func(ctx context.Context, b wire.Backend, id string) (*wire.PlanInfo, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <plan-id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				var out *wire.PlanInfo
				if err := e.withBackend(func(b wire.Backend) error {
					var err error
					out, err = call(cmd.Context(), b, args[0])
					return err
				}); err != nil {
					return err
				}
				return e.render(out, planColumns...)
			},
		}
	}
	c.AddCommand(idAction("show", "Show a plan", func(ctx context.Context, b wire.Backend, id string) (*wire.PlanInfo, error) {
		return b.PlanGet(ctx, id)
	}))
	c.AddCommand(idAction("apply", "Execute the frozen plan after re-checking revision, policy and approval", func(ctx context.Context, b wire.Backend, id string) (*wire.PlanInfo, error) {
		return b.PlanApply(ctx, id)
	}))
	c.AddCommand(idAction("cancel", "Cancel a pending plan or request cancellation of a running plan", func(ctx context.Context, b wire.Backend, id string) (*wire.PlanInfo, error) {
		return b.PlanCancel(ctx, id)
	}))
	return c
}
