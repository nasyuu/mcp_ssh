package capture

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"mssh/internal/diagnosis"
	"mssh/internal/errcode"
	"mssh/internal/logwatch"
)

// ExportOptions configures a diagnostic bundle export (Q74).
type ExportOptions struct {
	// Format is zip, tar.gz, json or markdown (md).
	Format string
	// OutDir is the local directory receiving the bundle. It defaults to the
	// manager's bundles directory.
	OutDir string
	// FileName overrides the default "<capture-id>.<ext>".
	FileName string
	// OmitRaw removes raw log text from the bundle (message/fields stay).
	OmitRaw bool
	// MaxBundleBytes overrides the size cap for this export.
	MaxBundleBytes int64
}

// FileEntry is one file inside a bundle.
type FileEntry struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

// Manifest describes the bundle contents and every known gap.
type Manifest struct {
	Bundle      string         `json:"bundle"`
	CaptureID   string         `json:"capture_id"`
	CaptureName string         `json:"capture_name"`
	GeneratedAt time.Time      `json:"generated_at"`
	Tool        string         `json:"tool"`
	Redacted    bool           `json:"redacted"`
	Redaction   string         `json:"redaction"`
	RawIncluded bool           `json:"raw_included"`
	LocalOnly   bool           `json:"local_only"`
	Window      Window         `json:"window"`
	EventCount  int            `json:"event_count"`
	Files       []FileEntry    `json:"files"`
	Gaps        []logwatch.Gap `json:"gaps"`
	Notes       []string       `json:"notes,omitempty"`
}

// Analysis is the derived read-only analysis included in a bundle.
type Analysis struct {
	TraceFields diagnosis.TraceFields  `json:"trace_fields"`
	Correlation *diagnosis.Correlation `json:"correlation"`
	Clusters    []diagnosis.Cluster    `json:"clusters"`
}

// ExportResult describes a written bundle.
type ExportResult struct {
	Path     string   `json:"path"`
	Format   string   `json:"format"`
	Bytes    int64    `json:"bytes"`
	SHA256   string   `json:"sha256"`
	Manifest Manifest `json:"manifest"`
	Timeline int      `json:"timeline_events"`
}

// Export writes a redacted bundle to a local directory only.
func (m *Manager) Export(_ context.Context, id string, opts ExportOptions) (*ExportResult, error) {
	c, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	format, ext, err := normalizeFormat(opts.Format)
	if err != nil {
		return nil, err
	}
	outDir := opts.OutDir
	if outDir == "" {
		outDir = m.opts.BundlesDir
	}
	if outDir == "" && m.opts.DataDir != "" {
		outDir = filepath.Join(m.opts.DataDir, "bundles")
	}
	if strings.TrimSpace(outDir) == "" {
		return nil, errcode.New(errcode.CodeInvalidArgument, "output directory is required for export")
	}
	outDir = filepath.Clean(outDir)
	if err := os.MkdirAll(outDir, 0o700); err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "create bundle directory", err)
	}
	name := opts.FileName
	if name == "" {
		name = c.ID + "." + ext
	}
	if filepath.Base(name) != name || name == "." || name == ".." || strings.ContainsAny(name, `/\`) {
		return nil, errcode.New(errcode.CodeInvalidArgument, "bundle file name must be a plain file name")
	}
	if !strings.HasSuffix(name, "."+ext) {
		name += "." + ext
	}
	if !opts.OmitRaw && !strings.HasSuffix(name, "."+ext) {
		name += "." + ext
	}

	redacted := redactCapture(c, m.opts.Redactor, opts.OmitRaw)
	analysis := analyse(redacted)
	summaryMD := renderMarkdown(redacted, analysis)
	files, manifest, err := buildBundleFiles(redacted, analysis, summaryMD, format, m.now(), opts.OmitRaw)
	if err != nil {
		return nil, err
	}
	var payload []byte
	switch format {
	case "json":
		payload = files["manifest.json"]
		// JSON bundles are the full structured document.
		payload, err = json.MarshalIndent(buildJSONBundle(redacted, analysis, summaryMD, manifest), "", "  ")
		if err != nil {
			return nil, err
		}
	case "markdown":
		payload = []byte(renderBundleMarkdown(redacted, analysis, summaryMD, manifest))
	case "zip":
		payload, err = zipFiles(files, m.now())
	case "tar.gz":
		payload, err = tarGzFiles(files, m.now())
	}
	if err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "build bundle", err)
	}
	maxBytes := opts.MaxBundleBytes
	if maxBytes <= 0 {
		maxBytes = m.opts.MaxBundleBytes
	}
	if int64(len(payload)) > maxBytes {
		return nil, errcode.New(errcode.CodeInvalidArgument, fmt.Sprintf("bundle size %d exceeds limit %d", len(payload), maxBytes))
	}
	finalPath := filepath.Join(outDir, name)
	tmp := finalPath + ".tmp"
	if err := os.WriteFile(tmp, payload, 0o600); err != nil {
		return nil, errcode.Wrap(errcode.CodeInternal, "write bundle", err)
	}
	_ = os.Chmod(tmp, 0o600)
	if err := os.Rename(tmp, finalPath); err != nil {
		_ = os.Remove(tmp)
		return nil, errcode.Wrap(errcode.CodeInternal, "finalize bundle", err)
	}
	return &ExportResult{
		Path:     finalPath,
		Format:   format,
		Bytes:    int64(len(payload)),
		SHA256:   sha256Hex(payload),
		Manifest: manifest,
		Timeline: len(redacted.Events),
	}, nil
}

func normalizeFormat(f string) (format, ext string, err error) {
	switch strings.ToLower(strings.TrimSpace(f)) {
	case "", "zip":
		return "zip", "zip", nil
	case "tar.gz", "tgz", "targz":
		return "tar.gz", "tar.gz", nil
	case "json":
		return "json", "json", nil
	case "markdown", "md":
		return "markdown", "md", nil
	}
	return "", "", errcode.New(errcode.CodeInvalidArgument, "unsupported bundle format "+f)
}

func redactCapture(c *Capture, r interface {
	Text(string) string
}, omitRaw bool) *Capture {
	out := cloneCapture(c)
	red := func(s string) string { return r.Text(s) }
	for i := range out.Events {
		e := &out.Events[i]
		e.Node = red(e.Node)
		e.Source = red(e.Source)
		e.File = red(e.File)
		e.Position = red(e.Position)
		e.Timezone = red(e.Timezone)
		e.Message = red(e.Message)
		e.Raw = red(e.Raw)
		if omitRaw {
			e.Raw = ""
		}
		if len(e.Fields) > 0 {
			fields := make(map[string]string, len(e.Fields))
			for k, v := range e.Fields {
				fields[red(k)] = redactField(red, k, v)
			}
			e.Fields = fields
		}
	}
	out.Name = red(out.Name)
	out.Purpose = red(out.Purpose)
	for i := range out.Sources {
		out.Sources[i].Node = red(out.Sources[i].Node)
		out.Sources[i].Source = red(out.Sources[i].Source)
	}
	for i := range out.Gaps {
		out.Gaps[i].Detail = red(out.Gaps[i].Detail)
		out.Gaps[i].Source = red(out.Gaps[i].Source)
	}
	for i := range out.Marks {
		out.Marks[i].Name = red(out.Marks[i].Name)
		out.Marks[i].Detail = red(out.Marks[i].Detail)
		out.Marks[i].By = red(out.Marks[i].By)
	}
	for i := range out.Tasks {
		out.Tasks[i] = red(out.Tasks[i])
	}
	return out
}

func analyse(c *Capture) *Analysis {
	fields := diagnosis.DefaultTraceFields()
	return &Analysis{
		TraceFields: fields,
		Correlation: diagnosis.Correlate(c.Events, fields),
		Clusters:    diagnosis.ClusterAnomalies(c.Events, diagnosis.ClusterOptions{}),
	}
}

type metadata struct {
	ID            string       `json:"id"`
	Name          string       `json:"name"`
	Purpose       string       `json:"purpose,omitempty"`
	Status        string       `json:"status"`
	Window        Window       `json:"window"`
	Sources       []SourceInfo `json:"sources,omitempty"`
	Tasks         []string     `json:"tasks,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
	StartedAt     time.Time    `json:"started_at"`
	StoppedAt     time.Time    `json:"stopped_at,omitempty"`
	DroppedEvents int          `json:"dropped_events,omitempty"`
	DroppedBytes  int64        `json:"dropped_bytes,omitempty"`
	Notes         []string     `json:"notes,omitempty"`
	EventCount    int          `json:"event_count"`
}

func buildBundleFiles(c *Capture, a *Analysis, summaryMD, format string, now time.Time, omitRaw bool) (map[string][]byte, Manifest, error) {
	files := map[string][]byte{}
	meta, _ := json.MarshalIndent(metadata{
		ID: c.ID, Name: c.Name, Purpose: c.Purpose, Status: c.Status, Window: c.Window,
		Sources: c.Sources, Tasks: c.Tasks, CreatedAt: c.CreatedAt, StartedAt: c.StartedAt,
		StoppedAt: c.StoppedAt, DroppedEvents: c.DroppedEvents, DroppedBytes: c.DroppedBytes,
		Notes: c.Notes, EventCount: len(c.Events),
	}, "", "  ")
	files["capture.json"] = meta
	var timeline bytes.Buffer
	for _, e := range c.Events {
		line, err := json.Marshal(e)
		if err != nil {
			return nil, Manifest{}, err
		}
		timeline.Write(line)
		timeline.WriteByte('\n')
	}
	files["timeline.jsonl"] = timeline.Bytes()
	gaps, _ := json.MarshalIndent(c.Gaps, "", "  ")
	if c.Gaps == nil {
		gaps = []byte("[]")
	}
	files["gaps.json"] = gaps
	marks, _ := json.MarshalIndent(c.Marks, "", "  ")
	if c.Marks == nil {
		marks = []byte("[]")
	}
	files["marks.json"] = marks
	an, _ := json.MarshalIndent(a, "", "  ")
	files["analysis.json"] = an
	files["summary.md"] = []byte(summaryMD)

	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	manifest := Manifest{
		Bundle: format, CaptureID: c.ID, CaptureName: c.Name, GeneratedAt: now,
		Tool: "mssh", Redacted: true, RawIncluded: !omitRaw, LocalOnly: true,
		Window: c.Window, EventCount: len(c.Events), Gaps: c.Gaps,
		Notes: []string{"all text fields were passed through the redactor; raw content grants no capability"},
	}
	for _, n := range names {
		manifest.Files = append(manifest.Files, FileEntry{Name: n, Size: len(files[n]), SHA256: sha256Hex(files[n])})
	}
	mb, _ := json.MarshalIndent(manifest, "", "  ")
	files["manifest.json"] = mb
	return files, manifest, nil
}

func buildJSONBundle(c *Capture, a *Analysis, summaryMD string, manifest Manifest) map[string]any {
	return map[string]any{
		"manifest":   manifest,
		"capture":    c,
		"timeline":   c.Events,
		"gaps":       c.Gaps,
		"marks":      c.Marks,
		"analysis":   a,
		"summary_md": summaryMD,
	}
}

func zipFiles(files map[string][]byte, now time.Time) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		hdr := &zip.FileHeader{Name: n, Method: zip.Deflate, Modified: now}
		hdr.SetMode(0o600)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(files[n]); err != nil {
			return nil, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func tarGzFiles(files map[string][]byte, now time.Time) ([]byte, error) {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		data := files[n]
		hdr := &tar.Header{Name: n, Mode: 0o600, Size: int64(len(data)), ModTime: now, Typeflag: tar.TypeReg}
		if err := tw.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func renderMarkdown(c *Capture, a *Analysis) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Capture %s — %s\n\n", c.ID, c.Name)
	if c.Purpose != "" {
		fmt.Fprintf(&b, "Purpose: %s\n\n", c.Purpose)
	}
	fmt.Fprintf(&b, "- Status: %s\n- Window: %s → %s\n- Events: %d (dropped %d)\n- Gaps: %d\n- Marks: %d\n- Tasks: %s\n\n",
		c.Status, formatTime(c.Window.From), formatTime(c.Window.To), len(c.Events), c.DroppedEvents, len(c.Gaps), len(c.Marks), strings.Join(c.Tasks, ", "))
	fmt.Fprintf(&b, "> 诊断包已脱敏，只落本地；证据只读，不构成执行授权。\n\n")
	if len(c.Sources) > 0 {
		b.WriteString("## Sources\n\n| Node | Source | Kind | Timezone | Clock offset |\n|---|---|---|---|---|\n")
		for _, s := range c.Sources {
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", mdCell(s.Node), mdCell(s.Source), mdCell(s.Kind), mdCell(s.Timezone), s.ClockOffset)
		}
		b.WriteString("\n")
	}
	if len(c.Marks) > 0 {
		b.WriteString("## Marks\n\n| Time | Name | Detail | Task |\n|---|---|---|---|\n")
		for _, mk := range c.Marks {
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", formatTime(mk.At), mdCell(mk.Name), mdCell(mk.Detail), mdCell(mk.TaskID))
		}
		b.WriteString("\n")
	}
	if len(c.Gaps) > 0 {
		b.WriteString("## Gaps\n\n| Seq | Source | Kind | Detail | From | To |\n|---|---|---|---|---|---|\n")
		for _, g := range c.Gaps {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %d | %d |\n", g.Seq, mdCell(g.Source), mdCell(g.Kind), mdCell(g.Detail), g.FromSeq, g.ToSeq)
		}
		b.WriteString("\n")
	}
	if len(a.Clusters) > 0 {
		b.WriteString("## Anomaly clusters\n\n| Count | Level | First | Last | Nodes | Template |\n|---|---|---|---|---|---|\n")
		for _, cl := range a.Clusters {
			fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n", cl.Count, mdCell(cl.Level), formatTime(cl.First), formatTime(cl.Last), mdCell(strings.Join(cl.Nodes, ",")), mdCell(cl.Template))
		}
		b.WriteString("\n")
	}
	if a.Correlation != nil && len(a.Correlation.Traces) > 0 {
		b.WriteString("## Traces\n\n| Trace | Spans | Completeness | Flags |\n|---|---|---|---|\n")
		for _, tr := range a.Correlation.Traces {
			fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", mdCell(tr.TraceID), tr.SpanCount, mdCell(tr.Completeness), mdCell(strings.Join(tr.Flags, "; ")))
		}
		b.WriteString("\n")
	}
	b.WriteString("## Timeline (first 200 events)\n\n| Time | Node | Source | Level | Message |\n|---|---|---|---|---|\n")
	for i, e := range c.Events {
		if i >= 200 {
			fmt.Fprintf(&b, "\n_%d more events in timeline.jsonl_\n", len(c.Events)-200)
			break
		}
		msg := e.Message
		if msg == "" {
			msg = e.Raw
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s |\n", formatTime(e.Time), mdCell(e.Node), mdCell(e.Source), mdCell(e.Level), mdCell(firstLine(msg)))
	}
	return b.String()
}

func renderBundleMarkdown(c *Capture, a *Analysis, summaryMD string, manifest Manifest) string {
	var b strings.Builder
	b.WriteString(summaryMD)
	b.WriteString("\n\n## Manifest\n\n")
	fmt.Fprintf(&b, "- Bundle: %s\n- Generated: %s\n- Redacted: %v\n- Local only: %v\n- Events: %d\n- Gaps: %d\n\n",
		manifest.Bundle, formatTime(manifest.GeneratedAt), manifest.Redacted, manifest.LocalOnly, manifest.EventCount, len(manifest.Gaps))
	b.WriteString("## Files\n\n| Name | Size | SHA256 |\n|---|---|---|\n")
	for _, f := range manifest.Files {
		fmt.Fprintf(&b, "| %s | %d | %s |\n", f.Name, f.Size, f.SHA256)
	}
	if a.Correlation != nil && len(a.Correlation.Traces) > 0 {
		b.WriteString("\n## Trace evidence\n\n")
		for _, tr := range a.Correlation.Traces {
			fmt.Fprintf(&b, "### Trace %s (%s)\n\n", tr.TraceID, tr.Completeness)
			var walk func(n *diagnosis.SpanNode, depth int)
			walk = func(n *diagnosis.SpanNode, depth int) {
				flags := ""
				if len(n.Flags) > 0 {
					flags = " [" + strings.Join(n.Flags, ",") + "]"
				}
				fmt.Fprintf(&b, "%s- `%s` %s (%s%s)\n", strings.Repeat("  ", depth), n.SpanID, n.Name, n.Duration, flags)
				for _, ch := range n.Children {
					walk(ch, depth+1)
				}
			}
			for _, root := range tr.Roots {
				walk(root, 0)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format(time.RFC3339)
}

// redactField applies key-aware redaction to a structured field value: the
// key=value form lets the redactor recognise credential-like keys, and the
// value alone is passed through the redactor as well.
func redactField(red func(string) string, key, value string) string {
	if value == "" {
		return ""
	}
	combined := key + "=" + value
	masked := red(combined)
	if masked != combined && strings.HasPrefix(masked, red(key)+"=") {
		return strings.TrimPrefix(masked, red(key)+"=")
	}
	if masked != combined && strings.HasPrefix(masked, key+"=") {
		return strings.TrimPrefix(masked, key+"=")
	}
	return red(value)
}
