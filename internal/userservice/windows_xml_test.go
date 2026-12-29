package userservice

import (
	"encoding/xml"
	"testing"
)

func TestWindowsTaskEncoding(t *testing.T) {
	m, _ := newTestManager(t, "windows", &fakeRunner{})
	data, err := m.Render()
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		XMLName xml.Name `xml:"Task"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
}
