package azuremonitoringconfig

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

// monitoringConfigListServer serves n monitoring configurations the way the
// Extensions 2.0 API does: 20 per page unless page-size asks otherwise, a page
// key that embeds the position and the page size, and HTTP 400 when page-size
// comes with next-page-key.
func monitoringConfigListServer(t *testing.T, n int, requests *[]url.Values) http.HandlerFunc {
	t.Helper()
	var mu sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		mu.Lock()
		*requests = append(*requests, q)
		mu.Unlock()

		// AGENTS.md constraint guard: page-size must not be combined with the
		// page key.
		if q.Get("page-size") != "" && q.Get("next-page-key") != "" {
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

		end := min(start+size, n)
		total := n
		resp := ListResponse{TotalCount: &total}
		for i := start; i < end; i++ {
			resp.Items = append(resp.Items, AzureMonitoringConfig{
				ObjectID: fmt.Sprintf("cfg-%d", i),
				Value:    Value{Description: fmt.Sprintf("config-%d", i), Enabled: true, Version: "1.0.0"},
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
	h, server := newMonitoringHandler(t, monitoringConfigListServer(t, 300, &requests))
	defer server.Close()

	page, err := h.ListPage(context.Background(), httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 50 || len(requests) != 1 {
		t.Fatalf("got %d items in %d requests, want 50 in 1", len(page.Items), len(requests))
	}
	if got := requests[0].Get("page-size"); got != "50" {
		t.Errorf("page-size = %q, want 50", got)
	}
	if page.Next == nil {
		t.Fatal("Next = nil, want the position after item 50")
	}
	if page.TotalCount == nil || *page.TotalCount != 300 {
		t.Errorf("TotalCount = %v, want 300", page.TotalCount)
	}
	if first := page.Items[0]; first.Description != "config-0" || !first.Enabled || first.Version != "1.0.0" {
		t.Errorf("first item = %+v, want the flattened description, enabled and version", first)
	}
}

func TestListPage_LimitAboveMaxCapsPageSize(t *testing.T) {
	var requests []url.Values
	h, server := newMonitoringHandler(t, monitoringConfigListServer(t, 300, &requests))
	defer server.Close()

	page, err := h.ListPage(context.Background(), httpclient.Cursor{}, 150)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 150 || len(requests) != 2 {
		t.Fatalf("got %d items in %d requests, want 150 in 2", len(page.Items), len(requests))
	}
	if got := requests[0].Get("page-size"); got != strconv.Itoa(maxPageSize) {
		t.Errorf("page-size = %q, want the API maximum %d", got, maxPageSize)
	}
	if page.Next == nil || page.Next.Skip != 50 {
		t.Fatalf("Next = %+v, want 50 items into the second page", page.Next)
	}
}

func TestListPage_ContinuesWithoutRepeats(t *testing.T) {
	const n = 23
	var requests []url.Values
	h, server := newMonitoringHandler(t, monitoringConfigListServer(t, n, &requests))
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
		if want := fmt.Sprintf("cfg-%d", i); id != want {
			t.Errorf("item %d = %s, want %s", i, id, want)
		}
	}
}

func TestListPage_LastPageHasNoNext(t *testing.T) {
	var requests []url.Values
	h, server := newMonitoringHandler(t, monitoringConfigListServer(t, 30, &requests))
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
	h, server := newMonitoringHandler(t, monitoringConfigListServer(t, 45, &requests))
	defer server.Close()

	items, err := h.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 45 || len(requests) != 3 {
		t.Fatalf("got %d items in %d requests, want 45 in 3", len(items), len(requests))
	}
	for i, q := range requests {
		if q.Has("page-size") {
			t.Errorf("request %d sent page-size=%q, want none", i, q.Get("page-size"))
		}
	}
}
