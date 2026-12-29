// Package render encodes CLI results in the documented output formats
// (Q165). Results go to stdout; diagnostics and progress never do.
package render

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Formats lists the output formats accepted by --output.
var Formats = map[string]bool{
	"table": true, "text": true, "json": true, "jsonl": true, "yaml": true, "csv": true, "markdown": true, "quiet": true,
}

// Options controls encoding.
type Options struct {
	Format  string
	Columns []string // optional explicit column order for tabular formats
}

// Encode renders v in the requested format.
func Encode(v any, opts Options) ([]byte, error) {
	format := opts.Format
	if format == "" {
		format = "table"
	}
	if !Formats[format] {
		return nil, fmt.Errorf("invalid --output value %q", format)
	}
	switch format {
	case "json":
		var b bytes.Buffer
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	case "jsonl":
		var b bytes.Buffer
		rv := reflect.ValueOf(v)
		for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
			if rv.IsNil() {
				break
			}
			rv = rv.Elem()
		}
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false)
		if rv.IsValid() && (rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array) {
			for i := 0; i < rv.Len(); i++ {
				if err := enc.Encode(rv.Index(i).Interface()); err != nil {
					return nil, err
				}
			}
		} else if err := enc.Encode(v); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	case "yaml":
		generic, err := toGeneric(v)
		if err != nil {
			return nil, err
		}
		return yaml.Marshal(generic)
	}
	cols, rows, err := tabular(v, opts.Columns)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	switch format {
	case "csv":
		w := csv.NewWriter(&b)
		if len(cols) > 0 {
			if err := w.Write(cols); err != nil {
				return nil, err
			}
		}
		for _, row := range rows {
			if err := w.Write(row); err != nil {
				return nil, err
			}
		}
		w.Flush()
		return b.Bytes(), w.Error()
	case "markdown":
		writeMarkdown(&b, cols, rows)
		return b.Bytes(), nil
	case "table":
		writeTable(&b, cols, rows)
		return b.Bytes(), nil
	case "text":
		writeText(&b, cols, rows)
		return b.Bytes(), nil
	case "quiet":
		writeQuiet(&b, rows)
		return b.Bytes(), nil
	}
	return nil, fmt.Errorf("invalid --output value %q", format)
}

func toGeneric(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// tabular converts records (structs or maps, single or slice) into ordered
// columns and string rows. Struct field order and json tags are honored.
func tabular(v any, wanted []string) ([]string, [][]string, error) {
	if v == nil {
		return wanted, nil, nil
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer || rv.Kind() == reflect.Interface {
		if rv.IsNil() {
			return wanted, nil, nil
		}
		rv = rv.Elem()
	}
	var elems []reflect.Value
	switch rv.Kind() {
	case reflect.Slice, reflect.Array:
		for i := 0; i < rv.Len(); i++ {
			elems = append(elems, rv.Index(i))
		}
	case reflect.Struct, reflect.Map:
		elems = []reflect.Value{rv}
	default:
		elems = []reflect.Value{reflect.ValueOf(fmt.Sprint(v))}
	}
	if len(elems) == 0 {
		return wanted, nil, nil
	}
	// Determine columns from the first structured element.
	var natural []string
	if len(wanted) == 0 {
		keys := map[string]bool{}
		for _, el := range elems {
			for _, k := range rowKeys(el) {
				keys[k] = true
			}
		}
		natural = orderedKeys(elems[0], keys)
	} else {
		natural = append([]string(nil), wanted...)
	}
	rows := make([][]string, 0, len(elems))
	for _, el := range elems {
		m := rowMap(el)
		row := make([]string, len(natural))
		for i, k := range natural {
			row[i] = m[k]
		}
		rows = append(rows, row)
	}
	return natural, rows, nil
}

func rowKeys(v reflect.Value) []string {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		var out []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name := fieldName(f)
			if name != "" && name != "-" {
				out = append(out, name)
			}
		}
		return out
	case reflect.Map:
		var out []string
		for _, k := range v.MapKeys() {
			out = append(out, fmt.Sprint(k.Interface()))
		}
		sort.Strings(out)
		return out
	}
	return []string{"value"}
}

func orderedKeys(first reflect.Value, set map[string]bool) []string {
	var out []string
	seen := map[string]bool{}
	// Preserve the first row's natural order, then append keys seen only in
	// later rows in sorted order for deterministic output.
	fv := first
	for fv.Kind() == reflect.Pointer || fv.Kind() == reflect.Interface {
		if fv.IsNil() {
			break
		}
		fv = fv.Elem()
	}
	if fv.IsValid() && (fv.Kind() == reflect.Struct || fv.Kind() == reflect.Map) {
		for _, k := range rowKeys(fv) {
			if set[k] && !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	} else if set["value"] {
		return []string{"value"}
	}
	var rest []string
	for k := range set {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(out, rest...)
}

func fieldName(f reflect.StructField) string {
	tag := f.Tag.Get("json")
	if tag == "" {
		return f.Name
	}
	name := strings.Split(tag, ",")[0]
	return name
}

func rowMap(v reflect.Value) map[string]string {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return map[string]string{}
		}
		v = v.Elem()
	}
	out := map[string]string{}
	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name := fieldName(f)
			if name == "" || name == "-" {
				continue
			}
			out[name] = cell(v.Field(i))
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			out[fmt.Sprint(iter.Key().Interface())] = cell(iter.Value())
		}
	default:
		out["value"] = cell(v)
	}
	return out
}

func cell(v reflect.Value) string {
	if !v.IsValid() {
		return ""
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.String:
		return v.String()
	case reflect.Bool:
		return strconv.FormatBool(v.Bool())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(v.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(v.Uint(), 10)
	case reflect.Float32, reflect.Float64:
		return strconv.FormatFloat(v.Float(), 'f', -1, 64)
	}
	b, err := json.Marshal(v.Interface())
	if err != nil {
		return fmt.Sprint(v.Interface())
	}
	return string(b)
}

func writeTable(w io.Writer, cols []string, rows [][]string) {
	if len(cols) == 0 {
		return
	}
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = len(c)
	}
	for _, row := range rows {
		for i := range cols {
			if i < len(row) && len(row[i]) > widths[i] {
				widths[i] = len(row[i])
			}
		}
	}
	writeRow := func(cells []string) {
		var b strings.Builder
		for i := range cols {
			if i > 0 {
				b.WriteString("  ")
			}
			val := ""
			if i < len(cells) {
				val = cells[i]
			}
			if i == len(cols)-1 {
				b.WriteString(val)
			} else {
				b.WriteString(val)
				b.WriteString(strings.Repeat(" ", widths[i]-len(val)))
			}
		}
		b.WriteString("\n")
		_, _ = io.WriteString(w, b.String())
	}
	writeRow(cols)
	for _, row := range rows {
		writeRow(row)
	}
}

func writeMarkdown(w io.Writer, cols []string, rows [][]string) {
	if len(cols) == 0 {
		return
	}
	esc := func(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", "\\|"), "\n", " ") }
	line := make([]string, len(cols))
	for i, c := range cols {
		line[i] = esc(c)
	}
	_, _ = fmt.Fprintln(w, "| "+strings.Join(line, " | ")+" |")
	sep := make([]string, len(cols))
	for i := range cols {
		sep[i] = "---"
	}
	_, _ = fmt.Fprintln(w, "| "+strings.Join(sep, " | ")+" |")
	for _, row := range rows {
		line = make([]string, len(cols))
		for i := range cols {
			if i < len(row) {
				line[i] = esc(row[i])
			}
		}
		_, _ = fmt.Fprintln(w, "| "+strings.Join(line, " | ")+" |")
	}
}

func writeText(w io.Writer, cols []string, rows [][]string) {
	if len(cols) == 0 {
		return
	}
	if len(cols) == 1 && cols[0] == "value" {
		for _, row := range rows {
			for _, c := range row {
				_, _ = fmt.Fprintln(w, c)
			}
		}
		return
	}
	for ri, row := range rows {
		if ri > 0 {
			_, _ = fmt.Fprintln(w)
		}
		for i, c := range cols {
			val := ""
			if i < len(row) {
				val = row[i]
			}
			if val == "" {
				continue
			}
			_, _ = fmt.Fprintf(w, "%s: %s\n", c, val)
		}
	}
}

func writeQuiet(w io.Writer, rows [][]string) {
	for _, row := range rows {
		if len(row) > 0 {
			_, _ = fmt.Fprintln(w, row[0])
		}
	}
}
