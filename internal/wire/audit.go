package wire

import "time"

// AuditQueryRequest asks for a page of redacted audit records. Since and
// Until are RFC 3339 timestamps; Since is inclusive and Until exclusive.
// Client filters by the actor's registered client id. The daemon applies
// the caller's authorization scope on top of these filters.
type AuditQueryRequest struct {
	Since         string `json:"since,omitempty"`
	Until         string `json:"until,omitempty"`
	Class         string `json:"class,omitempty"`
	Client        string `json:"client,omitempty"`
	Action        string `json:"action,omitempty"`
	Host          string `json:"host,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	SessionID     string `json:"session_id,omitempty"`
	ApprovalID    string `json:"approval_id,omitempty"`
	PlanID        string `json:"plan_id,omitempty"`
	CorrelationID string `json:"correlation_id,omitempty"`
	RequestID     string `json:"request_id,omitempty"`
	Decision      string `json:"decision,omitempty"`
	Result        string `json:"result,omitempty"`
	Offset        int    `json:"offset,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// AuditRecord is the redacted, client-visible view of one audit record.
// It deliberately has no sequence, hash, previous-hash or file fields:
// the raw audit store is never exposed through the query API.
type AuditRecord struct {
	Time          time.Time         `json:"time"`
	Class         string            `json:"class"`
	ClientID      string            `json:"client_id,omitempty"`
	ClientKind    string            `json:"client_kind,omitempty"`
	OSUser        string            `json:"os_user,omitempty"`
	Action        string            `json:"action"`
	Target        string            `json:"target,omitempty"`
	RemoteUser    string            `json:"remote_user,omitempty"`
	Decision      string            `json:"decision,omitempty"`
	Reason        string            `json:"reason,omitempty"`
	Result        string            `json:"result,omitempty"`
	Risk          string            `json:"risk,omitempty"`
	ApprovalID    string            `json:"approval_id,omitempty"`
	CorrelationID string            `json:"correlation_id,omitempty"`
	RequestID     string            `json:"request_id,omitempty"`
	SessionID     string            `json:"session_id,omitempty"`
	TaskID        string            `json:"task_id,omitempty"`
	DurationMS    int64             `json:"duration_ms,omitempty"`
	Detail        map[string]string `json:"detail,omitempty"`
}

// AuditQueryResult is one page of audit records. Total counts all records
// matching the request within the caller's authorized scope.
type AuditQueryResult struct {
	Records []AuditRecord `json:"records"`
	Total   int           `json:"total"`
	Offset  int           `json:"offset"`
	Limit   int           `json:"limit"`
}
