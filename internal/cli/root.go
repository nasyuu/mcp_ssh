package cli

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/alias"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/i18n"
	"mssh/internal/wire"
)

// NewRoot builds the mssh command tree. stdin/stdout/stderr are injected so
// tests can capture them; the binary wires os.Stdin/os.Stdout/os.Stderr.
func NewRoot(stdin io.Reader, stdout, stderr io.Writer) *cobra.Command {
	return newRoot(stdin, stdout, stderr, nil)
}

// NewRootWithBackend builds the command tree with an injected backend. It is
// used by tests and by embedders that already hold a daemon connection.
func NewRootWithBackend(stdin io.Reader, stdout, stderr io.Writer, backend wire.Backend) *cobra.Command {
	return newRoot(stdin, stdout, stderr, backend)
}

func newRoot(stdin io.Reader, stdout, stderr io.Writer, backend wire.Backend) *cobra.Command {
	g := &globalFlags{}
	e := newEnv(g, stdin, stdout, stderr, backend)
	root := &cobra.Command{
		Use:               "mssh",
		Short:             "MSSH: an operations client for people and AI agents",
		SilenceUsage:      true,
		SilenceErrors:     true,
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			if err := validateOutput(g.output); err != nil {
				return err
			}
			if g.lang != "" {
				l, err := i18n.Normalize(g.lang)
				if err != nil {
					return errcode.New(errcode.CodeInvalidArgument, err.Error())
				}
				e.lang = l
			}
			return nil
		},
	}
	root.SetIn(stdin)
	root.SetOut(stdout)
	root.SetErr(stderr)
	root.PersistentFlags().StringVar(&g.dataDir, "data-dir", "", "data directory (default ~/.mssh)")
	root.PersistentFlags().StringVar(&g.output, "output", "table", "output format: table, text, json, jsonl, yaml, csv, markdown, quiet")
	root.PersistentFlags().StringSliceVar(&g.sets, "set", nil, "override a configuration value for this invocation (dotted.path=value)")
	root.PersistentFlags().StringVar(&g.lang, "lang", "", "UI language: en or zh-CN (default from MSSH_LANG and the system locale)")

	root.AddCommand(newVersionCmd(stdout))
	root.AddCommand(newConfigCmd(g, stdout))
	root.AddCommand(newInitCmd(stdin, stdout))
	root.AddCommand(newDaemonCmd(g, stdout))
	root.AddCommand(newMCPCmd(g, stdout))
	root.AddCommand(newDoctorCmd(g, stdout))

	e.registerCommands(root)
	g.localizeHelp(root)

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
			_, _ = fmt.Fprintln(stdout, i18n.T(g.humanLanguage(), "cli.config.valid"))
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

// globalFlagValue reports whether name is a persistent flag that takes a value.
func globalFlagValue(name string) bool {
	switch name {
	case "--data-dir", "--output", "--set", "--lang":
		return true
	}
	return false
}

// knownHostTarget reports whether target names a configured host or alias.
func knownHostTarget(pre []string, target string) bool {
	dataDir := ""
	for i := 0; i < len(pre); i++ {
		a := pre[i]
		if a == "--data-dir" && i+1 < len(pre) {
			dataDir = pre[i+1]
		} else if strings.HasPrefix(a, "--data-dir=") {
			dataDir = strings.TrimPrefix(a, "--data-dir=")
		}
	}
	l := config.NewLoader(config.LoaderOptions{DataDir: config.DataDir(dataDir), Env: environ()})
	snap, err := l.Load(context.Background())
	if err != nil {
		return false
	}
	for _, h := range snap.Config.Hosts {
		if h.Name == target {
			return true
		}
		for _, a := range h.Aliases {
			if a == target {
				return true
			}
		}
	}
	return false
}

// expandShortcut implements the mssh <target> [command] shortcut. It returns
// args unchanged when the invocation names a built-in command, has no
// shortcut shape or carries an error.
func expandShortcut(args []string) ([]string, error) {
	var pre []string
	i := 0
	for i < len(args) {
		a := args[i]
		if a == "--" || !strings.HasPrefix(a, "-") {
			break
		}
		name := a
		hasEq := false
		if eq := strings.Index(a, "="); eq >= 0 {
			name = a[:eq]
			hasEq = true
		}
		if !globalFlagValue(name) {
			break
		}
		pre = append(pre, a)
		i++
		if !hasEq {
			if i >= len(args) {
				break
			}
			pre = append(pre, args[i])
			i++
		}
	}
	rest := args[i:]
	if len(rest) == 0 {
		return args, nil
	}
	if alias.BuiltinNames[rest[0]] {
		return args, nil
	}
	sc, err := alias.Resolve(rest)
	if err != nil {
		return nil, errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	if sc == nil {
		return args, nil
	}
	// A plain word that matches no configured host is treated as an unknown
	// command rather than as a connection shortcut. Targets carrying user,
	// address or path syntax are always shortcuts.
	if (sc.Kind == alias.Connect || sc.Kind == alias.Exec) && !strings.ContainsAny(sc.Target, ".:/@") && !knownHostTarget(pre, sc.Target) {
		return args, nil
	}
	var out []string
	out = append(out, pre...)
	switch sc.Kind {
	case alias.Connect:
		out = append(out, "connect", "--non-interactive", sc.Target)
		if sc.User != "" {
			out = append(out, "--user", sc.User)
		}
		if sc.Port != 0 {
			out = append(out, "--port", fmt.Sprint(sc.Port))
		}
		if len(sc.Jump) > 0 {
			out = append(out, "--jump", strings.Join(sc.Jump, ","))
		}
	case alias.Exec:
		out = append(out, "exec", "--non-interactive")
		if sc.User != "" {
			out = append(out, "--user", sc.User)
		}
		if sc.Port != 0 {
			out = append(out, "--port", fmt.Sprint(sc.Port))
		}
		if len(sc.Jump) > 0 {
			out = append(out, "--jump", strings.Join(sc.Jump, ","))
		}
		out = append(out, sc.Target, "--", sc.Command)
	}
	return out, nil
}
