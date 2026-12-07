package hub

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// Handler handles Dynatrace Hub catalog resources.
type Handler struct {
	client *httpclient.Client
}

// NewHandler creates a new Hub handler.
func NewHandler(c *httpclient.Client) *Handler {
	return &Handler{client: c}
}

// HubExtension represents a Dynatrace Hub catalog extension.
type HubExtension struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type,omitempty"`
	Description string `json:"description,omitempty"`
}

// HubExtensionList represents a paginated list of Hub extensions.
type HubExtensionList struct {
	Items       []HubExtension `json:"items"`
	TotalCount  int            `json:"totalCount"`
	NextPageKey string         `json:"nextPageKey,omitempty"`
}

// HubExtensionRelease represents a release of a Hub extension.
type HubExtensionRelease struct {
	Version     string `json:"version" yaml:"version"`
	ReleaseDate string `json:"releaseDate,omitempty" yaml:"releaseDate,omitempty"`
	Notes       string `json:"notes,omitempty" yaml:"notes,omitempty"`
}

// HubExtensionReleaseList represents a list of Hub extension releases.
type HubExtensionReleaseList struct {
	Items       []HubExtensionRelease `json:"releases"`
	TotalCount  int                   `json:"totalCount"`
	NextPageKey string                `json:"nextPageKey,omitempty"`
}

// ListExtensions lists all Hub catalog extensions with automatic pagination.
// filter is a case-insensitive substring matched against id, name, and description.
// A chunkSize of 0 returns the first page only.
func (h *Handler) ListExtensions(ctx context.Context, filter string, chunkSize int64) (*HubExtensionList, error) {
	page, err := h.ListExtensionsPage(ctx, chunkSize, httpclient.Cursor{}, 0)
	if err != nil {
		return nil, err
	}
	allItems := page.Items
	var totalCount int
	if page.TotalCount != nil {
		totalCount = *page.TotalCount
	}

	// Client-side filtering: the API does not support server-side filtering,
	// so we match case-insensitively against id, name, and description.
	if filter != "" {
		q := strings.ToLower(filter)
		filtered := allItems[:0]
		for _, ext := range allItems {
			if strings.Contains(strings.ToLower(ext.ID), q) ||
				strings.Contains(strings.ToLower(ext.Name), q) ||
				strings.Contains(strings.ToLower(ext.Description), q) {
				filtered = append(filtered, ext)
			}
		}
		allItems = filtered
		totalCount = len(filtered)
	}

	return &HubExtensionList{Items: allItems, TotalCount: totalCount}, nil
}

// hubExtensionPage is one page of the Hub catalog as the API sends it.
// TotalCount is a pointer so that a response without a count reports none
// rather than zero.
type hubExtensionPage struct {
	Items       []HubExtension `json:"items"`
	TotalCount  *int           `json:"totalCount"`
	NextPageKey string         `json:"nextPageKey"`
}

// ListExtensionsPage returns up to limit Hub catalog extensions (0 = all),
// starting at start, and requests no page it does not need. With a limit below
// chunkSize the API is asked for pages of that size, so a first page costs one
// request. A chunkSize of 0 fetches a single page at the API's default size.
//
// It does not filter: the API has no server-side filter, so a filtered list
// has to be fetched whole, which ListExtensions does.
func (h *Handler) ListExtensionsPage(ctx context.Context, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[HubExtension], error) {
	pager := httpclient.KeyPager[HubExtension]{
		Params: pageParams(chunkSize, limit),
		Fetch: func(ctx context.Context, query url.Values) (httpclient.KeyPage[HubExtension], error) {
			resp, err := h.client.HTTP().R().SetContext(ctx).
				SetQueryParamsFromValues(query).
				Get("/platform/hub/v1/catalog/extensions")
			if err != nil {
				return httpclient.KeyPage[HubExtension]{}, fmt.Errorf("list hub extensions: %w", err)
			}
			if err := httpclient.CheckResponse(resp); err != nil {
				return httpclient.KeyPage[HubExtension]{}, fmt.Errorf("list hub extensions: %w", err)
			}
			var result hubExtensionPage
			if err := json.Unmarshal(resp.Body(), &result); err != nil {
				return httpclient.KeyPage[HubExtension]{}, fmt.Errorf("list hub extensions: parse response: %w", err)
			}
			return httpclient.KeyPage[HubExtension]{
				Items:       result.Items,
				NextPageKey: result.NextPageKey,
				TotalCount:  result.TotalCount,
			}, nil
		},
	}
	return pager.Collect(ctx, start, limit)
}

// pageParams is the paging of every Hub catalog list: page-size on the first
// request only, page-key after it. With a limit below chunkSize the pages are
// requested at the limit's size.
func pageParams(chunkSize int64, limit int) httpclient.PaginationParams {
	pageSize := chunkSize
	if limit > 0 && pageSize > 0 && int64(limit) < pageSize {
		pageSize = int64(limit)
	}
	return httpclient.PaginationParams{
		Style:         httpclient.PaginationDefault,
		PageKeyParam:  "page-key",
		PageSizeParam: "page-size",
		PageSize:      pageSize,
	}
}

// GetExtension gets a specific Hub extension by ID.
func (h *Handler) GetExtension(ctx context.Context, id string) (*HubExtension, error) {
	resp, err := h.client.HTTP().R().SetContext(ctx).
		Get(fmt.Sprintf("/platform/hub/v1/catalog/extensions/%s", httpclient.PathSegment(id)))
	if err != nil {
		return nil, fmt.Errorf("get hub extension: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("get hub extension %q: %w", id, err)
	}

	var result HubExtension
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("get hub extension: parse response: %w", err)
	}

	return &result, nil
}

// ListExtensionReleases lists all releases for a Hub extension with automatic
// pagination. A chunkSize of 0 returns the first page only.
func (h *Handler) ListExtensionReleases(ctx context.Context, id string, chunkSize int64) (*HubExtensionReleaseList, error) {
	page, err := h.ListExtensionReleasesPage(ctx, id, chunkSize, httpclient.Cursor{}, 0)
	if err != nil {
		return nil, err
	}
	list := &HubExtensionReleaseList{Items: page.Items}
	if page.TotalCount != nil {
		list.TotalCount = *page.TotalCount
	}
	return list, nil
}

// hubReleasePage is one page of an extension's releases as the API sends it:
// the items are under "releases". TotalCount is a pointer so that a response
// without a count reports none rather than zero.
type hubReleasePage struct {
	Items       []HubExtensionRelease `json:"releases"`
	TotalCount  *int                  `json:"totalCount"`
	NextPageKey string                `json:"nextPageKey"`
}

// ListExtensionReleasesPage returns up to limit releases (0 = all) of the Hub
// extension id, starting at start, and requests no page it does not need. With
// a limit below chunkSize the API is asked for pages of that size, so a first
// page costs one request. A chunkSize of 0 fetches a single page at the API's
// default size.
func (h *Handler) ListExtensionReleasesPage(ctx context.Context, id string, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[HubExtensionRelease], error) {
	path := fmt.Sprintf("/platform/hub/v1/catalog/extensions/%s/releases", httpclient.PathSegment(id))
	pager := httpclient.KeyPager[HubExtensionRelease]{
		Params: pageParams(chunkSize, limit),
		Fetch: func(ctx context.Context, query url.Values) (httpclient.KeyPage[HubExtensionRelease], error) {
			resp, err := h.client.HTTP().R().SetContext(ctx).
				SetQueryParamsFromValues(query).
				Get(path)
			if err != nil {
				return httpclient.KeyPage[HubExtensionRelease]{}, fmt.Errorf("list hub extension releases: %w", err)
			}
			if err := httpclient.CheckResponse(resp); err != nil {
				return httpclient.KeyPage[HubExtensionRelease]{}, fmt.Errorf("list hub extension %q releases: %w", id, err)
			}
			var result hubReleasePage
			if err := json.Unmarshal(resp.Body(), &result); err != nil {
				return httpclient.KeyPage[HubExtensionRelease]{}, fmt.Errorf("list hub extension releases: parse response: %w", err)
			}
			return httpclient.KeyPage[HubExtensionRelease]{
				Items:       result.Items,
				NextPageKey: result.NextPageKey,
				TotalCount:  result.TotalCount,
			}, nil
		},
	}
	return pager.Collect(ctx, start, limit)
}
