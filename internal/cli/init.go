package cli

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/errcode"
)

// newInitCmd implements `mssh init` (Q176, AT-178): create the data
// directory, a minimal configuration and the modular directories. In
// portable mode everything lives under one directory that can be carried
// on a USB drive; the wizard asks for language and mode when interactive.
func newInitCmd(stdin io.Reader, stdout io.Writer) *cobra.Command {
	var (
		nonInteractive bool
		portable       string
	)
	c := &cobra.Command{
		Use:   "init",
		Short: "Create the MSSH data directory and an initial configuration",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			opts := initOptions{nonInteractive: nonInteractive}
			if cmd.Flags().Changed("data-dir") {
				opts.dataDir = flagValue(cmd, "data-dir")
			}
			if portable != "" {
				opts.portable = portable
				opts.dataDir = portable
			}
			return runInit(stdin, stdout, opts)
		},
	}
	c.Flags().BoolVar(&nonInteractive, "non-interactive", false, "create defaults without asking")
	c.Flags().StringVar(&portable, "portable", "", "create a portable layout under this directory")
	return c
}

type initOptions struct {
	nonInteractive bool
	portable       string
	dataDir        string
}

func flagValue(cmd *cobra.Command, name string) string {
	f := cmd.Flags().Lookup(name)
	if f == nil {
		pf := cmd.InheritedFlags().Lookup(name)
		if pf == nil {
			return ""
		}
		return pf.Value.String()
	}
	return f.Value.String()
}

// directories created under the data directory on first run.
var initDirs = []string{"hosts", "groups", "profiles", "policies", "clients", "logs", "run", "audit", "backups"}

func runInit(stdin io.Reader, stdout io.Writer, opts initOptions) error {
	if opts.dataDir == "" {
		opts.dataDir = config.DataDir("")
	}
	if _, err := os.Stat(filepath.Join(opts.dataDir, "config.yaml")); err == nil {
		return errcode.New(errcode.CodeConfigInvalid, fmt.Sprintf("%s already contains a configuration; nothing was changed", opts.dataDir))
	}
	if err := mkdirAll(opts.dataDir, 0o700); err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "cannot create "+opts.dataDir, err)
	}
	for _, d := range initDirs {
		if err := mkdirAll(filepath.Join(opts.dataDir, d), 0o700); err != nil {
			return errcode.Wrap(errcode.CodeConfigInvalid, "cannot create "+d, err)
		}
	}
	settings := initAnswers{Language: "zh-CN", Mode: config.ModeReadonly}
	if !opts.nonInteractive && isTerminal(stdin) {
		answers, err := askInit(stdin, stdout)
		if err != nil {
			return err
		}
		settings = answers
	}
	if opts.portable != "" {
		// Portable mode keeps the state next to the binary: the user
		// points MSSH_DATA_DIR (or --data-dir) at this directory.
		settings.portable = true
	}
	cfg := config.Defaults()
	cfg.Language = settings.Language
	cfg.Mode = settings.Mode
	if settings.auditDir != "" {
		cfg.Audit.Dir = settings.auditDir
	}
	if settings.portable {
		// Portable credentials live in the directory next to the binary and
		// unlock independently of the system keychain (Q173).
		cfg.CredentialStore.Backend = config.BackendFile
	}
	doc, err := config.ExportYAML(&cfg)
	if err != nil {
		return configError(err)
	}
	target := filepath.Join(opts.dataDir, "config.yaml")
	if err := writeFile(target, append(initHeader(settings), doc...), 0o600); err != nil {
		return errcode.Wrap(errcode.CodeConfigInvalid, "cannot write "+target, err)
	}
	_, _ = fmt.Fprintf(stdout, "created %s\n", target)
	_, _ = fmt.Fprintf(stdout, "data directory: %s\n", opts.dataDir)
	if settings.portable {
		_, _ = fmt.Fprintf(stdout, "portable mode: run with --data-dir %s or MSSH_DATA_DIR=%s\n", opts.dataDir, opts.dataDir)
	}
	return nil
}

type initAnswers struct {
	Language string
	Mode     config.Mode
	auditDir string
	portable bool
}

func askInit(stdin io.Reader, stdout io.Writer) (initAnswers, error) {
	r := bufio.NewReader(stdin)
	a := initAnswers{Language: "zh-CN", Mode: config.ModeReadonly}
	_, _ = fmt.Fprint(stdout, "Language / 语言 [zh-CN]: ")
	if v, _ := r.ReadString('\n'); v != "" && strings.TrimSpace(v) != "" {
		a.Language = strings.TrimSpace(v)
	}
	_, _ = fmt.Fprint(stdout, "Initial permission mode (readonly, debug, operations, automation) [readonly]: ")
	if v, _ := r.ReadString('\n'); v != "" && strings.TrimSpace(v) != "" {
		m := config.Mode(strings.TrimSpace(v))
		if !m.Valid() {
			return a, errcode.New(errcode.CodeInvalidArgument, "unknown mode "+string(m))
		}
		a.Mode = m
	}
	return a, nil
}

func initHeader(a initAnswers) []byte {
	var b strings.Builder
	b.WriteString("# MSSH configuration. See docs/protocol/ and the JSON Schema (mssh config schema).\n")
	b.WriteString("# Credentials are stored as references; never put secrets in this file.\n")
	if a.portable {
		b.WriteString("# Portable layout: keep this directory together with the mssh binary.\n")
	}
	return []byte(b.String())
}

// isTerminal reports whether r is an interactive terminal.
func isTerminal(r io.Reader) bool {
	f, ok := r.(*os.File)
	if !ok {
		return false
	}
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&os.ModeCharDevice != 0
}
