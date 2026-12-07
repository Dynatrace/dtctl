package document

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

const trashTestFilter = "type=='dashboard' and deletionInfo.deletedBy=='user@example.invalid'"

var trashTestOpts = TrashListOptions{Type: "dashboard", DeletedBy: "user@example.invalid"}

// trashListServer serves n trashed dashboards the way the Document API does: a
// page key that holds only the position, page-size accepted on every request
// (20 when it is missing), and the filter dropped unless it is sent again.
func trashListServer(t *testing.T, n int, requests *[]url.Values) http.Handler {
	t.Helper()
	deleted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/trash/documents", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		*requests = append(*requests, q)
		if q.Get("filter") != trashTestFilter {
			t.Errorf("request %q dropped the filter", r.URL.RawQuery)
		}
		start, _ := strconv.Atoi(q.Get("page-key"))
		size := 20
		if s := q.Get("page-size"); s != "" {
			size, _ = strconv.Atoi(s)
		}
		end := min(start+size, n)
		resp := TrashList{TotalCount: n}
		for i := start; i < end; i++ {
			resp.Documents = append(resp.Documents, TrashDocumentListEntry{
				ID:           fmt.Sprintf("doc-%d", i),
				Type:         "dashboard",
				DeletionInfo: DeletionInfo{DeletedBy: "user@example.invalid", DeletedTime: deleted},
			})
		}
		if end < n {
			resp.NextPageKey = strconv.Itoa(end)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	return mux
}

func TestTrashListPage_LimitCostsOneRequest(t *testing.T) {
	var requests []url.Values
	h := NewTrashHandler(newTestClient(t, trashListServer(t, 20000, &requests)))
	opts := trashTestOpts
	opts.ChunkSize = 500

	page, err := h.ListPage(context.Background(), opts, httpclient.Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 50 || len(requests) != 1 {
		t.Fatalf("got %d documents in %d requests, want 50 in 1", len(page.Items), len(requests))
	}
	if got := requests[0].Get("page-size"); got != "50" {
		t.Errorf("page-size = %q, want 50", got)
	}
	if page.TotalCount == nil || *page.TotalCount != 20000 {
		t.Errorf("TotalCount = %v, want 20000", page.TotalCount)
	}
	if page.Next == nil || page.Next.Key != "50" || page.Next.PageSize != 50 {
		t.Fatalf("Next = %+v, want the API's key for item 50 at page size 50", page.Next)
	}
	if page.Items[0].DeletedBy != "user@example.invalid" || page.Items[0].DeletedAt.IsZero() {
		t.Errorf("computed fields not populated: %+v", page.Items[0])
	}

	next, err := h.ListPage(context.Background(), opts, *page.Next, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Items) != 50 || next.Items[0].ID != "doc-50" {
		t.Fatalf("second page has %d documents, want 50 from doc-50", len(next.Items))
	}
	if got := requests[1]; got.Get("page-key") != "50" || got.Get("page-size") != "50" {
		t.Errorf("second request = %q, want page-key and page-size", got.Encode())
	}
}

func TestTrashListPage_ContinuingReturnsEveryDocumentOnce(t *testing.T) {
	for _, chunk := range []int64{500, 2, 0} {
		t.Run(fmt.Sprintf("chunk %d", chunk), func(t *testing.T) {
			var requests []url.Values
			h := NewTrashHandler(newTestClient(t, trashListServer(t, 23, &requests)))
			opts := trashTestOpts
			opts.ChunkSize = chunk

			seen := map[string]int{}
			var cursor httpclient.Cursor
			for pages := 0; ; pages++ {
				if pages > 23 {
					t.Fatal("list never ended")
				}
				page, err := h.ListPage(context.Background(), opts, cursor, 3)
				if err != nil {
					t.Fatal(err)
				}
				if page.TotalCount == nil || *page.TotalCount != 23 {
					t.Errorf("TotalCount = %v, want 23", page.TotalCount)
				}
				// A page with a Next is full, except in single-page mode
				// (chunk 0), which stops at the end of the API's page.
				if page.Next != nil && (len(page.Items) == 0 || len(page.Items) > 3 || chunk > 0 && len(page.Items) != 3) {
					t.Errorf("page with a Next has %d documents, want 3", len(page.Items))
				}
				for _, d := range page.Items {
					seen[d.ID]++
				}
				if page.Next == nil {
					break
				}
				cursor = *page.Next
			}
			for i := range 23 {
				if id := fmt.Sprintf("doc-%d", i); seen[id] != 1 {
					t.Errorf("%s returned %d times, want once", id, seen[id])
				}
			}
			if len(seen) != 23 {
				t.Errorf("got %d distinct documents, want 23", len(seen))
			}
		})
	}
}

func TestTrashListPage_LastPageHasNoNext(t *testing.T) {
	var requests []url.Values
	h := NewTrashHandler(newTestClient(t, trashListServer(t, 30, &requests)))
	opts := trashTestOpts
	opts.ChunkSize = 500

	page, err := h.ListPage(context.Background(), opts, httpclient.Cursor{Key: "20", PageSize: 20}, 20)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 10 || page.Next != nil {
		t.Fatalf("got %d documents, Next %+v; want the last 10 and no Next", len(page.Items), page.Next)
	}
}

func TestTrashList_WalksEveryPage(t *testing.T) {
	var requests []url.Values
	h := NewTrashHandler(newTestClient(t, trashListServer(t, 45, &requests)))
	opts := trashTestOpts
	opts.ChunkSize = 20

	docs, err := h.List(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 45 || len(requests) != 3 {
		t.Fatalf("got %d documents in %d requests, want 45 in 3", len(docs), len(requests))
	}
}

func TestTrashList_ChunkSizeZeroIsFirstPageOnly(t *testing.T) {
	var requests []url.Values
	h := NewTrashHandler(newTestClient(t, trashListServer(t, 45, &requests)))

	docs, err := h.List(context.Background(), trashTestOpts)
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 20 || len(requests) != 1 {
		t.Fatalf("got %d documents in %d requests, want the API's default page once", len(docs), len(requests))
	}
}
