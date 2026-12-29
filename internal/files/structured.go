package files

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// DetectFormat returns the structured format for a path, or "" when the
// extension is not a structured configuration format (Q81).
func DetectFormat(p string) string {
	base := strings.ToLower(path.Base(p))
	ext := strings.ToLower(path.Ext(base))
	switch ext {
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".ini", ".cfg", ".conf":
		return "ini"
	case ".properties", ".props":
		return "properties"
	case ".xml":
		return "xml"
	}
	if base == ".env" || strings.HasSuffix(base, ".env") || ext == ".env" {
		return "env"
	}
	return ""
}

// ValidateSyntax checks that content is syntactically valid for the format
// implied by p (Q84). Unknown extensions are accepted.
func ValidateSyntax(p string, data []byte) error {
	format := DetectFormat(p)
	if format == "" {
		return nil
	}
	switch format {
	case "json":
		if !json.Valid(data) && len(bytes.TrimSpace(data)) > 0 {
			return validationErr("invalid JSON")
		}
	case "yaml":
		var v any
		if len(bytes.TrimSpace(data)) > 0 {
			if err := yaml.Unmarshal(data, &v); err != nil {
				return validationErr("invalid YAML: %v", err)
			}
		}
	case "xml":
		if len(bytes.TrimSpace(data)) > 0 {
			if _, err := parseXMLDocument(data); err != nil {
				return validationErr("invalid XML: %v", err)
			}
		}
	case "toml", "ini", "properties", "env":
		if err := validateKV(format, string(data)); err != nil {
			return validationErr("invalid %s: %v", format, err)
		}
	}
	return nil
}

// ---- path parsing ----------------------------------------------------------

type segment struct {
	key      string
	index    int
	hasIndex bool
	attr     string
}

func parsePath(p string) ([]segment, error) {
	p = strings.TrimSpace(strings.TrimPrefix(p, "/"))
	if p == "" {
		return nil, validationErr("path is required")
	}
	var segs []segment
	for _, part := range strings.Split(p, ".") {
		if part == "" {
			return nil, validationErr("path contains an empty segment")
		}
		seg := segment{key: part}
		// Extract trailing @attribute (XML).
		if i := strings.Index(part, "@"); i >= 0 {
			seg.attr = part[i+1:]
			part = part[:i]
			seg.key = part
			if seg.attr == "" {
				return nil, validationErr("empty attribute name")
			}
		}
		// Extract [index].
		if strings.HasSuffix(part, "]") {
			if i := strings.LastIndex(part, "["); i > 0 {
				idx, err := strconv.Atoi(part[i+1 : len(part)-1])
				if err != nil || idx < 0 {
					return nil, validationErr("invalid array index in %q", part)
				}
				seg.key = part[:i]
				seg.index = idx
				seg.hasIndex = true
			}
		}
		if seg.key == "" && !seg.hasIndex {
			return nil, validationErr("empty path segment")
		}
		segs = append(segs, seg)
	}
	return segs, nil
}

// StructuredEditRequest sets or deletes one path in a structured
// configuration format and writes it through the safe edit pipeline (Q81).
type StructuredEditRequest struct {
	// Path is a dot path such as database.port, servers[0].host,
	// section.key (TOML/INI), KEY (properties/env) or root.child@attr (XML).
	Path   string `json:"path"`
	Value  any    `json:"value,omitempty"`
	Delete bool   `json:"delete,omitempty"`
	Format string `json:"format,omitempty"`
	EditRequest
}

// StructuredEdit performs a structured edit with format-change preview.
func StructuredEdit(ctx context.Context, fsys FS, p string, req StructuredEditRequest) (EditResult, error) {
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = DetectFormat(p)
	}
	if format == "" {
		return EditResult{}, validationErr("cannot infer structured format for %s", p)
	}
	segs, err := parsePath(req.Path)
	if err != nil {
		return EditResult{}, err
	}
	cur, exists, err := readCurrent(ctx, fsys, p, HardMaxPreviewBytes)
	if err != nil {
		return EditResult{}, err
	}
	if !exists {
		cur = nil
	}
	var updated []byte
	switch format {
	case "json":
		updated, err = editJSON(cur, segs, req)
	case "yaml":
		updated, err = editYAML(cur, segs, req)
	case "toml", "ini", "properties", "env":
		updated, err = editLines(format, cur, segs, req)
	case "xml":
		updated, err = editXML(cur, segs, req)
	default:
		return EditResult{}, validationErr("unsupported structured format %q", format)
	}
	if err != nil {
		return EditResult{}, err
	}
	er := req.EditRequest
	er.Overwrite = true
	er.Content = updated
	er.IncludeChanges = true
	res, err := EditFile(ctx, fsys, p, er)
	if err != nil {
		return res, err
	}
	res.Format = format
	return res, nil
}

// ---- JSON ------------------------------------------------------------------

func editJSON(cur []byte, segs []segment, req StructuredEditRequest) ([]byte, error) {
	var doc any
	if len(bytes.TrimSpace(cur)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(cur))
		dec.UseNumber()
		if err := dec.Decode(&doc); err != nil {
			return nil, validationErr("invalid JSON: %v", err)
		}
	} else {
		doc = map[string]any{}
	}
	var err error
	if req.Delete {
		doc, err = deleteGeneric(doc, segs)
	} else {
		doc, err = setGeneric(doc, segs, req.Value)
	}
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func setGeneric(v any, segs []segment, value any) (any, error) {
	if len(segs) == 0 {
		return value, nil
	}
	seg := segs[0]
	if seg.hasIndex {
		// A path such as items[0] addresses the array stored under the mapping
		// key "items"; a bare array value (for example the recursive element)
		// is indexed directly.
		if m, ok := v.(map[string]any); ok && seg.key != "" {
			child, err := setGeneric(m[seg.key], segs, value)
			if err != nil {
				return nil, err
			}
			m[seg.key] = child
			return m, nil
		}
		arr, ok := v.([]any)
		if !ok || arr == nil {
			arr = []any{}
		}
		// Allow index at most len (append).
		if seg.index > len(arr) {
			return nil, validationErr("index %d out of range (length %d)", seg.index, len(arr))
		}
		if seg.index == len(arr) {
			arr = append(arr, nil)
		}
		child, err := setGeneric(arr[seg.index], segs[1:], value)
		if err != nil {
			return nil, err
		}
		arr[seg.index] = child
		return arr, nil
	}
	m, ok := v.(map[string]any)
	if !ok || m == nil {
		m = map[string]any{}
	}
	child, err := setGeneric(m[seg.key], segs[1:], value)
	if err != nil {
		return nil, err
	}
	m[seg.key] = child
	return m, nil
}

func deleteGeneric(v any, segs []segment) (any, error) {
	if len(segs) == 0 {
		return nil, validationErr("cannot delete the document root")
	}
	seg := segs[0]
	if seg.hasIndex {
		if m, ok := v.(map[string]any); ok && seg.key != "" {
			child, exists := m[seg.key]
			if !exists {
				return nil, validationErr("path not found: %s", seg.key)
			}
			next, err := deleteGeneric(child, segs)
			if err != nil {
				return nil, err
			}
			m[seg.key] = next
			return m, nil
		}
	}
	if len(segs) == 1 {
		if seg.hasIndex {
			arr, ok := v.([]any)
			if !ok || seg.index >= len(arr) {
				return nil, validationErr("path not found")
			}
			return append(arr[:seg.index], arr[seg.index+1:]...), nil
		}
		m, ok := v.(map[string]any)
		if !ok {
			return nil, validationErr("path not found")
		}
		if _, exists := m[seg.key]; !exists {
			return nil, validationErr("path not found: %s", seg.key)
		}
		delete(m, seg.key)
		return m, nil
	}
	if seg.hasIndex {
		arr, ok := v.([]any)
		if !ok || seg.index >= len(arr) {
			return nil, validationErr("path not found")
		}
		child, err := deleteGeneric(arr[seg.index], segs[1:])
		if err != nil {
			return nil, err
		}
		arr[seg.index] = child
		return arr, nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, validationErr("path not found")
	}
	child, ok := m[seg.key]
	if !ok {
		return nil, validationErr("path not found: %s", seg.key)
	}
	next, err := deleteGeneric(child, segs[1:])
	if err != nil {
		return nil, err
	}
	m[seg.key] = next
	return m, nil
}

// ---- YAML ------------------------------------------------------------------

func editYAML(cur []byte, segs []segment, req StructuredEditRequest) ([]byte, error) {
	var doc yaml.Node
	if len(bytes.TrimSpace(cur)) > 0 {
		if err := yaml.Unmarshal(cur, &doc); err != nil {
			return nil, validationErr("invalid YAML: %v", err)
		}
	} else {
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	if len(doc.Content) == 0 {
		// Documents without content (for example a comment-only file) were
		// decoded into the zero Node; mark them as documents before encoding.
		doc.Kind = yaml.DocumentNode
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode}}
	}
	root := doc.Content[0]
	var err error
	if req.Delete {
		root, err = yamlDelete(root, segs)
	} else {
		root, err = yamlSet(root, segs, req.Value)
	}
	if err != nil {
		return nil, err
	}
	doc.Content[0] = root
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	_ = enc.Close()
	return buf.Bytes(), nil
}

func yamlValueNode(value any) (*yaml.Node, error) {
	raw, err := yaml.Marshal(value)
	if err != nil {
		return nil, err
	}
	var n yaml.Node
	if err := yaml.Unmarshal(raw, &n); err != nil {
		return nil, err
	}
	if len(n.Content) == 0 {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: "null"}, nil
	}
	return n.Content[0], nil
}

func yamlSet(node *yaml.Node, segs []segment, value any) (*yaml.Node, error) {
	if node == nil {
		node = &yaml.Node{Kind: yaml.MappingNode}
	}
	if len(segs) == 0 {
		return yamlValueNode(value)
	}
	seg := segs[0]
	if seg.hasIndex {
		if node.Kind == yaml.MappingNode && seg.key != "" {
			for i := 0; i+1 < len(node.Content); i += 2 {
				if node.Content[i].Value == seg.key {
					child, err := yamlSet(node.Content[i+1], segs, value)
					if err != nil {
						return nil, err
					}
					node.Content[i+1] = child
					return node, nil
				}
			}
			// The key is absent; start a new sequence so the indexed segment
			// below can append the element instead of recursing forever.
			child, err := yamlSet(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}, segs, value)
			if err != nil {
				return nil, err
			}
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: seg.key}, child)
			return node, nil
		}
		if node.Kind != yaml.SequenceNode {
			node = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		}
		if seg.index > len(node.Content) {
			return nil, validationErr("index %d out of range (length %d)", seg.index, len(node.Content))
		}
		if seg.index == len(node.Content) {
			node.Content = append(node.Content, &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"})
		}
		child, err := yamlSet(node.Content[seg.index], segs[1:], value)
		if err != nil {
			return nil, err
		}
		node.Content[seg.index] = child
		return node, nil
	}
	if node.Kind != yaml.MappingNode {
		node = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == seg.key {
			child, err := yamlSet(node.Content[i+1], segs[1:], value)
			if err != nil {
				return nil, err
			}
			node.Content[i+1] = child
			return node, nil
		}
	}
	child, err := yamlSet(nil, segs[1:], value)
	if err != nil {
		return nil, err
	}
	node.Content = append(node.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: seg.key}, child)
	return node, nil
}

func yamlDelete(node *yaml.Node, segs []segment) (*yaml.Node, error) {
	if node == nil || len(segs) == 0 {
		return nil, validationErr("path not found")
	}
	seg := segs[0]
	if seg.hasIndex && node.Kind == yaml.MappingNode && seg.key != "" {
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == seg.key {
				child, err := yamlDelete(node.Content[i+1], segs)
				if err != nil {
					return nil, err
				}
				node.Content[i+1] = child
				return node, nil
			}
		}
		return nil, validationErr("path not found: %s", seg.key)
	}
	if len(segs) == 1 {
		if seg.hasIndex {
			if node.Kind != yaml.SequenceNode || seg.index >= len(node.Content) {
				return nil, validationErr("path not found")
			}
			node.Content = append(node.Content[:seg.index], node.Content[seg.index+1:]...)
			return node, nil
		}
		if node.Kind != yaml.MappingNode {
			return nil, validationErr("path not found")
		}
		for i := 0; i+1 < len(node.Content); i += 2 {
			if node.Content[i].Value == seg.key {
				node.Content = append(node.Content[:i], node.Content[i+2:]...)
				return node, nil
			}
		}
		return nil, validationErr("path not found: %s", seg.key)
	}
	if seg.hasIndex {
		if node.Kind != yaml.SequenceNode || seg.index >= len(node.Content) {
			return nil, validationErr("path not found")
		}
		child, err := yamlDelete(node.Content[seg.index], segs[1:])
		if err != nil {
			return nil, err
		}
		node.Content[seg.index] = child
		return node, nil
	}
	if node.Kind != yaml.MappingNode {
		return nil, validationErr("path not found")
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == seg.key {
			child, err := yamlDelete(node.Content[i+1], segs[1:])
			if err != nil {
				return nil, err
			}
			node.Content[i+1] = child
			return node, nil
		}
	}
	return nil, validationErr("path not found: %s", seg.key)
}

// ---- TOML / INI / Properties / env -----------------------------------------

func validateKV(format, content string) error {
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			if format == "properties" || format == "env" {
				return fmt.Errorf("line %d: sections are not valid in %s", i+1, format)
			}
			continue
		}
		if !strings.Contains(line, "=") && !strings.Contains(line, ":") {
			return fmt.Errorf("line %d: expected key=value", i+1)
		}
		if format == "env" {
			key := line
			if idx := strings.IndexAny(key, "="); idx >= 0 {
				key = key[:idx]
			}
			if strings.TrimSpace(strings.TrimPrefix(key, "export ")) == "" {
				return fmt.Errorf("line %d: empty variable name", i+1)
			}
		}
	}
	return nil
}

func lineKeyValue(line string) (key string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
		return "", false
	}
	trimmed = strings.TrimPrefix(trimmed, "export ")
	idx := strings.IndexAny(trimmed, "=:")
	if idx <= 0 {
		return "", false
	}
	return strings.TrimSpace(trimmed[:idx]), true
}

func sectionOf(format string, segs []segment) (section, key string) {
	keys := make([]string, len(segs))
	for i, s := range segs {
		if s.hasIndex {
			keys[i] = fmt.Sprintf("%s[%d]", s.key, s.index)
		} else {
			keys[i] = s.key
		}
	}
	if format == "toml" || format == "ini" {
		if len(keys) >= 2 {
			return strings.Join(keys[:len(keys)-1], "."), keys[len(keys)-1]
		}
		return "", keys[0]
	}
	return "", strings.Join(keys, ".")
}

func formatLineValue(format string, v any) string {
	switch t := v.(type) {
	case nil:
		if format == "toml" {
			return `""`
		}
		return ""
	case string:
		if format == "toml" {
			return strconv.Quote(t)
		}
		return t
	case bool:
		return strconv.FormatBool(t)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case json.Number:
		return t.String()
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

func editLines(format string, cur []byte, segs []segment, req StructuredEditRequest) ([]byte, error) {
	text := string(cur)
	// Preserve the original newline style and trailing newline.
	nl := "\n"
	work := text
	if strings.Contains(text, "\r\n") {
		nl = "\r\n"
		work = strings.ReplaceAll(text, "\r\n", "\n")
	}
	trailing := strings.HasSuffix(work, "\n") || work == ""
	trimmed := strings.TrimSuffix(work, "\n")
	var lines []string
	if trimmed != "" {
		lines = strings.Split(trimmed, "\n")
	}
	section, key := sectionOf(format, segs)
	hasSections := format == "toml" || format == "ini"

	// Locate the target line within the section bounds.
	start, end := 0, len(lines)
	sectionFound := false
	if hasSections {
		if section == "" {
			start = 0
			end = len(lines)
			for i, raw := range lines {
				t := strings.TrimSpace(raw)
				if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
					end = i
					break
				}
			}
		} else {
			for i, raw := range lines {
				t := strings.TrimSpace(raw)
				if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
					name := strings.TrimSpace(t[1 : len(t)-1])
					if name == section {
						start = i + 1
						end = len(lines)
						sectionFound = true
						for j := i + 1; j < len(lines); j++ {
							tt := strings.TrimSpace(lines[j])
							if strings.HasPrefix(tt, "[") && strings.HasSuffix(tt, "]") {
								end = j
								break
							}
						}
						break
					}
				}
			}
			if !sectionFound {
				if req.Delete {
					return nil, validationErr("key not found: %s.%s", section, key)
				}
				lines = append(lines, "", "["+section+"]")
				start = len(lines)
				end = len(lines)
			}
		}
	}
	targetIdx := -1
	for i := start; i < end; i++ {
		if k, ok := lineKeyValue(lines[i]); ok && k == key {
			targetIdx = i
			break
		}
	}

	if req.Delete {
		if targetIdx < 0 {
			name := key
			if section != "" {
				name = section + "." + key
			}
			return nil, validationErr("key not found: %s", name)
		}
		lines = append(lines[:targetIdx], lines[targetIdx+1:]...)
	} else {
		defSep := " = "
		if format != "toml" {
			defSep = "="
		}
		newLine := key + defSep + formatLineValue(format, req.Value)
		if targetIdx >= 0 {
			// Preserve the original prefix (indentation, export prefix, key
			// spelling and separator style).
			orig := lines[targetIdx]
			if idx := strings.IndexAny(orig, "=:"); idx >= 0 {
				j := idx + 1
				for j < len(orig) && (orig[j] == ' ' || orig[j] == '\t') {
					j++
				}
				newLine = orig[:j] + formatLineValue(format, req.Value)
			}
			lines[targetIdx] = newLine
		} else {
			insertAt := end
			if insertAt > len(lines) {
				insertAt = len(lines)
			}
			// Insert after the last non-empty line of the section.
			for insertAt > start && strings.TrimSpace(lines[insertAt-1]) == "" {
				insertAt--
			}
			out := make([]string, 0, len(lines)+1)
			out = append(out, lines[:insertAt]...)
			out = append(out, newLine)
			out = append(out, lines[insertAt:]...)
			lines = out
		}
	}
	result := strings.Join(lines, "\n")
	if trailing && result != "" {
		result += "\n"
	} else if result != "" && strings.HasSuffix(trimmed, "\n") {
		result += "\n"
	}
	if nl == "\r\n" {
		result = strings.ReplaceAll(result, "\n", "\r\n")
	}
	if err := ValidateSyntax("file."+format, []byte(result)); err != nil {
		return nil, err
	}
	return []byte(result), nil
}

// ---- XML -------------------------------------------------------------------

type xmlNode struct {
	kind     string // element, chardata, comment, directive, procinst
	name     xml.Name
	attrs    []xml.Attr
	children []*xmlNode
	text     string
	target   string
}

func parseXMLDocument(data []byte) ([]*xmlNode, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var top []*xmlNode
	var stack []*xmlNode
	for {
		// RawToken keeps namespace prefixes unresolved so elements and
		// attributes can be rendered back with their original prefixes.
		tok, err := dec.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &xmlNode{kind: "element", name: t.Name, attrs: append([]xml.Attr(nil), t.Attr...)}
			if len(stack) == 0 {
				top = append(top, n)
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 0 || stack[len(stack)-1].name != t.Name {
				return nil, fmt.Errorf("unexpected end element %s", t.Name.Local)
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			s := string(t)
			if len(stack) == 0 {
				if strings.TrimSpace(s) != "" {
					return nil, fmt.Errorf("character data outside the root element")
				}
				continue
			}
			p := stack[len(stack)-1]
			p.children = append(p.children, &xmlNode{kind: "chardata", text: s})
		case xml.Comment:
			n := &xmlNode{kind: "comment", text: string(t)}
			if len(stack) == 0 {
				top = append(top, n)
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			}
		case xml.Directive:
			n := &xmlNode{kind: "directive", text: string(t)}
			if len(stack) == 0 {
				top = append(top, n)
			} else {
				p := stack[len(stack)-1]
				p.children = append(p.children, n)
			}
		case xml.ProcInst:
			n := &xmlNode{kind: "procinst", target: t.Target, text: string(t.Inst)}
			top = append(top, n)
		}
	}
	if len(stack) != 0 {
		return nil, fmt.Errorf("unclosed element %s", stack[len(stack)-1].name.Local)
	}
	return top, nil
}

func renderXML(nodes []*xmlNode) []byte {
	var buf bytes.Buffer
	for _, n := range nodes {
		renderXMLNode(&buf, n)
	}
	return buf.Bytes()
}

func renderXMLNode(buf *bytes.Buffer, n *xmlNode) {
	switch n.kind {
	case "procinst":
		buf.WriteString("<?" + n.target + " " + n.text + "?>")
	case "directive":
		buf.WriteString("<!" + n.text + ">")
	case "comment":
		buf.WriteString("<!--" + n.text + "-->")
	case "chardata":
		_ = xml.EscapeText(buf, []byte(n.text))
	case "element":
		buf.WriteByte('<')
		if n.name.Space != "" {
			buf.WriteString(n.name.Space + ":")
		}
		buf.WriteString(n.name.Local)
		for _, a := range n.attrs {
			buf.WriteByte(' ')
			if a.Name.Space != "" {
				buf.WriteString(a.Name.Space + ":")
			}
			buf.WriteString(a.Name.Local + `="` + escapeAttr(a.Value) + `"`)
		}
		if len(n.children) == 0 {
			buf.WriteString("/>")
			return
		}
		buf.WriteByte('>')
		for _, c := range n.children {
			renderXMLNode(buf, c)
		}
		buf.WriteString("</")
		if n.name.Space != "" {
			buf.WriteString(n.name.Space + ":")
		}
		buf.WriteString(n.name.Local + ">")
	}
}

func escapeAttr(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return strings.ReplaceAll(buf.String(), `"`, "&quot;")
}

func xmlSet(nodes []*xmlNode, segs []segment, value any) ([]*xmlNode, error) {
	if len(segs) == 0 {
		return nodes, nil
	}
	seg := segs[0]
	// Find the target element among nodes (only elements match by name).
	var matches []*xmlNode
	for _, n := range nodes {
		if n.kind == "element" && n.name.Local == seg.key {
			matches = append(matches, n)
		}
	}
	if len(matches) == 0 {
		if seg.hasIndex && seg.index > 0 {
			return nil, validationErr("element %s[%d] not found", seg.key, seg.index)
		}
		el := &xmlNode{kind: "element", name: xml.Name{Local: seg.key}}
		// Insert as the last element among existing elements.
		insertAt := len(nodes)
		for insertAt > 0 && nodes[insertAt-1].kind != "element" {
			insertAt--
		}
		out := make([]*xmlNode, 0, len(nodes)+1)
		out = append(out, nodes[:insertAt]...)
		out = append(out, el)
		out = append(out, nodes[insertAt:]...)
		nodes = out
		matches = []*xmlNode{el}
	}
	idx := seg.index
	if idx >= len(matches) {
		if seg.hasIndex && idx > len(matches) {
			return nil, validationErr("element %s[%d] not found", seg.key, idx)
		}
		idx = len(matches) - 1
	}
	target := matches[idx]
	if seg.attr != "" {
		if len(segs) != 1 {
			return nil, validationErr("attribute must be the final path segment")
		}
		val := fmt.Sprint(value)
		found := false
		for i := range target.attrs {
			if target.attrs[i].Name.Local == seg.attr {
				target.attrs[i].Value = val
				found = true
				break
			}
		}
		if !found {
			target.attrs = append(target.attrs, xml.Attr{Name: xml.Name{Local: seg.attr}, Value: val})
		}
		return nodes, nil
	}
	if len(segs) == 1 {
		if value == nil {
			target.children = nil
			return nodes, nil
		}
		text := fmt.Sprint(value)
		target.children = []*xmlNode{{kind: "chardata", text: text}}
		return nodes, nil
	}
	children, err := xmlSet(target.children, segs[1:], value)
	if err != nil {
		return nil, err
	}
	target.children = children
	return nodes, nil
}

func xmlDelete(nodes []*xmlNode, segs []segment) ([]*xmlNode, error) {
	if len(segs) == 0 {
		return nil, validationErr("cannot delete the document root")
	}
	seg := segs[0]
	var idxs []int
	for i, n := range nodes {
		if n.kind == "element" && n.name.Local == seg.key {
			idxs = append(idxs, i)
		}
	}
	if len(idxs) == 0 {
		return nil, validationErr("element not found: %s", seg.key)
	}
	pick := seg.index
	if pick >= len(idxs) {
		if seg.hasIndex {
			return nil, validationErr("element %s[%d] not found", seg.key, seg.index)
		}
		pick = len(idxs) - 1
	}
	at := idxs[pick]
	target := nodes[at]
	if seg.attr != "" {
		if len(segs) != 1 {
			return nil, validationErr("attribute must be the final path segment")
		}
		removed := false
		for i := range target.attrs {
			if target.attrs[i].Name.Local == seg.attr {
				target.attrs = append(target.attrs[:i], target.attrs[i+1:]...)
				removed = true
				break
			}
		}
		if !removed {
			return nil, validationErr("attribute not found: %s", seg.attr)
		}
		return nodes, nil
	}
	if len(segs) == 1 {
		return append(nodes[:at], nodes[at+1:]...), nil
	}
	children, err := xmlDelete(target.children, segs[1:])
	if err != nil {
		return nil, err
	}
	target.children = children
	return nodes, nil
}

func editXML(cur []byte, segs []segment, req StructuredEditRequest) ([]byte, error) {
	nodes, err := parseXMLDocument(cur)
	if err != nil {
		return nil, validationErr("invalid XML: %v", err)
	}
	// Paths are relative to the document root element unless they start with
	// the root element's own name ("config.server.host" targets the root).
	var root *xmlNode
	for _, n := range nodes {
		if n.kind == "element" {
			root = n
			break
		}
	}
	if root != nil && segs[0].key != root.name.Local {
		if req.Delete {
			children, derr := xmlDelete(root.children, segs)
			if derr != nil {
				return nil, derr
			}
			root.children = children
		} else {
			children, serr := xmlSet(root.children, segs, req.Value)
			if serr != nil {
				return nil, serr
			}
			root.children = children
		}
	} else if req.Delete {
		nodes, err = xmlDelete(nodes, segs)
		if err != nil {
			return nil, err
		}
	} else {
		nodes, err = xmlSet(nodes, segs, req.Value)
		if err != nil {
			return nil, err
		}
	}
	out := renderXML(nodes)
	if _, err := parseXMLDocument(out); err != nil {
		return nil, validationErr("rendered XML is invalid: %v", err)
	}
	return out, nil
}

// StructuredKeys returns sorted top-level keys of a JSON/YAML document,
// used by tests and previews.
func StructuredKeys(format string, data []byte) []string {
	v, ok := parseStructured(format, data)
	if !ok {
		return nil
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
