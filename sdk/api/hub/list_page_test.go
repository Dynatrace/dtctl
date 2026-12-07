package hub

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

// hubRequests records the query of every request a list server answered, and
// the page size it served.
type hubRequests struct {
	mu      sync.Mutex
	queries []url.Values
	sizes   []int
}

func (r *hubRequests) all() ([]url.Values, []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]url.Values(nil), r.queries...), append([]int(nil), r.sizes...)
}

// hubListServer serves n items under itemsKey at path the way the Hub API
// pages: page-size on the first request only (20 when it is missing), a page
// key that carries the position and the page size, and HTTP 400 for
// page-size combined with page-key. withTotal decides whether a response
// carries totalCount.
func hubListServer(t *testing.T, path, itemsKey string, n int, withTotal bool, item func(i int) any, rec *hubRequests) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// Simulate API constraint: page-size must not be combined with page-key
		if q.Get("page-size") != "" && q.Get("page-key") != "" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, `{"error":{"code":400,"message":"Constraints violated."}}`)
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
		items := []any{}
		for i := start; i < end; i++ {
			items = append(items, item(i))
		}
		resp := map[string]any{itemsKey: items}
		if withTotal {
			resp["totalCount"] = n
		}
		if end < n {
			resp["nextPageKey"] = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	return mux
}

// pageOf is one page of either list, reduced to its ids.
type pageOf struct {
	ids   []string
	next  *httpclient.Cursor
	total *int
}

// hubList is one Hub list under test: where it is served, under which JSON
// key, and how to page it.
type hubList struct {
	name     string
	path     string
	itemsKey string
	item     func(i int) any
	page     func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error)
}

const releasesOf = "com.example.extension"

func hubLists() []hubList {
	return []hubList{
		{
			name:     "extensions",
			path:     "/platform/hub/v1/catalog/extensions",
			itemsKey: "items",
			item:     func(i int) any { return HubExtension{ID: fmt.Sprintf("id-%02d", i)} },
			page: func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error) {
				res, err := h.ListExtensionsPage(context.Background(), chunk, start, limit)
				p := pageOf{next: res.Next, total: res.TotalCount}
				for _, e := range res.Items {
					p.ids = append(p.ids, e.ID)
				}
				return p, err
			},
		},
		{
			name:     "releases",
			path:     "/platform/hub/v1/catalog/extensions/" + releasesOf + "/releases",
			itemsKey: "releases",
			item:     func(i int) any { return HubExtensionRelease{Version: fmt.Sprintf("id-%02d", i)} },
			page: func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error) {
				res, err := h.ListExtensionReleasesPage(context.Background(), releasesOf, chunk, start, limit)
				p := pageOf{next: res.Next, total: res.TotalCount}
				for _, r := range res.Items {
					p.ids = append(p.ids, r.Version)
				}
				return p, err
			},
		},
	}
}

func (l hubList) serve(t *testing.T, n int) (*Handler, *hubRequests) {
	t.Helper()
	rec := &hubRequests{}
	return NewHandler(newTestClient(t, hubListServer(t, l.path, l.itemsKey, n, true, l.item, rec))), rec
}

// walk continues from start with limit until the list ends and returns the
// ids in the order they came, failing on a page larger than limit.
func (l hubList) walk(t *testing.T, h *Handler, start httpclient.Cursor, limit int) []string {
	t.Helper()
	var ids []string
	cursor := start
	for range 100 {
		page, err := l.page(h, 500, cursor, limit)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.ids) > limit {
			t.Fatalf("page has %d items, want at most %d", len(page.ids), limit)
		}
		if page.total == nil {
			t.Fatal("TotalCount is nil, want the API's count")
		}
		ids = append(ids, page.ids...)
		if page.next == nil {
			return ids
		}
		cursor = *page.next
	}
	t.Fatal("list did not end after 100 pages")
	return nil
}

// assertOnlyPaging checks that no request carries anything but its one paging
// parameter: these lists have no server-side filter.
func assertOnlyPaging(t *testing.T, queries []url.Values) {
	t.Helper()
	for i, q := range queries {
		if len(q) != 1 || (q.Get("page-size") == "" && q.Get("page-key") == "") {
			t.Errorf("request %d = %q, want exactly one of page-size or page-key", i, q.Encode())
		}
	}
}

func assertEveryItemOnce(t *testing.T, ids []string, from, n int) {
	t.Helper()
	if len(ids) != n-from {
		t.Fatalf("got %d items, want %d: %v", len(ids), n-from, ids)
	}
	for i, id := range ids {
		if want := fmt.Sprintf("id-%02d", from+i); id != want {
			t.Fatalf("item %d = %s, want %s (every item once, in order): %v", i, id, want, ids)
		}
	}
}

func TestListPage_LimitCostsOneRequest(t *testing.T) {
	for _, l := range hubLists() {
		t.Run(l.name, func(t *testing.T) {
			h, rec := l.serve(t, 1000)

			page, err := l.page(h, 500, httpclient.Cursor{}, 50)
			if err != nil {
				t.Fatal(err)
			}
			queries, _ := rec.all()
			if len(page.ids) != 50 || len(queries) != 1 {
				t.Fatalf("got %d items in %d requests, want 50 in 1", len(page.ids), len(queries))
			}
			if got := queries[0].Get("page-size"); got != "50" {
				t.Errorf("page-size = %q, want 50 (the limit, not the chunk size)", got)
			}
			assertOnlyPaging(t, queries)
			if page.next == nil || page.next.Key != "50:50" || page.next.PageSize != 50 || page.next.Skip != 0 {
				t.Fatalf("Next = %+v, want the API's key for item 50 at page size 50", page.next)
			}
			if page.total == nil || *page.total != 1000 {
				t.Errorf("TotalCount = %v, want 1000", page.total)
			}
		})
	}
}

func TestListPage_ContinuingReturnsEveryItemOnce(t *testing.T) {
	for _, l := range hubLists() {
		t.Run(l.name, func(t *testing.T) {
			h, rec := l.serve(t, 23)

			assertEveryItemOnce(t, l.walk(t, h, httpclient.Cursor{}, 3), 0, 23)

			queries, sizes := rec.all()
			if len(queries) != 8 {
				t.Errorf("walk took %d requests, want 8 (one per page of 3)", len(queries))
			}
			for i, size := range sizes {
				if size > 3 {
					t.Errorf("request %d (%s) asked for %d items, want at most 3", i, queries[i].Encode(), size)
				}
			}
			assertOnlyPaging(t, queries)
		})
	}
}

func TestListPage_ContinuesInsideAWiderPage(t *testing.T) {
	for _, l := range hubLists() {
		t.Run(l.name, func(t *testing.T) {
			h, rec := l.serve(t, 23)

			first, err := l.page(h, 500, httpclient.Cursor{}, 5)
			if err != nil {
				t.Fatal(err)
			}
			if first.next == nil {
				t.Fatal("Next is nil after 5 of 23 items")
			}
			// Pages of 3 out of API pages of 5: a cursor stops inside a page
			// and the next call fetches that page again at the size it had.
			assertEveryItemOnce(t, l.walk(t, h, *first.next, 3), 5, 23)

			queries, sizes := rec.all()
			for i, size := range sizes {
				if size != 5 {
					t.Errorf("request %d (%s) asked for %d items, want the cursor's page size 5", i, queries[i].Encode(), size)
				}
			}
			assertOnlyPaging(t, queries)
		})
	}
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	for _, l := range hubLists() {
		t.Run(l.name, func(t *testing.T) {
			h, _ := l.serve(t, 30)

			page, err := l.page(h, 500, httpclient.Cursor{Key: "20:20", PageSize: 20}, 20)
			if err != nil {
				t.Fatal(err)
			}
			if len(page.ids) != 10 || page.next != nil {
				t.Fatalf("got %d items, Next %+v; want the last 10 and no Next", len(page.ids), page.next)
			}
			if page.total == nil || *page.total != 30 {
				t.Errorf("TotalCount = %v, want 30", page.total)
			}
		})
	}
}

func TestListPage_NoTotalWhenTheAPIGivesNone(t *testing.T) {
	for _, l := range hubLists() {
		t.Run(l.name, func(t *testing.T) {
			rec := &hubRequests{}
			h := NewHandler(newTestClient(t, hubListServer(t, l.path, l.itemsKey, 30, false, l.item, rec)))

			page, err := l.page(h, 500, httpclient.Cursor{}, 10)
			if err != nil {
				t.Fatal(err)
			}
			if page.total != nil {
				t.Errorf("TotalCount = %d, want nil for a response without totalCount", *page.total)
			}
		})
	}
}

func TestListExtensionsAndReleases_RequestsAreUnchanged(t *testing.T) {
	type listed struct {
		count, total int
		next         string
	}
	full := map[string]func(h *Handler, chunk int64) (listed, error){
		"extensions": func(h *Handler, chunk int64) (listed, error) {
			r, err := h.ListExtensions(context.Background(), "", chunk)
			if err != nil {
				return listed{}, err
			}
			return listed{len(r.Items), r.TotalCount, r.NextPageKey}, nil
		},
		"releases": func(h *Handler, chunk int64) (listed, error) {
			r, err := h.ListExtensionReleases(context.Background(), releasesOf, chunk)
			if err != nil {
				return listed{}, err
			}
			return listed{len(r.Items), r.TotalCount, r.NextPageKey}, nil
		},
	}

	for _, l := range hubLists() {
		t.Run(l.name+"/chunked walks every page", func(t *testing.T) {
			h, rec := l.serve(t, 23)

			got, err := full[l.name](h, 10)
			if err != nil {
				t.Fatal(err)
			}
			if got != (listed{23, 23, ""}) {
				t.Errorf("got %+v, want 23 items, total 23 and no next key", got)
			}
			queries, _ := rec.all()
			var paging []string
			for _, q := range queries {
				paging = append(paging, q.Encode())
			}
			want := []string{"page-size=10", "page-key=10%3A10", "page-key=20%3A10"}
			if strings.Join(paging, "\n") != strings.Join(want, "\n") {
				t.Errorf("requests =\n%s\nwant\n%s", strings.Join(paging, "\n"), strings.Join(want, "\n"))
			}
		})

		// Both lists always returned the first page alone, without its key.
		t.Run(l.name+"/chunk 0 is the first page only", func(t *testing.T) {
			h, rec := l.serve(t, 45)

			got, err := full[l.name](h, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != (listed{20, 45, ""}) {
				t.Errorf("got %+v, want 20 items, total 45 and no next key", got)
			}
			queries, _ := rec.all()
			if len(queries) != 1 || len(queries[0]) != 0 {
				t.Fatalf("requests = %v, want one without parameters", queries)
			}
		})
	}
}

func TestListExtensions_SearchFiltersTheWholeList(t *testing.T) {
	rec := &hubRequests{}
	item := func(i int) any {
		return HubExtension{ID: fmt.Sprintf("id-%02d", i), Name: fmt.Sprintf("Extension %d", i)}
	}
	h := NewHandler(newTestClient(t, hubListServer(t, "/platform/hub/v1/catalog/extensions", "items", 23, true, item, rec)))

	// "id-1" matches id-10 … id-19, spread over the second and third pages of 7.
	list, err := h.ListExtensions(context.Background(), "ID-1", 7)
	if err != nil {
		t.Fatal(err)
	}
	queries, _ := rec.all()
	if len(queries) != 4 {
		t.Errorf("search took %d requests, want all 4 pages", len(queries))
	}
	if len(list.Items) != 10 || list.TotalCount != 10 {
		t.Fatalf("got %d matches, total %d; want 10 and 10", len(list.Items), list.TotalCount)
	}
	if list.Items[0].ID != "id-10" || list.Items[9].ID != "id-19" {
		t.Errorf("matches run %s … %s, want id-10 … id-19", list.Items[0].ID, list.Items[9].ID)
	}
}
