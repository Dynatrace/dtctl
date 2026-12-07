package httpclient

import (
	"context"
	"net/url"
)

// Cursor is a position in a paginated list: where the next page starts.
//
// Key is the API page key that fetches the page the position is in (empty for
// the first page), and Skip counts the items of that page already returned.
// Continuing fetches that page again and drops the first Skip items, so a
// caller can stop anywhere without holding more than one page. PageSize is the
// API page size Key and Skip refer to: a page fetched again must be fetched at
// the size it had, or Skip would count different items.
//
// Offset is the position for lists that page by offset, and for lists paged in
// memory.
//
// A Cursor is a position, not a snapshot. Skip and Offset count items, so when
// an item ahead of the position is created or deleted between two calls,
// continuing repeats an item or misses one. A position at the start of an API
// page (Skip 0) is as stable as the API's own page key. Continuing from inside
// a page fetches that page a second time.
//
// The JSON names are short because a Cursor travels inside the page keys a
// caller passes back on a command line.
type Cursor struct {
	Key      string `json:"k,omitempty"`
	Skip     int    `json:"s,omitempty"`
	Offset   int    `json:"o,omitempty"`
	PageSize int64  `json:"p,omitempty"`
}

// KeyPage is one page of a list that pages by key.
type KeyPage[T any] struct {
	Items       []T
	NextPageKey string
	// TotalCount is the API's count of the whole list, nil when it gives none.
	TotalCount *int
}

// KeyPager walks a list that pages by key, one API page at a time, and stops
// as soon as it has the items it was asked for.
type KeyPager[T any] struct {
	// Params sets the paging style, the parameter names, the filters and the
	// page size. A zero PageSize asks for the API's default page size and
	// fetches a single page.
	Params PaginationParams
	// Fetch requests one page with these query parameters.
	Fetch func(ctx context.Context, query url.Values) (KeyPage[T], error)
}

// PageResult is what KeyPager.Collect returns.
type PageResult[T any] struct {
	Items []T
	// Next is where the following page starts; nil when the list ended.
	Next *Cursor
	// TotalCount is the API's count of the whole list, nil when it gives none.
	TotalCount *int
}

// Collect returns up to limit items (0 = all) starting at start. It requests a
// page only when it still needs items, checks ctx before every request, and
// returns where it stopped, so the caller can continue from Next.
func (p KeyPager[T]) Collect(ctx context.Context, start Cursor, limit int) (PageResult[T], error) {
	params := p.Params
	if start.PageSize > 0 {
		params.PageSize = start.PageSize
	}
	key, skip := start.Key, start.Skip

	var res PageResult[T]
	for {
		if err := ctx.Err(); err != nil {
			return PageResult[T]{}, err
		}
		params.NextPageKey = key
		page, err := p.Fetch(ctx, params.QueryParams())
		if err != nil {
			return PageResult[T]{}, err
		}
		if page.TotalCount != nil {
			res.TotalCount = page.TotalCount
		}

		items := page.Items
		if skip >= len(items) {
			items = nil
		} else if skip > 0 {
			items = items[skip:]
		}

		if limit > 0 {
			if need := limit - len(res.Items); len(items) > need {
				res.Items = append(res.Items, items[:need]...)
				res.Next = &Cursor{Key: key, Skip: skip + need, PageSize: params.PageSize}
				return res, nil
			}
		}
		res.Items = append(res.Items, items...)

		if page.NextPageKey == "" {
			return res, nil
		}
		next := &Cursor{Key: page.NextPageKey, PageSize: params.PageSize}
		// A zero page size is single-page mode: the API's default page, once.
		if params.PageSize == 0 || (limit > 0 && len(res.Items) == limit) {
			res.Next = next
			return res, nil
		}
		key, skip = page.NextPageKey, 0
	}
}
