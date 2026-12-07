package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// Handler handles IAM resources.
type Handler struct {
	client *httpclient.Client
}

// NewHandler creates a new IAM handler.
func NewHandler(c *httpclient.Client) *Handler {
	return &Handler{client: c}
}

// User represents a Dynatrace user.
type User struct {
	UID         string `json:"uid"`
	Email       string `json:"email"`
	Name        string `json:"name,omitempty"`
	Surname     string `json:"surname,omitempty"`
	Description string `json:"description,omitempty"`
}

// UserListResponse represents a list of users.
type UserListResponse struct {
	Results     []User `json:"results"`
	NextPageKey string `json:"nextPageKey,omitempty"`
	TotalCount  int64  `json:"totalCount"`
}

// Group represents a Dynatrace group.
type Group struct {
	UUID      string `json:"uuid"`
	GroupName string `json:"groupName"`
	Type      string `json:"type"`
}

// GroupListResponse represents a list of groups.
type GroupListResponse struct {
	Results     []Group `json:"results"`
	NextPageKey string  `json:"nextPageKey,omitempty"`
	TotalCount  int64   `json:"totalCount"`
}

// extractEnvironmentID extracts the environment ID from the base URL.
func extractEnvironmentID(baseURL string) (string, error) {
	return httpclient.ExtractSubdomain(baseURL)
}

// ListUsers lists all users in the current environment with automatic
// pagination. A chunkSize of 0 returns the first page only, with the API's key
// to the next one.
func (h *Handler) ListUsers(ctx context.Context, partialString string, uuids []string, chunkSize int64) (*UserListResponse, error) {
	page, err := h.ListUsersPage(ctx, partialString, uuids, chunkSize, httpclient.Cursor{}, 0)
	if err != nil {
		return nil, err
	}
	list := &UserListResponse{Results: page.Items}
	if page.TotalCount != nil {
		list.TotalCount = int64(*page.TotalCount)
	}
	// Single-page mode keeps the API's key to the next page, as the first
	// page's response carried it.
	if chunkSize == 0 && page.Next != nil {
		list.NextPageKey = page.Next.Key
	}
	return list, nil
}

// ListUsersPage returns up to limit users (0 = all) of the current environment
// matching partialString and uuids, starting at start, and requests no page it
// does not need. With a limit below chunkSize the API is asked for pages of
// that size, so a first page costs one request. A chunkSize of 0 fetches a
// single page at the API's default size.
func (h *Handler) ListUsersPage(ctx context.Context, partialString string, uuids []string, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[User], error) {
	return listPage[User](ctx, h, "users", map[string]string{
		"partialString": partialString,
		"uuid":          strings.Join(uuids, ","),
	}, chunkSize, start, limit)
}

// iamPage is one page of an IAM list as the API sends it. TotalCount is a
// pointer so that a response without a count reports none rather than zero.
type iamPage[T any] struct {
	Results     []T    `json:"results"`
	NextPageKey string `json:"nextPageKey"`
	TotalCount  *int64 `json:"totalCount"`
}

// listPage pages through one of the environment's IAM collections ("users"
// or "groups"), sending filters on every request.
func listPage[T any](ctx context.Context, h *Handler, collection string, filters map[string]string, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[T], error) {
	envID, err := extractEnvironmentID(h.client.BaseURL())
	if err != nil {
		return httpclient.PageResult[T]{}, err
	}
	path := fmt.Sprintf("/platform/iam/v1/organizational-levels/environment/%s/%s", httpclient.PathSegment(envID), httpclient.PathSegment(collection))

	pageSize := chunkSize
	if limit > 0 && pageSize > 0 && int64(limit) < pageSize {
		pageSize = int64(limit)
	}

	pager := httpclient.KeyPager[T]{
		Params: httpclient.PaginationParams{
			Style:         httpclient.PaginationDefault,
			PageKeyParam:  "page-key",
			PageSizeParam: "page-size",
			PageSize:      pageSize,
			Filters:       filters,
		},
		Fetch: func(ctx context.Context, query url.Values) (httpclient.KeyPage[T], error) {
			resp, err := h.client.HTTP().R().SetContext(ctx).
				SetQueryParamsFromValues(query).
				Get(path)
			if err != nil {
				return httpclient.KeyPage[T]{}, fmt.Errorf("list %s: %w", collection, err)
			}
			if err := httpclient.CheckResponse(resp); err != nil {
				return httpclient.KeyPage[T]{}, fmt.Errorf("list %s: %w", collection, err)
			}
			var result iamPage[T]
			if err := json.Unmarshal(resp.Body(), &result); err != nil {
				return httpclient.KeyPage[T]{}, fmt.Errorf("list %s: parse response: %w", collection, err)
			}
			page := httpclient.KeyPage[T]{Items: result.Results, NextPageKey: result.NextPageKey}
			if result.TotalCount != nil {
				total := int(*result.TotalCount)
				page.TotalCount = &total
			}
			return page, nil
		},
	}
	return pager.Collect(ctx, start, limit)
}

// GetUser gets a specific user by UUID.
func (h *Handler) GetUser(ctx context.Context, uuid string) (*User, error) {
	envID, err := extractEnvironmentID(h.client.BaseURL())
	if err != nil {
		return nil, err
	}

	resp, err := h.client.HTTP().R().SetContext(ctx).
		Get(fmt.Sprintf("/platform/iam/v1/organizational-levels/environment/%s/users/%s", httpclient.PathSegment(envID), httpclient.PathSegment(uuid)))
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("get user %q: %w", uuid, err)
	}

	var result User
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("get user: parse response: %w", err)
	}

	return &result, nil
}

// ListGroups lists all groups in the current environment with automatic
// pagination. A chunkSize of 0 returns the first page only, with the API's key
// to the next one.
func (h *Handler) ListGroups(ctx context.Context, partialGroupName string, uuids []string, chunkSize int64) (*GroupListResponse, error) {
	page, err := h.ListGroupsPage(ctx, partialGroupName, uuids, chunkSize, httpclient.Cursor{}, 0)
	if err != nil {
		return nil, err
	}
	list := &GroupListResponse{Results: page.Items}
	if page.TotalCount != nil {
		list.TotalCount = int64(*page.TotalCount)
	}
	// Single-page mode keeps the API's key to the next page, as the first
	// page's response carried it.
	if chunkSize == 0 && page.Next != nil {
		list.NextPageKey = page.Next.Key
	}
	return list, nil
}

// ListGroupsPage returns up to limit groups (0 = all) of the current
// environment matching partialGroupName and uuids, starting at start, and
// requests no page it does not need. With a limit below chunkSize the API is
// asked for pages of that size, so a first page costs one request. A
// chunkSize of 0 fetches a single page at the API's default size.
func (h *Handler) ListGroupsPage(ctx context.Context, partialGroupName string, uuids []string, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[Group], error) {
	return listPage[Group](ctx, h, "groups", map[string]string{
		"partialGroupName": partialGroupName,
		"uuid":             strings.Join(uuids, ","),
	}, chunkSize, start, limit)
}
