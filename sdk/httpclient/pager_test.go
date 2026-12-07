package httpclient

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// fakeKeyList serves n items (first..first+n-1) the way a default-style
// Dynatrace API does: page-size only on the first request, and a page key that
// embeds both the start and the size of the next page. It rejects page-size
// combined with page-key, as the real APIs do.
type fakeKeyList struct {
	n           int
	first       int
	defaultSize int
	requests    []url.Values
}

func (f *fakeKeyList) fetch(_ context.Context, q url.Values) (KeyPage[int], error) {
	f.requests = append(f.requests, q)
	start, size := 0, f.defaultSize
	if key := q.Get("page-key"); key != "" {
		if q.Get("page-size") != "" {
			return KeyPage[int]{}, errors.New("400: page-size must not be combined with page-key")
		}
		parts := strings.SplitN(key, "/", 2)
		start, _ = strconv.Atoi(parts[0])
		size, _ = strconv.Atoi(parts[1])
	} else if s := q.Get("page-size"); s != "" {
		size, _ = strconv.Atoi(s)
	}
	end := min(start+size, f.n)
	page := KeyPage[int]{TotalCount: &f.n}
	for i := start; i < end; i++ {
		page.Items = append(page.Items, f.first+i)
	}
	if end < f.n {
		page.NextPageKey = fmt.Sprintf("%d/%d", end, size)
	}
	return page, nil
}

func (f *fakeKeyList) pager(pageSize int64) KeyPager[int] {
	return KeyPager[int]{
		Params: PaginationParams{
			Style:         PaginationDefault,
			PageKeyParam:  "page-key",
			PageSizeParam: "page-size",
			PageSize:      pageSize,
			Filters:       map[string]string{"filter": "type=='dashboard'"},
		},
		Fetch: f.fetch,
	}
}

func seq(from, to int) []int {
	var s []int
	for i := from; i < to; i++ {
		s = append(s, i)
	}
	return s
}

func TestKeyPager_NoLimitWalksEveryPage(t *testing.T) {
	f := &fakeKeyList{n: 23, defaultSize: 20}
	res, err := f.pager(10).Collect(context.Background(), Cursor{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Items, seq(0, 23)) {
		t.Fatalf("items = %v", res.Items)
	}
	if res.Next != nil {
		t.Errorf("Next = %+v, want nil at the end of the list", res.Next)
	}
	if len(f.requests) != 3 {
		t.Errorf("requests = %d, want 3", len(f.requests))
	}
	if res.TotalCount == nil || *res.TotalCount != 23 {
		t.Errorf("TotalCount = %v, want 23", res.TotalCount)
	}
}

func TestKeyPager_LimitStopsTheFetch(t *testing.T) {
	f := &fakeKeyList{n: 1000, defaultSize: 20}
	res, err := f.pager(50).Collect(context.Background(), Cursor{}, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 50 || len(f.requests) != 1 {
		t.Fatalf("got %d items in %d requests, want 50 in 1", len(res.Items), len(f.requests))
	}
	want := &Cursor{Key: "50/50", PageSize: 50}
	if !reflect.DeepEqual(res.Next, want) {
		t.Errorf("Next = %+v, want %+v", res.Next, want)
	}
}

// Paging with a limit that does not divide the API page size stops inside
// pages; continuing from each Next must return every item exactly once.
func TestKeyPager_ContinuationReturnsEveryItemOnce(t *testing.T) {
	f := &fakeKeyList{n: 23, defaultSize: 20}
	p := f.pager(5)

	var all []int
	cur := Cursor{}
	for pages := 0; ; pages++ {
		if pages > 20 {
			t.Fatal("paging did not end")
		}
		res, err := p.Collect(context.Background(), cur, 3)
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Items) > 3 {
			t.Fatalf("page of %d items, limit 3", len(res.Items))
		}
		all = append(all, res.Items...)
		if res.Next == nil {
			break
		}
		cur = *res.Next
	}
	if !reflect.DeepEqual(all, seq(0, 23)) {
		t.Fatalf("items = %v", all)
	}
}

func TestKeyPager_StopInsidePageRecordsSkip(t *testing.T) {
	f := &fakeKeyList{n: 100, defaultSize: 20}
	res, err := f.pager(10).Collect(context.Background(), Cursor{}, 4)
	if err != nil {
		t.Fatal(err)
	}
	want := &Cursor{Key: "", Skip: 4, PageSize: 10}
	if !reflect.DeepEqual(res.Next, want) {
		t.Fatalf("Next = %+v, want %+v", res.Next, want)
	}

	// Continuing fetches the first page again, at the size it had.
	res, err = f.pager(500).Collect(context.Background(), *res.Next, 4)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Items, seq(4, 8)) {
		t.Fatalf("items = %v, want 4..7", res.Items)
	}
	if got := f.requests[1].Get("page-size"); got != "10" {
		t.Errorf("page-size on the repeated page = %q, want the cursor's 10", got)
	}
}

// A Cursor is a position, not a snapshot: Skip counts items, so a change ahead
// of the position between two calls shifts what the next call returns.
func TestKeyPager_ChangedListRepeatsOrMissesAnItem(t *testing.T) {
	f := &fakeKeyList{n: 10, defaultSize: 20}
	res, err := f.pager(5).Collect(context.Background(), Cursor{}, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Items, seq(0, 3)) {
		t.Fatalf("items = %v, want 0..2", res.Items)
	}
	next := *res.Next

	for name, tc := range map[string]struct {
		first, n int
		want     []int
	}{
		"item created ahead": {first: -1, n: 11, want: seq(2, 5)}, // 2 again
		"item deleted ahead": {first: 1, n: 9, want: seq(4, 7)},   // 3 missed
	} {
		t.Run(name, func(t *testing.T) {
			changed := &fakeKeyList{n: tc.n, first: tc.first, defaultSize: 20}
			res, err := changed.pager(5).Collect(context.Background(), next, 3)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Items, tc.want) {
				t.Errorf("items = %v, want %v", res.Items, tc.want)
			}
		})
	}
}

func TestKeyPager_LimitAcrossPages(t *testing.T) {
	f := &fakeKeyList{n: 1000, defaultSize: 20}
	res, err := f.pager(100).Collect(context.Background(), Cursor{}, 250)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Items, seq(0, 250)) {
		t.Fatalf("items = %d, want 0..249", len(res.Items))
	}
	if len(f.requests) != 3 {
		t.Errorf("requests = %d, want 3", len(f.requests))
	}
	want := &Cursor{Key: "200/100", Skip: 50, PageSize: 100}
	if !reflect.DeepEqual(res.Next, want) {
		t.Errorf("Next = %+v, want %+v", res.Next, want)
	}
}

func TestKeyPager_FiltersOnEveryRequest(t *testing.T) {
	f := &fakeKeyList{n: 30, defaultSize: 20}
	if _, err := f.pager(10).Collect(context.Background(), Cursor{}, 0); err != nil {
		t.Fatal(err)
	}
	for i, q := range f.requests {
		if q.Get("filter") == "" {
			t.Errorf("request %d dropped the filter: %v", i, q)
		}
	}
}

func TestKeyPager_ZeroPageSizeIsSinglePage(t *testing.T) {
	f := &fakeKeyList{n: 100, defaultSize: 20}
	res, err := f.pager(0).Collect(context.Background(), Cursor{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) != 20 || len(f.requests) != 1 {
		t.Fatalf("got %d items in %d requests, want the API's default page once", len(res.Items), len(f.requests))
	}
	if res.Next == nil || res.Next.Key != "20/20" {
		t.Errorf("Next = %+v, want the API's next page key", res.Next)
	}
}

func TestKeyPager_ChecksContextBeforeEveryRequest(t *testing.T) {
	f := &fakeKeyList{n: 100, defaultSize: 20}
	ctx, cancel := context.WithCancel(context.Background())
	p := f.pager(10)
	fetch := p.Fetch
	p.Fetch = func(ctx context.Context, q url.Values) (KeyPage[int], error) {
		page, err := fetch(ctx, q)
		cancel() // cancelled while the first page was in flight
		return page, err
	}
	_, err := p.Collect(ctx, Cursor{}, 0)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(f.requests) != 1 {
		t.Errorf("requests = %d, want 1: no page after cancellation", len(f.requests))
	}
}

func TestKeyPager_FetchErrorIsReturned(t *testing.T) {
	boom := errors.New("boom")
	p := KeyPager[int]{
		Params: PaginationParams{Style: PaginationDefault, PageKeyParam: "page-key", PageSizeParam: "page-size", PageSize: 10},
		Fetch: func(context.Context, url.Values) (KeyPage[int], error) {
			return KeyPage[int]{}, boom
		},
	}
	if _, err := p.Collect(context.Background(), Cursor{}, 5); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}
