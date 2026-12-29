package output

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// fakePaging is an output.Paging whose keys name the offset they start at.
type fakePaging struct {
	offset int
	served bool
	next   string
	total  *int
}

func (f fakePaging) Served() (string, *int, bool, error) { return f.next, f.total, f.served, nil }
func (f fakePaging) Offset() int                         { return f.offset }
func (f fakePaging) KeyAt(offset int) (string, error)    { return fmt.Sprintf("key@%d", offset), nil }
func (f fakePaging) Command(key string) string           { return "dtctl get things --page-key " + key }

func pagedIDs(t *testing.T, out []byte) []string {
	t.Helper()
	var items []map[string]any
	if err := json.Unmarshal(out, &items); err != nil {
		t.Fatalf("unmarshal %q: %v", out, err)
	}
	var ids []string
	for _, it := range items {
		ids = append(ids, fmt.Sprint(it["id"]))
	}
	return ids
}

func TestShapingPrinter_InMemoryPageStartsAtOffset(t *testing.T) {
	var got, notices bytes.Buffer
	p := NewShapingPrinter(&JSONPrinter{writer: &got}, ShapeOptions{Limit: 1, Notices: &notices, Paging: fakePaging{offset: 1}})
	if err := p.PrintList(shapeTestDocs()); err != nil {
		t.Fatal(err)
	}
	if ids := pagedIDs(t, got.Bytes()); len(ids) != 1 || ids[0] != "d-2" {
		t.Fatalf("page = %v, want [d-2]", ids)
	}
	want := "Showing items 2-2 of 3. More: dtctl get things --page-key key@2"
	if !strings.Contains(notices.String(), want) {
		t.Errorf("notice = %q, want it to contain %q", notices.String(), want)
	}
}

func TestShapingPrinter_InMemoryLastPageNamesNoNext(t *testing.T) {
	var got, notices bytes.Buffer
	p := NewShapingPrinter(&JSONPrinter{writer: &got}, ShapeOptions{Limit: 2, Notices: &notices, Paging: fakePaging{offset: 2}})
	if err := p.PrintList(shapeTestDocs()); err != nil {
		t.Fatal(err)
	}
	if ids := pagedIDs(t, got.Bytes()); len(ids) != 1 || ids[0] != "d-3" {
		t.Fatalf("page = %v, want [d-3]", ids)
	}
	if notices.Len() != 0 {
		t.Errorf("the last page has no hint, got %q", notices.String())
	}
}

func TestShapingPrinter_ServedPageIsPrintedAsItIs(t *testing.T) {
	total := 20000
	var got bytes.Buffer
	ap := NewAgentPrinter(&got, nil)
	p := NewShapingPrinter(ap, ShapeOptions{Limit: 3, Paging: fakePaging{offset: 7, served: true, next: "api-key", total: &total}})
	if err := p.PrintList(shapeTestDocs()); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Result  []map[string]any `json:"result"`
		Context ResponseContext  `json:"context"`
	}
	if err := json.Unmarshal(got.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal %q: %v", got.String(), err)
	}
	if len(resp.Result) != 3 {
		t.Errorf("result has %d items, want the 3 the command fetched (no offset applied)", len(resp.Result))
	}
	c := resp.Context
	if !c.HasMore || c.NextPageKey != "api-key" || c.Next != "dtctl get things --page-key api-key" {
		t.Errorf("context = has_more %v, next_page_key %q, next %q", c.HasMore, c.NextPageKey, c.Next)
	}
	if c.Total == nil || *c.Total != total {
		t.Errorf("context.total = %v, want the API's %d", c.Total, total)
	}
}

func TestShapingPrinter_ServedLastPageHasNoNext(t *testing.T) {
	var got bytes.Buffer
	ap := NewAgentPrinter(&got, nil)
	p := NewShapingPrinter(ap, ShapeOptions{Limit: 3, Paging: fakePaging{served: true}})
	if err := p.PrintList(shapeTestDocs()); err != nil {
		t.Fatal(err)
	}
	c := ap.Context()
	if c.HasMore || c.NextPageKey != "" || c.Next != "" || len(c.Suggestions) != 0 {
		t.Errorf("the last page must report nothing more, got %+v", c)
	}
}
