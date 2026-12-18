package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// TestDraftEndpoints runs every draft call with admin access on, off, and
// never configured. Off and unconfigured must send the very same requests,
// without any adminAccess parameter.
func TestDraftEndpoints(t *testing.T) {
	adminOn := []string{
		"GET /platform/automation/v1/workflows/a%3Ab/draft adminAccess=true",
		"PUT /platform/automation/v1/workflows/a%3Ab/draft adminAccess=true",
		"POST /platform/automation/v1/workflows/a%3Ab/draft/deploy adminAccess=true",
		"DELETE /platform/automation/v1/workflows/a%3Ab/draft adminAccess=true",
	}
	adminOff := []string{
		"GET /platform/automation/v1/workflows/a%3Ab/draft",
		"PUT /platform/automation/v1/workflows/a%3Ab/draft",
		"POST /platform/automation/v1/workflows/a%3Ab/draft/deploy",
		"DELETE /platform/automation/v1/workflows/a%3Ab/draft",
	}
	tests := []struct {
		name  string
		setup func(*Handler) *Handler
		want  []string
	}{
		{"WithAdminAccess(true)", func(h *Handler) *Handler { return h.WithAdminAccess(true) }, adminOn},
		{"WithAdminAccess(false)", func(h *Handler) *Handler { return h.WithAdminAccess(false) }, adminOff},
		{"WithAdminAccess not called", func(h *Handler) *Handler { return h }, adminOff},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var calls []string
			mux := http.NewServeMux()
			mux.HandleFunc("/platform/automation/v1/workflows/", func(w http.ResponseWriter, r *http.Request) {
				call := r.Method + " " + r.URL.EscapedPath()
				if q := r.URL.Query(); q.Has("adminAccess") {
					call += " adminAccess=" + q.Get("adminAccess")
				}
				calls = append(calls, call)
				w.Header().Set("Content-Type", "application/json")
				switch r.Method {
				case http.MethodPut:
					w.WriteHeader(http.StatusCreated)
				case http.MethodDelete:
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = w.Write([]byte(`{"id":"a:b","title":"T","modificationInfo":{"lastModifiedBy":"u"},"lastExecution":{"id":"e"}}`))
			})
			h := tt.setup(NewHandler(newTestClient(t, mux)))
			ctx := context.Background()

			d, err := h.GetDraft(ctx, "a:b")
			if err != nil || d.Title != "T" || d.ModificationInfo["lastModifiedBy"] != "u" || d.LastExecution["id"] != "e" {
				t.Fatalf("GetDraft = %+v, %v", d, err)
			}
			if _, created, err := h.PutDraft(ctx, "a:b", []byte(`{}`)); err != nil || !created {
				t.Fatalf("PutDraft created=%v err=%v, want created for 201", created, err)
			}
			if _, err := h.DeployDraft(ctx, "a:b"); err != nil {
				t.Fatalf("DeployDraft: %v", err)
			}
			if err := h.DeleteDraft(ctx, "a:b"); err != nil {
				t.Fatalf("DeleteDraft: %v", err)
			}

			if strings.Join(calls, "\n") != strings.Join(tt.want, "\n") {
				t.Errorf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), strings.Join(tt.want, "\n"))
			}
		})
	}
}

func TestPutDraft_UpdateIsNotCreated(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/automation/v1/workflows/wf/draft", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"wf"}`))
	})
	_, created, err := NewHandler(newTestClient(t, mux)).PutDraft(context.Background(), "wf", []byte(`{}`))
	if err != nil || created {
		t.Fatalf("created=%v err=%v, want an update", created, err)
	}
}

// Field errors are keyed by field, so they live in APIError.Details; they must
// arrive whole, however long.
func TestDraft_ErrorDetailsAreNotTruncated(t *testing.T) {
	long := strings.Repeat("x", 2000)
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/automation/v1/workflows/wf/draft/deploy", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{
			"code": 400, "message": "Validation failed",
			"details": map[string]any{"tasks": map[string]any{"a": map[string]any{"input": long}}},
		}})
	})
	_, err := NewHandler(newTestClient(t, mux)).DeployDraft(context.Background(), "wf")
	var apiErr *httpclient.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want an APIError", err)
	}
	if !strings.Contains(apiErr.Details, long) {
		t.Errorf("details truncated: %d bytes", len(apiErr.Details))
	}
}

// Task inputs are arbitrary JSON: an integer above 2^53 must reach the caller
// as the exact token the server sent, or a draft read and applied back
// silently changes it.
func TestGetDraft_KeepsLargeIntegersExact(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/automation/v1/workflows/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"wf","title":"T","tasks":{"t":{"input":{"ts":9007199254740993}}}}`))
	})
	d, err := NewHandler(newTestClient(t, mux)).GetDraft(context.Background(), "wf")
	if err != nil {
		t.Fatalf("GetDraft: %v", err)
	}
	out, err := json.Marshal(d.Tasks)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), `"ts":9007199254740993`) {
		t.Errorf("tasks = %s, want ts kept exact", out)
	}
}
