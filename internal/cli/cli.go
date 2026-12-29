// Package cli implements the mssh command line. It is a thin layer over
// the use cases: it parses arguments, prints results to stdout, keeps
// diagnostics on stderr and maps errors onto the documented exit codes.
package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"mssh/internal/errcode"
)

// Version is the semantic version of the mssh binary. It is overridden at
// build time with -ldflags "-X mssh/internal/cli.Version=1.2.3".
var Version = "0.1.0-dev"

// outputFormats are the values accepted by --output (docs/protocol/cli-reference.md).
var outputFormats = map[string]bool{
	"table": true, "text": true, "json": true, "jsonl": true, "yaml": true, "csv": true, "markdown": true, "quiet": true,
}

// globalFlags are the options every command accepts.
type globalFlags struct {
	dataDir string
	output  string
	sets    []string
	lang    string
}

// Execute runs the command line and returns the process exit code. All
// results are written to stdout and all diagnostics to stderr.
func Execute(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	expanded, err := expandShortcut(args)
	if err != nil {
		return exitFor(err, stderr)
	}
	root := NewRoot(stdin, stdout, stderr)
	root.SetArgs(expanded)
	err = root.Execute()
	return exitFor(err, stderr)
}

// exitFor maps an error onto the documented exit code and prints the
// diagnostic. Usage errors from the command parser are INVALID_ARGUMENT;
// every other error must already carry a stable code.
func exitFor(err error, stderr io.Writer) int {
	if err == nil {
		return 0
	}
	var coded *errcode.Error
	if !errors.As(err, &coded) {
		err = errcode.Wrap(errcode.CodeInvalidArgument, strings.TrimSpace(err.Error()), err)
		coded = err.(*errcode.Error)
	}
	_, _ = fmt.Fprintln(stderr, "mssh:", coded.Message)
	return errcode.ExitCode(err)
}

// validateOutput turns an unknown --output value into INVALID_ARGUMENT.
func validateOutput(format string) error {
	if !outputFormats[format] {
		return errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("invalid --output value %q", format))
	}
	return nil
}
