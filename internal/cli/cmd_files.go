package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"mssh/internal/errcode"
	"mssh/internal/files"
	"mssh/internal/mirror"
	"mssh/internal/transfer"
	"mssh/internal/wire"
)

// splitFileTarget parses a file target argument while keeping flags that the
// caller bound. Callers that only need a single path use splitTarget.
func splitFileTarget(arg, user string, port int) wire.FileTarget {
	return splitTarget(arg, user, port)
}

func (e *env) newFileCmd() *cobra.Command {
	c := &cobra.Command{Use: "file", Short: "Read, search and edit files on local or remote hosts"}
	var user, sessionID, readApproval string
	var port int
	var pod, namespace, kubeContext, kubeconfig, containerName, runtimeName string

	target := func(arg string) wire.FileTarget {
		t := splitTarget(arg, user, port)
		t.Session = sessionID
		t.Pod, t.Namespace, t.Context, t.Kubeconfig = pod, namespace, kubeContext, kubeconfig
		t.Container, t.Runtime = containerName, runtimeName
		return t
	}
	bindTarget := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&user, "user", "", "remote user override")
		cmd.Flags().IntVar(&port, "port", 0, "SSH port override")
		cmd.Flags().StringVar(&pod, "pod", "", "Kubernetes Pod whose filesystem is the target (Q92)")
		cmd.Flags().StringVar(&namespace, "namespace", "", "Pod namespace")
		cmd.Flags().StringVar(&kubeContext, "context", "", "kubeconfig context")
		cmd.Flags().StringVar(&kubeconfig, "kubeconfig", "", "kubeconfig file on the kubectl host")
		cmd.Flags().StringVar(&containerName, "container", "", "container filesystem, or container inside the Pod")
		cmd.Flags().StringVar(&runtimeName, "runtime", "", "container runtime: docker, podman or nerdctl")
	}

	bindSession := func(cmd *cobra.Command) {
		cmd.Flags().StringVar(&sessionID, "session", "", "use a verified session with an active control lease")
		cmd.PreRunE = func(cmd *cobra.Command, args []string) error {
			if !cmd.Flags().Changed("session") {
				return nil
			}
			name := cmd.Name()
			return validateFileSession(target(args[0]), name == "read" || name == "edit" || name == "structured-edit")
		}
	}

	// list
	var recursive, hidden bool
	var maxDepth, limit, offset int
	list := &cobra.Command{
		Use:   "list <target>",
		Short: "List a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.FileListRequest{Target: target(args[0]), Recursive: recursive, MaxDepth: maxDepth, Limit: limit, Offset: offset, IncludeHidden: hidden}
			var out *files.ListResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileList(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if e.g.output == "text" || e.g.output == "quiet" {
				for _, en := range out.Entries {
					if e.g.output == "quiet" {
						_, _ = fmt.Fprintln(e.stdout, en.Path)
					} else {
						_, _ = fmt.Fprintf(e.stdout, "%s\t%d\t%s\t%s\n", en.Kind, en.Size, en.Mode, en.Path)
					}
				}
				return nil
			}
			return e.render(out.Entries, "name", "kind", "size", "mode", "mod_time", "link_target")
		},
	}
	fs := list.Flags()
	fs.BoolVar(&recursive, "recursive", false, "list recursively")
	fs.BoolVar(&hidden, "hidden", false, "include hidden entries")
	fs.IntVar(&maxDepth, "max-depth", 0, "maximum recursion depth")
	fs.IntVar(&limit, "limit", 0, "maximum entries")
	fs.IntVar(&offset, "offset", 0, "skip the first entries")
	bindTarget(list)
	bindSession(list)
	c.AddCommand(list)

	// stat
	stat := &cobra.Command{
		Use:   "stat <target>",
		Short: "Show metadata of one path",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *files.Entry
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileStat(cmd.Context(), wire.FileStatRequest{Target: target(args[0])})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "path", "kind", "size", "mode", "mod_time", "link_target")
		},
	}
	bindTarget(stat)
	bindSession(stat)
	c.AddCommand(stat)

	// read
	var mode string
	var lines, fromLine, toLine int
	var byteOffset, length, maxBytes int64
	read := &cobra.Command{
		Use:   "read <target>",
		Short: "Read a bounded preview of a file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.FilePreviewRequest{Target: target(args[0]), ApprovalID: readApproval, Mode: mode, Lines: lines, FromLine: fromLine, ToLine: toLine, Offset: byteOffset, Length: length, MaxBytes: maxBytes}
			var out *files.Preview
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileRead(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			switch e.g.output {
			case "table", "text", "quiet":
				if _, err := e.stdout.Write([]byte(out.Content)); err != nil {
					return err
				}
				if len(out.Content) > 0 && out.Content[len(out.Content)-1] != '\n' {
					_, _ = e.stdout.Write([]byte("\n"))
				}
				if e.g.output != "quiet" && out.Truncated {
					_, _ = fmt.Fprintln(e.stderr, "output truncated (see --output json for metadata)")
				}
				return nil
			default:
				return e.render(out, "path", "encoding", "total_lines", "total_bytes", "truncated", "sha256")
			}
		},
	}
	rf := read.Flags()
	rf.StringVar(&readApproval, "approval", "", "approval ID for this read")
	rf.StringVar(&mode, "mode", "auto", "preview mode: auto, head, tail, lines, bytes")
	rf.IntVar(&lines, "lines", 0, "number of lines")
	rf.IntVar(&fromLine, "from-line", 0, "first line (1-based)")
	rf.IntVar(&toLine, "to-line", 0, "last line (1-based, inclusive)")
	rf.Int64Var(&byteOffset, "offset", 0, "byte offset for bytes mode")
	rf.Int64Var(&length, "length", 0, "byte count for bytes mode")
	rf.Int64Var(&maxBytes, "max-bytes", 0, "maximum bytes returned")
	bindTarget(read)
	bindSession(read)
	c.AddCommand(read)

	// search
	var regex, ignoreCase, hiddenSearch bool
	var sDepth, sResults int
	var include, exclude []string
	search := &cobra.Command{
		Use:   "search <target> <pattern>",
		Short: "Search file contents below a directory",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.FileSearchRequest{
				Target: target(args[0]), Pattern: args[1], Regex: regex, IgnoreCase: ignoreCase,
				MaxDepth: sDepth, MaxResults: sResults, Include: include, Exclude: exclude, IncludeHidden: hiddenSearch,
			}
			var out *files.SearchResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileSearch(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			switch e.g.output {
			case "table", "text", "quiet":
				for _, m := range out.Matches {
					switch e.g.output {
					case "quiet":
						_, _ = fmt.Fprintln(e.stdout, m.Path)
					case "text":
						_, _ = fmt.Fprintf(e.stdout, "%s:%d:%s\n", m.Path, m.Line, m.Text)
					default:
						_, _ = fmt.Fprintf(e.stdout, "%s\t%d\t%s\n", m.Path, m.Line, m.Text)
					}
				}
				return nil
			}
			return e.render(out.Matches, "path", "line", "text")
		},
	}
	sf := search.Flags()
	sf.BoolVar(&regex, "regex", false, "use the pattern as a regular expression")
	sf.BoolVar(&ignoreCase, "ignore-case", false, "case-insensitive match")
	sf.IntVar(&sDepth, "max-depth", 4, "maximum recursion depth")
	sf.IntVar(&sResults, "max-results", 100, "maximum matches")
	sf.StringSliceVar(&include, "include", nil, "include file globs")
	sf.StringSliceVar(&exclude, "exclude", nil, "exclude file globs")
	sf.BoolVar(&hiddenSearch, "hidden", false, "include hidden files and directories")
	bindTarget(search)
	bindSession(search)
	c.AddCommand(search)

	// edit
	var opsJSON, contentArg, expectedSHA, approval string
	var overwrite, backup, includeChanges bool
	edit := &cobra.Command{
		Use:   "edit <target>",
		Short: "Apply guarded edits (replace, regex, insert, append, delete_lines, patch, overwrite)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.FileEditRequest{Target: target(args[0]), ExpectedSHA256: expectedSHA, Overwrite: overwrite, Backup: backup, IncludeChanges: includeChanges, ApprovalID: approval}
			if opsJSON != "" {
				if err := parseJSONArg(opsJSON, &req.Operations); err != nil {
					return err
				}
			}
			if contentArg != "" {
				if strings.HasPrefix(contentArg, "@") {
					b, err := os.ReadFile(strings.TrimPrefix(contentArg, "@"))
					if err != nil {
						return errcode.New(errcode.CodeInvalidArgument, "cannot read "+contentArg)
					}
					req.Content = b
				} else {
					req.Content = []byte(contentArg)
				}
			}
			var out *files.EditResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileEdit(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "path", "bytes", "backup_id", "before_sha256", "after_sha256", "diff")
		},
	}
	ef := edit.Flags()
	ef.StringVar(&opsJSON, "operations", "", "JSON array of edit operations (or @file)")
	ef.StringVar(&contentArg, "content", "", "whole-file content, or @file")
	ef.StringVar(&expectedSHA, "expected-sha256", "", "optimistic concurrency guard")
	ef.BoolVar(&overwrite, "overwrite", false, "replace the whole file with --content")
	ef.BoolVar(&backup, "backup", false, "save the previous version to history")
	ef.BoolVar(&includeChanges, "include-changes", false, "return structured changes")
	ef.StringVar(&approval, "approval", "", "approval id")
	bindTarget(edit)
	bindSession(edit)
	c.AddCommand(edit)

	// structured edit
	var valueJSON, format, sApproval, sSHA string
	var del, sBackup, sChanges bool
	sedit := &cobra.Command{
		Use:   "structured-edit <target> <path>",
		Short: "Edit one value of a JSON, YAML, TOML, INI, properties, .env or XML document",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.FileStructuredEditRequest{Target: target(args[0]), Path: args[1], Delete: del, Format: format, ExpectedSHA256: sSHA, Backup: sBackup, IncludeChanges: sChanges, ApprovalID: sApproval}
			if valueJSON != "" {
				if err := parseJSONArg(valueJSON, &req.Value); err != nil {
					return err
				}
			}
			var out *files.EditResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileStructuredEdit(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "path", "bytes", "backup_id", "diff")
		},
	}
	sf2 := sedit.Flags()
	sf2.StringVar(&valueJSON, "value", "", "JSON value (or @file)")
	sf2.BoolVar(&del, "delete", false, "delete the value")
	sf2.StringVar(&format, "format", "", "document format (default from extension)")
	sf2.StringVar(&sSHA, "expected-sha256", "", "optimistic concurrency guard")
	sf2.BoolVar(&sBackup, "backup", false, "save the previous version to history")
	sf2.BoolVar(&sChanges, "include-changes", false, "return structured changes")
	sf2.StringVar(&sApproval, "approval", "", "approval id")
	bindTarget(sedit)
	bindSession(sedit)
	c.AddCommand(sedit)

	// delete
	var delRecursive bool
	delCmd := &cobra.Command{
		Use:   "delete <target>",
		Short: "Delete a file or directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := e.withBackend(func(b wire.Backend) error {
				return b.FileDelete(cmd.Context(), wire.FileDeleteRequest{Target: target(args[0]), Recursive: delRecursive})
			}); err != nil {
				return err
			}
			return e.render(map[string]string{"deleted": args[0]}, "deleted")
		},
	}
	delCmd.Flags().BoolVar(&delRecursive, "recursive", false, "delete directories recursively")
	bindTarget(delCmd)
	c.AddCommand(delCmd)

	// mkdir
	var all bool
	var dirMode string
	mkdir := &cobra.Command{
		Use:   "mkdir <target>",
		Short: "Create a directory",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := e.withBackend(func(b wire.Backend) error {
				return b.FileMkdir(cmd.Context(), wire.FileMkdirRequest{Target: target(args[0]), All: all, Mode: dirMode})
			}); err != nil {
				return err
			}
			return e.render(map[string]string{"created": args[0]}, "created")
		},
	}
	mkdir.Flags().BoolVar(&all, "parents", false, "create missing parents")
	mkdir.Flags().StringVar(&dirMode, "mode", "", "permission mode (octal)")
	bindTarget(mkdir)
	c.AddCommand(mkdir)

	// move
	var moveOverwrite bool
	move := &cobra.Command{
		Use:   "move <from> <to>",
		Short: "Rename or move a path within one filesystem",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := e.withBackend(func(b wire.Backend) error {
				return b.FileMove(cmd.Context(), wire.FileMoveRequest{From: target(args[0]), To: target(args[1]), Overwrite: moveOverwrite})
			}); err != nil {
				return err
			}
			return e.render(map[string]string{"moved": args[1]}, "moved")
		},
	}
	move.Flags().BoolVar(&moveOverwrite, "overwrite", false, "replace the destination if it exists")
	bindTarget(move)
	c.AddCommand(move)

	// history
	var version string
	history := &cobra.Command{
		Use:   "history <target>",
		Short: "List saved versions of a file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out []files.HistoryVersion
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileHistory(cmd.Context(), wire.FileHistoryRequest{Target: target(args[0]), Version: version})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "path", "size", "mode", "saved_at", "label", "sha256")
		},
	}
	history.Flags().StringVar(&version, "version", "", "show the saved path of one version")
	bindTarget(history)
	c.AddCommand(history)

	// restore
	restore := &cobra.Command{
		Use:   "restore <target> <version>",
		Short: "Restore a saved version of a file",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *files.EditResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.FileRestore(cmd.Context(), wire.FileRestoreRequest{Target: target(args[0]), Version: args[1]})
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "path", "bytes", "backup_id", "diff")
		},
	}
	bindTarget(restore)
	c.AddCommand(restore)

	// diff
	var diffContext int
	diffCmd := e.newFileDiffCmd(&user, &port, &diffContext)
	c.AddCommand(diffCmd)

	return c
}

func (e *env) newFileDiffCmd(user *string, port *int, diffContext *int) *cobra.Command {
	diff := &cobra.Command{
		Use:   "diff <a> <b>",
		Short: "Show a unified diff between two files (local or remote)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			readAll := func(arg string) (string, error) {
				var p *files.Preview
				if err := e.withBackend(func(b wire.Backend) error {
					var err error
					p, err = b.FileRead(cmd.Context(), wire.FilePreviewRequest{Target: splitFileTarget(arg, *user, *port), Mode: "bytes", Length: files.HardMaxPreviewBytes})
					return err
				}); err != nil {
					return "", err
				}
				return p.Content, nil
			}
			a, err := readAll(args[0])
			if err != nil {
				return err
			}
			b, err := readAll(args[1])
			if err != nil {
				return err
			}
			return e.renderRaw([]byte(files.DiffText(a, b, *diffContext)))
		},
	}
	diff.Flags().IntVar(diffContext, "context", 3, "context lines around changes")
	diff.Flags().StringVar(user, "user", "", "remote user override")
	diff.Flags().IntVar(port, "port", 0, "SSH port override")
	return diff
}

// addTransferCommands registers upload, download, sync, archive and diff as
// top-level commands (they are aliases of file and transfer operations).
func (e *env) addTransferCommands(root *cobra.Command) {
	root.AddCommand(e.newTransferCmds())
	root.AddCommand(e.newUploadCmd())
	root.AddCommand(e.newDownloadCmd())
	root.AddCommand(e.newSyncCmd())
	root.AddCommand(e.newArchiveCmd())
	var user string
	var port int
	var ctx int
	root.AddCommand(e.newFileDiffCmd(&user, &port, &ctx))
}

// validateFileSession accepts a session target without overrides. allowUser
// is set for read/edit/structured-edit and transfers, where naming the
// verified switched-layer user is meaningful; list/stat/search keep it empty.
func validateFileSession(t wire.FileTarget, allowUser bool) error {
	if t.Session == "" || strings.TrimSpace(t.Session) != t.Session || t.Host == "" || t.Host == "local" || t.Host == "localhost" || t.Port != 0 || (!allowUser && t.User != "") || t.Pod != "" || t.Container != "" {
		return errcode.New(errcode.CodeInvalidArgument, "session requires a nonempty ID and a registered remote host without overrides")
	}
	return nil
}

type transferFlags struct {
	sourceSession, destinationSession                    string
	overwrite, preserveMode, preserveTime, resume, async bool
	maxBytes, rate                                       int64
	retry                                                int
	label, user, approval, protocol                      string
	port                                                 int
}

func (f *transferFlags) bindCopy(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.StringVar(&f.user, "user", "", "remote user override")
	fs.IntVar(&f.port, "port", 0, "SSH port override")
	fs.BoolVar(&f.overwrite, "overwrite", false, "replace the destination")
	fs.BoolVar(&f.preserveMode, "preserve-mode", false, "preserve file mode")
	fs.BoolVar(&f.preserveTime, "preserve-time", false, "preserve modification time")
	fs.StringVar(&f.protocol, "protocol", "", "transfer protocol: auto (default), scp, or direct (copy only, separately approved)")
	fs.Int64Var(&f.maxBytes, "max-bytes", 0, "maximum bytes")
	fs.Int64Var(&f.rate, "rate-limit", 0, "rate limit in bytes per second")
	fs.BoolVar(&f.resume, "resume", false, "resume an interrupted transfer")
	fs.IntVar(&f.retry, "retry", 0, "retry attempts")
	fs.BoolVar(&f.async, "async", false, "run as an async transfer job")
	fs.StringVar(&f.label, "label", "", "job label")
	fs.StringVar(&f.approval, "approval", "", "approval id")
}

func (f *transferFlags) bindSessions(cmd *cobra.Command) {
	flags := cmd.Flags()
	src, dst := "source-session", "destination-session"
	switch cmd.Name() {
	case "upload":
		src, dst = "", "session"
	case "download":
		src, dst = "session", ""
	}
	if src != "" {
		flags.StringVar(&f.sourceSession, src, "", "verified source session")
	}
	if dst != "" {
		flags.StringVar(&f.destinationSession, dst, "", "verified destination session")
	}
	cmd.PreRunE = func(_ *cobra.Command, args []string) error {
		req := f.copyRequest(args[0], args[1])
		if src != "" && flags.Changed(src) {
			if err := validateFileSession(req.Source, true); err != nil {
				return err
			}
		}
		if dst != "" && flags.Changed(dst) {
			return validateFileSession(req.Destination, true)
		}
		return nil
	}
}

func (f *transferFlags) copyRequest(src, dst string) wire.TransferCopyRequest {
	source, destination := splitFileTarget(src, f.user, f.port), splitFileTarget(dst, f.user, f.port)
	source.Session, destination.Session = f.sourceSession, f.destinationSession
	return wire.TransferCopyRequest{
		Source: source, Destination: destination,
		Overwrite: f.overwrite, PreserveMode: f.preserveMode, PreserveTime: f.preserveTime,
		Protocol: f.protocol, MaxBytes: f.maxBytes, RateLimit: f.rate, Resume: f.resume, Retry: f.retry, Async: f.async,
		Label: f.label, ApprovalID: f.approval,
	}
}

func (e *env) renderTransfer(_ *cobra.Command, do func(b wire.Backend) (*wire.TransferResult, error)) error {
	var out *wire.TransferResult
	if err := e.withBackend(func(b wire.Backend) error {
		var err error
		out, err = do(b)
		return err
	}); err != nil {
		return err
	}
	if out.Job != nil {
		return e.renderTransferJob(out.Job, true)
	}
	return e.render(&out.Result, "source_path", "dest_path", "bytes", "sha256", "overwritten")
}

func (e *env) renderTransferJob(j *transfer.Job, compact bool) error {
	if e.g.output == "text" || e.g.output == "quiet" {
		_, _ = fmt.Fprintf(e.stdout, "%s\t%s\t%d/%d\n", j.ID, j.Status, j.Bytes, j.Total)
		return nil
	}
	if compact && e.g.output == "table" {
		return e.render(j, "id", "kind", "status", "bytes", "total", "error")
	}
	return e.render(j, "id", "kind", "label", "status", "bytes", "total", "speed_bps", "eta_seconds", "error")
}

func (e *env) newTransferCmds() *cobra.Command {
	c := &cobra.Command{Use: "transfer", Short: "Copy files, manage async transfers and archives"}

	makeCopy := func(use, short string) *cobra.Command {
		f := &transferFlags{}
		cmd := &cobra.Command{
			Use:   use,
			Short: short,
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				return e.renderTransfer(cmd, func(b wire.Backend) (*wire.TransferResult, error) {
					return b.TransferCopy(cmd.Context(), f.copyRequest(args[0], args[1]))
				})
			},
		}
		f.bindCopy(cmd)
		f.bindSessions(cmd)
		return cmd
	}
	c.AddCommand(makeCopy("copy <source> <destination>", "Copy one file between local and remote targets"))
	// Batch copy: repeatable --source/--destination flags express one-to-many
	// and many-to-one copies without ambiguous positional arguments (Q89).
	batchFlags := &transferFlags{}
	var batchSources, batchDests []string
	batch := &cobra.Command{
		Use:   "batch --source <target> --destination <target> [--source ...] [--destination ...]",
		Short: "Copy one file to many targets or many files into one directory",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(batchSources) == 0 || len(batchDests) == 0 {
				return errcode.New(errcode.CodeInvalidArgument, "batch requires at least one --source and one --destination")
			}
			req := wire.TransferBatchRequest{
				Overwrite: batchFlags.overwrite, PreserveMode: batchFlags.preserveMode, PreserveTime: batchFlags.preserveTime,
				MaxBytes: batchFlags.maxBytes, RateLimit: batchFlags.rate, Resume: batchFlags.resume, Retry: batchFlags.retry,
				Async: batchFlags.async, Label: batchFlags.label, ApprovalID: batchFlags.approval,
			}
			for _, src := range batchSources {
				req.Sources = append(req.Sources, splitFileTarget(src, batchFlags.user, batchFlags.port))
			}
			for _, dst := range batchDests {
				req.Destinations = append(req.Destinations, splitFileTarget(dst, batchFlags.user, batchFlags.port))
			}
			var out *wire.TransferBatchResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TransferBatch(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if out.Job != nil {
				return e.renderTransferJob(out.Job, true)
			}
			type batchRow struct {
				SourcePath  string `json:"source_path"`
				DestPath    string `json:"dest_path"`
				Bytes       int64  `json:"bytes"`
				SHA256      string `json:"sha256"`
				Overwritten bool   `json:"overwritten"`
			}
			rows := make([]batchRow, 0, len(out.Items))
			for _, item := range out.Items {
				rows = append(rows, batchRow{
					SourcePath: item.Source.Path, DestPath: item.Destination.Path,
					Bytes: item.Result.Bytes, SHA256: item.Result.SHA256, Overwritten: item.Result.Overwritten,
				})
			}
			return e.render(rows, "source_path", "dest_path", "bytes", "sha256", "overwritten")
		},
	}
	batch.Flags().StringArrayVar(&batchSources, "source", nil, "source target (repeatable; host:path or local:path)")
	batch.Flags().StringArrayVar(&batchDests, "destination", nil, "destination target (repeatable; host:path or local:path)")
	batchFlags.bindCopy(batch)
	c.AddCommand(batch)

	c.AddCommand(e.newPackCmd())

	c.AddCommand(e.newExtractCmd())

	// jobs
	var jobStatus string
	jobs := &cobra.Command{
		Use:   "jobs",
		Short: "List transfer jobs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var out []transfer.Job
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.TransferJobs(cmd.Context(), jobStatus)
				return err
			}); err != nil {
				return err
			}
			return e.render(out, "id", "kind", "label", "status", "bytes", "total", "error")
		},
	}
	jobs.Flags().StringVar(&jobStatus, "status", "", "filter by status")
	c.AddCommand(jobs)

	showJob := func(b wire.Backend, ctx context.Context, id string) error {
		j, err := b.TransferJob(ctx, id)
		if err != nil {
			return err
		}
		return e.renderTransferJob(j, false)
	}
	c.AddCommand(&cobra.Command{
		Use:   "show <job-id>",
		Short: "Show one transfer job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return e.withBackend(func(b wire.Backend) error { return showJob(b, cmd.Context(), args[0]) })
		},
	})
	action := func(use, short string, fn func(b wire.Backend, ctx context.Context, id string) (*transfer.Job, error)) *cobra.Command {
		return &cobra.Command{
			Use:   use + " <job-id>",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				return e.withBackend(func(b wire.Backend) error {
					j, err := fn(b, cmd.Context(), args[0])
					if err != nil {
						return err
					}
					return e.renderTransferJob(j, false)
				})
			},
		}
	}
	c.AddCommand(action("pause", "Pause a queued or running transfer job", func(b wire.Backend, ctx context.Context, id string) (*transfer.Job, error) {
		return b.TransferJobPause(ctx, id)
	}))
	c.AddCommand(action("resume", "Resume a paused transfer job", func(b wire.Backend, ctx context.Context, id string) (*transfer.Job, error) {
		return b.TransferJobResume(ctx, id)
	}))
	c.AddCommand(action("cancel", "Cancel a transfer job", func(b wire.Backend, ctx context.Context, id string) (*transfer.Job, error) {
		return b.TransferJobCancel(ctx, id)
	}))
	return c
}

func (e *env) newPackCmd() *cobra.Command {
	var pf transferFlags
	var packFormat string
	pack := &cobra.Command{
		Use:   "pack <archive> <source...>",
		Short: "Create a tar/gz/bz2/xz/zip archive",
		Args:  cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.TransferPackRequest{Archive: splitFileTarget(args[0], pf.user, pf.port), Format: packFormat, Overwrite: pf.overwrite, Async: pf.async, Label: pf.label, ApprovalID: pf.approval}
			for _, s := range args[1:] {
				req.Sources = append(req.Sources, splitFileTarget(s, pf.user, pf.port))
			}
			return e.renderTransfer(cmd, func(b wire.Backend) (*wire.TransferResult, error) {
				return b.TransferPack(cmd.Context(), req)
			})
		},
	}
	pack.Flags().StringVar(&packFormat, "format", "", "archive format: tar, tar.gz, tgz, tar.bz2, tar.xz, zip, 7z")
	pack.Flags().BoolVar(&pf.overwrite, "overwrite", false, "replace the destination")
	pack.Flags().BoolVar(&pf.async, "async", false, "run as an async job")
	pack.Flags().StringVar(&pf.label, "label", "", "job label")
	pack.Flags().StringVar(&pf.user, "user", "", "remote user override")
	pack.Flags().IntVar(&pf.port, "port", 0, "SSH port override")
	pack.Flags().StringVar(&pf.approval, "approval", "", "approval id")
	return pack
}

func (e *env) newExtractCmd() *cobra.Command {
	var xf transferFlags
	var strip int
	extract := &cobra.Command{
		Use:   "extract <archive> <destination>",
		Short: "Extract an archive safely (traversal and link checks)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := wire.TransferExtractRequest{Archive: splitFileTarget(args[0], xf.user, xf.port), Destination: splitFileTarget(args[1], xf.user, xf.port), Overwrite: xf.overwrite, Strip: strip, MaxBytes: xf.maxBytes, Async: xf.async, Label: xf.label, ApprovalID: xf.approval}
			return e.renderTransfer(cmd, func(b wire.Backend) (*wire.TransferResult, error) {
				return b.TransferExtract(cmd.Context(), req)
			})
		},
	}
	extract.Flags().IntVar(&strip, "strip", 0, "strip leading path components")
	extract.Flags().BoolVar(&xf.overwrite, "overwrite", false, "replace existing files")
	extract.Flags().Int64Var(&xf.maxBytes, "max-bytes", 0, "maximum bytes extracted")
	extract.Flags().BoolVar(&xf.async, "async", false, "run as an async job")
	extract.Flags().StringVar(&xf.label, "label", "", "job label")
	extract.Flags().StringVar(&xf.user, "user", "", "remote user override")
	extract.Flags().IntVar(&xf.port, "port", 0, "SSH port override")
	extract.Flags().StringVar(&xf.approval, "approval", "", "approval id")
	return extract
}

func (e *env) newUploadCmd() *cobra.Command {
	f := &transferFlags{}
	cmd := &cobra.Command{
		Use:   "upload <local> <remote>",
		Short: "Copy a local file to a remote target",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := f.copyRequest(localTarget(args[0]), args[1])
			return e.renderTransfer(cmd, func(b wire.Backend) (*wire.TransferResult, error) {
				return b.TransferCopy(cmd.Context(), req)
			})
		},
	}
	f.bindCopy(cmd)
	f.bindSessions(cmd)
	return cmd
}

func (e *env) newDownloadCmd() *cobra.Command {
	f := &transferFlags{}
	cmd := &cobra.Command{
		Use:   "download <remote> <local>",
		Short: "Copy a remote file to a local target",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			req := f.copyRequest(args[0], localTarget(args[1]))
			return e.renderTransfer(cmd, func(b wire.Backend) (*wire.TransferResult, error) {
				return b.TransferCopy(cmd.Context(), req)
			})
		},
	}
	f.bindCopy(cmd)
	f.bindSessions(cmd)
	return cmd
}

func localTarget(path string) string {
	if !strings.HasPrefix(path, "local:") {
		return "local:" + path
	}
	return path
}

func (e *env) newArchiveCmd() *cobra.Command {
	c := &cobra.Command{Use: "archive", Short: "Create and extract archives"}
	c.AddCommand(e.newPackCmd())
	c.AddCommand(e.newExtractCmd())
	return c
}

func (e *env) newSyncCmd() *cobra.Command {
	c := &cobra.Command{Use: "sync", Short: "Compare and synchronise directories (Q94, Q97)"}

	makeReq := func(_ *cobra.Command, src, dst string, f *syncFlags) wire.SyncRequest {
		return wire.SyncRequest{
			Source: splitFileTarget(src, f.user, f.port), Destination: splitFileTarget(dst, f.user, f.port),
			Include: f.include, Exclude: f.exclude, Recursive: f.recursive, Delete: f.delete,
			DryRun: f.dryRun, PreserveMode: f.preserveMode, PreserveTime: f.preserveTime,
			MaxBytes: f.maxBytes, Symlinks: f.symlinks, Protocol: f.protocol, ApprovalID: f.approval,
		}
	}

	var cf syncFlags
	compare := &cobra.Command{
		Use:   "compare <source> <destination>",
		Short: "List changes that syncing would make",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out []mirrorChange
			if err := e.withBackend(func(b wire.Backend) error {
				changes, err := b.SyncCompare(cmd.Context(), makeReq(cmd, args[0], args[1], &cf))
				if err != nil {
					return err
				}
				for _, ch := range changes {
					out = append(out, mirrorChange{Path: ch.Path, Kind: ch.Kind, Reason: ch.Reason, Size: ch.Size})
				}
				return nil
			}); err != nil {
				return err
			}
			return e.render(out, "path", "kind", "reason", "size")
		},
	}
	cf.bind(compare)
	e.registerUserCompletion(compare)
	c.AddCommand(compare)

	var af syncFlags
	apply := &cobra.Command{
		Use:   "apply <source> <destination>",
		Short: "Synchronise destination from source",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *mirrorSummary
			if err := e.withBackend(func(b wire.Backend) error {
				s, err := b.SyncApply(cmd.Context(), makeReq(cmd, args[0], args[1], &af))
				if err != nil {
					return err
				}
				out = summaryFrom(s)
				return nil
			}); err != nil {
				return err
			}
			return e.render(out, "changes", "copied", "deleted", "mkdirs", "bytes", "dry_run")
		},
	}
	af.bind(apply)
	e.registerUserCompletion(apply)
	c.AddCommand(apply)

	var pf syncFlags
	preview := &cobra.Command{
		Use:   "preview <source> <destination>",
		Short: "Build a re-validated sync plan for later execution",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			var out *wire.SyncPlan
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.SyncPreview(cmd.Context(), makeReq(cmd, args[0], args[1], &pf))
				return err
			}); err != nil {
				return err
			}
			if e.g.output == "table" || e.g.output == "text" {
				return e.render(out.Changes, "path", "kind", "reason", "size")
			}
			return e.render(out, "source", "destination", "changes", "options", "protocol")
		},
	}
	pf.bind(preview)
	e.registerUserCompletion(preview)
	c.AddCommand(preview)

	var planFile string
	execute := &cobra.Command{
		Use:   "execute",
		Short: "Execute a previously previewed sync plan",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if planFile == "" {
				return errcode.New(errcode.CodeInvalidArgument, "--plan is required")
			}
			var plan wire.SyncPlan
			if err := parseJSONArg(planFile, &plan); err != nil {
				return err
			}
			var out *mirrorSummary
			if err := e.withBackend(func(b wire.Backend) error {
				s, err := b.SyncExecute(cmd.Context(), plan)
				if err != nil {
					return err
				}
				out = summaryFrom(s)
				return nil
			}); err != nil {
				return err
			}
			return e.render(out, "changes", "copied", "deleted", "mkdirs", "bytes", "dry_run")
		},
	}
	execute.Flags().StringVar(&planFile, "plan", "", "plan JSON file or inline JSON (or @file)")
	c.AddCommand(execute)
	return c
}

type syncFlags struct {
	include, exclude           []string
	recursive, delete, dryRun  bool
	preserveMode, preserveTime bool
	user, symlinks, approval   string
	protocol                   string
	port                       int
	maxBytes                   int64
}

func (f *syncFlags) bind(cmd *cobra.Command) {
	fs := cmd.Flags()
	fs.StringSliceVar(&f.include, "include", nil, "include globs")
	fs.StringSliceVar(&f.exclude, "exclude", nil, "exclude globs")
	fs.BoolVar(&f.recursive, "recursive", true, "recurse into directories")
	fs.BoolVar(&f.delete, "delete", false, "delete extra files in the destination")
	fs.BoolVar(&f.dryRun, "dry-run", false, "report without changing anything")
	fs.BoolVar(&f.preserveMode, "preserve-mode", false, "preserve file mode")
	fs.BoolVar(&f.preserveTime, "preserve-time", false, "preserve modification time")
	fs.Int64Var(&f.maxBytes, "max-bytes", 0, "maximum bytes per file")
	fs.StringVar(&f.symlinks, "symlinks", "", "symlink policy: skip, keep, follow")
	fs.StringVar(&f.protocol, "protocol", "", "sync channel: auto/native (built-in mirror) or rsync (same-host incremental)")
	fs.StringVar(&f.user, "user", "", "remote user override")
	fs.IntVar(&f.port, "port", 0, "SSH port override")
	fs.StringVar(&f.approval, "approval", "", "approval id")
}

type mirrorChange struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Reason string `json:"reason"`
	Size   int64  `json:"size,omitempty"`
}

type mirrorSummary struct {
	Changes int   `json:"changes"`
	Copied  int   `json:"copied"`
	Deleted int   `json:"deleted"`
	Mkdirs  int   `json:"mkdirs"`
	Bytes   int64 `json:"bytes"`
	DryRun  bool  `json:"dry_run"`
}

func summaryFrom(s *mirror.Summary) *mirrorSummary {
	if s == nil {
		return &mirrorSummary{}
	}
	return &mirrorSummary{Changes: len(s.Changes), Copied: s.Copied, Deleted: s.Deleted, Mkdirs: s.Mkdirs, Bytes: s.Bytes, DryRun: s.DryRun}
}
