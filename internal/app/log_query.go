package app

import (
	"context"
	"strings"

	"mssh/internal/errcode"
	"mssh/internal/logsource"
	"mssh/internal/redact"
)

// querySourcesPage runs the bounded paged query engine over remote sources.
// Readers reuse remoteOpener so rotated files and compressed archives stay
// bounded and command sources keep their existing execution limits.
func (d *Diagnostics) querySourcesPage(ctx context.Context, runner *execRunner, sources []logsource.Source, filter logsource.Filter, opts logsource.QueryOptions) (logsource.QueryResult, []string, error) {
	names := make([]string, 0, len(sources))
	for _, src := range sources {
		names = append(names, src.Name)
	}
	filter.Now = d.a.now()
	res, err := logsource.QueryLogs(ctx, remoteOpener{runner: runner}, sources, filter, opts)
	if err != nil {
		return logsource.QueryResult{}, names, classifyQueryError(ctx, err)
	}
	redactQueryEvents(d.a.redact, res.Events)
	return res, names, nil
}

func classifyQueryError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return errcode.Wrap(errcode.CodeCommandTimeout, "log query cancelled or timed out", ctxErr)
	}
	msg := err.Error()
	for _, marker := range []string{"invalid log query", "invalid log filter", "cannot be combined", "exceeds", "negative"} {
		if strings.Contains(msg, marker) {
			return errcode.Wrap(errcode.CodeInvalidArgument, "invalid log query", err)
		}
	}
	return errcode.Wrap(errcode.CodeConnectionFailed, "query log sources", err)
}

// redactQueryEvents removes credentials from every textual field before the
// result leaves the daemon. Structured fields are traversed recursively.
func redactQueryEvents(r *redact.Redactor, events []logsource.Event) {
	if r == nil {
		return
	}
	for i := range events {
		ev := &events[i]
		ev.Raw = r.Text(ev.Raw)
		ev.Message = r.Text(ev.Message)
		ev.File = r.Text(ev.File)
		ev.Fields = redactQueryFields(r, ev.Fields)
		for j := range ev.Lines {
			line := &ev.Lines[j]
			line.Raw = r.Text(line.Raw)
			line.Message = r.Text(line.Message)
			line.File = r.Text(line.File)
			line.Fields = redactQueryFields(r, line.Fields)
		}
	}
}

func redactQueryValue(r *redact.Redactor, v any) any {
	switch x := v.(type) {
	case string:
		return r.Text(x)
	case map[string]any:
		return redactQueryFields(r, x)
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = redactQueryValue(r, val)
		}
		return out
	case []string:
		out := make([]string, len(x))
		for i, val := range x {
			out[i] = r.Text(val)
		}
		return out
	default:
		return v
	}
}

func redactQueryFields(r *redact.Redactor, fields map[string]any) map[string]any {
	if fields == nil {
		return nil
	}
	out := make(map[string]any, len(fields))
	for k, val := range fields {
		if sensitiveQueryField(k) {
			if s, ok := val.(string); ok && s == "" {
				out[k] = s
				continue
			}
			out[k] = redact.DefaultPlaceholder
			continue
		}
		out[k] = redactQueryValue(r, val)
	}
	return out
}

func sensitiveQueryField(name string) bool {
	n := strings.ToLower(name)
	for _, marker := range []string{"password", "passwd", "secret", "token", "api_key", "apikey", "authorization", "cookie", "credential", "private_key"} {
		if strings.Contains(n, marker) {
			return true
		}
	}
	return false
}
