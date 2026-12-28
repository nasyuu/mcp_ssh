// Package audit keeps an append-only, hash-chained audit trail of operations,
// approvals and security changes, and exports it as JSON, CSV or Markdown.
//
// # Layout
//
// Every record belongs to a retention class: "ops" (operations and approvals,
// 90 days by default) or "security" (trust, credentials, clients, policy and
// high-privilege rule changes, 180 days by default). Each class has its own
// files and its own hash chain under Options.Dir, which is created with mode
// 0o700; record files are created with mode 0o600:
//
//	<dir>/<class>-<YYYYMMDD>-<seq>.jsonl
//
// The file number seq increases per class. The file with the highest number
// is the active file. Rotation (Options.MaxSizeBytes or Logger.Rotate) starts
// the next number with the date of the rotation. Expired rotated files are
// deleted when the store is opened and after every rotation; the active file
// is never deleted.
//
// # Record format
//
// Each line of a file is one record:
//
//	{"seq":n,"prev":"<hex>","hash":"<hex>",<record fields with sorted keys>}
//
// hash = sha256(prev || seq || canonical), where prev is the hex hash of the
// previous record of the class ("" for the first record), seq is its decimal
// number and canonical is the JSON encoding of the record fields with keys
// sorted at every level and "detail" keys sorted. The fields are time, class,
// actor{client_id,client_kind,os_user,uid}, action, target, remote_user,
// decision, reason, result, risk, approval_id, correlation_id, request_id,
// session_id, task_id, duration_ms and detail. Record numbers start at 1 and
// continue across rotations; the first record of a new file carries the hash
// of the previous record as prev.
//
// # Integrity
//
// [Logger.Verify] re-reads the files of a class in order and recomputes every
// hash; Open does the same before accepting a directory when
// Options.VerifyOnOpen is set. A modified, deleted, forged or unparsable line
// yields a [TamperError] wrapping [ErrTampered]. Retention removes whole files from the start of a chain, so
// Verify cannot tell a pruned first file from a deleted one; it checks that
// consecutive surviving records are numbered without gaps and requires an
// empty prev only for record 1. A crash can leave a partial last line; Open
// isolates it with a newline and continues the chain from the last complete
// record, while Verify keeps reporting that line as tampering. Records are
// not fsynced, so a host crash may lose the last records.
//
// # Redaction
//
// Records pass through Options.Redact before anything is written or exported.
// The hook receives the free-text fields (target, reason, remote_user,
// actor.os_user and every detail key and value); codes (class, action,
// decision, result, risk, actor.client_kind) and identifiers (client, request,
// session, task, approval and correlation ids) are stored verbatim.
//
// # Degraded mode
//
// A failed write, or free space below [Options.MinFreeBytes], degrades the
// store: [Logger.Log] returns an error wrapping [ErrDegraded] without
// advancing the chain, [Logger.Health] reports the state, and the logger
// retries on every call and recovers by itself once a write succeeds.
// Callers must treat high-risk operations as blocked while the store is
// degraded. Only one Logger may write to a directory at a time.
package audit

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Class separates retention classes. The retention of each class is set by
// the caller through [Options]; the defaults follow the data storage rules.
type Class string

const (
	// ClassOps holds operations and approvals (90 days by default).
	ClassOps Class = "ops"
	// ClassSecurity holds security changes: trust, credentials, clients,
	// policy and high-privilege rules (180 days by default).
	ClassSecurity Class = "security"
)

// DefaultMaxSizeBytes is the default size at which the active file rotates.
const DefaultMaxSizeBytes int64 = 16 << 20

// DefaultMinFreeBytes is the default free space below which the store degrades.
const DefaultMinFreeBytes int64 = 64 << 20

// Default retention of each class.
const (
	DefaultOpsRetention      = 90 * 24 * time.Hour
	DefaultSecurityRetention = 180 * 24 * time.Hour
)

const (
	dirPerm  = 0o700
	filePerm = 0o600
)

// Actor identifies who performed an action.
type Actor struct {
	ClientID   string `json:"client_id"`   // registered client id (may be empty for a local human CLI)
	ClientKind string `json:"client_kind"` // e.g. "cli", "mcp", "tui", "daemon"
	OSUser     string `json:"os_user"`     // local OS account name
	UID        int    `json:"uid"`
}

// Record is one audit event. Free-text fields are redacted before storage.
type Record struct {
	Time          time.Time // zero => now
	Class         Class     // "" => ClassOps
	Actor         Actor
	Action        string // stable English code, e.g. "client.register", "approval.decide", "task.exec", "policy.deny"
	Target        string // host/session/file target (free text, redacted)
	RemoteUser    string // remote identity if any (free text, redacted)
	Decision      string // "allow" | "ask" | "deny" | "" (not a decision record)
	Reason        string // free text, redacted
	Result        string // "ok" | "error" | "denied" | ""
	Risk          string // "low" | "medium" | "high" | ""
	ApprovalID    string
	CorrelationID string
	RequestID     string
	SessionID     string
	TaskID        string
	DurationMS    int64
	Detail        map[string]string // keys and values redacted; written sorted
}

// Format selects the export layout: JSON lines, CSV or Markdown.
type Format string

// The export formats accepted by [Logger.Export].
const (
	FormatJSON     Format = "json"
	FormatCSV      Format = "csv"
	FormatMarkdown Format = "markdown"
)

// Filter selects the records exported by [Logger.Export].
type Filter struct {
	Class    Class     // "" => every class
	Since    time.Time // records at or after this time
	Until    time.Time // records before this time
	ClientID string    // exact Actor.ClientID
	Action   string    // exact Action
	Limit    int       // 0 => no limit
}

// Options configures [Open].
type Options struct {
	Dir          string                  // directory for the files (created 0o700)
	MaxSizeBytes int64                   // rotate when the active file exceeds this; default 16<<20
	MaxAge       time.Duration           // delete rotated files older than this; default 90 days (ops) / 180 days (security)
	Retention    map[Class]time.Duration // per-class override of MaxAge
	Redact       func(string) string     // required; records are never written unredacted
	Now          func() time.Time        // clock for record times and file dates; default time.Now
	MinFreeBytes int64                   // below this free space the logger becomes degraded; default 64<<20
	Logger       *slog.Logger            // diagnostic logger; default slog.Default()
	VerifyOnOpen bool                    // verify the whole chain of existing files when opening; set it explicitly, the zero value skips verification
}

// Health is a snapshot of the store state reported by [Logger.Health].
type Health struct {
	Healthy             bool      // the last write succeeded and free space is sufficient
	LastError           string    // most recent failure message (kept after recovery)
	LastWriteAt         time.Time // time of the last successful write
	ConsecutiveFailures int       // failed writes since the last success
	FreeBytes           int64     // free space on the audit filesystem; negative when unknown
	DegradedSince       time.Time // start of the current degraded period; zero when healthy
}

// Errors reported by the package. Errors returned by Log and Open wrap one of
// these sentinels; use [errors.Is].
var (
	ErrNoRedaction   = errors.New("audit: redaction hook is required")
	ErrDegraded      = errors.New("audit: audit store is degraded")
	ErrTampered      = errors.New("audit: integrity verification failed")
	ErrClosed        = errors.New("audit: logger is closed")
	ErrInvalidRecord = errors.New("audit: invalid audit record")
	ErrInvalidFormat = errors.New("audit: invalid export format")
)

// TamperError describes the record that failed verification. File is the
// base name of the record file inside Options.Dir.
type TamperError struct {
	Seq    int64  // record number, 0 when the line could not be parsed
	File   string // base name of the file holding the record
	Line   int    // 1-based line number
	Reason string // what was wrong
}

func (e *TamperError) Error() string {
	return fmt.Sprintf("audit: integrity verification failed: %s line %d record %d: %s", e.File, e.Line, e.Seq, e.Reason)
}

// Unwrap returns [ErrTampered].
func (e *TamperError) Unwrap() error { return ErrTampered }

// normalize returns the class of a record and validates the record.
func (r Record) normalize() (Record, error) {
	class := r.Class
	if class == "" {
		class = ClassOps
	}
	switch class {
	case ClassOps, ClassSecurity:
	default:
		return Record{}, fmt.Errorf("%w: unknown class %q", ErrInvalidRecord, string(r.Class))
	}
	if strings.TrimSpace(r.Action) == "" {
		return Record{}, fmt.Errorf("%w: action is empty", ErrInvalidRecord)
	}
	r.Class = class
	return r, nil
}

// maxAge returns the retention of a class for the options.
func (o Options) maxAge(class Class) time.Duration {
	if d, ok := o.Retention[class]; ok && d > 0 {
		return d
	}
	if o.MaxAge > 0 {
		return o.MaxAge
	}
	if class == ClassSecurity {
		return DefaultSecurityRetention
	}
	return DefaultOpsRetention
}
