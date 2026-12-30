package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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
	"mssh/internal/userservice"
	"mssh/internal/vault"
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
	c.AddCommand(newDaemonServiceCmd(g, stdout))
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
			defer func() { _ = cl.Close() }()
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
			defer func() { _ = cl.Close() }()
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
			defer func() { _ = cl.Close() }()
			if err := cl.Lock(cmd.Context(), "manual"); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "credential store locked")
			return err
		},
	})
	var emergencyReason string
	emergency := &cobra.Command{
		Use:   "emergency-stop",
		Short: "Freeze dispatch, revoke leases and stop running tasks",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer func() { _ = cl.Close() }()
			var out map[string]any
			if err := cl.Call(cmd.Context(), "daemon.emergency_stop", map[string]any{"reason": emergencyReason}, &out); err != nil {
				return err
			}
			b, err := json.MarshalIndent(out, "", "  ")
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, string(b))
			return err
		},
	}
	emergency.Flags().StringVar(&emergencyReason, "reason", "", "reason recorded on stopped tasks")
	c.AddCommand(emergency)
	c.AddCommand(&cobra.Command{
		Use:   "resume",
		Short: "Allow new tasks after an emergency stop",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cl, err := daemonClient(g)
			if err != nil {
				return err
			}
			defer func() { _ = cl.Close() }()
			var out struct {
				Resumed bool `json:"resumed"`
			}
			if err := cl.Call(cmd.Context(), "daemon.resume", nil, &out); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "tasks resumed:", out.Resumed)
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
			defer func() { _ = cl.Close() }()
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
	var logFile string
	c := &cobra.Command{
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
			cfg, err := config.NewManager(config.ManagerOptions{Loader: loader, PollInterval: 5 * time.Second})
			if err != nil {
				return err
			}
			dataDir := config.DataDir(g.dataDir)
			var logger *slog.Logger
			if logFile != "" {
				if err := os.MkdirAll(filepath.Dir(logFile), 0o700); err != nil {
					return errcode.Wrap(errcode.CodeUnavailable, "cannot create log directory", err)
				}
				lf, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
				if err != nil {
					return errcode.Wrap(errcode.CodeUnavailable, "cannot open log file", err)
				}
				defer func() { _ = lf.Close() }()
				logger = slog.New(slog.NewTextHandler(lf, &slog.HandlerOptions{Level: slog.LevelInfo}))
			}
			a, err := app.Open(ctx, app.Options{DataDir: dataDir, Config: cfg, Version: Version, Logger: logger})
			if err != nil {
				return err
			}
			defer func() { _ = a.Close() }()
			d, err := daemon.New(daemon.Options{
				DataDir:   dataDir,
				Version:   Version,
				Logger:    logger,
				Clients:   a.ClientStore(),
				Approvals: a.Approvals(),
				Redact:    a.Redactor().Text,
				VerifyHuman: func(ctx context.Context, _ string, required bool) bool {
					if !required {
						return false
					}
					return vault.VerifySystemOperator(ctx) == nil
				},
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
			if logger != nil {
				logger.Info("daemon listening", "addr", d.Addr(), "version", Version)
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
	c.Flags().StringVar(&logFile, "log-file", "", "append daemon logs to this file")
	return c
}

func newDaemonServiceCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	c := &cobra.Command{
		Use:   "service",
		Short: "Install and manage the optional user-level daemon service",
	}
	manager := func() (*userservice.Manager, error) {
		return userservice.New(userservice.Options{DataDir: config.DataDir(g.dataDir)})
	}
	c.AddCommand(&cobra.Command{
		Use:   "install",
		Short: "Install user-level autostart for the daemon and start it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := manager()
			if err != nil {
				return err
			}
			if err := m.Install(cmd.Context()); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "daemon service installed:", m.UnitPath())
			return err
		},
	})
	c.AddCommand(&cobra.Command{
		Use:     "remove",
		Aliases: []string{"uninstall"},
		Short:   "Stop and remove the user-level daemon service",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := manager()
			if err != nil {
				return err
			}
			if err := m.Remove(cmd.Context()); err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, "daemon service removed")
			return err
		},
	})
	for _, action := range []struct {
		name string
		desc string
		fn   func(*userservice.Manager, context.Context) error
	}{
		{"start", "Start the installed daemon service", func(m *userservice.Manager, ctx context.Context) error { return m.Start(ctx) }},
		{"stop", "Stop the running daemon service", func(m *userservice.Manager, ctx context.Context) error { return m.Stop(ctx) }},
		{"restart", "Restart the daemon service", func(m *userservice.Manager, ctx context.Context) error { return m.Restart(ctx) }},
	} {
		action := action
		c.AddCommand(&cobra.Command{
			Use:   action.name,
			Short: action.desc,
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				m, err := manager()
				if err != nil {
					return err
				}
				if err := action.fn(m, cmd.Context()); err != nil {
					return err
				}
				done := map[string]string{"start": "started", "stop": "stopped", "restart": "restarted"}[action.name]
				_, err = fmt.Fprintln(stdout, "daemon service", done)
				return err
			},
		})
	}
	c.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show whether the daemon service is active",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m, err := manager()
			if err != nil {
				return err
			}
			st, err := m.Status(cmd.Context())
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, st)
			return err
		},
	})
	var lines int
	logs := &cobra.Command{
		Use:   "logs",
		Short: "Show the tail of the daemon service log",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			m, err := manager()
			if err != nil {
				return err
			}
			entries, err := m.Logs(lines)
			if err != nil {
				return err
			}
			for _, l := range entries {
				if _, err := fmt.Fprintln(stdout, l); err != nil {
					return err
				}
			}
			return nil
		},
	}
	logs.Flags().IntVar(&lines, "lines", 50, "number of log lines")
	c.AddCommand(logs)
	return c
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
