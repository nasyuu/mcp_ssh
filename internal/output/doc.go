// Package output provides bounded, cursor-addressable storage for command
// output and shell history.
//
// Two stores share one view model. A [Buffer] keeps the most recent bytes in
// memory for live output and task results; a [Spool] appends the same bytes
// to disk with rotation and retention for persistent shell history. Both
// implement [Viewer], so a caller can page a session's output with cursors
// (Q49: tail or follow without ever inventing progress) and can request
// head, tail, head_tail, range, filter, full, reference and since views that
// are all bounded by [ViewSpec.MaxBytes] (Q56).
//
// # Redaction at rest
//
// When a [Redactor] is configured, bytes are redacted before they are
// stored, so a Buffer's memory and a Spool's files never hold a matched
// secret and history stays searchable and exportable (Q35). Redaction rules
// match whole lines, so complete lines are redacted as a whole. A partial
// line is stored redacted on its own and also kept, unredacted, in memory
// (up to 4 KiB); the next Append replaces the stored copy with the redacted
// complete line, so a secret split across two Append calls is still matched.
// A partial line longer than 4 KiB, or one still pending when a Spool is
// closed, stays as stored. The returned view bytes are therefore already
// redacted; ViewSpec.Redact applies an optional second pass for data stored
// under older rules.
//
// # Cursors
//
// A [Cursor] names a byte position as a block sequence plus an offset.
// Buffers rotate blocks out of their ring and Spools delete rotated files,
// so a cursor is valid until its block is dropped. A since view whose cursor
// is no longer addressable reports [View.Dropped] and starts at the oldest
// retained data rather than failing, which is what a live follower needs.
//
// # Summaries
//
// [Summarize] derives a small, model-free digest of recent activity (Q36):
// the last lines with ANSI escapes removed and long identical runs
// collapsed.
package output
