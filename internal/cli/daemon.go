package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"mssh/internal/app"
	"mssh/internal/config"
	"mssh/internal/daemon"
	"mssh/internal/daemon/api"
	"mssh/internal/daemonclient"
	"mssh/internal/errcode"
	"mssh/internal/wire"
)

// daemonClient connects a CLI command to the daemon as a human client.
func daemonClient(g *globalFlags) (*daemonclient.Client, error) {
	opts := daemonclient.Options{
		DataDir: config.DataDir(g.dataDir),
		Kind:    "cli",
		Name:    "cli",
		Human:   true,
		Version: Version,
		Timeout: 10 * time.Second,
	}
	return daemonclient.New(context.Background(), opts)
}

func newDaemonCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	c := &cobra.Command{
		Use:   "daemon",
		Short: "Run the per-user daemon and manage its lifecycle",
	}
	c.AddCommand(newDaemonRunCmd(g, stdout))
	c.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show daemon status",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateOutput(g.output); err != nil {
				return err
			}
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer cl.Close()
			st, err := cl.Status(cmd.Context())
			if err != nil {
				return err
			}
			if g.output == "json" {
				return writeJSON(stdout, st)
			}
			lock := "unlocked"
			if st.Locked {
				lock = "locked"
			}
			_, err = fmt.Fprintf(stdout, "daemon: running (pid %d, version %s)\ncredential store: %s\nmode: %s\nclients: %d\nsessions: %d\ntasks: %d\npending approvals: %d\n",
				st.PID, st.Version, lock, st.Mode, st.Clients, st.Sessions, st.Tasks, st.Approvals)
			return err
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "unlock",
		Short: "Unlock the credential store (asks for the passphrase)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			pass, err := readPassphrase("Master passphrase: ")
			if err != nil {
				return err
			}
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer cl.Close()
			if err := cl.Unlock(cmd.Context(), wire.UnlockRequest{Passphrase: pass}); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "credential store unlocked")
			return err
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "lock",
		Short: "Lock the credential store",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer cl.Close()
			if err := cl.Lock(cmd.Context(), "manual"); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "credential store locked")
			return err
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "stop",
		Short: "Stop the running daemon",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer cl.Close()
			var out struct{}
			if err := cl.Call(cmd.Context(), "daemon.stop", nil, &out); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "daemon stopped")
			return err
		},
	})
	return c
}

func newDaemonRunCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "run",
		Short: "Run the daemon in the foreground (one per data directory)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			loader, err := g.loader()
			if err != nil {
				return err
			}
			cfg, err := config.NewManager(config.ManagerOptions{Loader: loader})
			if err != nil {
				return err
			}
			dataDir := config.DataDir(g.dataDir)
			a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg, Version: Version})
			if err != nil {
				return err
			}
			defer a.Close()
			d, err := daemon.New(daemon.Options{
				DataDir:   dataDir,
				Version:   Version,
				Clients:   a.ClientStore(),
				Approvals: a.Approvals(),
				Redact:    a.Redactor().Text,
			})
			if err != nil {
				return err
			}
			h := api.Register(d, a)
			defer h.Close()
			if err := d.Start(ctx); err != nil {
				if errors.Is(err, daemon.ErrAlreadyRunning) {
					return errcode.New(errcode.CodeUnavailable, "daemon is already running for "+dataDir)
				}
				return err
			}
			_, _ = fmt.Fprintln(stdout, "mssh daemon listening on", d.Addr())
			select {
			case <-ctx.Done():
			case <-d.Done():
			}
			shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = d.Stop(shutdown)
			return nil
		},
	}
}

// readPassphrase reads a secret from stdin. On a terminal the input is
// un-echoed; a piped stdin is read up to the first newline.
func readPassphrase(prompt string) (string, error) {
	if term.IsTerminal(int(os.Stdin.Fd())) {
		_, _ = fmt.Fprint(os.Stderr, prompt)
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		_, _ = fmt.Fprintln(os.Stderr)
		if err != nil {
			return "", errcode.Wrap(errcode.CodeInvalidArgument, "cannot read passphrase", err)
		}
		return strings.TrimRight(string(b), "\r\n"), nil
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && len(line) == 0 {
		return "", errcode.New(errcode.CodeInvalidArgument, "passphrase expected on stdin")
	}
	return strings.TrimRight(line, "\r\n"), nil
}

func writeJSON(w io.Writer, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(b))
	return err
}
