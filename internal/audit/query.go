package audit

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Pagination bounds for [Logger.Query].
const (
	// DefaultQueryLimit is the page size used when Query.Limit is zero.
	DefaultQueryLimit = 50
	// MaxQueryLimit caps a page size; larger requests are clamped.
	MaxQueryLimit = 200
)

// ErrInvalidQuery reports a malformed query (negative offset or limit,
// unknown class, or an Until before Since).
var ErrInvalidQuery = errors.New("audit: invalid query")

// Query selects redacted records for a paginated audit search. Empty
// fields match every record. Since is inclusive and Until is exclusive.
//
// Host matches a record whose Target is host or whose Detail["host"] is
// host; PlanID matches Detail["plan_id"]. The result never exposes the
// raw store: no chain fields, sequence numbers or file paths are returned,
// and free text passes through the configured redaction hook again.
type Query struct {
	Class         Class
	Since         time.Time
	Until         time.Time
	ClientID      string
	Action        string
	Host          string
	TaskID        string
	SessionID     string
	ApprovalID    string
	PlanID        string
	CorrelationID string
	RequestID     string
	Decision      string
	Result        string
	Offset        int
	Limit         int
}

// QueryPage is one page of [Logger.Query] results. Total counts every
// record matching the query before Offset and Limit are applied.
type QueryPage struct {
	Records []Record
	Total   int
	Offset  int
	Limit   int
}

// Query returns the records matching q in chronological order, redacted and
// paginated. Query reads the audit files internally and returns structured
// copies only; callers cannot select files, formats or raw lines.
func (l *Logger) Query(ctx context.Context, q Query) (QueryPage, error) {
	if q.Class != "" && q.Class != ClassOps && q.Class != ClassSecurity {
		return QueryPage{}, fmt.Errorf("%w: unknown class %q", ErrInvalidQuery, q.Class)
	}
	if q.Offset < 0 || q.Limit < 0 {
		return QueryPage{}, fmt.Errorf("%w: negative offset or limit", ErrInvalidQuery)
	}
	if !q.Since.IsZero() && !q.Until.IsZero() && q.Until.Before(q.Since) {
		return QueryPage{}, fmt.Errorf("%w: until is before since", ErrInvalidQuery)
	}
	limit := q.Limit
	if limit == 0 {
		limit = DefaultQueryLimit
	}
	if limit > MaxQueryLimit {
		limit = MaxQueryLimit
	}

	l.mu.Lock()
	rows, err := l.collect(ctx, Filter{Class: q.Class, Since: q.Since, Until: q.Until, ClientID: q.ClientID, Action: q.Action})
	l.mu.Unlock()
	if err != nil {
		return QueryPage{}, err
	}

	matched := make([]stored, 0, len(rows))
	for _, s := range rows {
		if q.matches(s) {
			matched = append(matched, s)
		}
	}
	page := QueryPage{Records: []Record{}, Total: len(matched), Offset: q.Offset, Limit: limit}
	if q.Offset >= len(matched) {
		return page, nil
	}
	end := q.Offset + limit
	if end > len(matched) {
		end = len(matched)
	}
	for _, s := range matched[q.Offset:end] {
		rec := l.redactStored(s).record()
		page.Records = append(page.Records, rec)
	}
	return page, nil
}

func (q Query) matches(s stored) bool {
	if q.Host != "" && s.Target != q.Host && s.Detail["host"] != q.Host {
		return false
	}
	if q.TaskID != "" && s.TaskID != q.TaskID {
		return false
	}
	if q.SessionID != "" && s.SessionID != q.SessionID {
		return false
	}
	if q.ApprovalID != "" && s.ApprovalID != q.ApprovalID {
		return false
	}
	if q.PlanID != "" && s.Detail["plan_id"] != q.PlanID {
		return false
	}
	if q.CorrelationID != "" && s.CorrelationID != q.CorrelationID {
		return false
	}
	if q.RequestID != "" && s.RequestID != q.RequestID {
		return false
	}
	if q.Decision != "" && s.Decision != q.Decision {
		return false
	}
	if q.Result != "" && s.Result != q.Result {
		return false
	}
	return true
}
