package logwatch

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"time"

	"mssh/internal/logsource"
)

const (
	windowBytes = 4 << 20
	windowLines = 16384
)

type rangeSource interface {
	logsource.Stater
	ReadRange(context.Context, logsource.Source, int64, int) ([]byte, error)
}

// lineEnd returns the byte offset after at most n complete lines.
func lineEnd(data []byte, n int) (end, lines int) {
	for lines < n {
		i := bytes.IndexByte(data[end:], '\n')
		if i < 0 {
			break
		}
		end += i + 1
		lines++
	}
	return
}

// pollWindowLocked commits only whole events. The last event of a non-final
// window is parsed again with its continuation lines in the next window.
func (w *Watcher) pollWindowLocked(ctx context.Context, r rangeSource, src logsource.Source, st logsource.FileStat, pos *Position, now time.Time, pending map[string]bool) error {
	key := sourceKey(src)
	if st.Size < 0 || pos != nil && (pos.Offset < 0 || pos.Lines < 0) {
		return fmt.Errorf("invalid file position")
	}
	read := func(off int64, size int) ([]byte, error) {
		if size == 0 {
			return nil, nil
		}
		b, err := r.ReadRange(ctx, src, off, size)
		if err == nil && len(b) != size {
			err = io.ErrUnexpectedEOF
		}
		return b, err
	}
	head, err := read(0, int(min(512, st.Size)))
	if err != nil {
		return err
	}
	if pos != nil && (pos.Offset > st.Size || pos.HeadHash != "" && pos.Offset > 0 && hashPrefix(head, pos.Offset) != pos.HeadHash) {
		w.addGapLocked(Gap{Source: key, Kind: GapTruncation, Detail: "file shrank or prefix changed", At: now, FromSeq: w.seq + 1, ToSeq: w.seq})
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
	if pos != nil && off < st.Size && pos.OverlapBytes > 0 && pos.OverlapBytes <= windowBytes/2 &&
		int64(pos.OverlapBytes) <= off && pos.OverlapLines > 0 && pos.OverlapLines <= min(lines, windowLines/2) {
		off -= int64(pos.OverlapBytes)
		lines -= pos.OverlapLines
	}
	size := int(min(st.Size-off, windowBytes))
	var data []byte
	if off == 0 && size <= len(head) {
		data = head[:size]
	} else {
		data, err = read(off, size)
		if err != nil {
			return err
		}
	}
	end, count := lineEnd(data, windowLines)
	more := int64(size) < st.Size-off || bytes.IndexByte(data[end:], '\n') >= 0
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
	if size > 0 {
		after, err := r.Stat(ctx, src)
		if err != nil {
			return err
		}
		if after.Dev != st.Dev || after.Ino != st.Ino || after.Size < off+int64(size) {
			return fmt.Errorf("logwatch: file changed during range read")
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
