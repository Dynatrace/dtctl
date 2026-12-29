package gcpconnection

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

// settingsListServer serves n GCP connections the way the Settings objects API
// does: 100 per page unless pageSize asks otherwise, a page key that embeds
// the position and the page size, and HTTP 400 when nextPageKey comes with any
// other parameter.
func settingsListServer(t *testing.T, n int, requests *[]url.Values) http.HandlerFunc {
	t.Helper()
	var mu sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		*requests = append(*requests, q)
		mu.Unlock()

		start, size := 0, 100
		if key := q.Get("nextPageKey"); key != "" {
			// AGENTS.md constraint guard: the Settings API rejects every other
			// parameter alongside nextPageKey.
			for _, p := range []string{"pageSize", "schemaIds", "scopes", "fields"} {
				if q.Get(p) != "" {
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprintf(w, `{"error":{"code":400,"message":"%s must not be used in combination with nextPageKey"}}`, p)
					return
				}
			}
			pos, sz, _ := strings.Cut(key, ":")
			start, _ = strconv.Atoi(pos)
			size, _ = strconv.Atoi(sz)
		} else {
			if got := q.Get("schemaIds"); got != SchemaID {
				t.Errorf("first page schemaIds = %q, want %q", got, SchemaID)
			}
			if got := q.Get("fields"); got != listFields {
				t.Errorf("first page fields = %q, want %q", got, listFields)
			}
			if s := q.Get("pageSize"); s != "" {
				size, _ = strconv.Atoi(s)
			}
		}

		end := min(start+size, n)
		resp := ListResponse{TotalCount: n}
		for i := start; i < end; i++ {
			resp.Items = append(resp.Items, GCPConnection{
				ObjectID: fmt.Sprintf("obj-%d", i),
				Value:    Value{Name: fmt.Sprintf("conn-%d", i), Type: TypeServiceAccountImpersonation},
			})
		}
		if end < n {
			resp.NextPageKey = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	}
}

func TestListPage_LimitCostsOneRequest(t *testing.T) {
	var requests []url.Values
	h, server := newHandler(t, settingsListServer(t, 1200, &requests))
	defer server.Close()

	page, err := h.ListPage(context.Background(), httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 50 || len(requests) != 1 {
		t.Fatalf("got %d items in %d requests, want 50 in 1", len(page.Items), len(requests))
	}
	if got := requests[0].Get("pageSize"); got != "50" {
		t.Errorf("pageSize = %q, want 50", got)
	}
	if page.Next == nil {
		t.Fatal("Next = nil, want the position after item 50")
	}
	if page.TotalCount == nil || *page.TotalCount != 1200 {
		t.Errorf("TotalCount = %v, want 1200", page.TotalCount)
	}
	if page.Items[0].Name != "conn-0" || page.Items[0].Type != TypeServiceAccountImpersonation {
		t.Errorf("first item = %+v, want the flattened name and type", page.Items[0])
	}
}

func TestListPage_LimitAboveMaxCapsPageSize(t *testing.T) {
	var requests []url.Values
	h, server := newHandler(t, settingsListServer(t, 1200, &requests))
	defer server.Close()

	page, err := h.ListPage(context.Background(), httpclient.Cursor{}, 700)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 700 || len(requests) != 2 {
		t.Fatalf("got %d items in %d requests, want 700 in 2", len(page.Items), len(requests))
	}
	if got := requests[0].Get("pageSize"); got != strconv.Itoa(maxSettingsPageSize) {
		t.Errorf("pageSize = %q, want the API maximum %d", got, maxSettingsPageSize)
	}
	if page.Next == nil || page.Next.Skip != 200 {
		t.Fatalf("Next = %+v, want 200 items into the second page", page.Next)
	}
}

func TestListPage_ContinuesWithoutRepeats(t *testing.T) {
	const n = 23
	var requests []url.Values
	h, server := newHandler(t, settingsListServer(t, n, &requests))
	defer server.Close()

	var ids []string
	start := httpclient.Cursor{}
	for pages := 0; ; pages++ {
		if pages > n {
			t.Fatal("ListPage never reached the end of the list")
		}
		page, err := h.ListPage(context.Background(), start, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Items) > 3 {
			t.Fatalf("page %d has %d items, want at most 3", pages, len(page.Items))
		}
		for _, item := range page.Items {
			ids = append(ids, item.ObjectID)
		}
		if page.Next == nil {
			break
		}
		start = *page.Next
	}

	if len(ids) != n {
		t.Fatalf("got %d items, want %d: %v", len(ids), n, ids)
	}
	for i, id := range ids {
		if want := fmt.Sprintf("obj-%d", i); id != want {
			t.Errorf("item %d = %s, want %s", i, id, want)
		}
	}
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	var requests []url.Values
	h, server := newHandler(t, settingsListServer(t, 30, &requests))
	defer server.Close()

	page, err := h.ListPage(context.Background(), httpclient.Cursor{Key: "20:20", PageSize: 20}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 10 || page.Next != nil {
		t.Fatalf("got %d items, Next %+v; want the last 10 and no Next", len(page.Items), page.Next)
	}
}

func TestList_SendsNoPageSize(t *testing.T) {
	var requests []url.Values
	h, server := newHandler(t, settingsListServer(t, 250, &requests))
	defer server.Close()

	items, err := h.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 250 || len(requests) != 3 {
		t.Fatalf("got %d items in %d requests, want 250 in 3", len(items), len(requests))
	}
	for i, q := range requests {
		if q.Has("pageSize") {
			t.Errorf("request %d sent pageSize=%q, want none", i, q.Get("pageSize"))
		}
	}
}
