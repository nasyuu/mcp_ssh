package app

import (
	"context"
	"path"
	"strings"
	"time"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/logsource"
	"mssh/internal/policy"
	"mssh/internal/wire"
)

// discoverLogs requires both log permission and the underlying read privilege.
// Located paths are suggestions only. Never execute or open a discovered path.
func (d *Diagnostics) discoverLogs(ctx context.Context, client policy.ClientInfo, hostName string, opts wire.LogDiscovery) (*wire.LogQueryResult, error) {
	if opts.MaxDepth == 0 {
		opts.MaxDepth = 3
	}
	if opts.MaxFiles == 0 {
		opts.MaxFiles = 200
	}
	if opts.MaxDepth < 1 || opts.MaxDepth > 8 || opts.MaxFiles < 1 || opts.MaxFiles > 1000 || opts.MaxAgeMinutes < 0 || opts.MaxAgeMinutes > 5256000 {
		return nil, errcode.New(errcode.CodeInvalidArgument, "invalid log discovery limits")
	}
	if opts.Mode == "directory" || opts.Mode == "config" {
		if !path.IsAbs(opts.Path) || path.Clean(opts.Path) != opts.Path || opts.Path == "/" || strings.ContainsAny(opts.Path, "\x00\r\n") {
			return nil, errcode.New(errcode.CodeInvalidArgument, "provide an absolute, non-root discovery path")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	target := Target{Host: hostName, Path: opts.Path}
	result := &wire.LogQueryResult{Host: hostName}
	switch opts.Mode {
	case "directory":
		cutoff := d.a.now().Add(-time.Duration(opts.MaxAgeMinutes) * time.Minute)
		err := d.a.Files().open(ctx, client, target, policy.ActionFileRead, "log discovery", "", func(fs files.FS, _ string) error {
			remaining := 10000
			var walk func(string, string, int) error
			walk = func(dir, resolved string, depth int) error {
				entries, err := fs.ReadDir(ctx, resolved)
				if err != nil {
					return err
				}
				for _, e := range entries {
					if err := ctx.Err(); err != nil {
						return err
					}
					if remaining == 0 || result.Truncated {
						result.Truncated = true
						break
					}
					remaining--
					if strings.HasPrefix(e.Name, ".") || e.Path != path.Join(resolved, e.Name) || path.Base(e.Name) != e.Name {
						continue
					}
					logical := path.Join(dir, e.Name)
					if e.Kind == files.KindDir && depth < opts.MaxDepth {
						if err := walk(logical, e.Path, depth+1); err != nil {
							return err
						}
					}
					if e.Kind != files.KindFile || !logsource.LooksLikeLog(e.Name) || opts.MaxAgeMinutes > 0 && e.ModTime.Before(cutoff) {
						continue
					}
					if len(result.Locations) == opts.MaxFiles {
						result.Truncated = true
						break
					}
					result.Locations = append(result.Locations, logsource.Located{Kind: "file", Name: e.Name, Path: logical})
				}
				return nil
			}
			startDir := opts.Path
			if st, err := fs.Stat(ctx, opts.Path, true); err == nil && st.Path != "" {
				startDir = st.Path
			}
			return walk(opts.Path, startDir, 0)
		})
		if err != nil {
			return nil, err
		}
	case "config":
		preview, err := d.a.Files().Preview(ctx, client, FilePreviewRequest{Target: target, Mode: "head", Lines: 10000, MaxBytes: 1 << 20})
		if err != nil {
			return nil, err
		}
		if preview.Binary {
			return nil, errcode.New(errcode.CodeInvalidArgument, "expected text configuration")
		}
		result.Locations = logsource.LocateFromConfig(preview.Content)
		result.Truncated = preview.Truncated
	case "process", "service":
		action, command, locate := policy.ActionHostRead, "ps -eo pid=,user=,pcpu=,pmem=,args=", logsource.LocateFromProcesses
		if opts.Mode == "service" {
			action, command, locate = policy.ActionServiceRead, "systemctl list-units --type=service --no-pager --no-legend --plain", logsource.LocateFromServices
		}
		if err := d.authorize(ctx, client, action, hostName, hostName); err != nil {
			return nil, err
		}
		conn, _, release, err := d.dial(ctx, client, hostName)
		if err != nil {
			return nil, err
		}
		defer release()
		raw, err := (&execRunner{conn: conn}).Exec(ctx, command)
		if err != nil {
			return nil, err
		}
		result.Locations = locate(string(raw))
	default:
		return nil, errcode.New(errcode.CodeInvalidArgument, "unknown log discovery mode")
	}
	if len(result.Locations) > opts.MaxFiles {
		result.Locations = result.Locations[:opts.MaxFiles]
		result.Truncated = true
	}
	for i := range result.Locations {
		// Configuration lines and process arguments may contain credentials.
		loc := &result.Locations[i]
		loc.Raw, loc.Detail = "", ""
		if redactor := d.a.Redactor(); redactor != nil {
			loc.Name = redactor.Text(loc.Name)
			loc.Path = redactor.Text(loc.Path)
			loc.User = redactor.Text(loc.User)
		}
	}
	return result, nil
}
