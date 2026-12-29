package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/errcode"
)

// NewRoot builds the mssh command tree. stdin/stdout/stderr are injected so
// tests can capture them; the binary wires os.Stdin/os.Stdout/os.Stderr.
func NewRoot(stdin io.Reader, stdout, stderr io.Writer) *cobra.Command {
	g := &globalFlags{}
	root := &cobra.Command{
		Use:               "mssh",
		Short:             "MSSH: an operations client for people and AI agents",
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.PersistentFlags().StringVar(&g.dataDir, "data-dir", "", "data directory (default ~/.mssh)")
	root.PersistentFlags().StringVar(&g.output, "output", "table", "output format: table, text, json, jsonl, yaml, csv, markdown, quiet")
	root.PersistentFlags().StringSliceVar(&g.sets, "set", nil, "override a configuration value for this invocation (dotted.path=value)")

	root.AddCommand(newVersionCmd(stdout))
	root.AddCommand(newConfigCmd(g, stdout))
	root.AddCommand(newInitCmd(stdin, stdout))
	root.AddCommand(newDaemonCmd(g, stdout))
	root.AddCommand(newMCPCmd(g, stdout))
	root.AddCommand(newDoctorCmd(g, stdout))

	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return errcode.New(errcode.CodeInvalidArgument, strings.TrimSpace(err.Error()))
	})
	return root
}

func newVersionCmd(stdout io.Writer) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(stdout, "mssh", Version)
			return err
		},
	}
}

// loader builds the configuration loader for this invocation.
func (g *globalFlags) loader() (*config.Loader, error) {
	for _, s := range g.sets {
		if !strings.Contains(s, "=") {
			return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("invalid --set %q: expected dotted.path=value", s))
		}
	}
	return config.NewLoader(config.LoaderOptions{
		DataDir: config.DataDir(g.dataDir),
		Env:     environ(),
		Set:     g.sets,
	}), nil
}

func newConfigCmd(g *globalFlags, stdout io.Writer) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Inspect, validate, import and export the configuration",
	}
	c.AddCommand(&cobra.Command{
		Use:   "show",
		Short: "Print the effective configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateOutput(g.output); err != nil {
				return err
			}
			snap, err := g.load(cmd)
			if err != nil {
				return err
			}
			return printConfig(stdout, g.output, snap.Config)
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "export",
		Short: "Export the effective configuration (json or yaml)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateOutput(g.output); err != nil {
				return err
			}
			snap, err := g.load(cmd)
			if err != nil {
				return err
			}
			return printConfig(stdout, g.output, snap.Config)
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "validate",
		Short: "Validate every configuration source",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := g.load(cmd); err != nil {
				return err
			}
			_, _ = fmt.Fprintln(stdout, "configuration is valid")
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "sources",
		Short: "List the configuration sources in precedence order",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			snap, err := g.load(cmd)
			if err != nil {
				return err
			}
			for _, s := range snap.Sources {
				path := s.Path
				if path == "" {
					path = "-"
				}
				_, _ = fmt.Fprintf(stdout, "%-9s %s\n", s.Layer, path)
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "schema",
		Short: "Print the JSON Schema of the configuration",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			b, err := config.JSONSchema()
			if err != nil {
				return err
			}
			_, err = stdout.Write(b)
			return err
		},
	})
	var dryRun bool
	imp := &cobra.Command{
		Use:   "import <file>",
		Short: "Import a configuration file into the user layer (secrets stay references)",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return runImport(g, stdout, args[0], dryRun)
		},
	}
	imp.Flags().BoolVar(&dryRun, "dry-run", false, "preview the import without writing")
	c.AddCommand(imp)
	return c
}

// load loads the effective configuration and maps failures to CONFIG_INVALID.
func (g *globalFlags) load(cmd *cobra.Command) (*config.Snapshot, error) {
	l, err := g.loader()
	if err != nil {
		return nil, err
	}
	snap, err := l.Load(cmd.Context())
	if err != nil {
		return nil, configError(err)
	}
	return snap, nil
}

// configError wraps configuration problems as CONFIG_INVALID, keeping the
// file and field names produced by the config package.
func configError(err error) error {
	if err == nil {
		return nil
	}
	var ve *config.ValidationError
	if errorsAs(err, &ve) {
		return errcode.Wrap(errcode.CodeConfigInvalid, ve.Error(), ve)
	}
	return errcode.Wrap(errcode.CodeConfigInvalid, err.Error(), err)
}

func printConfig(w io.Writer, format string, cfg *config.Config) error {
	switch format {
	case "json":
		b, err := config.ExportJSON(cfg)
		if err != nil {
			return configError(err)
		}
		_, err = fmt.Fprintln(w, string(b))
		return err
	default: // table, text and yaml print the readable YAML form
		b, err := config.ExportYAML(cfg)
		if err != nil {
			return configError(err)
		}
		_, err = w.Write(b)
		return err
	}
}

func runImport(g *globalFlags, stdout io.Writer, path string, dryRun bool) error {
	data, err := readFile(path)
	if err != nil {
		return errcode.Wrap(errcode.CodeInvalidArgument, fmt.Sprintf("cannot read %s", path), err)
	}
	res, err := config.ParseImport(data)
	if err != nil {
		return configError(err)
	}
	b, err := config.ExportYAML(res.Config)
	if err != nil {
		return configError(err)
	}
	var names []string
	for _, h := range res.Config.Hosts {
		names = append(names, h.Name)
	}
	_, _ = fmt.Fprintf(stdout, "hosts: %s\n", strings.Join(names, ", "))
	_, _ = fmt.Fprintf(stdout, "groups: %d, policies: %d, login profiles: %d\n", len(res.Config.Groups), len(res.Config.Policies), len(res.Config.LoginProfiles))
	for _, p := range res.Placeholders {
		_, _ = fmt.Fprintf(stdout, "credential placeholder: %s\n", p)
	}
	if dryRun {
		_, _ = fmt.Fprintln(stdout, "dry-run: nothing written")
		return nil
	}
	dir := config.DataDir(g.dataDir)
	target := dir + "/config.yaml"
	if err := mkdirAll(dir, 0o700); err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "cannot create the data directory", err)
	}
	if err := writeFile(target, b, 0o600); err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "cannot write "+target, err)
	}
	_, _ = fmt.Fprintf(stdout, "written: %s\n", target)
	return nil
}
