package apply

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/resources/document"
	"github.com/Dynatrace/dtctl/internal/util/format"
)

var exportPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// exportOf is 'dtctl get document -o json' output, built with the real model.
func exportOf(t *testing.T, id, docType string, content []byte, contentType string) []byte {
	t.Helper()
	out, err := json.Marshal(document.Document{
		ID: id, Name: "n", Type: docType, Owner: "o", Version: 3, Content: content, ContentType: contentType,
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func extract(t *testing.T, data []byte) (DocumentPayload, error) {
	t.Helper()
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	return ExtractDocumentPayload(data, doc, "acme:doc")
}

func TestExtractDocumentPayload(t *testing.T) {
	tests := []struct {
		name, data, wantContent, wantType string
	}{
		{"Markdown export", string(exportOf(t, "x", "markdown", []byte("# T\n"), "text/markdown")), "# T\n", "text/markdown"},
		{"image export is decoded", string(exportOf(t, "x", "acme:image", exportPNG, "image/png")), string(exportPNG), "image/png"},
		{"JSON export", string(exportOf(t, "x", "acme:cfg", []byte(`{"b":1,"a":2}`), "")), `{"b":1,"a":2}`, ""},
		{"export string without contentType is a JSON string",
			`{"id":"x","type":"t","owner":"o","isPrivate":false,"version":1,"content":"hi"}`, `"hi"`, ""},
		{"export with null content uploads null",
			`{"id":"x","type":"t","owner":"o","isPrivate":false,"version":1,"content":null}`, `null`, ""},
		{"raw content with content and contentType keys of its own is the whole file",
			`{"content":"hi","contentType":"text/plain","locale":"en"}`, `{"content":"hi","contentType":"text/plain","locale":"en"}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, err := extract(t, []byte(tt.data))
			if err != nil {
				t.Fatal(err)
			}
			if string(p.Content) != tt.wantContent || p.ContentType != tt.wantType {
				t.Errorf("got %q (%s), want %q (%s)", p.Content, p.ContentType, tt.wantContent, tt.wantType)
			}
		})
	}

	_, err := extract(t, []byte(`{"id":"x","type":"t","owner":"o","isPrivate":true,"version":2}`))
	var inputErr *format.InputError
	if !errors.As(err, &inputErr) {
		t.Errorf("an export without content: err = %v, want *format.InputError", err)
	}
}

// Applying a Markdown export used to store the whole export as the content.
// It now stores the text, with its type, on update and on create.
func TestApply_DocumentExportRoundTrip(t *testing.T) {
	var gotContent []byte
	var gotType string
	capture := func(r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Fatal(err)
		}
		fh := r.MultipartForm.File["content"][0]
		f, _ := fh.Open()
		defer f.Close()
		gotContent, _ = io.ReadAll(f)
		gotType = fh.Header.Get("Content-Type")
	}
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/md-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"md-1","type":"markdown","version":3,"owner":"o"}`))
		},
		"/platform/document/v1/documents/md-1": func(w http.ResponseWriter, r *http.Request) {
			capture(r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"md-1","type":"markdown","version":4}`))
		},
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			capture(r)
			customDocMultipartCreateResponse(w, "new-1", "n", "markdown")
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
	})
	defer srv.Close()

	for _, id := range []string{"md-1", ""} { // update, then create
		gotContent, gotType = nil, ""
		if _, err := NewApplier(c).Apply(exportOf(t, id, "markdown", []byte("# T\n"), "text/markdown"), ApplyOptions{}); err != nil {
			t.Fatalf("Apply(id=%q): %v", id, err)
		}
		if !bytes.Equal(gotContent, []byte("# T\n")) || gotType != "text/markdown" {
			t.Errorf("id=%q: uploaded %q (%s), want the text (text/markdown)", id, gotContent, gotType)
		}
	}
}

func TestShowDiff_NonJSONContent(t *testing.T) {
	var buf bytes.Buffer
	a := (&Applier{}).WithStderr(&buf)

	a.showJSONDiff([]byte("# Old\n"), []byte("# New\n"), "markdown")
	if got := buf.String(); !strings.Contains(got, "- # Old") || !strings.Contains(got, "+ # New") {
		t.Errorf("text diff = %q, want the changed lines", got)
	}

	buf.Reset()
	a.showJSONDiff(exportPNG, []byte("x"), "acme:image")
	if got := buf.String(); !strings.Contains(got, "binary; diff not shown") {
		t.Errorf("binary diff = %q, want a note that it is not shown", got)
	}

	buf.Reset()
	a.showJSONDiff([]byte("a\x00b"), []byte("a"), "acme:data")
	if got := buf.String(); !strings.Contains(got, "binary; diff not shown") {
		t.Errorf("UTF-8 with NUL diff = %q, want a note that it is binary", got)
	}

	buf.Reset()
	a.showJSONDiff([]byte("# Title"), []byte("# Title\n"), "markdown")
	if got := buf.String(); !strings.Contains(got, "trailing newline") {
		t.Errorf("trailing-newline diff = %q, want a note that the content differs", got)
	}
}

// An export whose id was removed, applied with --id, still uploads its
// content. A raw file with the same fields reads the same way: the two cannot
// be told apart, and the export wins. The export is at the live version, which
// it must be to update the document.
func TestApply_ExportWithoutIDUsesIDFlag(t *testing.T) {
	var got []byte
	var gotType string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/note-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"note-1","type":"acme:note","version":3,"owner":"o"}`))
		},
		"/platform/document/v1/documents/note-1": func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Fatal(err)
			}
			fh := r.MultipartForm.File["content"][0]
			f, _ := fh.Open()
			defer f.Close()
			got, _ = io.ReadAll(f)
			gotType = fh.Header.Get("Content-Type")
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"note-1","type":"acme:note","version":4}`))
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
	})
	defer srv.Close()

	export := `{"type":"acme:note","owner":"o","isPrivate":false,"version":3,"content":"# T\n","contentType":"text/markdown"}`
	for _, opts := range []ApplyOptions{{OverrideID: "note-1"}, {Type: "acme:note", OverrideID: "note-1"}} {
		got, gotType = nil, ""
		if _, err := NewApplier(c).Apply([]byte(export), opts); err != nil {
			t.Fatalf("Apply(%+v): %v", opts, err)
		}
		if string(got) != "# T\n" || gotType != "text/markdown" {
			t.Errorf("Apply(%+v) uploaded %q (%s), want the Markdown (text/markdown)", opts, got, gotType)
		}
	}
}

// TestExtractDocumentPayload_Envelope pins which files are envelopes, whose
// root "version" is the document's (locked on, and written back by
// --write-version): exactly those whose stored content leaves the root keys
// out. So the version is never part of the content an update stores.
func TestExtractDocumentPayload_Envelope(t *testing.T) {
	tests := []struct {
		name, docType, data, wantContent string
		wantEnvelope                     bool
	}{
		{"export with object content", "dashboard",
			`{"id":"d","type":"dashboard","owner":"o","isPrivate":false,"version":3,"content":{"version":21,"tiles":{}}}`,
			`{"version":21,"tiles":{}}`, true},
		{"export with string content", "markdown",
			`{"id":"m","type":"markdown","owner":"o","isPrivate":false,"version":3,"content":"# T\n","contentType":"text/markdown"}`,
			"# T\n", true},
		// Stored as the object under "content" however it was written, so the
		// root "version" is not the content's.
		{"hand-written file with object content", "acme:config",
			`{"content":{"setting":1},"version":7}`,
			`{"setting":1}`, true},
		{"custom body with string content", "acme:config",
			`{"content":"hello","version":7}`,
			`{"content":"hello","version":7}`, false},
		{"content-only dashboard", "dashboard",
			`{"version":21,"tiles":{}}`,
			`{"version":21,"tiles":{}}`, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var doc map[string]interface{}
			if err := json.Unmarshal([]byte(tt.data), &doc); err != nil {
				t.Fatal(err)
			}
			p, err := ExtractDocumentPayload([]byte(tt.data), doc, tt.docType)
			if err != nil {
				t.Fatal(err)
			}
			if p.Envelope != tt.wantEnvelope || string(p.Content) != tt.wantContent {
				t.Errorf("Envelope = %v, content %q; want %v, %q", p.Envelope, p.Content, tt.wantEnvelope, tt.wantContent)
			}
		})
	}
}

func TestExtractDocumentPayload_RefusesEmptyExportedContent(t *testing.T) {
	data := []byte(`{"type":"markdown","owner":"o","isPrivate":false,"version":1,"content":"","contentType":"text/markdown"}`)
	var doc map[string]interface{}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	_, err := ExtractDocumentPayload(data, doc, "markdown")
	var inputErr *format.InputError
	if !errors.As(err, &inputErr) || !strings.Contains(err.Error(), "content is empty") {
		t.Errorf("err = %v, want an InputError saying the content is empty", err)
	}
}

// TestExtractDocumentPayload_UnversionedExport: an export written by 'get
// --no-version' is still an export, so its content, not the whole file, is
// what an apply stores, whatever the content's shape, and it carries no
// version to lock on.
func TestExtractDocumentPayload_UnversionedExport(t *testing.T) {
	tests := []struct {
		name, content, contentType string
		wantContent, wantType      string
	}{
		{"text content", "hello", "text/plain", "hello", "text/plain"},
		{"array content", `[1,2]`, "application/json", `[1,2]`, ""},
		{"object content", `{"a":1}`, "application/json", `{"a":1}`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			export, err := json.Marshal(document.Unversioned{Document: document.Document{
				ID: "acme-1", Name: "Notes", Type: "acme:notes", Owner: "owner-a", Version: 7,
				Content: []byte(tt.content), ContentType: tt.contentType,
			}})
			if err != nil {
				t.Fatal(err)
			}
			var doc map[string]interface{}
			if err := json.Unmarshal(export, &doc); err != nil {
				t.Fatal(err)
			}
			if _, has := doc["version"]; has {
				t.Fatalf("export has a version: %s", export)
			}

			p, err := ExtractDocumentPayload(export, doc, "acme:notes")
			if err != nil {
				t.Fatalf("ExtractDocumentPayload() error = %v", err)
			}
			if !p.Envelope || string(p.Content) != tt.wantContent || p.ContentType != tt.wantType {
				t.Errorf("payload = envelope %v, content %q, content type %q; want an envelope with %q, %q (export: %s)",
					p.Envelope, p.Content, p.ContentType, tt.wantContent, tt.wantType, export)
			}
			if _, hasVersion, err := fileVersion(p.Envelope, doc["version"]); err != nil || hasVersion {
				t.Errorf("fileVersion() = %v, %v; want no version", hasVersion, err)
			}
		})
	}
}
