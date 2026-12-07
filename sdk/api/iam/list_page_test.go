package iam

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

// iamRequests records the query of every request a list server answered, and
// the page size it served.
type iamRequests struct {
	mu      sync.Mutex
	queries []url.Values
	sizes   []int
}

func (r *iamRequests) all() ([]url.Values, []int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]url.Values(nil), r.queries...), append([]int(nil), r.sizes...)
}

// iamListServer serves n items of one IAM collection the way the IAM API
// pages: page-size on the first request only (20 when it is missing), a page
// key that carries the position and the page size, and HTTP 400 for
// page-size combined with page-key.
func iamListServer(t *testing.T, collection string, n int, item func(i int) any, rec *iamRequests) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/iam/v1/organizational-levels/environment/127/"+collection, func(w http.ResponseWriter, r *http.Request) {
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
		results := []any{}
		for i := start; i < end; i++ {
			results = append(results, item(i))
		}
		resp := map[string]any{"results": results, "totalCount": n}
		if end < n {
			resp["nextPageKey"] = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	})
	return mux
}

// pageOf is one page of either collection, reduced to its ids.
type pageOf struct {
	ids   []string
	next  *httpclient.Cursor
	total *int
}

// iamList is one IAM collection under test: how to serve it, how to page it,
// and the filters every request has to carry.
type iamList struct {
	collection string
	item       func(i int) any
	page       func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error)
	filters    url.Values
}

var iamUUIDs = []string{"id-1", "id-2"}

func iamLists() []iamList {
	return []iamList{
		{
			collection: "users",
			item:       func(i int) any { return User{UID: fmt.Sprintf("id-%02d", i)} },
			page: func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error) {
				res, err := h.ListUsersPage(context.Background(), "ali", iamUUIDs, chunk, start, limit)
				p := pageOf{next: res.Next, total: res.TotalCount}
				for _, u := range res.Items {
					p.ids = append(p.ids, u.UID)
				}
				return p, err
			},
			filters: url.Values{"partialString": {"ali"}, "uuid": {"id-1,id-2"}},
		},
		{
			collection: "groups",
			item:       func(i int) any { return Group{UUID: fmt.Sprintf("id-%02d", i)} },
			page: func(h *Handler, chunk int64, start httpclient.Cursor, limit int) (pageOf, error) {
				res, err := h.ListGroupsPage(context.Background(), "adm", iamUUIDs, chunk, start, limit)
				p := pageOf{next: res.Next, total: res.TotalCount}
				for _, g := range res.Items {
					p.ids = append(p.ids, g.UUID)
				}
				return p, err
			},
			filters: url.Values{"partialGroupName": {"adm"}, "uuid": {"id-1,id-2"}},
		},
	}
}

func (l iamList) serve(t *testing.T, n int) (*Handler, *iamRequests) {
	t.Helper()
	rec := &iamRequests{}
	return NewHandler(newTestClient(t, iamListServer(t, l.collection, n, l.item, rec))), rec
}

// walk continues from start with limit until the list ends and returns the
// ids in the order they came, failing on a page larger than limit.
func (l iamList) walk(t *testing.T, h *Handler, start httpclient.Cursor, limit int) []string {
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

func (l iamList) assertFiltersOnEveryRequest(t *testing.T, queries []url.Values) {
	t.Helper()
	for i, q := range queries {
		for name, want := range l.filters {
			if got := q.Get(name); got != want[0] {
				t.Errorf("request %d (%s) has %s=%q, want %q", i, q.Encode(), name, got, want[0])
			}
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
	for _, l := range iamLists() {
		t.Run(l.collection, func(t *testing.T) {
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
			l.assertFiltersOnEveryRequest(t, queries)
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
	for _, l := range iamLists() {
		t.Run(l.collection, func(t *testing.T) {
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
			l.assertFiltersOnEveryRequest(t, queries)
		})
	}
}

func TestListPage_ContinuesInsideAWiderPage(t *testing.T) {
	for _, l := range iamLists() {
		t.Run(l.collection, func(t *testing.T) {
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
			l.assertFiltersOnEveryRequest(t, queries)
		})
	}
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	for _, l := range iamLists() {
		t.Run(l.collection, func(t *testing.T) {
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

func TestListUsersAndGroups_RequestsAreUnchanged(t *testing.T) {
	type listed struct {
		count int
		total int64
		next  string
	}
	full := map[string]func(h *Handler, chunk int64) (listed, error){
		"users": func(h *Handler, chunk int64) (listed, error) {
			r, err := h.ListUsers(context.Background(), "ali", iamUUIDs, chunk)
			if err != nil {
				return listed{}, err
			}
			return listed{len(r.Results), r.TotalCount, r.NextPageKey}, nil
		},
		"groups": func(h *Handler, chunk int64) (listed, error) {
			r, err := h.ListGroups(context.Background(), "adm", iamUUIDs, chunk)
			if err != nil {
				return listed{}, err
			}
			return listed{len(r.Results), r.TotalCount, r.NextPageKey}, nil
		},
	}

	for _, l := range iamLists() {
		t.Run(l.collection+"/chunked walks every page", func(t *testing.T) {
			h, rec := l.serve(t, 23)

			got, err := full[l.collection](h, 10)
			if err != nil {
				t.Fatal(err)
			}
			if got != (listed{23, 23, ""}) {
				t.Errorf("got %+v, want 23 items, total 23 and no next key", got)
			}
			queries, _ := rec.all()
			var paging []string
			for i, q := range queries {
				paging = append(paging, fmt.Sprintf("page-size=%s page-key=%s", q.Get("page-size"), q.Get("page-key")))
				if len(q) != len(l.filters)+1 {
					t.Errorf("request %d = %s, want the filters and one paging parameter", i, q.Encode())
				}
			}
			want := []string{
				"page-size=10 page-key=",
				"page-size= page-key=10:10",
				"page-size= page-key=20:10",
			}
			if strings.Join(paging, "\n") != strings.Join(want, "\n") {
				t.Errorf("paging =\n%s\nwant\n%s", strings.Join(paging, "\n"), strings.Join(want, "\n"))
			}
			l.assertFiltersOnEveryRequest(t, queries)
		})

		t.Run(l.collection+"/chunk 0 is the first page with its key", func(t *testing.T) {
			h, rec := l.serve(t, 45)

			got, err := full[l.collection](h, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got != (listed{20, 45, "20:20"}) {
				t.Errorf("got %+v, want 20 items, total 45 and next key 20:20", got)
			}
			queries, _ := rec.all()
			if len(queries) != 1 || len(queries[0]) != len(l.filters) {
				t.Fatalf("requests = %v, want one with only the filters", queries)
			}
			l.assertFiltersOnEveryRequest(t, queries)
		})
	}
}
