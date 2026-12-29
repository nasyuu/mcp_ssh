package cli

import (
	"fmt"
	"path/filepath"

	"github.com/spf13/cobra"

	"mssh/internal/config"
	"mssh/internal/skills"
)

func newMCPSkillsCmd(g *globalFlags, stdout interface{ Write([]byte) (int, error) }) *cobra.Command {
	c := &cobra.Command{Use: "skills", Short: "List, show and install the bundled agent skills"}
	c.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List bundled skills",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			for _, n := range skills.Names() {
				if _, err := fmt.Fprintln(stdout, n); err != nil {
					return err
				}
			}
			return nil
		},
	})
	c.AddCommand(&cobra.Command{
		Use:   "show <name>",
		Short: "Print one skill's SKILL.md",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			text, err := skills.Read(args[0])
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(stdout, text)
			return err
		},
	})
	var dir string
	install := &cobra.Command{
		Use:   "install",
		Short: "Write the bundled skills into a directory (default <data-dir>/skills)",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			target := dir
			if target == "" {
				target = filepath.Join(config.DataDir(g.dataDir), "skills")
			}
			written, err := skills.Install(target)
			if err != nil {
				return err
			}
			for _, p := range written {
				if _, err := fmt.Fprintln(stdout, p); err != nil {
					return err
				}
			}
			return nil
		},
	}
	install.Flags().StringVar(&dir, "dir", "", "target directory (default <data-dir>/skills)")
	c.AddCommand(install)
	return c
}
