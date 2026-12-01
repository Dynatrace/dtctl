package document

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"testing"

	"gopkg.in/yaml.v3"
)

var pngBytes = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

func TestParseMultipartDocument_KeepsContentType(t *testing.T) {
	for _, contentFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("content part first %v", contentFirst), func(t *testing.T) {
			h := NewHandler(newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mw := multipart.NewWriter(w)
				w.Header().Set("Content-Type", mw.FormDataContentType())
				writeMeta := func() {
					meta, _ := mw.CreateFormField("metadata")
					_, _ = meta.Write([]byte(`{"id":"doc-1","type":"acme:image","version":"1"}`))
				}
				if !contentFirst {
					writeMeta()
				}
				part, _ := mw.CreatePart(textproto.MIMEHeader{
					"Content-Disposition": {`form-data; name="content"; filename="content"`},
					"Content-Type":        {"image/png"},
				})
				_, _ = part.Write(pngBytes)
				if contentFirst {
					writeMeta()
				}
				_ = mw.Close()
			})))
			doc, err := h.Get(context.Background(), "doc-1")
			if err != nil {
				t.Fatalf("Get: %v", err)
			}
			if doc.ContentType != "image/png" || !bytes.Equal(doc.Content, pngBytes) {
				t.Errorf("got %q (%s), want the PNG bytes (image/png)", doc.Content, doc.ContentType)
			}
		})
	}
}

func TestDocumentOutput_Content(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		contentType string
		want        string // content, contentType, contentEncoding as JSON
	}{
		{"binary is base64 with its type", string(pngBytes), "image/png",
			`"iVBORw0KGgoAAAANSUhEUg==" "image/png" "base64"`},
		{"binary of unknown type is octet-stream", string(pngBytes), "",
			`"iVBORw0KGgoAAAANSUhEUg==" "application/octet-stream" "base64"`},
		{"UTF-8 with a NUL byte is base64", "a\x00b", "application/x-acme",
			`"YQBi" "application/x-acme" "base64"`},
		{"text keeps its type", "# Title\n", "text/markdown", `"# Title\n" "text/markdown" null`},
		{"text keeps a JSON type it does not match", "not json", "application/json", `"not json" "application/json" null`},
		{"JSON is structured with no type, whatever the stored type", `{"a":1}`, "text/plain", `{"a":1} null null`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := Document{ID: "doc-1", Content: []byte(tt.content), ContentType: tt.contentType}
			js, _ := json.Marshal(d)
			ys, err := yaml.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			var fromJSON, fromYAML map[string]any
			_ = json.Unmarshal(js, &fromJSON)
			_ = yaml.Unmarshal(ys, &fromYAML)
			for format, out := range map[string]map[string]any{"json": fromJSON, "yaml": fromYAML} {
				c, _ := json.Marshal(out["content"])
				ct, _ := json.Marshal(out["contentType"])
				ce, _ := json.Marshal(out["contentEncoding"])
				if got := string(c) + " " + string(ct) + " " + string(ce); got != tt.want {
					t.Errorf("%s: got %s, want %s", format, got, tt.want)
				}
			}
		})
	}
}

// Output reads back into the same bytes and type.
func TestDocumentOutput_RoundTrip(t *testing.T) {
	for _, d := range []Document{
		{ID: "img", Content: pngBytes, ContentType: "image/png"},
		{ID: "md", Content: []byte("# Title\n"), ContentType: "text/markdown"},
	} {
		js, _ := json.Marshal(d)
		var back Document
		if err := json.Unmarshal(js, &back); err != nil {
			t.Fatalf("%s: %v", d.ID, err)
		}
		if !bytes.Equal(back.Content, d.Content) || back.ContentType != d.ContentType {
			t.Errorf("%s: got %q (%s), want %q (%s)", d.ID, back.Content, back.ContentType, d.Content, d.ContentType)
		}
	}
}
