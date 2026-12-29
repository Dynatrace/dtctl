package extension

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// activeVersionServer serves n extensions in pages keyed "<position>:<size>"
// (400 on page-size with next-page-key), and the active version of each one,
// recording which extensions it was asked the active version of.
type activeVersionServer struct {
	n       int
	mu      sync.Mutex
	lookups []string
}

func (s *activeVersionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	const prefix = "/platform/extensions/v2/extensions"
	if name, ok := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, prefix+"/"), "/environment-configuration"); ok {
		s.mu.Lock()
		s.lookups = append(s.lookups, name)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "active-" + name})
		return
	}
	if r.URL.Path != prefix {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	q := r.URL.Query()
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
	} else if ps := q.Get("page-size"); ps != "" {
		size, _ = strconv.Atoi(ps)
	}
	end := min(start+size, s.n)
	resp := ExtensionList{TotalCount: s.n}
	for i := start; i < end; i++ {
		resp.Items = append(resp.Items, Extension{ExtensionName: fmt.Sprintf("ext-%d", i), Version: "1.0.0"})
	}
	if end < s.n {
		resp.NextPageKey = fmt.Sprintf("%d:%d", end, size)
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// takeLookups returns the extensions looked up since the last call, sorted.
func (s *activeVersionServer) takeLookups() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	got := s.lookups
	s.lookups = nil
	slices.Sort(got)
	return got
}

func TestListPage_LooksUpActiveVersionsOfThePageOnly(t *testing.T) {
	srv := &activeVersionServer{n: 500}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	c, err := client.NewForTesting(ts.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP().SetRetryCount(0)
	h := NewHandler(c)

	page, err := h.ListPage(context.Background(), 500, httpclient.Cursor{}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := srv.takeLookups(), []string{"ext-0", "ext-1", "ext-2", "ext-3", "ext-4"}; !slices.Equal(got, want) {
		t.Fatalf("looked up the active version of %v, want %v", got, want)
	}
	for _, e := range page.Items {
		if e.ActiveVersion != "active-"+e.ExtensionName {
			t.Errorf("%s ActiveVersion = %q, want it set", e.ExtensionName, e.ActiveVersion)
		}
	}
	if page.TotalCount == nil || *page.TotalCount != 500 {
		t.Errorf("TotalCount = %v, want 500", page.TotalCount)
	}
	if page.Next == nil {
		t.Fatal("Next = nil, want where the next page starts")
	}

	next, err := h.ListPage(context.Background(), 500, *page.Next, 5)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := srv.takeLookups(), []string{"ext-5", "ext-6", "ext-7", "ext-8", "ext-9"}; !slices.Equal(got, want) {
		t.Fatalf("second page looked up the active version of %v, want %v", got, want)
	}
	if len(next.Items) != 5 || next.Items[0].ExtensionName != "ext-5" {
		t.Errorf("second page = %+v, want ext-5 .. ext-9", next.Items)
	}

	// Mid-way into an API page of 10: the page fetched holds ext-20 .. ext-29,
	// the page returned only ext-23 .. ext-27, and only those are looked up.
	if _, err := h.ListPage(context.Background(), 500, httpclient.Cursor{Key: "20:10", Skip: 3, PageSize: 10}, 5); err != nil {
		t.Fatal(err)
	}
	if got, want := srv.takeLookups(), []string{"ext-23", "ext-24", "ext-25", "ext-26", "ext-27"}; !slices.Equal(got, want) {
		t.Fatalf("mid-page start looked up the active version of %v, want %v", got, want)
	}
}

func TestListMonitoringConfigurationsPage_ConvertsThePage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Has("version") {
			t.Errorf("request %q sends a version", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"items":       []map[string]any{{"objectId": "cfg-0"}, {"objectId": "cfg-1"}},
			"totalCount":  7,
			"nextPageKey": "2:2",
		})
	}))
	defer ts.Close()
	c, err := client.NewForTesting(ts.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	c.HTTP().SetRetryCount(0)

	page, err := NewHandler(c).ListMonitoringConfigurationsPage(context.Background(), "com.example.ext", 2, httpclient.Cursor{}, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 2 || page.Items[1].ObjectID != "cfg-1" || page.Items[1].ExtensionName != "com.example.ext" {
		t.Errorf("Items = %+v, want cfg-0 and cfg-1 of com.example.ext", page.Items)
	}
	if page.TotalCount == nil || *page.TotalCount != 7 || page.Next == nil || page.Next.Key != "2:2" {
		t.Errorf("TotalCount %v, Next %+v; want 7 and the API's key", page.TotalCount, page.Next)
	}
}
