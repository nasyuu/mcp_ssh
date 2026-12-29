// Package rsync drives the rsync binary for incremental transfers. It runs on
// machines where both endpoints of a synchronisation are reachable locally: a
// local-to-local pair, or two paths on the same authorised SSH target. Every
// other combination stays on the relayed SFTP/exec channels.
package rsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"sort"
	"strconv"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/mirror"
)

// ErrToolMissing reports that the rsync binary could not be started.
var ErrToolMissing = errors.New("rsync: binary not found")

// Runner executes rsync with an argv slice and no shell. stdin may be nil.
type Runner interface {
	Run(ctx context.Context, argv []string, stdin io.Reader) (stdout, stderr []byte, exit int, err error)
}

// LocalRunner runs the rsync binary available to this process.
type LocalRunner struct {
	// Path overrides the binary name; empty uses "rsync" from PATH.
	Path string
}

// Run executes rsync once. A non-zero exit is reported through exit with a nil
// error; a missing binary returns an error wrapping ErrToolMissing.
func (l *LocalRunner) Run(ctx context.Context, argv []string, stdin io.Reader) ([]byte, []byte, int, error) {
	bin := l.Path
	if bin == "" {
		bin = "rsync"
	}
	cmd := exec.CommandContext(ctx, bin, argv...)
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var out, errBuf bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	err := cmd.Run()
	if err != nil {
		if ctx.Err() != nil {
			return out.Bytes(), errBuf.Bytes(), -1, ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return out.Bytes(), errBuf.Bytes(), -1, fmt.Errorf("%w: %v", ErrToolMissing, err)
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return out.Bytes(), errBuf.Bytes(), exitErr.ExitCode(), nil
		}
		return out.Bytes(), errBuf.Bytes(), -1, err
	}
	return out.Bytes(), errBuf.Bytes(), 0, nil
}

// Plan is a comparison result that can be re-validated before execution.
type Plan struct {
	Source      string          `json:"source"`
	Destination string          `json:"destination"`
	Changes     []mirror.Change `json:"changes"`
	Options     mirror.Options  `json:"options"`
}

// Compare lists the changes rsync would make, without writing anything.
func Compare(ctx context.Context, runner Runner, src, dst string, opt mirror.Options) ([]mirror.Change, error) {
	return compare(ctx, runner, src, dst, opt, true)
}

func compare(ctx context.Context, runner Runner, src, dst string, opt mirror.Options, dryRun bool) ([]mirror.Change, error) {
	srcPath, dstPath, err := Prepare(src, dst, opt)
	if err != nil {
		return nil, err
	}
	stdout, err := run(ctx, runner, srcPath, dstPath, opt, dryRun)
	if err != nil {
		return nil, err
	}
	changes := parseOutput(stdout)
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].Kind < changes[j].Kind
	})
	return changes, nil
}

// Preview returns a plan without writing anything.
func Preview(ctx context.Context, runner Runner, src, dst string, opt mirror.Options) (Plan, error) {
	changes, err := Compare(ctx, runner, src, dst, opt)
	if err != nil {
		return Plan{}, err
	}
	return Plan{Source: src, Destination: dst, Changes: changes, Options: opt}, nil
}

// Apply compares the trees and, when they differ, runs the transfer once. No
// transfer runs when the trees already match or when opt.DryRun is set.
func Apply(ctx context.Context, runner Runner, src, dst string, opt mirror.Options) (mirror.Summary, error) {
	changes, err := compare(ctx, runner, src, dst, opt, true)
	if err != nil {
		return mirror.Summary{}, err
	}
	return applyChanges(ctx, runner, src, dst, opt, changes)
}

// Execute re-validates a previewed plan and refuses with mirror.ErrStalePlan
// when the trees changed since the plan was produced.
func Execute(ctx context.Context, runner Runner, plan Plan, src, dst string) (mirror.Summary, error) {
	current, err := compare(ctx, runner, src, dst, plan.Options, true)
	if err != nil {
		return mirror.Summary{}, err
	}
	if !sameChanges(plan.Changes, current) {
		return mirror.Summary{}, mirror.ErrStalePlan
	}
	opt := plan.Options
	opt.DryRun = false
	return applyChanges(ctx, runner, src, dst, opt, current)
}

func applyChanges(ctx context.Context, runner Runner, src, dst string, opt mirror.Options, changes []mirror.Change) (mirror.Summary, error) {
	sum := mirror.Summary{Changes: changes, DryRun: opt.DryRun}
	if opt.DryRun || len(changes) == 0 {
		return sum, nil
	}
	for _, ch := range changes {
		switch ch.Kind {
		case mirror.KindAdd, mirror.KindUpdate:
			sum.Copied++
			sum.Bytes += ch.Size
		case mirror.KindMkdir:
			sum.Mkdirs++
		case mirror.KindDelete:
			sum.Deleted++
		}
	}
	srcPath, dstPath, err := Prepare(src, dst, opt)
	if err != nil {
		return mirror.Summary{}, err
	}
	if _, err := run(ctx, runner, srcPath, dstPath, opt, false); err != nil {
		return mirror.Summary{}, err
	}
	return sum, nil
}

func sameChanges(a, b []mirror.Change) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// ValidateOptions rejects options the rsync channel cannot honour instead of
// silently degrading. Callers use it before authorisation and dialling.
func ValidateOptions(opt mirror.Options) error {
	if opt.MaxBytes > 0 {
		return capability("rsync does not enforce a per-file byte limit; use the relayed channels for max_bytes")
	}
	switch opt.Symlinks {
	case "", "skip", "follow":
	case "reject":
		return capability("rsync does not offer a reject-symlinks mode; use the relayed channels for symlinks=reject")
	default:
		return invalid("unsupported symlinks policy %q", opt.Symlinks)
	}
	for _, pattern := range opt.Include {
		if strings.ContainsAny(pattern, "\x00\r\n") {
			return invalid("include pattern contains a line break or NUL")
		}
	}
	for _, pattern := range opt.Exclude {
		if strings.ContainsAny(pattern, "\x00\r\n") {
			return invalid("exclude pattern contains a line break or NUL")
		}
	}
	return nil
}

// Prepare validates options and path boundaries and returns the rsync operands
// with trailing slashes so the trees themselves are synchronised.
func Prepare(src, dst string, opt mirror.Options) (string, string, error) {
	if err := ValidateOptions(opt); err != nil {
		return "", "", err
	}
	srcPath, err := cleanAbsolute(src, "source")
	if err != nil {
		return "", "", err
	}
	dstPath, err := cleanAbsolute(dst, "destination")
	if err != nil {
		return "", "", err
	}
	return srcPath + "/", dstPath + "/", nil
}

func cleanAbsolute(p, label string) (string, error) {
	if strings.ContainsAny(p, "\x00\r\n") {
		return "", invalid("%s path contains a line break or NUL", label)
	}
	if !strings.HasPrefix(p, "/") {
		return "", invalid("%s path must be absolute", label)
	}
	for _, segment := range strings.Split(p, "/") {
		if segment == ".." {
			return "", invalid("%s path must not contain a parent segment", label)
		}
	}
	cleaned := path.Clean(p)
	if cleaned == "/" {
		return "", nil
	}
	// A trailing slash is added by the caller; keep "/" root as "" + "/".
	return cleaned, nil
}

func args(src, dst string, opt mirror.Options, dryRun bool) []string {
	argv := make([]string, 0, 16)
	if opt.Recursive {
		argv = append(argv, "-r")
	} else {
		argv = append(argv, "--dirs")
	}
	if opt.PreserveTime {
		argv = append(argv, "-t")
	}
	if opt.PreserveMode {
		argv = append(argv, "-p")
	}
	if opt.Symlinks == "follow" {
		argv = append(argv, "-L")
	}
	for _, pattern := range opt.Exclude {
		argv = append(argv, "--exclude="+pattern)
	}
	for _, pattern := range opt.Include {
		argv = append(argv, "--include="+pattern)
	}
	if len(opt.Include) > 0 {
		// Keep parent directories reachable when the include list is set.
		argv = append(argv, "--include=*/", "--exclude=*")
	}
	if opt.Delete {
		argv = append(argv, "--delete")
	}
	if dryRun {
		argv = append(argv, "-n")
	}
	argv = append(argv, "--out-format=%i %l %n", "--", src, dst)
	return argv
}

func run(ctx context.Context, runner Runner, src, dst string, opt mirror.Options, dryRun bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	stdout, stderr, exit, err := runner.Run(ctx, args(src, dst, opt, dryRun), nil)
	if err != nil {
		if errors.Is(err, ErrToolMissing) {
			return nil, errcode.Wrap(errcode.CodeCapabilityUnavailable, "rsync is not available on the target", err)
		}
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, errcode.Wrap(errcode.CodeUnavailable, fmt.Sprintf("rsync could not be started: %v", err), err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if exit != 0 {
		detail := strings.TrimSpace(string(stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(stdout))
		}
		if len(detail) > 300 {
			detail = detail[:300]
		}
		msg := fmt.Sprintf("rsync exited with status %d", exit)
		if detail != "" {
			msg += ": " + detail
		}
		return nil, errcode.Wrap(errcode.CodeUnavailable, msg, fmt.Errorf("rsync exited with status %d", exit))
	}
	return stdout, nil
}

// parseOutput converts rsync --out-format='%i %l %n' lines into changes.
func parseOutput(stdout []byte) []mirror.Change {
	changes := make([]mirror.Change, 0)
	seen := make(map[string]int)
	text := strings.ReplaceAll(string(stdout), "\r\n", "\n")
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if rest, ok := strings.CutPrefix(strings.TrimLeft(line, " "), "*deleting"); ok {
			name := strings.TrimSpace(rest)
			dir := strings.HasSuffix(name, "/")
			name = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(name), "./"), "/")
			if name == "" || name == "." {
				continue
			}
			ch := mirror.Change{Path: name, Kind: mirror.KindDelete}
			if dir {
				ch.Reason = "directory"
			}
			changes = addChange(changes, seen, ch)
			continue
		}
		item, rest := splitField(strings.TrimLeft(line, " "))
		if !validItemize(item) {
			continue
		}
		sizeText, name := splitField(rest)
		size, err := strconv.ParseInt(sizeText, 10, 64)
		if err != nil {
			continue
		}
		name = strings.TrimSpace(name)
		pathName := strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
		if pathName == "" || pathName == "." {
			continue
		}
		var ch mirror.Change
		switch {
		case strings.HasPrefix(item, "cd"):
			ch = mirror.Change{Path: pathName, Kind: mirror.KindMkdir}
		case strings.HasPrefix(item, ">f"), strings.HasPrefix(item, "<f"),
			strings.HasPrefix(item, "cf"), strings.HasPrefix(item, ".f"),
			strings.HasPrefix(item, "h"):
			kind := mirror.KindUpdate
			if strings.Contains(item[2:], "+") {
				kind = mirror.KindAdd
			}
			ch = mirror.Change{Path: pathName, Kind: kind, Size: size}
		default:
			continue
		}
		changes = addChange(changes, seen, ch)
	}
	return changes
}

func addChange(changes []mirror.Change, seen map[string]int, ch mirror.Change) []mirror.Change {
	if i, ok := seen[ch.Path]; ok {
		changes[i] = ch
		return changes
	}
	seen[ch.Path] = len(changes)
	return append(changes, ch)
}

// splitField splits off the first space-delimited field and returns the rest.
func splitField(s string) (string, string) {
	s = strings.TrimLeft(s, " ")
	i := strings.IndexByte(s, ' ')
	if i < 0 {
		return s, ""
	}
	return s[:i], strings.TrimLeft(s[i+1:], " ")
}

func validItemize(item string) bool {
	if len(item) < 2 {
		return false
	}
	switch item[0] {
	case '<', '>', 'c', 'h', '.', '*':
	default:
		return false
	}
	switch item[1] {
	case 'f', 'd', 'L', 'D', 'S', 'h':
		return true
	}
	return false
}

func capability(msg string) error {
	return errcode.Wrap(errcode.CodeCapabilityUnavailable, msg, nil)
}

func invalid(format string, args ...any) error {
	return errcode.Wrap(errcode.CodeInvalidArgument, fmt.Sprintf(format, args...), nil)
}
