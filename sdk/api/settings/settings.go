package settings

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/go-resty/resty/v2"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// AdminAccessScope is the scope the Settings API requires, on top of an
// operation's own scope, before it honors adminAccess=true. The tenant's IAM
// policy must grant the permission of the same name as well.
const AdminAccessScope = "settings:objects:admin"

// Handler handles settings resources.
type Handler struct {
	client      *httpclient.Client
	adminAccess bool
}

// NewHandler creates a new settings handler.
func NewHandler(c *httpclient.Client) *Handler {
	return &Handler{client: c}
}

// WithAdminAccess returns a copy of h whose settings-object requests send
// adminAccess=true, which makes the Settings API act as if the caller owned
// every object, rather than only those they own or were shared. Schemas with
// owner-based access control (OpenPipeline pipelines, for one) otherwise hide
// other users' objects from a listing and refuse to change them. It requires
// AdminAccessScope.
func (h *Handler) WithAdminAccess(on bool) *Handler {
	c := *h
	c.adminAccess = on
	return &c
}

// objectRequest starts a request to a /settings/objects endpoint, carrying
// adminAccess=true when h was built with WithAdminAccess. Every objects
// endpoint accepts the parameter; the schema endpoints do not.
func (h *Handler) objectRequest(ctx context.Context) *resty.Request {
	req := h.client.HTTP().R().SetContext(ctx)
	if h.adminAccess {
		req.SetQueryParam("adminAccess", "true")
	}
	return req
}

// Schema represents a settings schema.
type Schema struct {
	SchemaID    string         `json:"schemaId"`
	DisplayName string         `json:"displayName"`
	Description string         `json:"description,omitempty"`
	Version     string         `json:"version"`
	MultiObject bool           `json:"multiObject,omitempty"`
	Ordered     bool           `json:"ordered,omitempty"`
	Properties  map[string]any `json:"properties,omitempty"`
	Scopes      []string       `json:"scopes,omitempty"`
}

// SchemaList represents a list of schemas.
type SchemaList struct {
	Items      []Schema `json:"items"`
	TotalCount int      `json:"totalCount"`
}

// SettingsObject represents a settings object.
type SettingsObject struct {
	ObjectID         string            `json:"objectId"`
	SchemaID         string            `json:"schemaId"`
	SchemaVersion    string            `json:"schemaVersion,omitempty"`
	Scope            string            `json:"scope"`
	ExternalID       string            `json:"externalId,omitempty"`
	Summary          string            `json:"summary,omitempty"`
	Value            map[string]any    `json:"value,omitempty"`
	ModificationInfo *ModificationInfo `json:"modificationInfo,omitempty"`
}

// ModificationInfo contains modification timestamps.
type ModificationInfo struct {
	CreatedBy        string `json:"createdBy,omitempty"`
	CreatedTime      string `json:"createdTime,omitempty"`
	LastModifiedBy   string `json:"lastModifiedBy,omitempty"`
	LastModifiedTime string `json:"lastModifiedTime,omitempty"`
}

// SettingsObjectsList represents a list of settings objects.
type SettingsObjectsList struct {
	Items       []SettingsObject `json:"items"`
	TotalCount  int              `json:"totalCount"`
	NextPageKey string           `json:"nextPageKey,omitempty"`
}

// SettingsObjectCreate represents the request body for creating a settings object.
type SettingsObjectCreate struct {
	SchemaID      string         `json:"schemaId"`
	Scope         string         `json:"scope"`
	Value         map[string]any `json:"value"`
	SchemaVersion string         `json:"schemaVersion,omitempty"`
	ExternalID    string         `json:"externalId,omitempty"`
}

// SettingsObjectResponse represents the response from creating/updating a settings object.
type SettingsObjectResponse struct {
	ObjectID string `json:"objectId"`
	Code     int    `json:"code,omitempty"`
	Error    *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// CreateResponse represents the response from batch create.
type CreateResponse struct {
	Items []SettingsObjectResponse `json:"items"`
}

// ListSchemas lists all available settings schemas.
func (h *Handler) ListSchemas(ctx context.Context) (*SchemaList, error) {
	resp, err := h.client.HTTP().R().SetContext(ctx).
		Get("/platform/classic/environment-api/v2/settings/schemas")
	if err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("list schemas: %w", err)
	}

	var result SchemaList
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("parse schemas response: %w", err)
	}

	return &result, nil
}

// GetSchema gets a specific schema definition.
func (h *Handler) GetSchema(ctx context.Context, schemaID string) (map[string]any, error) {
	resp, err := h.client.HTTP().R().SetContext(ctx).
		Get(fmt.Sprintf("/platform/classic/environment-api/v2/settings/schemas/%s", httpclient.PathSegment(schemaID)))
	if err != nil {
		return nil, fmt.Errorf("get schema %q: %w", schemaID, err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("get schema %q: %w", schemaID, err)
	}

	var result map[string]any
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("parse schema response: %w", err)
	}

	return result, nil
}

// objectFields are the settings-object fields a read asks for: the API leaves
// scope, value and the rest out unless they are named.
const objectFields = "objectId,scope,schemaId,schemaVersion,externalId,summary,value,modificationInfo"

// ListObjects lists settings objects for a schema with automatic pagination.
// A chunkSize of 0 fetches the API's first page only and keeps its key to the
// next page.
func (h *Handler) ListObjects(ctx context.Context, schemaID, scope string, chunkSize int64) (*SettingsObjectsList, error) {
	page, err := h.ListObjectsPage(ctx, schemaID, scope, chunkSize, httpclient.Cursor{}, 0)
	if err != nil {
		return nil, err
	}
	list := &SettingsObjectsList{Items: page.Items}
	if page.TotalCount != nil {
		list.TotalCount = *page.TotalCount
	}
	if chunkSize == 0 && page.Next != nil {
		list.NextPageKey = page.Next.Key
	}
	return list, nil
}

// ListObjectsPage returns up to limit settings objects (0 = all) of a schema,
// starting at start, and requests no page it does not need. With a limit
// below chunkSize the API is asked for pages of that size, so a first page
// costs one request.
func (h *Handler) ListObjectsPage(ctx context.Context, schemaID, scope string, chunkSize int64, start httpclient.Cursor, limit int) (httpclient.PageResult[SettingsObject], error) {
	pageSize := chunkSize
	if limit > 0 && pageSize > 0 && int64(limit) < pageSize {
		pageSize = int64(limit)
	}

	// The Settings API embeds every query parameter (fields and adminAccess
	// included) in nextPageKey and answers 400 when one is sent next to it,
	// so these go on the first page only: the Settings pagination style.
	filters := map[string]string{"schemaIds": schemaID, "scopes": scope, "fields": objectFields}
	if h.adminAccess {
		filters["adminAccess"] = "true"
	}

	pager := httpclient.KeyPager[SettingsObject]{
		Params: httpclient.PaginationParams{
			Style:         httpclient.PaginationSettingsAPI,
			PageKeyParam:  "nextPageKey",
			PageSizeParam: "pageSize",
			PageSize:      pageSize,
			Filters:       filters,
		},
		Fetch: func(ctx context.Context, query url.Values) (httpclient.KeyPage[SettingsObject], error) {
			resp, err := h.client.HTTP().R().SetContext(ctx).
				SetQueryParamsFromValues(query).
				Get("/platform/classic/environment-api/v2/settings/objects")
			if err != nil {
				return httpclient.KeyPage[SettingsObject]{}, fmt.Errorf("list settings objects: %w", err)
			}
			if err := httpclient.CheckResponse(resp); err != nil {
				return httpclient.KeyPage[SettingsObject]{}, fmt.Errorf("list settings objects for schema %q: %w", schemaID, err)
			}

			var result SettingsObjectsList
			if err := json.Unmarshal(resp.Body(), &result); err != nil {
				return httpclient.KeyPage[SettingsObject]{}, fmt.Errorf("parse settings objects response: %w", err)
			}

			// API bug workaround: The API returns empty schemaId field, so populate it from the query parameter
			if schemaID != "" {
				for i := range result.Items {
					if result.Items[i].SchemaID == "" {
						result.Items[i].SchemaID = schemaID
					}
				}
			}

			total := result.TotalCount
			return httpclient.KeyPage[SettingsObject]{
				Items:       result.Items,
				NextPageKey: result.NextPageKey,
				TotalCount:  &total,
			}, nil
		},
	}
	return pager.Collect(ctx, start, limit)
}

// Get gets a specific settings object by objectId.
func (h *Handler) Get(ctx context.Context, objectID string) (*SettingsObject, error) {
	resp, err := h.objectRequest(ctx).
		SetQueryParam("fields", objectFields).
		Get(fmt.Sprintf("/platform/classic/environment-api/v2/settings/objects/%s", httpclient.PathSegment(objectID)))
	if err != nil {
		return nil, fmt.Errorf("get settings object %q: %w", objectID, err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("get settings object %q: %w", objectID, err)
	}

	var result SettingsObject
	if err := json.Unmarshal(resp.Body(), &result); err != nil {
		return nil, fmt.Errorf("parse settings object response: %w", err)
	}

	return &result, nil
}

// ValidateCreate validates a settings object without creating it.
func (h *Handler) ValidateCreate(ctx context.Context, req SettingsObjectCreate) error {
	body := []SettingsObjectCreate{req}

	resp, err := h.objectRequest(ctx).
		SetBody(body).
		SetQueryParam("validateOnly", "true").
		Post("/platform/classic/environment-api/v2/settings/objects")
	if err != nil {
		return fmt.Errorf("validate settings object: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return fmt.Errorf("validate settings object for schema %q: %w", req.SchemaID, err)
	}

	return nil
}

// Create creates a new settings object.
func (h *Handler) Create(ctx context.Context, req SettingsObjectCreate) (*SettingsObjectResponse, error) {
	body := []SettingsObjectCreate{req}

	resp, err := h.objectRequest(ctx).
		SetBody(body).
		Post("/platform/classic/environment-api/v2/settings/objects")
	if err != nil {
		return nil, fmt.Errorf("create settings object: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return nil, fmt.Errorf("create settings object for schema %q: %w", req.SchemaID, err)
	}

	var createResp []SettingsObjectResponse
	if err := json.Unmarshal(resp.Body(), &createResp); err != nil {
		return nil, fmt.Errorf("parse create response: %w", err)
	}

	if len(createResp) == 0 {
		return nil, fmt.Errorf("no items returned in create response")
	}

	result := &createResp[0]
	if result.Error != nil {
		return nil, fmt.Errorf("create failed: %s", result.Error.Message)
	}

	return result, nil
}

// ValidateUpdate validates a settings object update without applying it.
// The schemaVersion is used for the If-Match header (obtain it from Get).
func (h *Handler) ValidateUpdate(ctx context.Context, objectID, schemaVersion string, value map[string]any) error {
	body := map[string]any{"value": value}

	resp, err := h.objectRequest(ctx).
		SetBody(body).
		SetHeader("If-Match", schemaVersion).
		SetQueryParam("validateOnly", "true").
		Put(fmt.Sprintf("/platform/classic/environment-api/v2/settings/objects/%s", httpclient.PathSegment(objectID)))
	if err != nil {
		return fmt.Errorf("validate settings object update: %w", err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return fmt.Errorf("validate settings object %q update: %w", objectID, err)
	}

	return nil
}

// Update updates an existing settings object.
// The schemaVersion is used for the If-Match header (obtain it from Get).
func (h *Handler) Update(ctx context.Context, objectID, schemaVersion string, value map[string]any) error {
	body := map[string]any{"value": value}

	resp, err := h.objectRequest(ctx).
		SetBody(body).
		SetHeader("If-Match", schemaVersion).
		Put(fmt.Sprintf("/platform/classic/environment-api/v2/settings/objects/%s", httpclient.PathSegment(objectID)))
	if err != nil {
		return fmt.Errorf("update settings object %q: %w", objectID, err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return fmt.Errorf("update settings object %q: %w", objectID, err)
	}

	return nil
}

// Delete deletes a settings object.
// The schemaVersion is used for the If-Match header (obtain it from Get).
func (h *Handler) Delete(ctx context.Context, objectID, schemaVersion string) error {
	resp, err := h.objectRequest(ctx).
		SetHeader("If-Match", schemaVersion).
		Delete(fmt.Sprintf("/platform/classic/environment-api/v2/settings/objects/%s", httpclient.PathSegment(objectID)))
	if err != nil {
		return fmt.Errorf("delete settings object %q: %w", objectID, err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return fmt.Errorf("delete settings object %q: %w", objectID, err)
	}

	return nil
}
