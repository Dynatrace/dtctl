package document

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

func TestTrashHandler_ListPage_ConvertsThePage(t *testing.T) {
	deleted := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		q := r.URL.Query()
		if q.Get("page-size") != "2" || q.Get("filter") != "type=='dashboard'" {
			t.Errorf("request %q, want page-size 2 and the filter", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(TrashList{
			Documents: []TrashDocumentListEntry{
				{ID: "doc-0", Type: "dashboard", DeletionInfo: DeletionInfo{DeletedBy: "user@example.invalid", DeletedTime: deleted}},
				{ID: "doc-1", Type: "dashboard", DeletionInfo: DeletionInfo{DeletedBy: "user@example.invalid", DeletedTime: deleted}},
			},
			TotalCount:  9,
			NextPageKey: "2",
		})
	}))
	defer server.Close()
	c, err := client.NewForTesting(server.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP().SetRetryCount(0)

	page, err := NewTrashHandler(c).ListPage(context.Background(), TrashListOptions{Type: "dashboard", ChunkSize: 500}, httpclient.Cursor{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || len(page.Items) != 2 {
		t.Fatalf("got %d documents in %d requests, want 2 in 1", len(page.Items), requests)
	}
	if d := page.Items[1]; d.ID != "doc-1" || d.DeletedBy != "user@example.invalid" || !d.DeletedAt.Equal(deleted) {
		t.Errorf("Items[1] = %+v, want doc-1 with its computed fields", d)
	}
	if page.TotalCount == nil || *page.TotalCount != 9 || page.Next == nil || page.Next.Key != "2" {
		t.Errorf("TotalCount %v, Next %+v; want 9 and the API's key", page.TotalCount, page.Next)
	}
}
