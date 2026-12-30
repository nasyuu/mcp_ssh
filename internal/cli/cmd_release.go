package cli

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/backup"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/i18n"
	"mssh/internal/migrate"
	"mssh/internal/release"
	"mssh/internal/upgrade"
)

func (e *env) addReleaseCommands(root *cobra.Command) {
	root.AddCommand(e.newBackupCmd())
	root.AddCommand(e.newMigrateCmd())
	root.AddCommand(e.newUpdateCmd())
}

func (e *env) newBackupCmd() *cobra.Command {
	c := &cobra.Command{Use: "backup", Short: "Create, inspect, verify and restore local backups"}
	var kind, outDir string
	create := &cobra.Command{
		Use:   "create",
		Short: "Create a backup archive",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			k, err := backup.ParseKind(kind)
			if err != nil {
				return err
			}
			res, err := backup.Create(cmd.Context(), backup.Options{DataDir: config.DataDir(e.g.dataDir), OutputDir: outDir, Kind: k, Version: Version})
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, res)
			}
			_, err = fmt.Fprintf(e.stdout, "backup created: %s (%d files, %d bytes)\n", res.Path, res.Files, res.Bytes)
			return err
		},
	}
	create.Flags().StringVar(&kind, "kind", string(backup.KindFull), "backup kind: config, project, data, full, credentials")
	create.Flags().StringVar(&outDir, "dir", "", "output directory (default <data-dir>/backups)")

	var listDir string
	list := &cobra.Command{
		Use:   "list",
		Short: "List verified backups",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			dir := listDir
			if dir == "" {
				dir = backup.DefaultDir(config.DataDir(e.g.dataDir))
			}
			items, err := backup.List(dir)
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, items)
			}
			for _, it := range items {
				if _, err := fmt.Fprintf(e.stdout, "%s\t%s\t%s\t%d files\n", it.Path, it.Kind, it.CreatedAt.Format(time.RFC3339), it.Files); err != nil {
					return err
				}
			}
			return nil
		},
	}
	list.Flags().StringVar(&listDir, "dir", "", "backup directory (default <data-dir>/backups)")

	verify := &cobra.Command{
		Use:   "verify <archive>",
		Short: "Verify archive structure and checksums",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			m, err := backup.Verify(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, m)
			}
			_, err = fmt.Fprintf(e.stdout, "verified %s backup (%d files, created %s)\n", m.Kind, len(m.Files), m.CreatedAt.Format(time.RFC3339))
			return err
		},
	}

	var yes bool
	restore := &cobra.Command{
		Use:   "restore <archive>",
		Short: "Restore an archive after taking a pre-restore snapshot",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !yes {
				return errcode.New(errcode.CodeInvalidArgument, i18n.T(e.g.humanLanguage(), "cli.restore.confirm"))
			}
			res, err := backup.Restore(cmd.Context(), backup.RestoreOptions{Archive: args[0], DataDir: config.DataDir(e.g.dataDir), Version: Version})
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, res)
			}
			_, err = fmt.Fprintf(e.stdout, "restored %s backup (%d files); pre-restore snapshot: %s\n", res.Kind, res.Files, res.Snapshot)
			return err
		},
	}
	restore.Flags().BoolVar(&yes, "yes", false, "confirm replacing local data")

	c.AddCommand(create, list, verify, restore)
	return c
}

func (e *env) newMigrateCmd() *cobra.Command {
	c := &cobra.Command{Use: "migrate", Short: "Preview and apply configuration and database migrations"}
	preview := &cobra.Command{
		Use:   "preview",
		Short: "Preview pending migrations without changing anything",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			plan, err := migrate.Preview(config.DataDir(e.g.dataDir))
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, plan)
			}
			_, err = fmt.Fprintf(e.stdout, "config: version %d (target %d, pending %t)\ndatabase: schema %d (target %d, pending %v)\nmigration required: %t (major change: %t)\n",
				plan.ConfigVersion, plan.ConfigTarget, plan.ConfigPending, plan.DBSchemaVersion, plan.DBTarget, plan.Pending, plan.NeedsMigration, plan.MajorChange)
			return err
		},
	}
	var yes bool
	apply := &cobra.Command{
		Use:   "apply",
		Short: "Apply pending migrations after taking a backup",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			res, err := migrate.Apply(cmd.Context(), migrate.Options{DataDir: config.DataDir(e.g.dataDir), Version: Version, Confirm: yes})
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, res)
			}
			if !res.Applied {
				_, err = fmt.Fprintln(e.stdout, "no migrations required")
				return err
			}
			_, err = fmt.Fprintf(e.stdout, "migrations applied; pre-migration backup: %s\n", res.Backup)
			return err
		},
	}
	apply.Flags().BoolVar(&yes, "yes", false, "confirm major configuration or schema changes")
	c.AddCommand(preview, apply)
	return c
}

func (e *env) newUpdateCmd() *cobra.Command {
	var fromDir, baseURL, publicKey, installDir string
	var rollbackFlag, allowInsecure, allowUnsigned bool
	c := &cobra.Command{
		Use:   "update",
		Short: "Verify and install a release package offline (or from an explicitly given URL)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir := installDir
			if dir == "" {
				exe, err := os.Executable()
				if err != nil {
					return err
				}
				if resolved, err := filepath.EvalSymlinks(exe); err == nil {
					exe = resolved
				}
				dir = filepath.Dir(exe)
			}
			dataDir := config.DataDir(e.g.dataDir)
			if rollbackFlag {
				res, err := upgrade.Rollback(cmd.Context(), upgrade.Options{InstallDir: dir, DataDir: dataDir})
				if err != nil {
					return err
				}
				if e.g.output == "json" {
					return writeJSON(e.stdout, res)
				}
				_, err = fmt.Fprintf(e.stdout, "rolled back to %s\n", res.Version)
				return err
			}
			if (fromDir == "") == (baseURL == "") {
				return errcode.New(errcode.CodeInvalidArgument, "specify exactly one of --from <release-dir> or --url <release-url>")
			}
			metaDir := fromDir
			if baseURL != "" {
				tmp, err := os.MkdirTemp("", "mssh-download-*")
				if err != nil {
					return err
				}
				defer func() { _ = os.RemoveAll(tmp) }()
				if err := fetchRelease(cmd.Context(), baseURL, tmp, allowInsecure); err != nil {
					return err
				}
				metaDir = tmp
			}
			archive, err := findArchive(metaDir)
			if err != nil {
				return err
			}
			res, err := upgrade.Install(cmd.Context(), upgrade.Options{
				InstallDir: dir, DataDir: dataDir, Archive: archive, MetadataDir: metaDir,
				PublicKey: publicKey, AllowUnsigned: allowUnsigned, CurrentVersion: Version,
			})
			if err != nil {
				return err
			}
			if e.g.output == "json" {
				return writeJSON(e.stdout, res)
			}
			_, err = fmt.Fprintf(e.stdout, "upgraded to %s; previous binary: %s; data backup: %s\n", res.Version, res.PreviousBinary, res.Backup)
			return err
		},
	}
	c.Flags().StringVar(&fromDir, "from", "", "local release directory containing manifest.json, SHA256SUMS and packages")
	c.Flags().StringVar(&baseURL, "url", "", "explicit release URL to download metadata and package from")
	c.Flags().StringVar(&publicKey, "public-key", "", "Ed25519 public key file; requires a valid release signature")
	c.Flags().StringVar(&installDir, "install-dir", "", "directory of the installed mssh binary (default: this executable)")
	c.Flags().BoolVar(&rollbackFlag, "rollback", false, "restore the binary saved by the previous upgrade")
	c.Flags().BoolVar(&allowInsecure, "allow-insecure", false, "allow plain HTTP for non-loopback update URLs")
	c.Flags().BoolVar(&allowUnsigned, "allow-unsigned", false, "allow installing an archive without Ed25519 signature verification")
	return c
}

func findArchive(metaDir string) (string, error) {
	m, err := release.ReadManifest(filepath.Join(metaDir, release.ManifestName))
	if err != nil {
		return "", errcode.Wrap(errcode.CodeInvalidArgument, "cannot read release manifest", err)
	}
	for _, a := range m.Artifacts {
		if a.OS == runtime.GOOS && a.Arch == runtime.GOARCH {
			if !filepath.IsLocal(a.Name) || filepath.Base(a.Name) != a.Name {
				return "", errcode.New(errcode.CodeInvalidArgument, "invalid release archive name "+a.Name)
			}
			p := filepath.Join(metaDir, a.Name)
			if _, err := os.Stat(p); err != nil {
				return "", errcode.Wrap(errcode.CodeInvalidArgument, "release package "+a.Name+" is missing", err)
			}
			return p, nil
		}
	}
	return "", errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("release %s has no package for %s/%s", m.Version, runtime.GOOS, runtime.GOARCH))
}

// fetchRelease downloads release metadata and the current platform package
// only when the user explicitly supplied --url (Q192).
func fetchRelease(ctx context.Context, base, dir string, allowInsecure bool) error {
	u, err := url.Parse(base)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return errcode.New(errcode.CodeInvalidArgument, "invalid release URL "+base)
	}
	if u.Scheme != "https" && !allowInsecure && !isLoopbackHost(u.Hostname()) {
		return errcode.New(errcode.CodeInvalidArgument, "release URL must use https (pass --allow-insecure to override)")
	}
	base = strings.TrimRight(base, "/")
	client := &http.Client{Timeout: 60 * time.Second}
	fetch := func(name string, optional bool) error {
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			return errcode.New(errcode.CodeInvalidArgument, "invalid release file name "+name)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+url.PathEscape(name), nil)
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return errcode.Wrap(errcode.CodeUnavailable, "download "+name+" failed", err)
		}
		defer func() { _ = resp.Body.Close() }()
		if resp.StatusCode != http.StatusOK {
			if optional && resp.StatusCode == http.StatusNotFound {
				return nil
			}
			return errcode.New(errcode.CodeUnavailable, fmt.Sprintf("download %s: HTTP %d", name, resp.StatusCode))
		}
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		const maxSize = 512 << 20
		n, err := io.Copy(f, io.LimitReader(resp.Body, maxSize+1))
		cerr := f.Close()
		if err != nil {
			return err
		}
		if cerr != nil {
			return cerr
		}
		if n > maxSize {
			_ = os.Remove(filepath.Join(dir, name))
			return errcode.New(errcode.CodeInvalidArgument, name+" exceeds the maximum download size")
		}
		return nil
	}
	for _, name := range []string{release.ManifestName, release.ChecksumsName} {
		if err := fetch(name, false); err != nil {
			return err
		}
	}
	if err := fetch(release.SignatureName, true); err != nil {
		return err
	}
	m, err := release.ReadManifest(filepath.Join(dir, release.ManifestName))
	if err != nil {
		return errcode.New(errcode.CodeInvalidArgument, err.Error())
	}
	for _, a := range m.Artifacts {
		if a.OS == runtime.GOOS && a.Arch == runtime.GOARCH {
			return fetch(a.Name, false)
		}
	}
	return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("release %s has no package for %s/%s", m.Version, runtime.GOOS, runtime.GOARCH))
}

func isLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
