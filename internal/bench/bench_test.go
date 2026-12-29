// Package bench holds Phase 14 baseline micro-benchmarks for hot paths
// (redaction, log parsing and terminal ring buffering). They are executed by
// the performance acceptance suite; full end-to-end load results are recorded
// in docs/reports/phase-14/performance.md.
package bench

import (
	"strings"
	"testing"

	"mssh/internal/logsource"
	"mssh/internal/redact"
	"mssh/internal/task"
)

func BenchmarkRedactText(b *testing.B) {
	r := redact.New()
	sample := "2026-01-01 INFO login user=alice password=hunter2 token=abcdef0123456789 host=10.0.0.1"
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if out := r.Text(sample); strings.Contains(out, "hunter2") {
			b.Fatal("secret was not redacted")
		}
	}
}

func BenchmarkLogsourceParseText(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 1000; i++ {
		sb.WriteString("2026-01-01 10:00:00 INFO request id=42 path=/api/v1/hosts status=200\n")
	}
	data := sb.String()
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		events, err := logsource.Parse(strings.NewReader(data), logsource.ParseOptions{Source: "bench", Format: logsource.FormatText})
		if err != nil || len(events) != 1000 {
			b.Fatalf("parse = %d events, err=%v", len(events), err)
		}
	}
}

func BenchmarkTaskRingAppend(b *testing.B) {
	chunk := []byte(strings.Repeat("x", 1024))
	ring := task.NewRing(64 * 1024)
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ring.Append(chunk)
	}
}
