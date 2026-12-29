package cli

import (
	"time"

	"github.com/spf13/cobra"

	"mssh/internal/wire"
)

// newAuditQueryCmd queries the daemon's redacted audit view within the
// caller's authorization scope (Q144, Q145, Q150). Unlike `audit export`,
// which is a local human-only tool over the audit directory, this command
// goes through the daemon policy and never exposes the raw store.
func (e *env) newAuditQueryCmd() *cobra.Command {
	var since, until, class, client, action, host, task, session, approval, plan, correlation, request, decision, result string
	var offset, limit int
	c := &cobra.Command{
		Use:   "query",
		Short: "Query redacted audit records within your authorization scope",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			req := wire.AuditQueryRequest{
				Class: class, Client: client, Action: action, Host: host,
				TaskID: task, SessionID: session, ApprovalID: approval, PlanID: plan,
				CorrelationID: correlation, RequestID: request, Decision: decision, Result: result,
				Offset: offset, Limit: limit,
			}
			if since != "" {
				t, err := parseTime(since)
				if err != nil {
					return err
				}
				req.Since = t.Format(time.RFC3339Nano)
			}
			if until != "" {
				t, err := parseTime(until)
				if err != nil {
					return err
				}
				req.Until = t.Format(time.RFC3339Nano)
			}
			var out *wire.AuditQueryResult
			if err := e.withBackend(func(b wire.Backend) error {
				var err error
				out, err = b.AuditQuery(cmd.Context(), req)
				return err
			}); err != nil {
				return err
			}
			if isTextOutput(e.g.output) {
				return e.render(out.Records, "time", "class", "action", "client_id", "target", "decision", "result", "task_id", "approval_id")
			}
			return e.render(out)
		},
	}
	fs := c.Flags()
	fs.StringVar(&since, "since", "", "records at or after this time (RFC 3339 or relative duration)")
	fs.StringVar(&until, "until", "", "records before this time (RFC 3339 or relative duration)")
	fs.StringVar(&class, "class", "", "class: ops or security")
	fs.StringVar(&client, "client", "", "actor client id")
	fs.StringVar(&action, "action", "", "audit action code")
	fs.StringVar(&host, "host", "", "host matched against target or detail host")
	fs.StringVar(&task, "task", "", "task id")
	fs.StringVar(&session, "session", "", "session id")
	fs.StringVar(&approval, "approval", "", "approval id")
	fs.StringVar(&plan, "plan", "", "change plan id")
	fs.StringVar(&correlation, "correlation", "", "correlation id")
	fs.StringVar(&request, "request", "", "request id")
	fs.StringVar(&decision, "decision", "", "decision: allow, ask or deny")
	fs.StringVar(&result, "result", "", "result: ok, error or denied")
	fs.IntVar(&offset, "offset", 0, "number of matching records to skip")
	fs.IntVar(&limit, "limit", 0, "page size (default 50, maximum 200)")
	return c
}
