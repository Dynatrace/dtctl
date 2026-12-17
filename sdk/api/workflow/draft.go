package workflow

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/go-resty/resty/v2"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// WorkflowDraft is the draft of a workflow. An undeployed workflow is its own
// draft.
type WorkflowDraft struct {
	Workflow
	ModificationInfo map[string]interface{} `json:"modificationInfo,omitempty"`
	LastExecution    map[string]interface{} `json:"lastExecution,omitempty"`
}

// checkAuthoringResponse is httpclient.CheckResponse with the details cap
// raised: the field errors of a draft or preview are what the caller needs.
func checkAuthoringResponse(resp *resty.Response) error {
	if resp == nil || !resp.IsError() {
		return nil
	}
	return httpclient.ParseAPIErrorLimit(resp.StatusCode(), resp.Status(), resp.Body(), httpclient.MaxAuthoringDetails)
}

// decodeDraft decodes a draft response with UseNumber: task and workflow inputs
// are arbitrary JSON, and float64 would round an integer above 2^53, so a
// draft read and applied back would silently change it.
func decodeDraft(body []byte) (*WorkflowDraft, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var result WorkflowDraft
	if err := dec.Decode(&result); err != nil {
		return nil, err
	}
	return &result, nil
}

func draftPath(id string) string {
	return fmt.Sprintf("/platform/automation/v1/workflows/%s/draft", httpclient.PathSegment(id))
}

// GetDraft retrieves the draft of a workflow. A deployed workflow without a
// draft is a 404.
func (h *Handler) GetDraft(ctx context.Context, id string) (*WorkflowDraft, error) {
	resp, err := h.request(ctx).Get(draftPath(id))
	if err != nil {
		return nil, fmt.Errorf("get workflow draft: %w", err)
	}
	if err := checkAuthoringResponse(resp); err != nil {
		return nil, fmt.Errorf("get workflow draft: %w", err)
	}
	result, err := decodeDraft(resp.Body())
	if err != nil {
		return nil, fmt.Errorf("get workflow draft: parse response: %w", err)
	}
	return result, nil
}

// PutDraft creates or updates the draft of a workflow. An unknown id creates
// an undeployed workflow; created reports that (HTTP 201).
func (h *Handler) PutDraft(ctx context.Context, id string, data []byte) (draft *WorkflowDraft, created bool, err error) {
	resp, err := h.request(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(data).
		Put(draftPath(id))
	if err != nil {
		return nil, false, fmt.Errorf("put workflow draft: %w", err)
	}
	if err := checkAuthoringResponse(resp); err != nil {
		return nil, false, fmt.Errorf("put workflow draft: %w", err)
	}
	result, err := decodeDraft(resp.Body())
	if err != nil {
		return nil, false, fmt.Errorf("put workflow draft: parse response: %w", err)
	}
	return result, resp.StatusCode() == http.StatusCreated, nil
}

// DeployDraft makes the draft the live workflow.
func (h *Handler) DeployDraft(ctx context.Context, id string) (*WorkflowDraft, error) {
	resp, err := h.request(ctx).Post(draftPath(id) + "/deploy")
	if err != nil {
		return nil, fmt.Errorf("deploy workflow draft: %w", err)
	}
	if err := checkAuthoringResponse(resp); err != nil {
		return nil, fmt.Errorf("deploy workflow draft: %w", err)
	}
	result, err := decodeDraft(resp.Body())
	if err != nil {
		return nil, fmt.Errorf("deploy workflow draft: parse response: %w", err)
	}
	return result, nil
}

// DeleteDraft deletes the draft of a workflow. On an undeployed workflow the
// server deletes the whole workflow.
func (h *Handler) DeleteDraft(ctx context.Context, id string) error {
	resp, err := h.request(ctx).Delete(draftPath(id))
	if err != nil {
		return fmt.Errorf("delete workflow draft: %w", err)
	}
	if err := checkAuthoringResponse(resp); err != nil {
		return fmt.Errorf("delete workflow draft: %w", err)
	}
	return nil
}
