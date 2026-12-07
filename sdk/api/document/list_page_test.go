package document

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// documentListServer serves n dashboards the way the Document API does: a
// page key that holds only the position, page-size on every request (20 when
// it is missing), and the filter dropped unless it is sent again.
func documentListServer(t *testing.T, n int, requests *[]string) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		*requests = append(*requests, r.URL.RawQuery)
		if q.Get("filter") != "type=='dashboard'" {
			t.Errorf("request %q dropped the filter", r.URL.RawQuery)
		}
		start, _ := strconv.Atoi(q.Get("page-key"))
		size := 20
		if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		end := min(start+size, n)
		resp := DocumentList{TotalCount: n}
		for i := start; i < end; i++ {
			resp.Documents = append(resp.Documents, DocumentMetadata{ID: fmt.Sprintf("doc-%d", i), Type: "dashboard"})
		}
		if end < n {
			resp.NextPageKey = strconv.Itoa(end)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func TestListPage_LimitCostsOneRequest(t *testing.T) {
	var requests []string
	h := NewHandler(newTestClient(t, documentListServer(t, 20000, &requests)))

	page, err := h.ListPage(context.Background(), DocumentFilters{Type: "dashboard", ChunkSize: 500}, httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Documents) != 50 || len(requests) != 1 {
		t.Fatalf("got %d documents in %d requests, want 50 in 1", len(page.Documents), len(requests))
	}
	if page.TotalCount != 20000 {
		t.Errorf("TotalCount = %d, want 20000", page.TotalCount)
	}
	if page.Next == nil || page.Next.Key != "50" || page.Next.PageSize != 50 {
		t.Fatalf("Next = %+v, want the API's key for item 50 at page size 50", page.Next)
	}

	next, err := h.ListPage(context.Background(), DocumentFilters{Type: "dashboard", ChunkSize: 500}, *page.Next, 50)
	if err != nil {
		t.Fatal(err)
	}
	if next.Documents[0].ID != "doc-50" || len(next.Documents) != 50 {
		t.Fatalf("second page starts at %s with %d documents, want doc-50 and 50", next.Documents[0].ID, len(next.Documents))
	}
	if got := requests[1]; got != "filter=type%3D%3D%27dashboard%27&page-key=50&page-size=50" {
		t.Errorf("second request = %q, want page-key, page-size and the filter", got)
	}
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	var requests []string
	h := NewHandler(newTestClient(t, documentListServer(t, 30, &requests)))

	page, err := h.ListPage(context.Background(), DocumentFilters{Type: "dashboard", ChunkSize: 500}, httpclient.Cursor{Key: "20", PageSize: 20}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Documents) != 10 || page.Next != nil {
		t.Fatalf("got %d documents, Next %+v; want the last 10 and no Next", len(page.Documents), page.Next)
	}
}

func TestList_WalksEveryPage(t *testing.T) {
	var requests []string
	h := NewHandler(newTestClient(t, documentListServer(t, 45, &requests)))

	list, err := h.List(context.Background(), DocumentFilters{Type: "dashboard", ChunkSize: 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Documents) != 45 || len(requests) != 3 {
		t.Fatalf("got %d documents in %d requests, want 45 in 3", len(list.Documents), len(requests))
	}
	if list.NextPageKey != "" {
		t.Errorf("NextPageKey = %q, want empty for a full list", list.NextPageKey)
	}
}

func TestList_ChunkSizeZeroIsFirstPageOnly(t *testing.T) {
	var requests []string
	h := NewHandler(newTestClient(t, documentListServer(t, 45, &requests)))

	list, err := h.List(context.Background(), DocumentFilters{Type: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Documents) != 20 || len(requests) != 1 {
		t.Fatalf("got %d documents in %d requests, want the API's default page once", len(list.Documents), len(requests))
	}
	if list.NextPageKey != "20" {
		t.Errorf("NextPageKey = %q, want the first page's key", list.NextPageKey)
	}
}
