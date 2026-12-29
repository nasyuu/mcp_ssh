package cli

import (
	"context"
	"path/filepath"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/repl"
	"mssh/internal/wire"
)

func (e *env) newREPLCmd() *cobra.Command {
	var noHistory bool
	c := &cobra.Command{
		Use:   "repl",
		Short: "Interactive MSSH loop with explicit local/remote context, history and completion (Q164)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			backend, closeFn, err := e.backendFor()
			if err != nil {
				return err
			}
			defer closeFn()
			eng := &repl.Engine{
				Lang:     e.lang,
				In:       e.stdin,
				Out:      e.stdout,
				Err:      e.stderr,
				Backend:  backend,
				Commands: e.replCommands(),
			}
			if !noHistory {
				eng.HistoryPath = filepath.Join(config.DataDir(e.g.dataDir), "repl_history")
			}
			eng.Dispatch = func(ctx context.Context, words []string) error {
				return e.dispatchLocal(ctx, backend, words)
			}
			return eng.Run(cmd.Context())
		},
	}
	c.Flags().BoolVar(&noHistory, "no-history", false, "do not load or save the REPL history file")
	return c
}

// replCommands lists the local command names offered for completion.
func (e *env) replCommands() []string {
	root := NewRootWithBackend(e.stdin, e.stdout, e.stderr, nil)
	var out []string
	for _, c := range root.Commands() {
		if c.Name() == "help" || c.Name() == "completion" {
			continue
		}
		out = append(out, c.Name())
	}
	return out
}

// dispatchLocal executes one local MSSH command line inside the REPL using a
// fresh command tree bound to the same daemon connection.
func (e *env) dispatchLocal(ctx context.Context, backend wire.Backend, words []string) error {
	root := NewRootWithBackend(e.stdin, e.stdout, e.stderr, backend)
	args := make([]string, 0, len(words)+4)
	if e.g.dataDir != "" {
		args = append(args, "--data-dir", e.g.dataDir)
	}
	if e.g.output != "" {
		args = append(args, "--output", e.g.output)
	}
	args = append(args, words...)
	root.SetArgs(args)
	return root.ExecuteContext(ctx)
}
