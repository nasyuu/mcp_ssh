package cli

import (
	"github.com/spf13/cobra"
	"golang.org/x/term"

	"mssh/internal/tui"
)

func (e *env) newTUICmd() *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Terminal UI for hosts, sessions, transfers, logs, approvals, takeover and emergency (Q163)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			backend, closeFn, err := e.backendFor()
			if err != nil {
				return err
			}
			defer closeFn()
			var raw tui.Caller
			if rc, ok := backend.(tui.Caller); ok {
				raw = rc
			} else if r, closeRaw, err := e.rawClient(); err == nil {
				defer closeRaw()
				raw = r
			}
			width, height := 120, 32
			if f, ok := e.stdout.(interface{ Fd() uintptr }); ok && term.IsTerminal(int(f.Fd())) {
				if w, h, err := term.GetSize(int(f.Fd())); err == nil && w > 0 && h > 0 {
					width, height = w, h
				}
			}
			m := tui.New(backend, raw, width, height)
			m.Lang = e.lang
			return m.Run(cmd.Context(), e.stdin, e.stdout)
		},
	}
}
