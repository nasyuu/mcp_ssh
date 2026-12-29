package cli

import (
	"context"
	"fmt"
	"io"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/daemonclient"
	"mssh/internal/mcpconfig"
	"mssh/internal/mcpserver"
)

func newMCPCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Run the MCP server and generate client configuration",
	}
	c.AddCommand(newMCPServeCmd(g))
	c.AddCommand(newMCPConfigCmd(g, stdout))
	return c
}

func newMCPServeCmd(g *globalFlags) *cobra.Command {
	var name, preset string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve MSSH tools over MCP stdio (connects to the local daemon)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			// MCP hosts are automation clients: no policy grants them human
			// status (Q151), so user-level changes always require approval.
			cl, err := daemonclient.New(ctx, daemonclient.Options{
				DataDir: config.DataDir(g.dataDir),
				Kind:    "mcp",
				Name:    name,
				Human:   false,
				Version: Version,
				Timeout: 30 * time.Second,
			})
			if err != nil {
				return err
			}
			defer cl.Close()
			srv, err := mcpserver.New(mcpserver.Options{Backend: cl, Preset: preset, Version: Version})
			if err != nil {
				return err
			}
			return srv.Serve(ctx, &mcp.StdioTransport{})
		},
	}
	cmd.Flags().StringVar(&name, "name", "mcp", "client name registered with the daemon")
	cmd.Flags().StringVar(&preset, "preset", "full", "tool preset: full, readonly, or a comma-separated tool list")
	return cmd
}

func newMCPConfigCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	var client, command, preset string
	var args []string
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Print the MCP client configuration snippet",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if command == "" {
				command = "mssh"
			}
			if len(args) == 0 {
				args = []string{"mcp", "serve"}
				if g.dataDir != "" {
					args = append(args, "--data-dir", g.dataDir)
				}
				if preset != "" {
					args = append(args, "--preset", preset)
				}
			}
			out, err := mcpconfig.Generate(client, mcpconfig.Options{Command: command, Args: args})
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, out)
			return err
		},
	}
	cmd.Flags().StringVar(&client, "client", mcpconfig.ClientGeneric, "target client: "+strings.Join(mcpconfig.Clients(), ", "))
	cmd.Flags().StringVar(&command, "command", "", "command used to launch MSSH (default mssh)")
	cmd.Flags().StringArrayVar(&args, "arg", nil, "override the launch arguments (repeatable)")
	cmd.Flags().StringVar(&preset, "preset", "", "tool preset passed to mcp serve")
	return cmd
}

// doctorClient connects to the daemon for read-only diagnostics.
func doctorClient(g *globalFlags) (*daemonclient.Client, error) {
	return daemonclient.New(context.Background(), daemonclient.Options{
		DataDir: config.DataDir(g.dataDir),
		Kind:    "cli",
		Name:    "doctor",
		Human:   true,
		Version: Version,
		Timeout: 5 * time.Second,
	})
}
