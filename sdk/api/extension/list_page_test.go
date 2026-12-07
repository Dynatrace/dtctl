package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

const testMonitoringConfigsPath = "/platform/extensions/v2/extensions/com.example.ext/monitoring-configurations"

// keyListServer serves n items at path the way the Extensions 2.0 API does:
// page-size on the first page only (20 when it is missing, at most 100), a
// next-page-key ("<position>:<size>") that embeds the page size, and a 400
// when page-size is sent next to it. Filters are free to come on every page.
func keyListServer(t *testing.T, path string, n int, item func(i int) any, requests *[]url.Values) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		*requests = append(*requests, q)

		// Simulate API constraint: page-size must not be combined with next-page-key
		if q.Get("page-size") != "" && q.Get("next-page-key") != "" {
			t.Errorf("request %q sends page-size with next-page-key", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"Constraints violated."}}`)
			return
		}

		start, size := 0, 20
		if key := q.Get("next-page-key"); key != "" {
			pos, sz, _ := strings.Cut(key, ":")
			start, _ = strconv.Atoi(pos)
			size, _ = strconv.Atoi(sz)
		} else if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		if size > maxPageSize {
			t.Errorf("page size %d is above the API's maximum", size)
		}

		end := min(start+size, n)
		items := []any{}
		for i := start; i < end; i++ {
			items = append(items, item(i))
		}
		resp := map[string]any{"items": items, "totalCount": n}
		if end < n {
			resp["nextPageKey"] = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func extensionItem(i int) any {
	return Extension{ExtensionName: fmt.Sprintf("com.example.ext-%d", i), Version: "1.0.0"}
}

func monitoringConfigItem(i int) any {
	version := "1.0.0"
	if i%2 == 1 {
		version = "2.0.0"
	}
	return MonitoringConfiguration{
		ObjectID: fmt.Sprintf("cfg-%d", i),
		Scope:    "environment",
		Value:    json.RawMessage(fmt.Sprintf(`{"version":%q}`, version)),
	}
}

// pageLister is ListPage or ListMonitoringConfigurationsPage, with the item
// type's identity reduced to a string.
type pageLister func(ctx context.Context, chunk int64, start httpclient.Cursor, limit int) ([]string, *httpclient.Cursor, *int, error)

func extensionPages(h *Handler) pageLister {
	return func(ctx context.Context, chunk int64, start httpclient.Cursor, limit int) ([]string, *httpclient.Cursor, *int, error) {
		page, err := h.ListPage(ctx, chunk, start, limit)
		var ids []string
		for _, e := range page.Items {
			ids = append(ids, e.ExtensionName)
		}
		return ids, page.Next, page.TotalCount, err
	}
}

func monitoringConfigPages(h *Handler) pageLister {
	return func(ctx context.Context, chunk int64, start httpclient.Cursor, limit int) ([]string, *httpclient.Cursor, *int, error) {
		page, err := h.ListMonitoringConfigurationsPage(ctx, "com.example.ext", chunk, start, limit)
		var ids []string
		for _, m := range page.Items {
			if m.Type != "extension_monitoring_config" || m.ExtensionName != "com.example.ext" {
				return nil, nil, nil, fmt.Errorf("%s: Type %q, ExtensionName %q not populated", m.ObjectID, m.Type, m.ExtensionName)
			}
			ids = append(ids, m.ObjectID)
		}
		return ids, page.Next, page.TotalCount, err
	}
}

var pageListCases = []struct {
	name   string
	path   string
	item   func(int) any
	id     func(int) string
	lister func(*Handler) pageLister
	// filter is the parameter the API ignores and the page function must not send.
	filter string
}{
	{"extensions", "/platform/extensions/v2/extensions", extensionItem,
		func(i int) string { return fmt.Sprintf("com.example.ext-%d", i) }, extensionPages, "name"},
	{"monitoring configurations", testMonitoringConfigsPath, monitoringConfigItem,
		func(i int) string { return fmt.Sprintf("cfg-%d", i) }, monitoringConfigPages, "version"},
}

func TestListPages_LimitCostsOneRequest(t *testing.T) {
	for _, tc := range pageListCases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []url.Values
			list := tc.lister(NewHandler(newTestClient(t, keyListServer(t, tc.path, 20000, tc.item, &requests))))

			ids, next, total, err := list(context.Background(), 500, httpclient.Cursor{}, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) != 50 || len(requests) != 1 {
				t.Fatalf("got %d items in %d requests, want 50 in 1", len(ids), len(requests))
			}
			if got := requests[0].Get("page-size"); got != "50" {
				t.Errorf("page-size = %q, want 50", got)
			}
			if requests[0].Has(tc.filter) {
				t.Errorf("request %q sends %s, which the page function takes no value for", requests[0].Encode(), tc.filter)
			}
			if total == nil || *total != 20000 {
				t.Errorf("TotalCount = %v, want 20000", total)
			}
			if next == nil || next.Key != "50:50" || next.PageSize != 50 {
				t.Fatalf("Next = %+v, want the API's key for item 50 at page size 50", next)
			}

			ids, _, _, err = list(context.Background(), 500, *next, 50)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) != 50 || ids[0] != tc.id(50) {
				t.Fatalf("second page has %d items from %v, want 50 from %s", len(ids), ids, tc.id(50))
			}
			if got := requests[1].Encode(); got != "next-page-key=50%3A50" {
				t.Errorf("second request = %q, want only next-page-key", got)
			}
		})
	}
}

func TestListPages_ChunkIsCappedAtTheAPIMaximum(t *testing.T) {
	for _, tc := range pageListCases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []url.Values
			list := tc.lister(NewHandler(newTestClient(t, keyListServer(t, tc.path, 20000, tc.item, &requests))))

			ids, next, _, err := list(context.Background(), 500, httpclient.Cursor{}, 150)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) != 150 || len(requests) != 2 {
				t.Fatalf("got %d items in %d requests, want 150 in 2", len(ids), len(requests))
			}
			if got := requests[0].Get("page-size"); got != "100" {
				t.Errorf("page-size = %q, want the cap of 100", got)
			}
			if next == nil || next.Key != "100:100" || next.Skip != 50 || next.PageSize != 100 {
				t.Errorf("Next = %+v, want 50 into the page at 100", next)
			}
		})
	}
}

func TestListPages_ContinuingReturnsEveryItemOnce(t *testing.T) {
	for _, tc := range pageListCases {
		for _, chunk := range []int64{500, 2, 0} {
			t.Run(fmt.Sprintf("%s chunk %d", tc.name, chunk), func(t *testing.T) {
				var requests []url.Values
				list := tc.lister(NewHandler(newTestClient(t, keyListServer(t, tc.path, 23, tc.item, &requests))))

				seen := map[string]int{}
				var cursor httpclient.Cursor
				for pages := 0; ; pages++ {
					if pages > 23 {
						t.Fatal("list never ended")
					}
					ids, next, total, err := list(context.Background(), chunk, cursor, 3)
					if err != nil {
						t.Fatal(err)
					}
					if total == nil || *total != 23 {
						t.Errorf("TotalCount = %v, want 23", total)
					}
					// A page with a Next is full, except in single-page mode
					// (chunk 0), which stops at the end of the API's page.
					if next != nil && (len(ids) == 0 || len(ids) > 3 || chunk > 0 && len(ids) != 3) {
						t.Errorf("page with a Next has %d items, want 3", len(ids))
					}
					for _, id := range ids {
						seen[id]++
					}
					if next == nil {
						break
					}
					cursor = *next
				}
				for i := range 23 {
					if seen[tc.id(i)] != 1 {
						t.Errorf("%s returned %d times, want once", tc.id(i), seen[tc.id(i)])
					}
				}
				if len(seen) != 23 {
					t.Errorf("got %d distinct items, want 23", len(seen))
				}
			})
		}
	}
}

func TestListPages_LastPageHasNoNext(t *testing.T) {
	for _, tc := range pageListCases {
		t.Run(tc.name, func(t *testing.T) {
			var requests []url.Values
			list := tc.lister(NewHandler(newTestClient(t, keyListServer(t, tc.path, 30, tc.item, &requests))))

			ids, next, _, err := list(context.Background(), 500, httpclient.Cursor{Key: "20:20", PageSize: 20}, 20)
			if err != nil {
				t.Fatal(err)
			}
			if len(ids) != 10 || next != nil {
				t.Fatalf("got %d items, Next %+v; want the last 10 and no Next", len(ids), next)
			}
		})
	}
}

// List keeps sending the name the API ignores, on every page, and filters by
// it in memory over the whole list.
func TestList_NameFiltersTheWholeListInMemory(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, keyListServer(t, "/platform/extensions/v2/extensions", 45, extensionItem, &requests)))

	list, err := h.List(context.Background(), "EXT-1", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 {
		t.Fatalf("got %d requests, want 3", len(requests))
	}
	for _, q := range requests {
		if q.Get("name") != "EXT-1" {
			t.Errorf("request %q dropped the name", q.Encode())
		}
	}
	// ext-1 and ext-10 .. ext-19
	if len(list.Items) != 11 || list.TotalCount != 11 {
		t.Errorf("got %d items, TotalCount %d; want 11 and 11", len(list.Items), list.TotalCount)
	}
}

func TestList_ChunkSizeZeroIsFirstPageOnly(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, keyListServer(t, "/platform/extensions/v2/extensions", 45, extensionItem, &requests)))

	list, err := h.List(context.Background(), "", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 20 || len(requests) != 1 || requests[0].Has("page-size") {
		t.Fatalf("got %d items in %d requests (%v), want the API's default page once", len(list.Items), len(requests), requests)
	}
	if list.TotalCount != 45 || list.NextPageKey != "" {
		t.Errorf("TotalCount %d, NextPageKey %q; want 45 and none", list.TotalCount, list.NextPageKey)
	}
}

// ListMonitoringConfigurations keeps sending the version the API ignores, on
// every page, and filters by it in memory over the whole list.
func TestListMonitoringConfigurations_VersionFiltersTheWholeListInMemory(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, keyListServer(t, testMonitoringConfigsPath, 45, monitoringConfigItem, &requests)))

	list, err := h.ListMonitoringConfigurations(context.Background(), "com.example.ext", "2.0.0", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(requests) != 3 {
		t.Fatalf("got %d requests, want 3", len(requests))
	}
	for _, q := range requests {
		if q.Get("version") != "2.0.0" {
			t.Errorf("request %q dropped the version", q.Encode())
		}
	}
	if len(list.Items) != 22 || list.TotalCount != 22 {
		t.Errorf("got %d items, TotalCount %d; want 22 and 22", len(list.Items), list.TotalCount)
	}
	if list.Items[0].Type != "extension_monitoring_config" || list.Items[0].ExtensionName != "com.example.ext" {
		t.Errorf("Type/ExtensionName not populated: %+v", list.Items[0])
	}
}
