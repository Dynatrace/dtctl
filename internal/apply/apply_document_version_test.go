package apply

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/util/format"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// versionDocServer serves documents at a live version and records the
// optimistic-locking-version of every update it receives.
type versionDocServer struct {
	mu      sync.Mutex
	patches map[string][]string // document id -> optimistic-locking-version per PATCH
	uploads map[string][]string // document id -> content part per PATCH
	content map[string]string   // document id -> live content, when set
	stderr  bytes.Buffer        // what the applier writes to stderr
}

// setContent sets the live content GET serves for document id.
func (s *versionDocServer) setContent(id, content string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.content[id] = content
}

func (s *versionDocServer) sent(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.patches[id]
}

// uploaded is the content each update of document id sent.
func (s *versionDocServer) uploaded(id string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.uploads[id]
}

// newVersionDocServer serves each document in docs (id -> type) at version
// live, last modified by "user-b" at a fixed time.
func newVersionDocServer(t *testing.T, live int, docs map[string]string) (*versionDocServer, *Applier, func()) {
	t.Helper()
	s := &versionDocServer{patches: map[string][]string{}, uploads: map[string][]string{}, content: map[string]string{}}
	handlers := map[string]http.HandlerFunc{"/platform/metadata/v1/user": unauthorizedUser}
	for id, docType := range docs {
		id, docType := id, docType
		handlers["/platform/document/v1/documents/"+id+"/metadata"] = func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": id, "name": "Doc", "type": docType, "version": live, "owner": "owner-a",
				"modificationInfo": map[string]interface{}{
					"lastModifiedBy":   "user-b",
					"lastModifiedTime": "2026-10-20T10:02:00Z",
				},
			})
		}
		handlers["/platform/document/v1/documents/"+id] = func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				// The live content, which a stale update diffs against.
				s.mu.Lock()
				content, ok := s.content[id]
				s.mu.Unlock()
				if !ok {
					http.Error(w, "no content", http.StatusInternalServerError)
					return
				}
				const boundary = "doc-boundary"
				w.Header().Set("Content-Type", "multipart/form-data; boundary="+boundary)
				fmt.Fprintf(w, "--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n"+
					"{\"id\":%q,\"name\":\"Doc\",\"type\":%q,\"version\":%d}\r\n"+
					"--%s\r\nContent-Disposition: form-data; name=\"content\"; filename=\"content\"\r\nContent-Type: application/json\r\n\r\n%s\r\n--%s--\r\n",
					boundary, id, docType, live, boundary, content, boundary)
				return
			}
			if r.Method != http.MethodPatch {
				t.Errorf("%s %s: want PATCH", r.Method, r.URL.Path)
			}
			upload := ""
			if mr, err := r.MultipartReader(); err == nil {
				for part, err := mr.NextPart(); err == nil; part, err = mr.NextPart() {
					if part.FormName() == "content" {
						data, _ := io.ReadAll(part)
						upload = string(data)
					}
				}
			}
			s.mu.Lock()
			s.patches[id] = append(s.patches[id], r.URL.Query().Get("optimistic-locking-version"))
			s.uploads[id] = append(s.uploads[id], upload)
			s.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{"id": id, "name": "Doc", "type": docType, "version": live + 1})
		}
	}
	srv, c := newApplyTestServer(t, handlers)
	return s, NewApplier(c).WithStderr(&s.stderr), srv.Close
}

// resultWarnings is the warnings of a document apply's result.
func resultWarnings(t *testing.T, r ApplyResult) []string {
	t.Helper()
	switch v := r.(type) {
	case *DashboardApplyResult:
		return v.Warnings
	case *NotebookApplyResult:
		return v.Warnings
	case *DocumentApplyResult:
		return v.Warnings
	case *DryRunResult:
		return v.Warnings
	}
	t.Fatalf("result %T is not a document result", r)
	return nil
}

// staleWarning is the warning among warnings that an update went over changes
// made since its file's version, or "" when there is none.
func staleWarning(warnings []string) string {
	for _, w := range warnings {
		if strings.Contains(w, "A future release of dtctl will refuse such an update") {
			return w
		}
	}
	return ""
}

// TestApply_DocumentVersion covers which files carry a document version and
// what an update does with it: every file is written over the live version,
// as before, and one at another version with a warning that a future release
// will refuse it, whichever document --id targets.
func TestApply_DocumentVersion(t *testing.T) {
	const live = 3
	tests := []struct {
		name      string
		file      string
		opts      ApplyOptions
		wantStale bool
		wantWarn  string
	}{
		{
			name: "export at the live version",
			file: `{"id":"dash-1","type":"dashboard","version":3,"content":{"tiles":{},"version":21}}`,
		},
		{
			name: "YAML export at the live version",
			file: "id: dash-1\ntype: dashboard\nowner: owner-a\nisPrivate: false\nversion: 3\ncontent:\n  version: 21\n  tiles: {}\n",
		},
		{
			name:      "export at an older version",
			file:      `{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{},"version":21}}`,
			wantStale: true,
		},
		{
			name:      "YAML export at an older version",
			file:      "id: dash-1\ntype: dashboard\nversion: 1\ncontent:\n  version: 21\n  tiles: {}\n",
			wantStale: true,
		},
		{
			name:      "export at a version above the live one",
			file:      `{"id":"dash-1","type":"dashboard","version":7,"content":{"tiles":{}}}`,
			wantStale: true,
		},
		{
			name:      "version written as a string",
			file:      `{"id":"dash-1","type":"dashboard","version":"2","content":{"tiles":{}}}`,
			wantStale: true,
		},
		{
			name: "older version with --overwrite",
			file: `{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{}}}`,
			opts: ApplyOptions{Overwrite: true},
		},
		{
			name: "no root version",
			file: `{"id":"dash-1","type":"dashboard","content":{"tiles":{},"version":21}}`,
		},
		{
			name: "null root version",
			file: `{"id":"dash-1","type":"dashboard","version":null,"content":{"tiles":{}}}`,
		},
		{
			// The root version of a content-only dashboard is its schema version.
			name: "content-only dashboard aimed with --id",
			file: `{"version":21,"tiles":{}}`,
			opts: ApplyOptions{OverrideID: "dash-1"},
		},
		{
			name: "content-only dashboard that names itself",
			file: `{"id":"dash-1","version":21,"tiles":{}}`,
		},
		{
			// The file says which version it overwrites, whatever --id targets.
			name:      "export of another document aimed with --id",
			file:      `{"id":"dash-other","type":"dashboard","version":1,"content":{"tiles":{}}}`,
			opts:      ApplyOptions{OverrideID: "dash-1"},
			wantStale: true,
		},
		{
			name:      "export without an id aimed with --id",
			file:      `{"type":"dashboard","version":1,"content":{"tiles":{}}}`,
			opts:      ApplyOptions{OverrideID: "dash-1"},
			wantStale: true,
		},
		{
			name: "export without an id aimed with --id at the live version",
			file: `{"type":"dashboard","version":3,"content":{"tiles":{}}}`,
			opts: ApplyOptions{OverrideID: "dash-1"},
		},
		{
			name: "export of another document aimed with --id, with --overwrite",
			file: `{"id":"dash-other","type":"dashboard","version":1,"content":{"tiles":{}}}`,
			opts: ApplyOptions{OverrideID: "dash-1", Overwrite: true},
		},
		{
			name: "template without a version aimed with --id",
			file: `{"type":"dashboard","content":{"tiles":{}}}`,
			opts: ApplyOptions{OverrideID: "dash-1"},
		},
		{
			name:      "export aimed at itself with --id",
			file:      `{"id":"dash-1","type":"dashboard","version":1,"content":{"tiles":{}}}`,
			opts:      ApplyOptions{OverrideID: "dash-1"},
			wantStale: true,
		},
		{
			name:      "update document: export aimed at itself",
			file:      `{"id":"dash-1","type":"dashboard","version":1,"content":{"tiles":{}}}`,
			opts:      ApplyOptions{OverrideID: "dash-1", Type: "dashboard", RequireExisting: true},
			wantStale: true,
		},
		{
			name:      "custom document type",
			file:      `{"id":"cfg-1","type":"acme:config","version":2,"content":{"enabled":true}}`,
			wantStale: true,
		},
		{
			// A custom document's body may have "content" and "version" keys
			// of its own: not an export, so the whole file is the content.
			name: "custom document body with its own content and version",
			file: `{"content":"hello","version":2}`,
			opts: ApplyOptions{Type: "acme:config", OverrideID: "cfg-1"},
		},
		{
			// An object under "content" is what is stored, so the file is an
			// envelope and its root version the document's.
			name:      "custom document file with object content",
			file:      `{"content":{"setting":1},"version":2}`,
			opts:      ApplyOptions{Type: "acme:config", OverrideID: "cfg-1"},
			wantStale: true,
		},
		{
			name: "custom document body with its own non-numeric version",
			file: `{"content":"hello","version":"1.2.0"}`,
			opts: ApplyOptions{Type: "acme:config", OverrideID: "cfg-1"},
		},
		{
			name:     "root version that is not a version",
			file:     `{"id":"dash-1","type":"dashboard","version":"1.2.0","content":{"tiles":{}}}`,
			wantWarn: `the file's version 1.2.0 is not a document version: it must be the whole number 'dtctl get document -o yaml' writes, or left out. It was ignored, but a future release of dtctl will refuse the file`,
		},
		{
			name:     "fractional root version",
			file:     `{"id":"dash-1","type":"dashboard","version":2.5,"content":{"tiles":{}}}`,
			wantWarn: `the file's version 2.5 is not a document version`,
		},
		{
			// --overwrite writes over the live version whatever the file says.
			name: "root version that is not a version, with --overwrite",
			file: `{"content":{"setting":1},"version":"1.2.0"}`,
			opts: ApplyOptions{Type: "acme:config", OverrideID: "cfg-1", Overwrite: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, live, map[string]string{"dash-1": "dashboard", "cfg-1": "acme:config"})
			defer done()

			results, err := a.Apply([]byte(tt.file), tt.opts)
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			sent := append(srv.sent("dash-1"), srv.sent("cfg-1")...)
			if len(sent) != 1 || sent[0] != "3" {
				t.Errorf("optimistic-locking-version sent = %v, want [3] (the live version)", sent)
			}
			if len(results) != 1 {
				t.Fatalf("results = %d, want 1", len(results))
			}
			warnings := resultWarnings(t, results[0])
			if got := staleWarning(warnings) != ""; got != tt.wantStale {
				t.Errorf("stale warning = %v, want %v (warnings %q)", got, tt.wantStale, warnings)
			}
			if tt.wantWarn != "" && !slices.ContainsFunc(warnings, func(w string) bool { return strings.Contains(w, tt.wantWarn) }) {
				t.Errorf("warnings = %q, want one containing %q", warnings, tt.wantWarn)
			}
			if (tt.wantStale || tt.wantWarn != "") != strings.Contains(srv.stderr.String(), "Warning: ") {
				t.Errorf("stderr = %q, want a warning only with one in the result", srv.stderr.String())
			}
		})
	}
}

// TestApply_DocumentVersion_StaleWarning pins what an update over changes
// made since its file's version says: what it replaced, naming the live
// version, who wrote it and when, that a future release will refuse it, and
// how to replace the live version on purpose without the warning. It sends
// nobody to export the document again: the changes are already replaced.
func TestApply_DocumentVersion_StaleWarning(t *testing.T) {
	srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
	defer done()

	results, err := a.Apply([]byte(`{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{}}}`), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	warning := staleWarning(resultWarnings(t, results[0]))
	for _, want := range []string{
		`dashboard "dash-1" changed since the file's version 2`,
		"it is at version 3 now, last modified by user-b at 2026-10-20T10:02:00Z",
		"applying the file replaced those changes",
		"A future release of dtctl will refuse such an update as a conflict",
		"To replace the live version on purpose, pass --overwrite",
	} {
		if !strings.Contains(warning, want) {
			t.Errorf("warning %q does not contain %q", warning, want)
		}
	}
	if strings.Contains(warning, "dtctl get") {
		t.Errorf("warning %q sends the user to export again", warning)
	}
	if !strings.Contains(srv.stderr.String(), "Warning: "+warning) {
		t.Errorf("stderr = %q, want the warning", srv.stderr.String())
	}
}

// TestStaleDocumentError pins the refusal a future release will make in place
// of the warning: a 409 conflict, naming the live version, who wrote it and
// when, and the two ways out.
func TestStaleDocumentError(t *testing.T) {
	live := &document.DocumentMetadata{Version: 3}
	live.ModificationInfo.LastModifiedBy = "user-b"
	live.ModificationInfo.LastModifiedTime = time.Date(2026, 10, 20, 10, 2, 0, 0, time.UTC)
	var err error = staleDocument("dashboard", "dash-1", 2, live, nil)
	stale := err.(*StaleDocumentError)
	if stale.ID != "dash-1" || stale.DocType != "dashboard" || stale.FileVersion != 2 || stale.LiveVersion != 3 || stale.ModifiedBy != "user-b" {
		t.Errorf("error fields = %+v", stale)
	}
	for _, want := range []string{
		`dashboard "dash-1" changed since the file's version 2`,
		"it is at version 3 now, last modified by user-b at 2026-10-20T10:02:00Z",
		"dtctl get dashboard dash-1 -o yaml",
		"--overwrite",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
	if !errors.Is(err, httpclient.ErrConflict) {
		t.Error("error does not match httpclient.ErrConflict")
	}
	var apiErr *httpclient.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Errorf("error does not unwrap to a 409 APIError: %v", apiErr)
	}
	if s := stale.Suggestions(); len(s) != 2 || !strings.Contains(s[0], "dtctl get dashboard dash-1 -o yaml") || !strings.Contains(s[1], "--overwrite") {
		t.Errorf("Suggestions() = %v", s)
	}
}

// TestApply_DocumentVersion_NewerFile words a file version above the live
// one as a mismatch, not as changes made since.
func TestApply_DocumentVersion_NewerFile(t *testing.T) {
	_, a, done := newVersionDocServer(t, 3, map[string]string{"cfg-1": "acme:config"})
	defer done()

	results, err := a.Apply([]byte(`{"id":"cfg-1","type":"acme:config","version":9,"content":{"enabled":true}}`), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	warning := staleWarning(resultWarnings(t, results[0]))
	if !strings.Contains(warning, `the file's version 9 doesn't match the current version 3 of acme:config "cfg-1": the file was written over the current version`) {
		t.Errorf("warning = %q", warning)
	}
	// The refusal a future release will make names the export command of a
	// custom type.
	if err := staleDocument("acme:config", "cfg-1", 9, &document.DocumentMetadata{Version: 3}, nil); !strings.Contains(err.Error(), "dtctl get document cfg-1 -o yaml") {
		t.Errorf("error %q does not name the export command for a custom type", err)
	}
}

// TestApply_DocumentVersion_ResultCarriesNewVersion: the result reports the
// version the update wrote, which the file must carry to be applied again.
func TestApply_DocumentVersion_ResultCarriesNewVersion(t *testing.T) {
	_, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
	defer done()

	results, err := a.Apply([]byte(`{"id":"dash-1","type":"dashboard","version":3,"content":{"tiles":{}}}`), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	res, ok := results[0].(*DashboardApplyResult)
	if !ok || res.Version != 4 {
		t.Errorf("result = %#v, want a dashboard result with version 4", results[0])
	}
}

// TestApply_DocumentVersion_DryRun: a preview of an update over changes made
// since sends nothing, and says what the update would replace.
func TestApply_DocumentVersion_DryRun(t *testing.T) {
	srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
	defer done()

	results, err := a.Apply([]byte(`{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{},"version":21}}`), ApplyOptions{DryRun: true})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if sent := srv.sent("dash-1"); len(sent) != 0 {
		t.Errorf("updates sent = %v, want none for a dry run", sent)
	}
	res := results[0].(*DryRunResult)
	if res.Action != ActionUpdated {
		t.Errorf("action = %q, want %q", res.Action, ActionUpdated)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "applying the file would replace those changes") || !strings.Contains(res.Warnings[0], "--overwrite") {
		t.Errorf("warnings = %v, want what the update would replace", res.Warnings)
	}
	// A person sees it too: the table does not show the result's warnings.
	if !strings.Contains(srv.stderr.String(), "Warning: dashboard \"dash-1\" changed since the file's version 2") {
		t.Errorf("stderr = %q, want the warning", srv.stderr.String())
	}
	srv.stderr.Reset()

	// At the live version, or with --overwrite, the preview has nothing to say.
	for _, opts := range []ApplyOptions{{DryRun: true}, {DryRun: true, Overwrite: true}} {
		file := `{"id":"dash-1","type":"dashboard","version":3,"content":{"tiles":{},"version":21}}`
		if opts.Overwrite {
			file = `{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{},"version":21}}`
		}
		results, err := a.Apply([]byte(file), opts)
		if err != nil {
			t.Fatalf("Apply(%+v) error = %v", opts, err)
		}
		if w := results[0].(*DryRunResult).Warnings; len(w) != 0 {
			t.Errorf("Apply(%+v) warnings = %v, want none", opts, w)
		}
	}
	if srv.stderr.Len() != 0 {
		t.Errorf("stderr = %q, want no warning", srv.stderr.String())
	}
}

// TestApply_DocumentVersion_List: in a list, a stale item is written with a
// warning of its own, and the others as before.
func TestApply_DocumentVersion_List(t *testing.T) {
	srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard", "dash-2": "dashboard"})
	defer done()

	file := `[
		{"id":"dash-1","type":"dashboard","version":2,"content":{"tiles":{}}},
		{"id":"dash-2","type":"dashboard","version":3,"content":{"tiles":{}}}
	]`
	results, err := a.Apply([]byte(file), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	if staleWarning(resultWarnings(t, results[0])) == "" || staleWarning(resultWarnings(t, results[1])) != "" {
		t.Errorf("warnings = %q, %q; want one for item 1 only", resultWarnings(t, results[0]), resultWarnings(t, results[1]))
	}
	for _, id := range []string{"dash-1", "dash-2"} {
		if sent := srv.sent(id); len(sent) != 1 || sent[0] != "3" {
			t.Errorf("%s updates = %v, want one at the live version", id, sent)
		}
	}
}

// TestApply_DocumentVersion_Markdown: a markdown export carries its version
// like any other, and a bare .md body carries none.
func TestApply_DocumentVersion_Markdown(t *testing.T) {
	const export = "id: md-1\ntype: markdown\nversion: 2\ncontent: |\n  # Notes\n"
	tests := []struct {
		name      string
		source    string
		file      string
		opts      ApplyOptions
		wantStale bool
		wantWarn  bool
	}{
		{name: "export at an older version", source: "doc.yaml", file: export, wantStale: true},
		{name: "export at the live version", source: "doc.yaml", file: strings.Replace(export, "version: 2", "version: 3", 1)},
		{name: "older version with --overwrite", source: "doc.yaml", file: export, opts: ApplyOptions{Overwrite: true}},
		{name: "export aimed at itself with --id", source: "doc.yaml", file: export, opts: ApplyOptions{OverrideID: "md-1"}, wantStale: true},
		{name: "export of another document aimed with --id", source: "doc.yaml", file: strings.Replace(export, "id: md-1", "id: md-other", 1), opts: ApplyOptions{OverrideID: "md-1"}, wantStale: true},
		{name: "bare body", source: "notes.md", file: "# Notes\n", opts: ApplyOptions{OverrideID: "md-1", Type: "markdown"}},
		{name: "dry run of an older version", source: "doc.yaml", file: export, opts: ApplyOptions{DryRun: true}, wantWarn: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, 3, map[string]string{"md-1": "markdown"})
			defer done()

			results, err := a.WithSourceFile(tt.source).Apply([]byte(tt.file), tt.opts)
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			if tt.opts.DryRun {
				w := results[0].(*DryRunResult).Warnings
				if tt.wantWarn != (len(w) == 1 && strings.Contains(w[0], "applying the file would replace those changes")) {
					t.Errorf("warnings = %v", w)
				}
				return
			}
			if sent := srv.sent("md-1"); len(sent) != 1 || sent[0] != "3" {
				t.Errorf("optimistic-locking-version sent = %v, want [3]", sent)
			}
			if got := staleWarning(resultWarnings(t, results[0])) != ""; got != tt.wantStale {
				t.Errorf("stale warning = %v, want %v", got, tt.wantStale)
			}
		})
	}
}

// TestApply_DocumentVersion_StaleDiff: the warning carries how the file's
// content differs from the live version's, what the update replaced, compared
// as data: key order is no change.
func TestApply_DocumentVersion_StaleDiff(t *testing.T) {
	const file = `{"id":"dash-1","type":"dashboard","version":2,"content":{"version":21,"tiles":{"1":{"title":"CPU"},"2":{"title":"Memory"}}}}`
	tests := []struct {
		name    string
		file    string // "" applies the JSON file above
		live    string // "" serves no content: the diff cannot be made
		source  string
		want    []string
		wantNot []string
	}{
		{
			name:   "content changed on both sides",
			live:   `{"tiles":{"1":{"title":"CPU usage"}},"version":21}`,
			source: "dash.yaml",
			want: []string{
				"--- live dashboard (version 3)\n+++ dash.yaml (version 2)\n",
				"\n-      \"title\": \"CPU usage\"\n+      \"title\": \"CPU\"\n",
				"\n+    },\n+    \"2\": {\n+      \"title\": \"Memory\"\n",
			},
			wantNot: []string{`"version": 21`},
		},
		{
			name:   "a YAML file is shown its content in YAML",
			file:   "id: dash-1\ntype: dashboard\nversion: 2\ncontent:\n  version: 21\n  tiles:\n    \"1\": {title: CPU}\n    \"2\": {title: Memory}\n",
			live:   `{"tiles":{"1":{"title":"CPU usage"}},"version":21}`,
			source: "dash.yaml",
			want: []string{
				"--- live dashboard (version 3)\n+++ dash.yaml (version 2)\n",
				"\n-    title: CPU usage\n+    title: CPU\n+  \"2\":\n+    title: Memory\n",
			},
			wantNot: []string{"version: 21"},
		},
		{
			name:   "from stdin",
			live:   `{"tiles":{}}`,
			source: StdinSourceFile,
			want:   []string{"+++ <stdin> (version 2)\n"},
		},
		{
			name: "source not known",
			live: `{"tiles":{}}`,
			want: []string{"+++ the file (version 2)\n"},
		},
		{
			name:   "only key order differs",
			live:   `{"tiles":{"2":{"title":"Memory"},"1":{"title":"CPU"}},"version":21}`,
			source: "dash.yaml",
		},
		{
			name:   "live content unreadable",
			source: "dash.yaml",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
			defer done()
			if tt.live != "" {
				srv.setContent("dash-1", tt.live)
			}

			input := file
			if tt.file != "" {
				input = tt.file
			}
			results, err := a.WithSourceFile(tt.source).Apply([]byte(input), ApplyOptions{})
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			warning := staleWarning(resultWarnings(t, results[0]))
			_, diff, _ := strings.Cut(warning, "\n\n")
			if len(tt.want) == 0 && diff != "" {
				t.Errorf("diff = %q, want none", diff)
			}
			for _, want := range tt.want {
				if !strings.Contains(diff, want) {
					t.Errorf("diff does not contain %q:\n%s", want, diff)
				}
				if !strings.Contains(srv.stderr.String(), want) {
					t.Errorf("stderr does not show the diff's %q:\n%s", want, srv.stderr.String())
				}
			}
			for _, not := range tt.wantNot {
				if strings.Contains(diff, "-"+not) || strings.Contains(diff, "+"+not) {
					t.Errorf("diff shows unchanged %q as a change:\n%s", not, diff)
				}
			}
			if sent := srv.sent("dash-1"); len(sent) != 1 || sent[0] != "3" {
				t.Errorf("updates sent = %v, want one at the live version", sent)
			}
		})
	}
}

// TestApply_DocumentVersion_StaleDiffMarkdown: a text document is diffed as
// text.
func TestApply_DocumentVersion_StaleDiffMarkdown(t *testing.T) {
	srv, a, done := newVersionDocServer(t, 3, map[string]string{"md-1": "markdown"})
	defer done()
	srv.setContent("md-1", "# Notes\nadded by a colleague\n")

	results, err := a.WithSourceFile("notes.yaml").Apply([]byte("id: md-1\ntype: markdown\nversion: 2\ncontent: |\n  # Notes\n  my line\n"), ApplyOptions{})
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	want := "--- live markdown (version 3)\n+++ notes.yaml (version 2)\n@@ -1,2 +1,2 @@\n # Notes\n-added by a colleague\n+my line\n"
	if _, diff, _ := strings.Cut(staleWarning(resultWarnings(t, results[0])), "\n\n"); diff != want {
		t.Errorf("diff =\n%s\nwant\n%s", diff, want)
	}
}

// TestFileFormat: an apply's file is shown its content in the format it is
// written in.
func TestFileFormat(t *testing.T) {
	tests := []struct {
		data string
		want format.Format
	}{
		{`{"id":"a"}`, format.FormatJSON},
		{"[\n  {}\n]", format.FormatJSON},
		{"\xef\xbb\xbf\n  {\"id\":\"a\"}", format.FormatJSON},
		{"id: a\ncontent: {}\n", format.FormatYAML},
		{"# comment\n{\"id\":\"a\"}", format.FormatYAML},
		{"", format.FormatYAML},
	}
	for _, tt := range tests {
		if got := fileFormat([]byte(tt.data)); got != tt.want {
			t.Errorf("fileFormat(%q) = %q, want %q", tt.data, got, tt.want)
		}
	}
}

// TestApply_RawContentWithExportFields: raw content applied with --type may
// have type, owner and isPrivate fields of its own. Without a version it is an
// export only when its type is the document's, so raw content whose "type" is
// its own is uploaded whole, while an export taken without its version is
// still read for its content.
func TestApply_RawContentWithExportFields(t *testing.T) {
	tests := []struct {
		name, file, want string
	}{
		{
			// All of it, with the id --id puts in it, as for any raw content.
			name: "raw content, a type of its own",
			file: `{"type":"widget","owner":"team-a","isPrivate":false,"content":"hello"}`,
			want: `{"id":"doc-1","type":"widget","owner":"team-a","isPrivate":false,"content":"hello"}`,
		},
		{
			name: "export without its version",
			file: `{"id":"doc-1","name":"Doc","type":"acme:x","owner":"owner-a","isPrivate":false,"content":[1,2]}`,
			want: `[1,2]`,
		},
		{
			name: "with a version, an export as before",
			file: `{"type":"widget","owner":"team-a","isPrivate":false,"version":3,"content":"hello"}`,
			want: `"hello"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, 3, map[string]string{"doc-1": "acme:x"})
			defer done()
			if _, err := a.Apply([]byte(tt.file), ApplyOptions{Type: "acme:x", OverrideID: "doc-1"}); err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			if got := srv.uploaded("doc-1"); len(got) != 1 || got[0] != tt.want {
				t.Errorf("uploaded %q, want %q", got, tt.want)
			}
		})
	}
}
