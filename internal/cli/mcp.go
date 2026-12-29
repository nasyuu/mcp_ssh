package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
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
	"mssh/internal/errcode"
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
	c.AddCommand(newMCPSkillsCmd(g, stdout))
	return c
}

func newMCPServeCmd(g *globalFlags) *cobra.Command {
	var name, preset string
	var tools []string
	var httpAddr, httpToken, httpCert, httpKey string
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Serve MSSH tools over MCP stdio (connects to the local daemon)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := mcpserver.ValidateToolSelection(preset, tools); err != nil {
				return errcode.New(errcode.CodeInvalidArgument, err.Error())
			}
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
			defer func() { _ = cl.Close() }()
			srv, err := mcpserver.New(mcpserver.Options{Backend: cl, Preset: preset, Custom: tools, Version: Version})
			if err != nil {
				return err
			}
			defer srv.Close()
			// Streamable HTTP is off unless a listener address is given
			// (Q170). It serves only MCP behind an independent bearer token
			// and never exposes daemon management or human approval (Q237).
			if httpAddr != "" {
				if httpToken == "" {
					var buf [32]byte
					if _, err := rand.Read(buf[:]); err != nil {
						return err
					}
					httpToken = hex.EncodeToString(buf[:])
					_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "mssh: MCP HTTP bearer token: %s\n", httpToken)
				}
				httpErr := make(chan error, 1)
				httpOpts := mcpserver.HTTPOptions{
					Addr:     httpAddr,
					Token:    httpToken,
					CertFile: httpCert,
					KeyFile:  httpKey,
					Logger:   srv.Logger(),
				}
				go func() { httpErr <- srv.ServeHTTP(ctx, httpOpts) }()
				stdioErr := make(chan error, 1)
				go func() { stdioErr <- srv.Serve(ctx, &mcp.StdioTransport{}) }()
				select {
				case err := <-httpErr:
					if err != nil {
						return err
					}
					return <-stdioErr
				case err := <-stdioErr:
					if err != nil && !errors.Is(err, context.Canceled) {
						return err
					}
					return <-httpErr
				}
			}
			return srv.Serve(ctx, &mcp.StdioTransport{})
		},
	}
	cmd.Flags().StringVar(&name, "name", "mcp", "client name registered with the daemon")
	cmd.Flags().StringArrayVar(&tools, "tool", nil, "tool name for --preset custom (repeatable)")
	cmd.Flags().StringVar(&preset, "preset", mcpserver.DefaultPreset, "tool preset: "+strings.Join(mcpserver.Presets(), ", "))
	cmd.Flags().StringVar(&httpAddr, "http-addr", "", "optional Streamable HTTP listen address (disabled by default; loopback uses http, other addresses require TLS)")
	cmd.Flags().StringVar(&httpToken, "http-token", "", "bearer token for Streamable HTTP (generated when omitted)")
	cmd.Flags().StringVar(&httpCert, "http-cert", "", "TLS certificate file for Streamable HTTP")
	cmd.Flags().StringVar(&httpKey, "http-key", "", "TLS key file for Streamable HTTP")
	return cmd
}

func newMCPConfigCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	var client, command, preset string
	var args, tools []string
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Print the MCP client configuration snippet",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			if err := mcpserver.ValidateToolSelection(preset, tools); err != nil {
				return errcode.New(errcode.CodeInvalidArgument, err.Error())
			}
			if len(tools) > 0 && len(args) > 0 {
				return errcode.New(errcode.CodeInvalidArgument, "--tool cannot be combined with --arg")
			}
			launchCommand := command
			if launchCommand == "" {
				launchCommand = "mssh"
			}
			launchArgs := append([]string(nil), args...)
			if len(launchArgs) == 0 {
				launchArgs = []string{"mcp", "serve"}
				if g.dataDir != "" {
					launchArgs = append(launchArgs, "--data-dir", g.dataDir)
				}
				if preset != "" {
					launchArgs = append(launchArgs, "--preset", preset)
				}
			}
			for _, name := range tools {
				launchArgs = append(launchArgs, "--tool", name)
			}
			out, err := mcpconfig.Generate(client, mcpconfig.Options{Command: launchCommand, Args: launchArgs})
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
	cmd.Flags().StringArrayVar(&tools, "tool", nil, "tool name for --preset custom (repeatable)")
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
