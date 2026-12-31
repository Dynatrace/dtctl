package workflow

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// EventTriggerValidation is the result of validating an event trigger. An
// invalid trigger is a successful call with Valid=false.
type EventTriggerValidation struct {
	Valid                bool                   `json:"valid"`
	Details              map[string]interface{} `json:"details,omitempty"`
	TriggerConfiguration map[string]interface{} `json:"triggerConfiguration,omitempty"`
	MatcherLength        map[string]interface{} `json:"matcherLength,omitempty"`
}

// SchedulePreview lists the upcoming executions of a schedule.
type SchedulePreview struct {
	NextExecutions []string `json:"nextExecutions"`
}

// ExpressionPreviewRequest is the body of an expression preview.
type ExpressionPreviewRequest struct {
	Expression interface{}     `json:"expression"`
	Workflow   json.RawMessage `json:"workflow"`
	Task       string          `json:"task,omitempty"`
	// Context simulates what the expression resolves against: an object
	// with any of "event", "input" (overrides the workflow's input) and
	// "taskResults" (keyed by task name, replacing the sample results).
	// Omitted, everything falls back to the workflow definition.
	Context json.RawMessage `json:"context,omitempty"`
}

// ExpressionPreview is the evaluated expression.
type ExpressionPreview struct {
	Value interface{} `json:"value"`
}

func (h *Handler) postPreview(ctx context.Context, op, path string, body, out interface{}) error {
	resp, err := h.request(ctx).
		SetHeader("Content-Type", "application/json").
		SetBody(body).
		Post(path)
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if err := httpclient.CheckResponse(resp); err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if err := json.Unmarshal(resp.Body(), out); err != nil {
		return fmt.Errorf("%s: parse response: %w", op, err)
	}
	return nil
}

// ValidateEventTrigger validates an event trigger configuration.
func (h *Handler) ValidateEventTrigger(ctx context.Context, triggerConfig json.RawMessage) (*EventTriggerValidation, error) {
	var out EventTriggerValidation
	body := map[string]json.RawMessage{"triggerConfiguration": triggerConfig}
	if err := h.postPreview(ctx, "validate event trigger", "/platform/automation/v1/event-triggers/validate", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewSchedule returns the next executions of a schedule.
func (h *Handler) PreviewSchedule(ctx context.Context, schedule json.RawMessage) (*SchedulePreview, error) {
	var out SchedulePreview
	body := map[string]json.RawMessage{"schedule": schedule}
	if err := h.postPreview(ctx, "preview schedule", "/platform/automation/v1/schedules/preview", body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// PreviewExpression evaluates an expression against a workflow.
func (h *Handler) PreviewExpression(ctx context.Context, req ExpressionPreviewRequest) (*ExpressionPreview, error) {
	var out ExpressionPreview
	if err := h.postPreview(ctx, "preview expression", "/platform/automation/v1/expressions/preview", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
