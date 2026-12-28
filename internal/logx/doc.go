// Package logx tails a local log file and turns its bytes into a bounded
// stream of sequenced events, surviving rotation, truncation, transient
// errors and slow consumers.
//
// # State machine
//
// A Follower runs one goroutine that is always in one of these states:
//
//	waiting    the path cannot be opened or read right now; retrying
//	following  a file handle is open and is polled every PollInterval
//	paused     reading is suspended by Pause until Resume; the handle is kept
//	lost       terminal: the retry budget was spent, KindLost was emitted and
//	           the Events channel is closed
//
// Entry. Follow and Resume return immediately and start the goroutine in
// waiting. When the path can be opened the goroutine moves to following and
// emits:
//
//   - KindOpened (Detail "start=head" or "start=tail") for Follow;
//   - KindResumed for Resume when the file's identity matches the checkpoint:
//     reading continues at Checkpoint.Offset;
//   - KindReopened (Detail "identity_changed") for Resume when the path now
//     names a different file, or when the path was missing and has appeared:
//     the file is read from byte 0.
//
// If the path cannot be opened within RetryOpen the goroutine goes to lost
// with KindLost Detail "open_failed".
//
// Polling (following). Each PollInterval the goroutine stats the path and
// acts on the first condition that applies:
//
//   - Stat fails and the path does not exist (rotation in progress or
//     deletion): keep the handle, drain the old file to EOF, wait one
//     interval. The handle is kept so late writes to the renamed file are
//     still delivered.
//   - Stat fails for another reason (failure code "stat_failed") or a read
//     fails ("read_failed"): close the handle and retry with backoff, the
//     interval doubling up to 5s, within the RetryOpen budget.
//   - The file identity differs from the one being read: the old file is
//     drained, a held-back partial line is flushed, and the new file is read
//     from byte 0 after KindRotated (Detail "<old identity>→<new identity>").
//   - The file size is below the read offset: a held-back partial line is
//     flushed, reading restarts at byte 0 after KindTruncated (Offset is the
//     offset the follower was at).
//   - Otherwise the file is read to EOF; every complete line becomes a
//     KindLine. A trailing fragment without a newline is held back until the
//     newline arrives; it is flushed as KindLine with Detail
//     "partial_no_newline" when the file is rotated or truncated, or before
//     KindLost. A line longer than MaxLineBytes is cut to MaxLineBytes bytes
//     and reported with Detail "line_truncated".
//
// Reconnecting (waiting → following). When the path can be opened again
// within RetryOpen the goroutine compares identities:
//
//   - same identity: seek back to the checkpoint offset (the start of the
//     line being assembled, so nothing is duplicated or skipped) and emit
//     KindReopened with the failure code in Detail;
//   - different identity: read from byte 0 and emit KindRotated.
//
// If the budget is exhausted instead, the goroutine flushes any held-back
// partial line, emits KindLost (Detail is the failure code) and goes to
// lost.
//
// Pause and Resume. Pause makes the goroutine stop reading between lines and
// wait. Resume wakes it. Lines appended while paused are read after Resume.
//
// # Sequences, checkpoints and bounded buffering
//
// Every event carries Seq, strictly increasing per follower and never
// reused, continuing from Checkpoint.Seq after Resume. Checkpoint reports
// the path, the identity of the file being read, the offset just after the
// last complete line emitted and the last Seq emitted; it is safe to call
// concurrently with the goroutine.
//
// The follower never blocks on its consumer. Events are queued in a channel
// of capacity Options.Buffer; when it is full the oldest queued event is
// discarded to make room for the newest one, so memory stays bounded. Drops
// are counted in Dropped and reported as KindGap (Detail "dropped=N", N being
// the number of events discarded since the previous KindGap) ahead of the
// next event that fits. A consumer therefore sees a contiguous Seq for the
// events it received and can account for the rest through Dropped and the
// KindGap reports.
//
// # Limits
//
// A file that is truncated and rewritten beyond the read offset between two
// polls cannot be told apart from an append. Multi-line records (for example
// Java stack traces) are not assembled; every line is its own event.
package logx
