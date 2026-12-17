package apply

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func draftServer(t *testing.T, existing bool, putStatus int, seen *[]string, putBody *map[string]any) map[string]http.HandlerFunc {
	t.Helper()
	return map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"/platform/automation/v1/workflows/": func(w http.ResponseWriter, r *http.Request) {
			*seen = append(*seen, r.Method+" "+r.URL.Path+" admin="+r.URL.Query().Get("adminAccess"))
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet:
				if !existing {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
					return
				}
				_, _ = w.Write([]byte(`{"id":"wf-1","title":"T","owner":"someone"}`))
			case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/draft"):
				b, _ := io.ReadAll(r.Body)
				_ = json.Unmarshal(b, putBody)
				w.WriteHeader(putStatus)
				_, _ = w.Write([]byte(`{"id":"` + strings.Split(r.URL.Path, "/")[5] + `","title":"T"}`))
			default:
				w.WriteHeader(http.StatusTeapot)
			}
		},
	}
}

func TestApplyWorkflowDraft_NoIDGeneratesMatchingIDAndWritesItBack(t *testing.T) {
	var seen []string
	var body map[string]any
	srv, c := newApplyTestServer(t, draftServer(t, false, http.StatusCreated, &seen, &body))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "wf.json")
	if err := os.WriteFile(file, []byte(`{"title":"T","tasks":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	results, err := NewApplier(c).WithSourceFile(file).WithStderr(io.Discard).
		Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{Draft: true, WriteID: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	res := results[0].(*WorkflowApplyResult)
	if res.Action != ActionCreated || !res.Draft {
		t.Fatalf("result = %+v", res)
	}
	if len(seen) != 1 || !strings.HasPrefix(seen[0], "PUT /platform/automation/v1/workflows/") {
		t.Fatalf("calls = %v, want a single PUT to /draft", seen)
	}
	id, _ := body["id"].(string)
	if id == "" || !strings.Contains(seen[0], "/"+id+"/draft") {
		t.Errorf("body id %q must match the path id (%s)", id, seen[0])
	}
	written, _ := os.ReadFile(file)
	if !strings.Contains(string(written), id) {
		t.Errorf("--write-id did not stamp %s into the file: %s", id, written)
	}
}

func TestApplyWorkflowDraft_ExistingWorkflowIsUpdated(t *testing.T) {
	var seen []string
	var body map[string]any
	srv, c := newApplyTestServer(t, draftServer(t, true, http.StatusOK, &seen, &body))
	defer srv.Close()

	results, err := NewApplier(c).Apply([]byte(`{"id":"wf-1","title":"T","tasks":{}}`), ApplyOptions{Draft: true, AdminAccess: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res := results[0].(*WorkflowApplyResult); res.Action != ActionUpdated || !res.Draft {
		t.Fatalf("result = %+v", res)
	}
	want := []string{
		"GET /platform/automation/v1/workflows/wf-1 admin=true",
		"PUT /platform/automation/v1/workflows/wf-1/draft admin=true",
	}
	if strings.Join(seen, "|") != strings.Join(want, "|") {
		t.Errorf("calls = %v, want %v", seen, want)
	}
}

func TestApplyWorkflowDraft_UnknownIDCreatesUndeployedWorkflow(t *testing.T) {
	var seen []string
	var body map[string]any
	srv, c := newApplyTestServer(t, draftServer(t, false, http.StatusCreated, &seen, &body))
	defer srv.Close()

	results, err := NewApplier(c).Apply([]byte(`{"id":"wf-new","title":"T","tasks":{}}`), ApplyOptions{Draft: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res := results[0].(*WorkflowApplyResult); res.Action != ActionCreated || res.ID != "wf-new" {
		t.Fatalf("result = %+v", res)
	}
}

// Without --draft the live create path is unchanged.
func TestApplyWorkflow_WithoutDraftStillPostsLive(t *testing.T) {
	var method, path string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"/platform/automation/v1/workflows": func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"new","title":"T"}`))
		},
	})
	defer srv.Close()

	results, err := NewApplier(c).WithStderr(io.Discard).Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if method != http.MethodPost || path != "/platform/automation/v1/workflows" || results[0].(*WorkflowApplyResult).Draft {
		t.Errorf("got %s %s, draft=%v", method, path, results[0].(*WorkflowApplyResult).Draft)
	}
}

// The generic write-id hint omits --draft; following it would apply the live
// workflow.
func TestApplyWorkflowDraft_WriteIDHintKeepsDraft(t *testing.T) {
	var seen []string
	var body map[string]any
	srv, c := newApplyTestServer(t, draftServer(t, false, http.StatusCreated, &seen, &body))
	defer srv.Close()

	var stderr strings.Builder
	file := filepath.Join(t.TempDir(), "wf.yaml")
	if _, err := NewApplier(c).WithSourceFile(file).WithStderr(&stderr).
		Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{Draft: true}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !strings.Contains(stderr.String(), "dtctl apply workflow -f "+file+" --draft --write-id --id ") {
		t.Errorf("hint = %q, want the draft apply command", stderr.String())
	}
}
