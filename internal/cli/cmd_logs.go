package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/audit"
	"mssh/internal/capture"
	"mssh/internal/config"
	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/logwatch"
	"mssh/internal/wire"
)

// addOpsCommands registers the operational command families.
func (e *env) addOpsCommands(root *cobra.Command) {
	root.AddCommand(e.newLogCmd())
	root.AddCommand(e.newCaptureCmd())
	root.AddCommand(e.newDiagnoseCmd())
	root.AddCommand(e.newK8sCmd(), e.newHelmCmd(), e.newKustomizeCmd())
	root.AddCommand(e.newTunnelCmd())
	root.AddCommand(e.newContainerCmd())
	root.AddCommand(e.newCommandCmd(), e.newServiceCmd(), e.newBatchCmd(), e.newWorkflowCmd())
	root.AddCommand(e.newEmergencyCmd())
}

// --- log ------------------------------------------------------------------

func (e *env) newLogCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "log", Short: "Query and watch host logs"}
	var host, profile, format, since, until, timezone, kind, command string
	var sources, levels, keywords, regexes, excludes []string
	var last, maxEvents int
	var mode string
	var contextLines, before, after, pageSize, maxBytes int
	var cursor uint64

	bindFilter := func(c *cobra.Command) {
		fs := c.Flags()
		fs.StringVar(&host, "host", "", "target host")
		fs.StringSliceVar(&sources, "source", nil, "additional log sources")
		fs.StringVar(&profile, "profile", "", "log profile name")
		fs.StringVar(&format, "format", "", "log format: auto, text, json, journald, syslog, kube")
		fs.StringVar(&since, "since", "", "relative duration or RFC3339 start time")
		fs.StringVar(&until, "until", "", "RFC3339 end time")
		fs.StringSliceVar(&levels, "level", nil, "severity levels")
		fs.StringSliceVar(&keywords, "grep", nil, "substring keywords")
		fs.StringSliceVar(&regexes, "regex", nil, "RE2 patterns")
		fs.StringSliceVar(&excludes, "exclude", nil, "exclude substrings")
		fs.IntVar(&last, "last", 0, "keep the last N matches")
		fs.IntVar(&maxEvents, "max", 0, "maximum events")
		fs.StringVar(&timezone, "timezone", "", "assumed timezone")
		fs.StringVar(&kind, "source-kind", "file", "source kind: file, rotated, system, container, pod, command")
		fs.StringVar(&command, "command", "", "command source to execute on the host")
	}
	buildSources := func(args []string) []logsource.Source {
		all := append(append([]string{}, args...), sources...)
		var out []logsource.Source
		for _, p := range all {
			s := logsource.Source{Name: p, Kind: kind, Path: p, Format: logsource.Format(format), Timezone: timezone, Command: command}
			if kind == "command" || command != "" {
				s.Kind = "command"
				s.Command = command
				s.Name = p
			}
			out = append(out, s)
		}
		return out
	}
	filter := func() (logsource.Filter, error) {
		flt := logsource.Filter{Levels: levels, Keywords: keywords, Regex: regexes, Exclude: excludes, Last: last}
		if since != "" {
			if _, err := time.ParseDuration(since); err == nil || strings.HasSuffix(since, "d") {
				flt.Relative = since
			} else {
				t, err := parseTime(since)
				if err != nil {
					return flt, err
				}
				flt.From = &t
			}
		}
		if until != "" {
			t, err := parseTime(until)
			if err != nil {
				return flt, err
			}
			flt.To = &t
		}
		return flt, nil
	}

	query := &cobra.Command{
		Use:   "query [source...]",
		Short: "Query logs from a host",
		Args:  cobra.ArbitraryArgs,
		RunE: func(c *cobra.Command, args []string) error {
			if host == "" {
				return errcode.New(errcode.CodeInvalidArgument, "a host is required (--host)")
			}
			flt, err := filter()
			if err != nil {
				return err
			}
			req := wire.LogQueryRequest{Host: host, Sources: buildSources(args), Profile: profile, Filter: flt, MaxEvents: maxEvents,
				Mode: mode, Context: contextLines, Before: before, After: after, PageSize: pageSize, Cursor: cursor, MaxBytes: maxBytes}
			var res *wire.LogQueryResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				res, err = b.LogQuery(c.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if isTextOutput(e.g.output) {
				for _, ev := range res.Events {
					line := ev.Raw
					if line == "" {
						line = ev.Message
					}
					if line != "" {
						_, _ = fmt.Fprintln(e.stdout, line)
					}
				}
				if res.Truncated || res.HasMore {
					_, _ = fmt.Fprintf(e.stderr, "log query truncated: has_more=%t next_cursor=%d\n", res.HasMore, res.NextCursor)
				}
				return nil
			}
			return e.render(res)
		},
	}
	bindFilter(query)
	query.Flags().StringVar(&mode, "mode", "", "query granularity: event (default) or line")
	query.Flags().IntVar(&contextLines, "context", 0, "events or lines of context before and after each match")
	query.Flags().IntVar(&before, "before", 0, "events or lines of context before each match")
	query.Flags().IntVar(&after, "after", 0, "events or lines of context after each match")
	query.Flags().IntVar(&pageSize, "page-size", 0, "matches per page")
	query.Flags().Uint64Var(&cursor, "cursor", 0, "next_cursor returned by the previous page")
	query.Flags().IntVar(&maxBytes, "max-bytes", 0, "maximum retained text bytes per response")

	watch := &cobra.Command{Use: "watch <action> [watch-id]", Short: "Manage log watches: start, list, stop, status, events, pause, resume, checkpoint, temp_checkpoint, load_checkpoint, delete_checkpoint, checkpoints, wait_trigger", Args: cobra.RangeArgs(1, 2)}
	var checkpoint string
	var sinceSeq uint64
	var limit int
	watch.Flags().StringVar(&checkpoint, "checkpoint", "", "checkpoint name to resume on start, save, load or delete")
	watch.Flags().Uint64Var(&sinceSeq, "since-seq", 0, "events: return records after this cursor")
	watch.Flags().IntVar(&limit, "limit", 0, "events: maximum records per page")
	var interval int
	var triggers []string
	watch.Flags().StringVar(&host, "host", "", "host for starting a watch")
	watch.Flags().StringVar(&profile, "profile", "", "log profile")
	watch.Flags().IntVar(&interval, "interval", 0, "poll interval seconds")
	watch.Flags().IntVar(&maxEvents, "max", 0, "maximum events")
	watch.Flags().StringSliceVar(&sources, "source", nil, "log sources")
	watch.Flags().StringVar(&kind, "source-kind", "file", "source kind")
	watch.Flags().StringSliceVar(&triggers, "trigger", nil, "name=pattern on start, trigger ID for wait_trigger")
	watch.Flags().StringArrayVar(&triggers, "trigger-regex", nil, "trigger RE2 pattern")
	watch.RunE = func(c *cobra.Command, args []string) error {
		req := wire.LogWatchRequest{Action: args[0], Host: host, Profile: profile, Sources: buildSources(nil), PollIntervalSeconds: interval, MaxEvents: maxEvents}
		switch req.Action {
		case "status":
			req.Action = "stats"
		case "wait_trigger":
			if len(triggers) != 1 || triggers[0] == "" {
				return errcode.New(errcode.CodeInvalidArgument, "provide a single --trigger ID")
			}
			req.Trigger = triggers[0]
		case "start":
			if checkpoint == "" {
				break
			}
			fallthrough
		case "checkpoint", "save_checkpoint", "load_checkpoint", "delete_checkpoint":
			if !logwatch.ValidCheckpointName(checkpoint) {
				return errcode.New(errcode.CodeInvalidArgument, "provide a valid --checkpoint name")
			}
			if req.Action == "checkpoint" {
				req.Action = "save_checkpoint"
			}
			req.Checkpoint = checkpoint
		case "events":
			if limit < 0 {
				return errcode.New(errcode.CodeInvalidArgument, "--limit cannot be negative")
			}
			req.SinceSeq, req.Limit = sinceSeq, limit
		}
		if len(args) > 1 {
			req.Watch = args[1]
		}
		for _, tr := range triggers {
			if req.Action == "wait_trigger" {
				break
			}
			name, pattern := "trigger", tr
			if i := strings.Index(tr, "="); i > 0 {
				name, pattern = tr[:i], tr[i+1:]
			}
			spec := logwatch.TriggerSpec{ID: name, Regex: []string{pattern}, Levels: []string{"error"}, Window: time.Minute}
			if !strings.HasPrefix(pattern, "(?i)") && !strings.ContainsAny(pattern, "[]()*+?{}|^$\\") {
				spec = logwatch.TriggerSpec{ID: name, Keywords: []string{pattern}, Window: time.Minute}
			}
			req.Triggers = append(req.Triggers, spec)
		}
		if len(req.Triggers) > 0 {
			req.Trigger = req.Triggers[0].ID
		}
		var res *wire.LogWatchResult
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.LogWatch(c.Context(), req)
			return err
		}); err != nil {
			return err
		}
		return e.render(res)
	}
	var discovery wire.LogDiscovery
	discover := &cobra.Command{Use: "discover <directory|config|process|service>", Short: "Locate log files, configuration paths, processes or services", Args: cobra.ExactArgs(1), RunE: func(c *cobra.Command, args []string) error {
		discovery.Mode = args[0]
		var res *wire.LogQueryResult
		if err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.LogQuery(c.Context(), wire.LogQueryRequest{Host: host, Discovery: &discovery})
			return err
		}); err != nil {
			return err
		}
		if e.g.output == "json" || e.g.output == "yaml" {
			return e.render(res)
		}
		if res.Truncated {
			_, _ = fmt.Fprintln(e.stderr, "Log discovery truncated; narrow the search")
		}
		return e.render(res.Locations, "kind", "name", "user", "path")
	}}
	discover.Flags().StringVar(&host, "host", "", "target host")
	discover.Flags().StringVar(&discovery.Path, "path", "", "absolute directory or configuration file path")
	discover.Flags().IntVar(&discovery.MaxDepth, "max-depth", 3, "maximum directory depth (1-8)")
	discover.Flags().IntVar(&discovery.MaxFiles, "max-files", 200, "maximum results (1-1000)")
	discover.Flags().IntVar(&discovery.MaxAgeMinutes, "max-age-minutes", 0, "maximum file age in minutes (0 for all)")
	cmd.AddCommand(query, watch, discover)
	return cmd
}

// --- capture --------------------------------------------------------------

func (e *env) newCaptureCmd() *cobra.Command {
	c := &cobra.Command{Use: "capture", Short: "Create, inspect and export diagnostic captures"}
	call := func(ctx context.Context, req wire.CaptureRequest) (*wire.CaptureResult, error) {
		var res *wire.CaptureResult
		err := e.withBackend(func(b wire.Backend) error {
			var err error
			res, err = b.Capture(ctx, req)
			return err
		})
		return res, err
	}
	c.AddCommand(&cobra.Command{Use: "list", Short: "List captures", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "list"})
		if err != nil {
			return err
		}
		return e.render(res.Summaries, "id", "name", "status", "events", "bytes")
	}})
	var name, purpose string
	var sources []string
	var from, to string
	var tasks []string
	start := &cobra.Command{Use: "start", Short: "Start a capture session", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		req := wire.CaptureRequest{Action: "start", Name: name, Purpose: purpose, Tasks: tasks}
		for _, s := range sources {
			node, src := "local", s
			if i := strings.Index(s, ":"); i > 0 {
				node, src = s[:i], s[i+1:]
			}
			req.Sources = append(req.Sources, capture.SourceInfo{Node: node, Source: src, Kind: "auto"})
		}
		for _, p := range []struct {
			raw string
			dst **time.Time
		}{{from, &req.From}, {to, &req.To}} {
			if p.raw == "" {
				continue
			}
			t, err := parseTime(p.raw)
			if err != nil {
				return err
			}
			*p.dst = &t
		}
		res, err := call(cmd.Context(), req)
		if err != nil {
			return err
		}
		return e.render(res.Capture, "id", "name", "purpose", "status", "created_at")
	}}
	start.Flags().StringVar(&name, "name", "", "capture name")
	start.Flags().StringVar(&purpose, "purpose", "", "capture purpose")
	start.Flags().StringSliceVar(&sources, "source", nil, "source: HOST or HOST:source")
	start.Flags().StringVar(&from, "from", "", "window start (RFC3339 or relative)")
	start.Flags().StringVar(&to, "to", "", "window end (RFC3339 or relative)")
	start.Flags().StringSliceVar(&tasks, "task", nil, "task ids included in the capture")
	c.AddCommand(start)
	var markName, markDetail string
	mark := &cobra.Command{Use: "mark <capture-id>", Short: "Add a mark to a capture", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "mark", CaptureID: args[0], Mark: &capture.Mark{Name: markName, Detail: markDetail}})
		if err != nil {
			return err
		}
		return e.render(res.Mark)
	}}
	c.AddCommand(mark)
	mark.Flags().StringVar(&markName, "name", "", "mark name")
	mark.Flags().StringVar(&markDetail, "detail", "", "mark detail")
	c.AddCommand(&cobra.Command{Use: "stop <capture-id>", Short: "Stop a capture session", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "stop", CaptureID: args[0]})
		if err != nil {
			return err
		}
		return e.render(res.Summary, "id", "name", "events", "bytes")
	}})
	c.AddCommand(&cobra.Command{Use: "show <capture-id>", Short: "Show one capture", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "get", CaptureID: args[0]})
		if err != nil {
			return err
		}
		if isTextOutput(e.g.output) {
			return e.render(res.Summary, "id", "name", "status", "events", "bytes")
		}
		return e.render(res, "id", "name", "purpose", "events", "bytes")
	}})
	var exportFormat, outDir, fileName string
	var omitRaw bool
	export := &cobra.Command{Use: "export <capture-id>", Short: "Export a redacted capture bundle", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "export", CaptureID: args[0], Format: exportFormat, OutDir: outDir, FileName: fileName, OmitRaw: omitRaw})
		if err != nil {
			return err
		}
		if e.g.output == "quiet" {
			if res.Export != nil {
				_, _ = fmt.Fprintln(e.stdout, res.Export.Path)
			}
			return nil
		}
		return e.render(res.Export, "path", "format", "bytes", "sha256")
	}}
	export.Flags().StringVar(&exportFormat, "format", "json", "export format: json, zip, tar.gz, markdown")
	export.Flags().StringVar(&outDir, "out-dir", "", "output directory")
	export.Flags().StringVar(&fileName, "file", "", "output file name")
	export.Flags().BoolVar(&omitRaw, "omit-raw", false, "omit raw log payloads")
	c.AddCommand(export)
	var ignore []string
	compare := &cobra.Command{Use: "compare <a> <b>", Short: "Compare two captures", Args: cobra.ExactArgs(2), RunE: func(cmd *cobra.Command, args []string) error {
		res, err := call(cmd.Context(), wire.CaptureRequest{Action: "compare", CaptureID: args[0], CompareID: args[1], IgnoreFields: ignore})
		if err != nil {
			return err
		}
		return e.render(res.Compare)
	}}
	compare.Flags().StringSliceVar(&ignore, "ignore", nil, "fields to ignore")
	c.AddCommand(compare)
	return c
}

// --- diagnose -------------------------------------------------------------

func (e *env) newDiagnoseCmd() *cobra.Command {
	var profile string
	var maxEvents int
	var sources []string
	var probes []string
	c := &cobra.Command{
		Use:   "diagnose",
		Short: "Collect correlated diagnostics for a host",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			host, _ := cmd.Flags().GetString("host")
			if host == "" {
				return errcode.New(errcode.CodeInvalidArgument, "a host is required (--host)")
			}
			var srcs []logsource.Source
			for _, s := range sources {
				k := "auto"
				if i := strings.Index(s, ":"); i > 0 {
					k, s = s[:i], s[i+1:]
				}
				srcs = append(srcs, logsource.Source{Name: s, Kind: k, Path: s})
			}
			var res *wire.DiagnoseResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				res, err = b.Diagnose(cmd.Context(), wire.DiagnoseRequest{Host: host, Sources: srcs, Profile: profile, Probes: probes, MaxEvents: maxEvents})
				return err
			}); err != nil {
				return err
			}
			if isTextOutput(e.g.output) {
				if res.Timeline != nil {
					for _, ev := range res.Timeline.Events {
						_, _ = fmt.Fprintf(e.stdout, "%s\t%s\t%s\n", ev.Time.Format(time.RFC3339), ev.Level, ev.Message)
					}
				}
				if res.Correlation != nil {
					_, _ = fmt.Fprintf(e.stdout, "correlation: %d traces, %d request groups\n", len(res.Correlation.Traces), len(res.Correlation.Requests))
				}
				return nil
			}
			return e.render(res)
		},
	}
	c.Flags().String("host", "", "target host")
	c.Flags().StringVar(&profile, "profile", "", "log profile")
	c.Flags().IntVar(&maxEvents, "max-events", 0, "maximum log events")
	c.Flags().StringSliceVar(&sources, "source", nil, "source: KIND:path")
	c.Flags().StringSliceVar(&probes, "probe", nil, "inspection probes")
	return c
}

// --- audit ----------------------------------------------------------------

func (e *env) newAuditCmd() *cobra.Command {
	c := &cobra.Command{Use: "audit", Short: "Export and verify the audit log"}
	dirOf := func() string {
		return filepath.Join(config.DataDir(e.g.dataDir), "audit")
	}
	openAudit := func() (*audit.Logger, error) {
		dir := dirOf()
		if _, err := os.Stat(dir); err != nil {
			return nil, errcode.New(errcode.CodeNotFound, "audit directory not found: "+dir)
		}
		return audit.Open(audit.Options{Dir: dir, Redact: func(s string) string { return s }, VerifyOnOpen: true})
	}
	var class, since, until, clientID, action string
	var limit int
	export := &cobra.Command{Use: "export", Short: "Export audit records", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		format := e.g.output
		if format == "table" || format == "text" {
			format = "json"
		}
		if format == "jsonl" {
			format = "json"
		}
		af := audit.Format(format)
		switch af {
		case audit.FormatJSON, audit.FormatCSV, audit.FormatMarkdown:
		default:
			return errcode.New(errcode.CodeInvalidArgument, "audit export supports json, csv and markdown (use --output)")
		}
		flt := audit.Filter{Class: audit.Class(class), ClientID: clientID, Action: action, Limit: limit}
		if since != "" {
			t, err := parseTime(since)
			if err != nil {
				return err
			}
			flt.Since = t
		}
		if until != "" {
			t, err := parseTime(until)
			if err != nil {
				return err
			}
			flt.Until = t
		}
		lg, err := openAudit()
		if err != nil {
			return err
		}
		defer func() { _ = lg.Close() }()
		return lg.Export(cmd.Context(), e.stdout, af, flt)
	}}
	export.Flags().StringVar(&class, "class", "", "class: ops or security")
	export.Flags().StringVar(&since, "since", "", "start time or relative duration")
	export.Flags().StringVar(&until, "until", "", "end time")
	export.Flags().StringVar(&clientID, "client", "", "client ID")
	export.Flags().StringVar(&action, "action", "", "action")
	export.Flags().IntVar(&limit, "limit", 0, "maximum records")
	c.AddCommand(export)
	c.AddCommand(e.newAuditQueryCmd())
	c.AddCommand(&cobra.Command{Use: "verify", Short: "Verify the audit hash chain", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		lg, err := openAudit()
		if err != nil {
			return err
		}
		defer func() { _ = lg.Close() }()
		classes := []audit.Class{audit.ClassOps, audit.ClassSecurity}
		if class != "" {
			classes = []audit.Class{audit.Class(class)}
		}
		result := map[string]any{"verified": true, "dir": dirOf()}
		total := 0
		for _, cl := range classes {
			n, err := lg.Verify(cmd.Context(), cl)
			if err != nil {
				return err
			}
			total += n
		}
		result["records"] = total
		if isTextOutput(e.g.output) {
			_, _ = fmt.Fprintf(e.stdout, "audit chain verified (%d records)\n", total)
			return nil
		}
		return e.render(result)
	}})
	return c
}

// --- emergency ------------------------------------------------------------

func (e *env) newEmergencyCmd() *cobra.Command {
	c := &cobra.Command{Use: "emergency", Short: "Emergency lock, unlock and stop"}
	var reason string
	lock := &cobra.Command{Use: "lock", Short: "Lock the vault", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if err := e.withBackend(func(b wire.Backend) error { return b.Lock(cmd.Context(), reason) }); err != nil {
			return err
		}
		return e.render(map[string]bool{"locked": true}, "locked")
	}}
	lock.Flags().StringVar(&reason, "reason", "", "lock reason")
	c.AddCommand(lock)
	var pass string
	unlock := &cobra.Command{Use: "unlock", Short: "Unlock the vault (human clients only)", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if pass == "" {
			pass = os.Getenv("MSSH_PASSPHRASE")
		}
		if pass == "" {
			return errcode.New(errcode.CodeInvalidArgument, "passphrase is required (--passphrase or MSSH_PASSPHRASE)")
		}
		if err := e.withBackend(func(b wire.Backend) error {
			return b.Unlock(cmd.Context(), wire.UnlockRequest{Passphrase: pass})
		}); err != nil {
			return err
		}
		return e.render(map[string]bool{"locked": false}, "locked")
	}}
	unlock.Flags().StringVar(&pass, "passphrase", "", "master passphrase")
	c.AddCommand(unlock)
	c.AddCommand(&cobra.Command{Use: "stop", Short: "Stop the daemon gracefully", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		rc, closeFn, err := e.rawClient()
		if err != nil {
			return err
		}
		defer closeFn()
		if err := rc.Call(cmd.Context(), "daemon.stop", nil, nil); err != nil {
			return err
		}
		return e.render(map[string]bool{"stopped": true}, "stopped")
	}})
	return c
}

func isTextOutput(format string) bool {
	return format == "table" || format == "text" || format == "csv" || format == "quiet"
}
