package slo

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// sloRequests records the query of every request a list server answered.
type sloRequests struct {
	mu      sync.Mutex
	queries []url.Values
	sizes   []int
}

func (r *sloRequests) all() ([]url.Values, []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]url.Values(nil), r.queries...), append([]int(nil), r.sizes...)
}

// sloListServer serves n SLOs the way the SLO API pages: page-size on the
// first request only (20 when it is missing), a page key that carries the
// position and the page size, and HTTP 400 for page-size combined with
// page-key.
func sloListServer(t *testing.T, n int, rec *sloRequests) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/slo/v1/slos", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// Simulate API constraint: page-size must not be combined with page-key
		if q.Get("page-size") != "" && q.Get("page-key") != "" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"error":{"code":400,"message":"Constraints violated."}}`))
			return
		}
		start, size := 0, 20
		if key := q.Get("page-key"); key != "" {
			s, z, _ := strings.Cut(key, ":")
			start, _ = strconv.Atoi(s)
			size, _ = strconv.Atoi(z)
		} else if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		rec.mu.Lock()
		rec.queries = append(rec.queries, q)
		rec.sizes = append(rec.sizes, size)
		rec.mu.Unlock()

		end := min(start+size, n)
		resp := SLOList{TotalCount: n}
		for i := start; i < end; i++ {
			resp.SLOs = append(resp.SLOs, SLO{ID: fmt.Sprintf("slo-%02d", i)})
		}
		if end < n {
			resp.NextPageKey = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	return mux
}

const sloFilter = "name~'checkout'"

// walkSLOs continues from start with limit until the list ends and returns
// the ids in the order they came, failing on a page larger than limit.
func walkSLOs(t *testing.T, h *Handler, start httpclient.Cursor, limit int) []string {
	t.Helper()
	var ids []string
	cursor := start
	for range 100 {
		page, err := h.ListPage(context.Background(), sloFilter, 500, cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > limit {
			t.Fatalf("page has %d SLOs, want at most %d", len(page.Items), limit)
		}
		if page.TotalCount == nil {
			t.Fatal("TotalCount is nil, want the API's count")
		}
		for _, s := range page.Items {
			ids = append(ids, s.ID)
		}
		if page.Next == nil {
			return ids
		}
		cursor = *page.Next
	}
	t.Fatal("list did not end after 100 pages")
	return nil
}

func assertEverySLOOnce(t *testing.T, ids []string, from, n int) {
	t.Helper()
	if len(ids) != n-from {
		t.Fatalf("got %d SLOs, want %d: %v", len(ids), n-from, ids)
	}
	for i, id := range ids {
		if want := fmt.Sprintf("slo-%02d", from+i); id != want {
			t.Fatalf("SLO %d = %s, want %s (every SLO once, in order): %v", i, id, want, ids)
		}
	}
}

func assertSLOFilterOnEveryRequest(t *testing.T, queries []url.Values) {
	t.Helper()
	for i, q := range queries {
		if got := q.Get("filter"); got != sloFilter {
			t.Errorf("request %d (%s) has filter %q, want %q", i, q.Encode(), got, sloFilter)
		}
	}
}

func TestListPage_LimitCostsOneRequest(t *testing.T) {
	rec := &sloRequests{}
	h := NewHandler(newTestClient(t, sloListServer(t, 1000, rec)))

	page, err := h.ListPage(context.Background(), sloFilter, 500, httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	queries, _ := rec.all()
	if len(page.Items) != 50 || len(queries) != 1 {
		t.Fatalf("got %d SLOs in %d requests, want 50 in 1", len(page.Items), len(queries))
	}
	if got := queries[0].Get("page-size"); got != "50" {
		t.Errorf("page-size = %q, want 50 (the limit, not the chunk size)", got)
	}
	assertSLOFilterOnEveryRequest(t, queries)
	if page.Next == nil || page.Next.Key != "50:50" || page.Next.PageSize != 50 || page.Next.Skip != 0 {
		t.Fatalf("Next = %+v, want the API's key for SLO 50 at page size 50", page.Next)
	}
	if page.TotalCount == nil || *page.TotalCount != 1000 {
		t.Errorf("TotalCount = %v, want 1000", page.TotalCount)
	}
}

func TestListPage_ContinuingReturnsEverySLOOnce(t *testing.T) {
	rec := &sloRequests{}
	h := NewHandler(newTestClient(t, sloListServer(t, 23, rec)))

	assertEverySLOOnce(t, walkSLOs(t, h, httpclient.Cursor{}, 3), 0, 23)

	queries, sizes := rec.all()
	if len(queries) != 8 {
		t.Errorf("walk took %d requests, want 8 (one per page of 3)", len(queries))
	}
	for i, size := range sizes {
		if size > 3 {
			t.Errorf("request %d (%s) asked for %d SLOs, want at most 3", i, queries[i].Encode(), size)
		}
	}
	assertSLOFilterOnEveryRequest(t, queries)
}

func TestListPage_ContinuesInsideAWiderPage(t *testing.T) {
	rec := &sloRequests{}
	h := NewHandler(newTestClient(t, sloListServer(t, 23, rec)))

	first, err := h.ListPage(context.Background(), sloFilter, 500, httpclient.Cursor{}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if first.Next == nil {
		t.Fatal("Next is nil after 5 of 23 SLOs")
	}
	// Pages of 3 out of API pages of 5: a cursor stops inside a page and the
	// next call fetches that page again at the size it had.
	assertEverySLOOnce(t, walkSLOs(t, h, *first.Next, 3), 5, 23)

	queries, sizes := rec.all()
	for i, size := range sizes {
		if size != 5 {
			t.Errorf("request %d (%s) asked for %d SLOs, want the cursor's page size 5", i, queries[i].Encode(), size)
		}
	}
	assertSLOFilterOnEveryRequest(t, queries)
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	rec := &sloRequests{}
	h := NewHandler(newTestClient(t, sloListServer(t, 30, rec)))

	page, err := h.ListPage(context.Background(), sloFilter, 500, httpclient.Cursor{Key: "20:20", PageSize: 20}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 10 || page.Next != nil {
		t.Fatalf("got %d SLOs, Next %+v; want the last 10 and no Next", len(page.Items), page.Next)
	}
	if page.TotalCount == nil || *page.TotalCount != 30 {
		t.Errorf("TotalCount = %v, want 30", page.TotalCount)
	}
}

func TestList_RequestsAreUnchanged(t *testing.T) {
	t.Run("chunked walks every page", func(t *testing.T) {
		rec := &sloRequests{}
		h := NewHandler(newTestClient(t, sloListServer(t, 23, rec)))

		list, err := h.List(context.Background(), sloFilter, 10)
		if err != nil {
			t.Fatal(err)
		}
		queries, _ := rec.all()
		var got []string
		for _, q := range queries {
			got = append(got, q.Encode())
		}
		want := []string{
			url.Values{"filter": {sloFilter}, "page-size": {"10"}}.Encode(),
			url.Values{"filter": {sloFilter}, "page-key": {"10:10"}}.Encode(),
			url.Values{"filter": {sloFilter}, "page-key": {"20:10"}}.Encode(),
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("requests =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		if len(list.SLOs) != 23 || list.TotalCount != 23 || list.NextPageKey != "" {
			t.Errorf("got %d SLOs, total %d, next key %q; want 23, 23 and none", len(list.SLOs), list.TotalCount, list.NextPageKey)
		}
	})

	t.Run("chunk 0 is the first page with its key", func(t *testing.T) {
		rec := &sloRequests{}
		h := NewHandler(newTestClient(t, sloListServer(t, 45, rec)))

		list, err := h.List(context.Background(), sloFilter, 0)
		if err != nil {
			t.Fatal(err)
		}
		queries, _ := rec.all()
		if len(queries) != 1 || queries[0].Encode() != (url.Values{"filter": {sloFilter}}).Encode() {
			t.Fatalf("requests = %v, want one with only the filter", queries)
		}
		if len(list.SLOs) != 20 || list.TotalCount != 45 || list.NextPageKey != "20:20" {
			t.Errorf("got %d SLOs, total %d, next key %q; want 20, 45 and 20:20", len(list.SLOs), list.TotalCount, list.NextPageKey)
		}
	})
}
