// Package migrate previews and applies configuration and database schema
// migrations (Q185). Every apply takes a full backup first; a failure restores
// that backup. Databases newer than the running binary are never opened for
// writing.
package migrate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"mssh/internal/backup"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/storage"
)

// afterDBHook is replaced only by tests to inject a failure between the
// database and configuration steps.
var afterDBHook func() error

// Plan describes what a migration would change.
type Plan struct {
	DataDir         string `json:"data_dir"`
	ConfigVersion   int    `json:"config_version"`
	ConfigTarget    int    `json:"config_target"`
	ConfigPending   bool   `json:"config_pending"`
	DBSchemaVersion int    `json:"db_schema_version"`
	DBTarget        int    `json:"db_target"`
	Pending         []int  `json:"pending_migrations"`
	MajorChange     bool   `json:"major_change"`
	NeedsMigration  bool   `json:"needs_migration"`
}

// Preview inspects config.yaml and state.db without modifying them.
func Preview(dataDir string) (Plan, error) {
	if dataDir == "" {
		return Plan{}, errcode.New(errcode.CodeInvalidArgument, "data directory is required")
	}
	p := Plan{DataDir: dataDir, ConfigTarget: config.Version, DBTarget: storage.LatestSchemaVersion()}
	cfgPath := filepath.Join(dataDir, "config.yaml")
	if data, err := os.ReadFile(cfgPath); err == nil {
		var header struct {
			Version int `yaml:"version"`
		}
		if err := yaml.Unmarshal(data, &header); err != nil {
			return Plan{}, errcode.New(errcode.CodeConfigInvalid, "cannot parse config.yaml: "+err.Error())
		}
		if header.Version == 0 {
			header.Version = config.Version
		}
		p.ConfigVersion = header.Version
		if header.Version > config.Version {
			return Plan{}, errcode.New(errcode.CodeConfigInvalid, fmt.Sprintf("configuration version %d is newer than this build (%d); upgrade MSSH", header.Version, config.Version))
		}
		p.ConfigPending = header.Version < config.Version
	} else if !errors.Is(err, os.ErrNotExist) {
		return Plan{}, err
	}
	dbPath := filepath.Join(dataDir, "state.db")
	if _, err := os.Stat(dbPath); err == nil {
		st, err := storage.Open(context.Background(), dbPath)
		if err != nil {
			if errors.Is(err, storage.ErrSchemaTooNew) {
				return Plan{}, errcode.New(errcode.CodeUnavailable, "database schema is newer than this build; upgrade MSSH before writing")
			}
			return Plan{}, err
		}
		defer func() { _ = st.Close() }()
		ctx := context.Background()
		v, err := st.SchemaVersion(ctx)
		if err != nil {
			return Plan{}, err
		}
		p.DBSchemaVersion = v
		if v > p.DBTarget {
			return Plan{}, errcode.New(errcode.CodeUnavailable, "database schema is newer than this build; upgrade MSSH before writing")
		}
		pending, err := st.PendingMigrations(ctx)
		if err != nil {
			return Plan{}, err
		}
		p.Pending = pending
	} else if !errors.Is(err, os.ErrNotExist) {
		return Plan{}, err
	}
	p.NeedsMigration = p.ConfigPending || len(p.Pending) > 0
	// A schema version bump or configuration version change is a major change
	// and needs explicit confirmation.
	p.MajorChange = p.ConfigPending || len(p.Pending) > 0
	if p.Pending == nil {
		p.Pending = []int{}
	}
	return p, nil
}

// Options configures Apply.
type Options struct {
	DataDir   string
	BackupDir string
	Version   string
	Confirm   bool
	Now       func() time.Time
}

// Result reports what Apply did.
type Result struct {
	Plan     Plan   `json:"plan"`
	Applied  bool   `json:"applied"`
	Backup   string `json:"backup,omitempty"`
	Restored bool   `json:"restored,omitempty"`
}

// Apply runs pending migrations after taking a snapshot. On any failure the
// snapshot is restored and the error is returned.
func Apply(ctx context.Context, opts Options) (Result, error) {
	plan, err := Preview(opts.DataDir)
	if err != nil {
		return Result{}, err
	}
	res := Result{Plan: plan}
	if !plan.NeedsMigration {
		return res, nil
	}
	if !opts.Confirm {
		return res, errcode.New(errcode.CodeInvalidArgument, "migration requires confirmation (pass --yes)")
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	snap, err := backup.Create(ctx, backup.Options{DataDir: opts.DataDir, OutputDir: opts.BackupDir, Kind: backup.KindFull, Version: opts.Version, Now: opts.Now})
	if err != nil {
		return res, errcode.Wrap(errcode.CodeUnavailable, "pre-migration backup failed: "+err.Error(), err)
	}
	res.Backup = snap.Path

	restore := func(cause error) (Result, error) {
		_, rerr := backup.Restore(ctx, backup.RestoreOptions{Archive: snap.Path, DataDir: opts.DataDir, BackupDir: opts.BackupDir, Version: opts.Version, Now: opts.Now})
		res.Restored = rerr == nil
		if rerr != nil {
			return res, errcode.New(errcode.CodeUnavailable, cause.Error()+"; restoring backup "+snap.Path+" failed: "+rerr.Error())
		}
		return res, errcode.New(errcode.CodeUnavailable, cause.Error()+"; restored pre-migration backup "+snap.Path)
	}

	if len(plan.Pending) > 0 {
		st, err := storage.Open(ctx, filepath.Join(opts.DataDir, "state.db"))
		if err != nil {
			return restore(err)
		}
		err = st.Migrate(ctx)
		_ = st.Close()
		if err != nil {
			return restore(err)
		}
	}
	if afterDBHook != nil {
		if err := afterDBHook(); err != nil {
			return restore(err)
		}
	}
	if plan.ConfigPending {
		if err := bumpConfigVersion(filepath.Join(opts.DataDir, "config.yaml"), plan.ConfigTarget); err != nil {
			return restore(err)
		}
	}
	res.Applied = true
	return res, nil
}

// bumpConfigVersion rewrites only the top-level version field, keeping the
// rest of the document intact.
func bumpConfigVersion(path string, target int) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return errcode.New(errcode.CodeConfigInvalid, "config.yaml is not a mapping")
	}
	root := doc.Content[0]
	found := false
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value == "version" {
			root.Content[i+1].Kind = yaml.ScalarNode
			root.Content[i+1].Tag = "!!int"
			root.Content[i+1].Value = itoa(target)
			found = true
			break
		}
	}
	if !found {
		root.Content = append([]*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: "version"}, {Kind: yaml.ScalarNode, Tag: "!!int", Value: itoa(target)}}, root.Content...)
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return err
	}
	tmp := path + ".migrate.tmp"
	if err := os.WriteFile(tmp, out, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
