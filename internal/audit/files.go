package audit

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	fileSuffix   = ".jsonl"
	fileDateForm = "20060102"
)

// scanFiles returns the record files of the class in dir in ascending file
// order. Names that do not follow the <class>-<YYYYMMDD>-<n>.jsonl layout
// are ignored.
func scanFiles(dir string, class Class) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type numbered struct {
		path   string
		number int64
	}
	var found []numbered
	for _, e := range entries {
		name := e.Name()
		n, ok := fileNumber(name, class)
		if !ok || !e.Type().IsRegular() {
			continue
		}
		found = append(found, numbered{path: filepath.Join(dir, name), number: n})
	}
	sort.Slice(found, func(i, j int) bool { return found[i].number < found[j].number })
	files := make([]string, len(found))
	for i, f := range found {
		files[i] = f.path
	}
	return files
}

// fileNumber reports whether name follows the <class>-<YYYYMMDD>-<n>.jsonl
// layout and returns n.
func fileNumber(name string, class Class) (int64, bool) {
	prefix := string(class) + "-"
	if !strings.HasPrefix(name, prefix) || !strings.HasSuffix(name, fileSuffix) {
		return 0, false
	}
	date, number, ok := strings.Cut(strings.TrimSuffix(strings.TrimPrefix(name, prefix), fileSuffix), "-")
	n, err := strconv.ParseInt(number, 10, 64)
	if !ok || err != nil || n < 1 {
		return 0, false
	}
	if _, err := time.Parse(fileDateForm, date); err != nil {
		return 0, false
	}
	return n, true
}

// appendFile appends data to path, creating the file when it is missing.
func appendFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, filePerm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// splitLines splits file content into lines without their terminators. A
// trailing newline does not produce an empty last line, so a partial last
// line is returned as it is.
func splitLines(data []byte) [][]byte {
	if len(data) == 0 {
		return nil
	}
	lines := bytes.Split(data, []byte{'\n'})
	if len(lines[len(lines)-1]) == 0 {
		lines = lines[:len(lines)-1]
	}
	return lines
}
