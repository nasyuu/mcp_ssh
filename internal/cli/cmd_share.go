package cli

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/share"
)

func (e *env) shareConfigPath() string {
	return filepath.Join(config.DataDir(e.g.dataDir), "config.yaml")
}

func (e *env) newShareCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "share",
		Short: "Export, preview, diff and import sanitized configuration bundles (Q181)",
	}

	var exportPath, kind string
	exportCmd := &cobra.Command{
		Use:   "export",
		Short: "Sanitize the configuration and write a shareable bundle (credentials are replaced by placeholders)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			snap, err := e.g.load(cmd)
			if err != nil {
				return err
			}
			if exportPath == "" {
				return errcode.New(errcode.CodeInvalidArgument, "--output is required")
			}
			res, err := share.Export(snap.Config, share.ExportOptions{Kind: kind, Out: exportPath, ToolVersion: Version})
			if err != nil {
				return err
			}
			out := map[string]any{
				"path": res.Path, "kind": res.Kind, "format": res.Manifest.Format,
				"files": res.Files, "counts": res.Manifest.Counts,
				"placeholders": res.Manifest.Placeholders,
			}
			if isTextOutput(e.g.output) {
				_, _ = fmt.Fprintf(e.stdout, "exported %s bundle: %s\n", res.Kind, res.Path)
				_, _ = fmt.Fprintf(e.stdout, "hosts: %d, groups: %d, credential placeholders: %d\n", res.Manifest.Counts["hosts"], res.Manifest.Counts["groups"], len(res.Manifest.Placeholders))
				for _, p := range res.Manifest.Placeholders {
					_, _ = fmt.Fprintf(e.stdout, "  placeholder: %s\n", p)
				}
				_, _ = fmt.Fprintln(e.stdout, "no credentials are included; bind placeholders to the local vault before use")
				return nil
			}
			return e.render(out, "path", "kind", "format")
		},
	}
	exportCmd.Flags().StringVarP(&exportPath, "output", "o", "", "bundle path (directory, .zip file or git directory)")
	exportCmd.Flags().StringVar(&kind, "kind", "dir", "bundle kind: dir, zip or git")

	renderPreview := func(p *share.Preview) error {
		if !isTextOutput(e.g.output) {
			return e.render(map[string]any{
				"format": p.Format, "new_hosts": p.NewHosts, "changed_hosts": p.ChangedHosts, "same_hosts": p.SameHosts,
				"new_groups": p.NewGroups, "placeholders": p.Placeholders,
				"hosts": len(p.Config.Hosts), "groups": len(p.Config.Groups),
				"manifest": p.Manifest,
			}, "format", "hosts", "groups")
		}
		_, _ = fmt.Fprintf(e.stdout, "bundle format: %s, bundle format version: %s\n", p.Format, p.Manifest.Format)
		_, _ = fmt.Fprintf(e.stdout, "hosts: %d (new %d, changed %d, same %d), new groups: %d\n", len(p.Config.Hosts), len(p.NewHosts), len(p.ChangedHosts), len(p.SameHosts), len(p.NewGroups))
		for _, name := range p.NewHosts {
			_, _ = fmt.Fprintf(e.stdout, "  new host: %s\n", name)
		}
		for _, name := range p.ChangedHosts {
			_, _ = fmt.Fprintf(e.stdout, "  changed host: %s\n", name)
		}
		for _, ph := range p.Placeholders {
			_, _ = fmt.Fprintf(e.stdout, "  credential placeholder: %s\n", ph)
		}
		_, _ = fmt.Fprintln(e.stdout, "no credentials are included")
		return nil
	}

	previewCmd := &cobra.Command{
		Use:   "preview <path>",
		Short: "Preview a shared bundle without writing anything",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := share.Read(args[0])
			if err != nil {
				return err
			}
			return renderPreview(p)
		},
	}
	c.AddCommand(previewCmd)

	var diffConfig string
	diffCmd := &cobra.Command{
		Use:   "diff <path>",
		Short: "Show what importing the bundle would change in the local configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := share.Read(args[0])
			if err != nil {
				return err
			}
			cfgPath := diffConfig
			if cfgPath == "" {
				cfgPath = e.shareConfigPath()
			}
			if err := p.Diff(cfgPath); err != nil {
				return err
			}
			if !isTextOutput(e.g.output) {
				return e.render(map[string]any{
					"format": p.Format, "new_hosts": p.NewHosts, "changed_hosts": p.ChangedHosts, "same_hosts": p.SameHosts,
					"new_groups": p.NewGroups, "placeholders": p.Placeholders,
				}, "format", "new_hosts", "changed_hosts")
			}
			_, _ = fmt.Fprintf(e.stdout, "hosts in bundle: %d (new %d, changed %d, same %d), new groups: %d\n", len(p.Config.Hosts), len(p.NewHosts), len(p.ChangedHosts), len(p.SameHosts), len(p.NewGroups))
			for _, name := range p.NewHosts {
				_, _ = fmt.Fprintf(e.stdout, "  new host: %s\n", name)
			}
			for _, name := range p.ChangedHosts {
				_, _ = fmt.Fprintf(e.stdout, "  changed host: %s\n", name)
			}
			return nil
		},
	}
	diffCmd.Flags().StringVar(&diffConfig, "config", "", "local configuration file to compare against")

	var apply bool
	var importConfig string
	importCmd := &cobra.Command{
		Use:   "import <path>",
		Short: "Preview then merge a shared bundle into the local configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			p, err := share.Read(args[0])
			if err != nil {
				return err
			}
			cfgPath := importConfig
			if cfgPath == "" {
				cfgPath = e.shareConfigPath()
			}
			if !apply {
				if err := p.Diff(cfgPath); err != nil {
					return err
				}
				if err := renderPreview(p); err != nil {
					return err
				}
				_, _ = fmt.Fprintln(e.stdout, "preview only: re-run with --apply to merge into", cfgPath)
				return nil
			}
			report, err := p.Apply(cfgPath)
			if err != nil {
				return err
			}
			if !isTextOutput(e.g.output) {
				return e.render(report, "hosts", "groups", "login_profiles")
			}
			_, _ = fmt.Fprintf(e.stdout, "applied to %s\n", cfgPath)
			_, _ = fmt.Fprintf(e.stdout, "hosts: +%d ~%d =%d, groups: +%d ~%d =%d, login profiles: +%d ~%d =%d\n",
				report.Hosts.Added, report.Hosts.Updated, report.Hosts.Unchanged,
				report.Groups.Added, report.Groups.Updated, report.Groups.Unchanged,
				report.LoginProfiles.Added, report.LoginProfiles.Updated, report.LoginProfiles.Unchanged)
			if len(p.Placeholders) > 0 {
				_, _ = fmt.Fprintln(e.stdout, "bind these credential placeholders to the local vault before connecting:")
				for _, ph := range p.Placeholders {
					_, _ = fmt.Fprintf(e.stdout, "  %s\n", ph)
				}
			}
			return nil
		},
	}
	importCmd.Flags().BoolVar(&apply, "apply", false, "merge the bundle into the local configuration")
	importCmd.Flags().StringVar(&importConfig, "config", "", "local configuration file to merge into")

	c.AddCommand(exportCmd, diffCmd, importCmd)
	return c
}
