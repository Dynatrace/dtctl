package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

func previewServer(t *testing.T, path string, status int, response string, got *map[string]json.RawMessage) *Handler {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, got); err != nil {
			t.Errorf("body %q: %v", b, err)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	})
	return NewHandler(newTestClient(t, mux))
}

func TestValidateEventTrigger_InvalidIsAResultNotAnError(t *testing.T) {
	var body map[string]json.RawMessage
	h := previewServer(t, "/platform/automation/v1/event-triggers/validate", 200,
		`{"valid":false,"details":{"errorCode":"MATCHER_INVALID","matcherErrors":["bad"]},"matcherLength":{"used":3,"limit":2}}`, &body)

	res, err := h.ValidateEventTrigger(context.Background(), json.RawMessage(`{"type":"events"}`))
	if err != nil {
		t.Fatalf("err = %v, want none for valid:false", err)
	}
	if res.Valid || res.Details["errorCode"] != "MATCHER_INVALID" || res.MatcherLength["limit"] != float64(2) {
		t.Errorf("result = %+v", res)
	}
	if string(body["triggerConfiguration"]) != `{"type":"events"}` {
		t.Errorf("body = %v", body)
	}
}

func TestPreviewSchedule(t *testing.T) {
	var body map[string]json.RawMessage
	h := previewServer(t, "/platform/automation/v1/schedules/preview", 200, `{"nextExecutions":["2026-01-01T00:00:00Z"]}`, &body)
	res, err := h.PreviewSchedule(context.Background(), json.RawMessage(`{"trigger":{}}`))
	if err != nil || len(res.NextExecutions) != 1 {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if string(body["schedule"]) != `{"trigger":{}}` {
		t.Errorf("body = %v", body)
	}
}

func TestPreviewSchedule_BadRequestKeepsDetails(t *testing.T) {
	var body map[string]json.RawMessage
	h := previewServer(t, "/platform/automation/v1/schedules/preview", 400,
		`{"error":{"code":400,"message":"Invalid","details":{"schedule":{"trigger":["required"]}}}}`, &body)
	_, err := h.PreviewSchedule(context.Background(), json.RawMessage(`{}`))
	var apiErr *httpclient.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 400 || apiErr.Details == "" {
		t.Fatalf("err = %v, want a 400 APIError with details", err)
	}
}

func TestPreviewExpression_BodyShape(t *testing.T) {
	var body map[string]json.RawMessage
	h := previewServer(t, "/platform/automation/v1/expressions/preview", 200, `{"value":"x"}`, &body)

	res, err := h.PreviewExpression(context.Background(), ExpressionPreviewRequest{
		Expression: "{{ 1 }}", Workflow: json.RawMessage(`{"title":"t"}`),
	})
	if err != nil || res.Value != "x" {
		t.Fatalf("res = %+v, err = %v", res, err)
	}
	if string(body["expression"]) != `"{{ 1 }}"` || string(body["workflow"]) != `{"title":"t"}` {
		t.Errorf("body = %v", body)
	}
	if _, ok := body["task"]; ok {
		t.Error("task must be omitted when empty")
	}
}

func TestPreviewExpression_SendsContextOnlyWhenSet(t *testing.T) {
	var body map[string]json.RawMessage
	h := previewServer(t, "/platform/automation/v1/expressions/preview", 200, `{"value":3}`, &body)

	if _, err := h.PreviewExpression(context.Background(), ExpressionPreviewRequest{
		Expression: "{{ 1 }}", Workflow: json.RawMessage(`{}`),
		Context: json.RawMessage(`{"taskResults":{"fetch":{"count":3}}}`),
	}); err != nil {
		t.Fatal(err)
	}
	if string(body["context"]) != `{"taskResults":{"fetch":{"count":3}}}` {
		t.Errorf("context = %s", body["context"])
	}

	body = nil
	if _, err := h.PreviewExpression(context.Background(), ExpressionPreviewRequest{Expression: "x", Workflow: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["context"]; ok {
		t.Error("context must be omitted when not set")
	}
}
