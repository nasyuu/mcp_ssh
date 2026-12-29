package logwatch

import (
	"bytes"
	"context"
	"fmt"
	"time"

	"mssh/internal/logsource"
)

type archiveRangeSource interface {
	logsource.Stater
	logsource.ArchiveRangeReader
}

// pollArchiveLocked follows a compressed archive incrementally. Offsets and
// line numbers are decompressed byte/line positions; each poll reads at most
// one window through the bounded archive range API. A truncated, rewritten
// or rotated archive is detected by its head hash or file identity and a new
// stream starts explicitly, never silently skipping bytes.
func (w *Watcher) pollArchiveLocked(ctx context.Context, r archiveRangeSource, src logsource.Source, st logsource.FileStat, pos *Position, now time.Time, pending map[string]bool) error {
	key := sourceKey(src)
	read := func(off int64, size int) ([]byte, error) {
		if size <= 0 {
			return nil, nil
		}
		b, err := r.ReadArchiveRange(ctx, src, off, size)
		if err != nil {
			return nil, err
		}
		if len(b) > size {
			return nil, fmt.Errorf("logwatch: archive range exceeded requested size")
		}
		return b, nil
	}
	head, err := read(0, 512)
	if err != nil {
		return err
	}
	if pos != nil && pos.Offset > 0 && pos.HeadHash != "" && hashPrefix(head, pos.Offset) != pos.HeadHash {
		w.addGapLocked(Gap{Source: key, Kind: GapTruncation, Detail: "archive content was rewritten (head changed); restarting at offset 0", At: now, FromSeq: w.seq + 1, ToSeq: w.seq})
		pos = nil
	}
	var off int64
	var lines int
	opts := src.ParseOptions()
	if pos != nil {
		off, lines = pos.Offset, pos.Lines
		if (opts.Format == "" || opts.Format == "auto") && pos.Format != "" {
			opts.Format = pos.Format
		}
	}
	committed := lines
	if pos != nil && pos.OverlapBytes > 0 && pos.OverlapBytes <= windowBytes/2 &&
		int64(pos.OverlapBytes) <= off && pos.OverlapLines > 0 && pos.OverlapLines <= min(lines, windowLines/2) {
		off -= int64(pos.OverlapBytes)
		lines -= pos.OverlapLines
	}
	data, err := read(off, windowBytes)
	if err != nil {
		return err
	}
	if pos != nil && pos.Offset > 0 && len(data) < int(pos.Offset-off) {
		// The compressed size cannot be compared with a decompressed offset.
		// If the read cannot reach the saved offset, the archive shrank below
		// the checkpoint and must restart explicitly.
		w.addGapLocked(Gap{Source: key, Kind: GapTruncation, Detail: fmt.Sprintf("archive shrank below saved offset %d; restarting at offset 0", pos.Offset), At: now, FromSeq: w.seq + 1, ToSeq: w.seq})
		return w.pollArchiveLocked(ctx, r, src, st, nil, now, pending)
	}
	if pos != nil && pos.Offset > 0 && pos.OverlapBytes == 0 && len(data) == 0 {
		// Format without overlap: confirm the last consumed byte still
		// exists before treating an empty read as an idle poll.
		last, lerr := read(pos.Offset-1, 1)
		if lerr != nil {
			return lerr
		}
		if len(last) != 1 {
			w.addGapLocked(Gap{Source: key, Kind: GapTruncation, Detail: fmt.Sprintf("archive shrank below saved offset %d; restarting at offset 0", pos.Offset), At: now, FromSeq: w.seq + 1, ToSeq: w.seq})
			return w.pollArchiveLocked(ctx, r, src, st, nil, now, pending)
		}
	}
	end, count := lineEnd(data, windowLines)
	// A full window may not be the end of the archive even if it ends on a
	// line boundary; require one more read to observe a clean short read.
	more := len(data) == windowBytes || bytes.IndexByte(data[end:], '\n') >= 0
	if more && count == 0 {
		return fmt.Errorf("logwatch: line exceeds read window of %d bytes", windowBytes)
	}
	opts.FirstLine = lines + 1
	events, err := logsource.Parse(bytes.NewReader(data[:end]), opts)
	if err != nil {
		return err
	}
	if more && len(events) > 0 {
		last := events[len(events)-1]
		if last.StartLine > opts.FirstLine && last.StartLine > committed+1 {
			end, count = lineEnd(data, last.StartLine-opts.FirstLine)
			events = events[:len(events)-1]
		}
	}
	if lines+count < committed || more && lines+count == committed {
		return fmt.Errorf("logwatch: cannot advance across incomplete record")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > 0 {
		after, serr := r.Stat(ctx, src)
		if serr != nil {
			return serr
		}
		if after.Dev != st.Dev || after.Ino != st.Ino {
			return fmt.Errorf("logwatch: archive changed during range read")
		}
	}
	w.reconnectedLocked(key, now)
	var emitted uint64
	var lastID string
	for _, ev := range events {
		if ev.StartLine > committed && w.deliverLocked(src, ev, now, false) {
			emitted++
			lastID = ev.ID
		}
	}
	p := w.updatedPosition(pos, key, src, st, now, off+int64(end), lines+count, emitted, lastID, nil)
	p.HeadHash = hashPrefix(head, p.Offset)
	if len(events) > 0 {
		p.Format = events[0].Format
		if p.Format == logsource.FormatText || p.Format == logsource.FormatPython {
			last := events[len(events)-1]
			start, _ := lineEnd(data, last.StartLine-opts.FirstLine)
			p.OverlapBytes = end - start
			p.OverlapLines = lines + count - last.StartLine + 1
		}
	}
	w.positions[key] = p
	if more {
		pending[key] = true
	}
	return nil
}
