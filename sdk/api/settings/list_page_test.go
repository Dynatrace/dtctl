package settings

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

const testSchema = "builtin:alerting.profile"

// settingsListServer serves n objects of testSchema the way the Settings API
// does: the first page carries pageSize and every filter, the page token
// ("<position>:<size>") embeds them all, and any of them sent next to the
// token is a 400. A missing pageSize means 100.
func settingsListServer(t *testing.T, n int, requests *[]url.Values) http.Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/classic/environment-api/v2/settings/objects", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		*requests = append(*requests, q)

		start, size := 0, 100
		if key := q.Get("nextPageKey"); key != "" {
			for _, param := range []string{"pageSize", "schemaIds", "scopes", "fields", "adminAccess"} {
				if q.Get(param) != "" {
					t.Errorf("request %q sends %s with nextPageKey", r.URL.RawQuery, param)
					w.WriteHeader(http.StatusBadRequest)
					fmt.Fprint(w, `{"error":{"code":400,"message":"Constraints violated."}}`)
					return
				}
			}
			pos, sz, _ := strings.Cut(key, ":")
			start, _ = strconv.Atoi(pos)
			size, _ = strconv.Atoi(sz)
		} else {
			if q.Get("schemaIds") != testSchema || q.Get("scopes") != "environment" || q.Get("fields") == "" {
				t.Errorf("first-page request %q lacks schemaIds, scopes or fields", r.URL.RawQuery)
			}
			if s := q.Get("pageSize"); s != "" {
				size, _ = strconv.Atoi(s)
			}
		}

		end := min(start+size, n)
		resp := SettingsObjectsList{TotalCount: n}
		for i := start; i < end; i++ {
			// The API leaves schemaId empty; ListObjectsPage fills it in.
			resp.Items = append(resp.Items, SettingsObject{ObjectID: fmt.Sprintf("obj-%d", i), Scope: "environment"})
		}
		if end < n {
			resp.NextPageKey = fmt.Sprintf("%d:%d", end, size)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func TestListObjectsPage_LimitCostsOneRequest(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, settingsListServer(t, 20000, &requests))).WithAdminAccess(true)

	page, err := h.ListObjectsPage(context.Background(), testSchema, "environment", 500, httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 50 || len(requests) != 1 {
		t.Fatalf("got %d objects in %d requests, want 50 in 1", len(page.Items), len(requests))
	}
	if got := requests[0].Get("pageSize"); got != "50" {
		t.Errorf("pageSize = %q, want 50", got)
	}
	if got := requests[0].Get("adminAccess"); got != "true" {
		t.Errorf("first page adminAccess = %q, want true", got)
	}
	if page.TotalCount == nil || *page.TotalCount != 20000 {
		t.Errorf("TotalCount = %v, want 20000", page.TotalCount)
	}
	if page.Next == nil || page.Next.Key != "50:50" || page.Next.PageSize != 50 {
		t.Fatalf("Next = %+v, want the API's token for item 50 at page size 50", page.Next)
	}
	if page.Items[0].SchemaID != testSchema {
		t.Errorf("SchemaID = %q, want it filled in from the query", page.Items[0].SchemaID)
	}

	next, err := h.ListObjectsPage(context.Background(), testSchema, "environment", 500, *page.Next, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Items) != 50 || next.Items[0].ObjectID != "obj-50" {
		t.Fatalf("second page has %d objects starting at %v, want 50 from obj-50", len(next.Items), next.Items)
	}
	if got := requests[1].Encode(); got != "nextPageKey=50%3A50" {
		t.Errorf("second request = %q, want only nextPageKey", got)
	}
}

func TestListObjectsPage_ContinuingReturnsEveryObjectOnce(t *testing.T) {
	for _, chunk := range []int64{500, 2, 0} {
		t.Run(fmt.Sprintf("chunk %d", chunk), func(t *testing.T) {
			var requests []url.Values
			h := NewHandler(newTestClient(t, settingsListServer(t, 23, &requests)))

			seen := map[string]int{}
			var cursor httpclient.Cursor
			for pages := 0; ; pages++ {
				if pages > 23 {
					t.Fatal("list never ended")
				}
				page, err := h.ListObjectsPage(context.Background(), testSchema, "environment", chunk, cursor, 3)
				if err != nil {
					t.Fatal(err)
				}
				if page.TotalCount == nil || *page.TotalCount != 23 {
					t.Errorf("TotalCount = %v, want 23", page.TotalCount)
				}
				// A page with a Next is full, except in single-page mode
				// (chunk 0), which stops at the end of the API's page.
				if page.Next != nil && (len(page.Items) == 0 || len(page.Items) > 3 || chunk > 0 && len(page.Items) != 3) {
					t.Errorf("page with a Next has %d objects, want 3", len(page.Items))
				}
				for _, o := range page.Items {
					seen[o.ObjectID]++
				}
				if page.Next == nil {
					break
				}
				cursor = *page.Next
			}
			for i := range 23 {
				if id := fmt.Sprintf("obj-%d", i); seen[id] != 1 {
					t.Errorf("%s returned %d times, want once", id, seen[id])
				}
			}
			if len(seen) != 23 {
				t.Errorf("got %d distinct objects, want 23", len(seen))
			}
		})
	}
}

func TestListObjectsPage_LastPageHasNoNext(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, settingsListServer(t, 30, &requests)))

	page, err := h.ListObjectsPage(context.Background(), testSchema, "environment", 500, httpclient.Cursor{Key: "20:20", PageSize: 20}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 10 || page.Next != nil {
		t.Fatalf("got %d objects, Next %+v; want the last 10 and no Next", len(page.Items), page.Next)
	}
}

func TestListObjects_ChunkSizeZeroIsFirstPageOnly(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, settingsListServer(t, 150, &requests)))

	list, err := h.ListObjects(context.Background(), testSchema, "environment", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 100 || len(requests) != 1 {
		t.Fatalf("got %d objects in %d requests, want the API's default page once", len(list.Items), len(requests))
	}
	if list.TotalCount != 150 || list.NextPageKey != "100:100" {
		t.Errorf("TotalCount %d, NextPageKey %q; want 150 and the first page's token", list.TotalCount, list.NextPageKey)
	}
}

func TestListObjects_WalksEveryPage(t *testing.T) {
	var requests []url.Values
	h := NewHandler(newTestClient(t, settingsListServer(t, 45, &requests)))

	list, err := h.ListObjects(context.Background(), testSchema, "environment", 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 45 || len(requests) != 3 {
		t.Fatalf("got %d objects in %d requests, want 45 in 3", len(list.Items), len(requests))
	}
	if list.TotalCount != 45 || list.NextPageKey != "" {
		t.Errorf("TotalCount %d, NextPageKey %q; want 45 and none", list.TotalCount, list.NextPageKey)
	}
}
