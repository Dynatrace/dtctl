package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

func TestListObjectsPage_ConvertsThePage(t *testing.T) {
	var requests int
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/classic/environment-api/v2/settings/objects", func(w http.ResponseWriter, r *http.Request) {
		requests++
		// Simulate Settings API constraint: pageSize, schemaIds, scopes, and
		// fields must NOT be combined with nextPageKey (all are embedded in
		// the page token).
		if r.URL.Query().Get("nextPageKey") != "" {
			for _, param := range []string{"pageSize", "schemaIds", "scopes", "fields"} {
				if r.URL.Query().Get(param) != "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"code":400,"message":"Constraints violated."}}`))
					return
				}
			}
		}
		if got := r.URL.Query().Get("pageSize"); got != "2" {
			t.Errorf("pageSize = %q, want the limit of 2", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(SettingsObjectsList{
			Items: []SettingsObject{
				{ObjectID: "obj-0123456789abcdefghijklmn", Scope: "HOST-0000000000000001"},
				{ObjectID: "obj-1", Scope: "environment"},
			},
			TotalCount:  9,
			NextPageKey: "page2",
		})
	})
	h, cleanup := newTestHandler(t, mux)
	defer cleanup()

	page, err := h.ListObjectsPage(context.Background(), "builtin:alerting.profile", "", 500, httpclient.Cursor{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if requests != 1 || len(page.Items) != 2 {
		t.Fatalf("got %d objects in %d requests, want 2 in 1", len(page.Items), requests)
	}
	first := page.Items[0]
	if first.SchemaID != "builtin:alerting.profile" || first.ObjectIDShort != "obj-0123456789abcdef..." || first.ScopeType != "HOST" {
		t.Errorf("display fields not populated: %+v", first)
	}
	if page.TotalCount == nil || *page.TotalCount != 9 || page.Next == nil || page.Next.Key != "page2" {
		t.Errorf("TotalCount %v, Next %+v; want 9 and the API's token", page.TotalCount, page.Next)
	}
}
