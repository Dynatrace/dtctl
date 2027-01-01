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

// The generated id goes into the bytes; re-encoding the decoded workflow would
// round every number above 2^53 through float64.
func TestApplyWorkflowDraft_NoIDKeepsNumbersExact(t *testing.T) {
	var raw string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"/platform/automation/v1/workflows/": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			raw = string(b)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + strings.Split(r.URL.Path, "/")[5] + `","title":"T"}`))
		},
	})
	defer srv.Close()

	if _, err := NewApplier(c).WithStderr(io.Discard).
		Apply([]byte(`{"title":"T","tasks":{"t":{"input":{"ts":9007199254740993}}}}`), ApplyOptions{Draft: true}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !strings.Contains(raw, `"ts":9007199254740993`) {
		t.Errorf("PUT body = %s, want ts kept exact", raw)
	}
}

// `--draft --write-id --id <id>` must stamp the id into a file without one,
// or the next plain apply creates another workflow: on an update (the
// recovery the create hint prints) and on a create (an id no workflow has,
// so the PUT returns 201).
func TestApplyWorkflowDraft_WriteIDWithOverrideIDStamps(t *testing.T) {
	for _, tc := range []struct {
		name     string
		existing bool
		status   int
		want     string
	}{
		{"update", true, http.StatusOK, ActionUpdated},
		{"create", false, http.StatusCreated, ActionCreated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			var body map[string]any
			srv, c := newApplyTestServer(t, draftServer(t, tc.existing, tc.status, &seen, &body))
			defer srv.Close()

			file := filepath.Join(t.TempDir(), "wf.yaml")
			if err := os.WriteFile(file, []byte("title: T\ntasks: {}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr strings.Builder
			results, err := NewApplier(c).WithSourceFile(file).WithStderr(&stderr).
				Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{Draft: true, WriteID: true, OverrideID: "wf-1"})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if res := results[0].(*WorkflowApplyResult); res.Action != tc.want {
				t.Fatalf("result = %+v, want %s", res, tc.want)
			}
			written, _ := os.ReadFile(file)
			if !strings.HasPrefix(string(written), "id: wf-1\n") {
				t.Errorf("file = %q, want the id stamped", written)
			}
			if !strings.Contains(stderr.String(), "Wrote id wf-1") {
				t.Errorf("stderr = %q, want the write-back reported", stderr.String())
			}

			// A file that already has an id is left alone, and nothing claims a write.
			stderr.Reset()
			if _, err := NewApplier(c).WithSourceFile(file).WithStderr(&stderr).
				Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{Draft: true, WriteID: true, OverrideID: "wf-1"}); err != nil {
				t.Fatalf("second Apply: %v", err)
			}
			if strings.Contains(stderr.String(), "Wrote id") {
				t.Errorf("stderr = %q, want no write-back claim for a file that has an id", stderr.String())
			}
		})
	}
}

// A draft dry run resolves the action the way the draft PUT will, with reads
// only, and says that the draft is the target.
func TestApplyWorkflowDraft_DryRun(t *testing.T) {
	for _, tc := range []struct {
		name       string
		doc        string
		live       bool
		hasDraft   bool
		wantAction string
		wantCalls  []string
	}{
		{"no id creates", `{"title":"T","tasks":{}}`, false, false, ActionCreated, nil},
		{"unknown id creates an undeployed workflow", `{"id":"wf-1","title":"T","tasks":{}}`, false, false, ActionCreated,
			[]string{"GET /platform/automation/v1/workflows/wf-1"}},
		{"first draft of a deployed workflow is created", `{"id":"wf-1","title":"T","tasks":{}}`, true, false, ActionCreated,
			[]string{"GET /platform/automation/v1/workflows/wf-1", "GET /platform/automation/v1/workflows/wf-1/draft"}},
		{"existing draft is updated", `{"id":"wf-1","title":"T","tasks":{}}`, true, true, ActionUpdated,
			[]string{"GET /platform/automation/v1/workflows/wf-1", "GET /platform/automation/v1/workflows/wf-1/draft"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
				"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
				"/platform/automation/v1/workflows/": func(w http.ResponseWriter, r *http.Request) {
					calls = append(calls, r.Method+" "+r.URL.Path)
					w.Header().Set("Content-Type", "application/json")
					found := tc.live
					if strings.HasSuffix(r.URL.Path, "/draft") {
						found = tc.hasDraft
					}
					if r.Method != http.MethodGet || !found {
						w.WriteHeader(http.StatusNotFound)
						_, _ = w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
						return
					}
					_, _ = w.Write([]byte(`{"id":"wf-1","title":"T","isDeployed":true}`))
				},
			})
			defer srv.Close()

			results, err := NewApplier(c).Apply([]byte(tc.doc), ApplyOptions{Draft: true, DryRun: true})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			res, ok := results[0].(*DryRunResult)
			if !ok || !res.Draft || res.Action != tc.wantAction {
				t.Fatalf("result = %#v, want a draft dry run that is %q", results[0], tc.wantAction)
			}
			if strings.Join(calls, "|") != strings.Join(tc.wantCalls, "|") {
				t.Errorf("calls = %v, want %v", calls, tc.wantCalls)
			}
		})
	}
}

// A failed lookup is not an absent workflow: the preview must not promise a
// create it cannot know about.
func TestApplyWorkflowDraft_DryRunLookupErrorFails(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"/platform/automation/v1/workflows/": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
		},
	})
	defer srv.Close()

	if _, err := NewApplier(c).Apply([]byte(`{"id":"wf-1","title":"T"}`), ApplyOptions{Draft: true, DryRun: true}); err == nil {
		t.Fatal("dry run succeeded on a 403, want the lookup error")
	}
}

// The recovery update must stamp the id even when a task input carries an
// "id:" of its own.
func TestApplyWorkflowDraft_WriteIDIgnoresNestedID(t *testing.T) {
	var seen []string
	var body map[string]any
	srv, c := newApplyTestServer(t, draftServer(t, true, http.StatusOK, &seen, &body))
	defer srv.Close()

	file := filepath.Join(t.TempDir(), "wf.yaml")
	content := "title: T\ntasks:\n  fetch:\n    input:\n      id: not-the-workflow\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewApplier(c).WithSourceFile(file).WithStderr(io.Discard).
		Apply([]byte(`{"title":"T","tasks":{"fetch":{"input":{"id":"not-the-workflow"}}}}`), ApplyOptions{Draft: true, WriteID: true, OverrideID: "wf-1"}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	written, _ := os.ReadFile(file)
	if !strings.HasPrefix(string(written), "id: wf-1\n") {
		t.Errorf("file = %q, want the workflow id stamped", written)
	}
}

// The recovery update fills an empty id in a flow-style YAML file, which
// starts with a brace but is no JSON, and keeps an anchor on the id; a form it
// cannot rewrite is reported as a warning, never passed over in silence.
func TestApplyWorkflowDraft_WriteIDFlowYAMLAndWarnings(t *testing.T) {
	for _, tc := range []struct {
		name, content, want, wantWarning string
	}{
		{"flow mapping with an empty id", "{id: \"\", title: T, tasks: {}}\n", "{id: wf-1, title: T, tasks: {}}\n", ""},
		{"anchored empty id", "id: &wid ''\ntitle: T\ntasks: {}\nnote: *wid\n", "id: &wid wf-1\ntitle: T\ntasks: {}\nnote: *wid\n", ""},
		{"empty block scalar id", "id: |\ntitle: T\ntasks: {}\n", "id: |\ntitle: T\ntasks: {}\n", "could not write ID back to file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var seen []string
			var body map[string]any
			srv, c := newApplyTestServer(t, draftServer(t, true, http.StatusOK, &seen, &body))
			defer srv.Close()

			file := filepath.Join(t.TempDir(), "wf.yaml")
			if err := os.WriteFile(file, []byte(tc.content), 0o600); err != nil {
				t.Fatal(err)
			}
			var stderr strings.Builder
			results, err := NewApplier(c).WithSourceFile(file).WithStderr(&stderr).
				Apply([]byte(`{"title":"T","tasks":{}}`), ApplyOptions{Draft: true, WriteID: true, OverrideID: "wf-1"})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if written, _ := os.ReadFile(file); string(written) != tc.want {
				t.Errorf("file = %q, want %q", written, tc.want)
			}
			warnings := strings.Join(results[0].(*WorkflowApplyResult).Warnings, "\n")
			if tc.wantWarning == "" && warnings != "" {
				t.Errorf("warnings = %q, want none", warnings)
			}
			if tc.wantWarning != "" && !strings.Contains(warnings, tc.wantWarning) {
				t.Errorf("warnings = %q, want %q", warnings, tc.wantWarning)
			}
		})
	}
}

// A YAML workflow goes through the YAML-to-JSON conversion before the id is
// injected: numbers a float64 cannot hold must reach the PUT body as written.
func TestApplyWorkflowDraft_YAMLKeepsNumbersExact(t *testing.T) {
	var raw string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
		"/platform/automation/v1/workflows/": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			raw = string(b)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id":"` + strings.Split(r.URL.Path, "/")[5] + `","title":"T"}`))
		},
	})
	defer srv.Close()

	yamlDoc := "title: T\ntasks:\n  t:\n    input:\n      a: 9007199254740993\n      b: 9007199254740993.0\n      c: 12345678901234567890123\n"
	if _, err := NewApplier(c).WithStderr(io.Discard).Apply([]byte(yamlDoc), ApplyOptions{Draft: true}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, want := range []string{`"a":9007199254740993`, `"b":9007199254740993.0`, `"c":12345678901234567890123`} {
		if !strings.Contains(raw, want) {
			t.Errorf("PUT body = %s, want %s", raw, want)
		}
	}
}
