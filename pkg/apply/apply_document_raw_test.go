package apply

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"testing"
)

// rawPart is one multipart part captured from a request.
type rawPart struct {
	contentType string
	body        string
}

func readParts(t *testing.T, r *http.Request) map[string]rawPart {
	t.Helper()
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		t.Fatalf("parse content type: %v", err)
	}
	mr := multipart.NewReader(r.Body, params["boundary"])
	parts := map[string]rawPart{}
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return parts
		}
		if err != nil {
			t.Fatalf("next part: %v", err)
		}
		b, _ := io.ReadAll(p)
		parts[p.FormName()] = rawPart{contentType: p.Header.Get("Content-Type"), body: string(b)}
	}
}

const rawMD = "# Team strategy\n\nSome **markdown**.\n"

func TestApply_MarkdownCreate_UploadsRawBytes(t *testing.T) {
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			customDocMultipartCreateResponse(w, "md-1", "Team strategy", "markdown")
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
	})
	defer srv.Close()

	results, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown"})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	res := results[0].(*DocumentApplyResult)
	if res.Action != ActionCreated || res.ResourceType != "markdown" || res.ID != "md-1" {
		t.Errorf("unexpected result %+v", res)
	}
	if got["content"].body != rawMD {
		t.Errorf("content = %q, want unchanged markdown", got["content"].body)
	}
	if got["content"].contentType != "text/markdown" {
		t.Errorf("content type = %q, want text/markdown", got["content"].contentType)
	}
	if got["name"].body != "Team strategy" || got["type"].body != "markdown" {
		t.Errorf("name/type = %q/%q", got["name"].body, got["type"].body)
	}
}

func TestApply_MarkdownUpdate_UploadsRawBytes(t *testing.T) {
	const id = "md-existing"
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/" + id + "/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{"id": id, "name": "Old", "type": "markdown", "version": 2, "owner": "x"})
		},
		"/platform/document/v1/documents/" + id: func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPatch || r.URL.Query().Get("optimistic-locking-version") != "2" {
				t.Errorf("unexpected %s %s", r.Method, r.URL)
			}
			got = readParts(t, r)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{"id": id, "name": "Old", "type": "markdown", "version": 3})
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) },
	})
	defer srv.Close()

	results, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: id, RequireExisting: true})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if res := results[0].(*DocumentApplyResult); res.Action != ActionUpdated {
		t.Errorf("action = %q, want updated", res.Action)
	}
	if got["content"].body != rawMD || got["content"].contentType != "text/markdown" {
		t.Errorf("content part = %+v", got["content"])
	}
	if _, sent := got["name"]; sent {
		t.Error("update must not rename the document unless --name is given")
	}
}

func TestApply_MarkdownUpdate_RequiresID(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	_, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", RequireExisting: true})
	if err == nil || !strings.Contains(err.Error(), "without an id") {
		t.Errorf("expected missing id error, got %v", err)
	}
}

func TestApply_MarkdownEmptyFile(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	if _, err := NewApplier(c).Apply(nil, ApplyOptions{Type: "markdown"}); err == nil {
		t.Error("expected error for empty markdown")
	}
}

func TestApply_MarkdownDryRun_SendsNothing(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	results, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", DryRun: true})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	// The same result type the JSON document path returns for a dry run.
	if res := results[0].(*DryRunResult); res.Name != "Team strategy" || res.Action != ActionCreated {
		t.Errorf("result = %+v", res)
	}
}

// A dry run looks the target up like the real run, so it reports an update
// for an existing document and refuses what the real run refuses.
func TestApply_MarkdownDryRun_ChecksTarget(t *testing.T) {
	written := false
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/md-1/metadata":   metadataHandler("md-1", "markdown"),
		"/platform/document/v1/documents/dash-1/metadata": metadataHandler("dash-1", "dashboard"),
		"/platform/document/v1/documents/md-1":            func(w http.ResponseWriter, r *http.Request) { written = true },
		"/platform/document/v1/documents/dash-1":          func(w http.ResponseWriter, r *http.Request) { written = true },
	})
	defer srv.Close()

	results, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: "md-1", DryRun: true})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if res := results[0].(*DryRunResult); res.Action != ActionUpdated || res.ExistingName != "Old" {
		t.Errorf("result = %+v, want an update of the existing document", res)
	}
	if _, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: "dash-1", DryRun: true}); err == nil || !strings.Contains(err.Error(), "is a dashboard") {
		t.Errorf("dry run onto a dashboard: err = %v, want the type refusal", err)
	}
	if written {
		t.Error("a dry run must not write")
	}
}

// The wrapper people write by hand, with no --type: the "content" string is
// the body, not the whole JSON object.
func TestApply_MarkdownWrapper_UploadsContentString(t *testing.T) {
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			customDocMultipartCreateResponse(w, "md-1", "Strategy", "markdown")
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	wrapper := `{"type":"markdown","name":"Strategy","description":"Q3","content":"# Team strategy\n\nSome **markdown**.\n"}`
	results, err := NewApplier(c).WithSourceFile("wrapper.json").Apply([]byte(wrapper), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if res := results[0].(*DocumentApplyResult); res.ResourceType != "markdown" || res.Action != ActionCreated {
		t.Errorf("result = %+v", res)
	}
	if got["content"].body != rawMD || got["content"].contentType != "text/markdown" {
		t.Errorf("content part = %+v, want the content string as text/markdown", got["content"])
	}
	if got["name"].body != "Strategy" || got["description"].body != "Q3" {
		t.Errorf("name/description = %q/%q, want the wrapper's", got["name"].body, got["description"].body)
	}
}

// 'get document -o yaml' output applies back: its id names the target and its
// content string is the new body.
func TestApply_MarkdownExport_RoundTrip(t *testing.T) {
	const id = "md-existing"
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/" + id + "/metadata": metadataHandler(id, "markdown"),
		"/platform/document/v1/documents/" + id: func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{"id": id, "name": "Renamed", "type": "markdown", "version": 2})
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	export := "id: " + id + "\nname: Renamed\ntype: markdown\nversion: 1\ncontent: |\n  # Team strategy\n\n  Some **markdown**.\n"
	results, err := NewApplier(c).WithSourceFile("doc.yaml").Apply([]byte(export), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if res := results[0].(*DocumentApplyResult); res.Action != ActionUpdated || res.ID != id {
		t.Errorf("result = %+v", res)
	}
	if got["content"].body != rawMD || got["content"].contentType != "text/markdown" {
		t.Errorf("content part = %+v", got["content"])
	}
	if got["name"].body != "Renamed" {
		t.Errorf("name = %q, want the export's name", got["name"].body)
	}
}

// A .md file is the body even when its text happens to parse as an object
// with a "content" key.
func TestApply_MarkdownFile_IsNeverUnwrapped(t *testing.T) {
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			customDocMultipartCreateResponse(w, "md-1", "notes", "markdown")
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	const body = "content: what this page covers\n"
	if _, err := NewApplier(c).WithSourceFile("notes.md").Apply([]byte(body), ApplyOptions{Type: "markdown"}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if got["content"].body != body {
		t.Errorf("content = %q, want the file unchanged", got["content"].body)
	}
}

func TestApply_MarkdownWrapper_RefusesNonStringContent(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	_, err := NewApplier(c).Apply([]byte(`{"type":"markdown","content":{"text":"x"}}`), ApplyOptions{})
	if err == nil || !strings.Contains(err.Error(), "must be a string") {
		t.Errorf("err = %v, want the string-content error", err)
	}
}

func metadataHandler(id, docType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{"id": id, "name": "Old", "type": docType, "version": 1, "owner": "x"})
	}
}

func notFoundHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	w.Write([]byte(`{"error":{"code":404,"message":"Document not found"}}`))
}

func unauthorizedUser(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusUnauthorized) }

func TestApply_MarkdownUpdate_RefusesOtherType(t *testing.T) {
	const id = "dash-1"
	patched := false
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/" + id + "/metadata": metadataHandler(id, "dashboard"),
		"/platform/document/v1/documents/" + id:               func(w http.ResponseWriter, r *http.Request) { patched = true },
		"/platform/metadata/v1/user":                          unauthorizedUser,
	})
	defer srv.Close()

	_, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: id})
	if err == nil || !strings.Contains(err.Error(), "is a dashboard") {
		t.Fatalf("expected type mismatch error, got %v", err)
	}
	if patched {
		t.Error("the dashboard must not be overwritten")
	}
}

func TestApply_MarkdownUpdate_NotFound(t *testing.T) {
	const id = "md-missing"
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/" + id + "/metadata": notFoundHandler,
		"/platform/metadata/v1/user":                          unauthorizedUser,
	})
	defer srv.Close()

	_, err := NewApplier(c).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: id, RequireExisting: true})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected not found error, got %v", err)
	}
}

func TestApply_MarkdownCreate_UUIDIDIsDropped(t *testing.T) {
	const id = "0b5a2c4e-1f3d-4a6b-8c9d-0e1f2a3b4c5d"
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/" + id + "/metadata": notFoundHandler,
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			customDocMultipartCreateResponse(w, "md-new", "Team strategy", "markdown")
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	var stderr strings.Builder
	results, err := NewApplier(c).WithStderr(&stderr).Apply([]byte(rawMD), ApplyOptions{Type: "markdown", OverrideID: id})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if _, sent := got["id"]; sent {
		t.Error("a UUID id must not be sent on create")
	}
	if res := results[0].(*DocumentApplyResult); res.ID != "md-new" || len(res.Warnings) == 0 {
		t.Errorf("result = %+v, want new id and a warning", res)
	}
	if !strings.Contains(stderr.String(), "UUID") {
		t.Errorf("stderr = %q, want the UUID note", stderr.String())
	}
}

func TestApply_MarkdownCreate_NameFromFileName(t *testing.T) {
	var got map[string]rawPart
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readParts(t, r)
			customDocMultipartCreateResponse(w, "md-1", "", "markdown")
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	_, err := NewApplier(c).WithSourceFile("notes/release-plan.md").Apply([]byte("no heading here\n"), ApplyOptions{Type: "markdown"})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if got["name"].body != "release-plan" {
		t.Errorf("name = %q, want the file's base name", got["name"].body)
	}
}

func TestApply_MarkdownWhitespaceOnly(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	if _, err := NewApplier(c).Apply([]byte(" \n\t\n"), ApplyOptions{Type: "markdown"}); err == nil {
		t.Error("expected error for whitespace-only markdown")
	}
}

func TestApply_MarkdownRefusesWriteIDAndAdminAccess(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{})
	defer srv.Close()
	for name, opts := range map[string]ApplyOptions{
		"write-id":     {Type: "markdown", WriteID: true},
		"admin-access": {Type: "markdown", AdminAccess: true},
	} {
		if _, err := NewApplier(c).Apply([]byte(rawMD), opts); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestApply_MarkdownPreApplyHook(t *testing.T) {
	created := false
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			created = true
			customDocMultipartCreateResponse(w, "md-1", "Team strategy", "markdown")
		},
		"/platform/metadata/v1/user": unauthorizedUser,
	})
	defer srv.Close()

	// The hook sees the raw markdown on stdin and rejects it.
	reject := writeHookScript(t, `grep -q '^# Team strategy' && exit 3; exit 0`)
	_, err := NewApplier(c).WithPreApplyHook(reject).WithSourceFile("s.md").
		WithHookOutputs(io.Discard, io.Discard).Apply([]byte(rawMD), ApplyOptions{Type: "markdown"})
	var hookErr *HookRejectedError
	if !errorAs(err, &hookErr) || hookErr.ExitCode != 3 {
		t.Fatalf("expected HookRejectedError with exit 3, got %v", err)
	}
	if created {
		t.Error("a rejected apply must not create the document")
	}

	// --no-hooks skips it.
	if _, err := NewApplier(c).WithPreApplyHook(reject).WithSourceFile("s.md").
		Apply([]byte(rawMD), ApplyOptions{Type: "markdown", NoHooks: true}); err != nil || !created {
		t.Errorf("with NoHooks: err = %v, created = %v", err, created)
	}
}
