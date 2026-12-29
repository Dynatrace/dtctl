package apply

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/resources/document"
)

// TestApply_DocumentYAMLRoundTrip_PreservesContentKeyOrder pins the YAML half
// of #804: a notebook printed with 'get -o yaml' and applied back uploads its
// content with the keys in the stored order. Both ends used to go through a
// map, so the round trip sorted every object's keys.
func TestApply_DocumentYAMLRoundTrip_PreservesContentKeyOrder(t *testing.T) {
	exported, err := yaml.Marshal(document.Document{
		ID: "nb-1", Name: "NB", Type: "notebook", Version: 3, Content: []byte(orderedContent),
	})
	if err != nil {
		t.Fatalf("yaml.Marshal(Document) error = %v", err)
	}

	var got string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/nb-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "nb-1", "name": "NB", "type": "notebook", "version": 3,
			})
		},
		"/platform/document/v1/documents/nb-1": func(w http.ResponseWriter, r *http.Request) {
			got = readContentPart(t, r)
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]interface{}{
				"id": "nb-1", "name": "NB", "type": "notebook", "version": 4,
			})
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
	})
	defer srv.Close()

	if _, err := NewApplier(c).Apply(exported, ApplyOptions{}); err != nil {
		t.Fatalf("Apply() error = %v\ninput:\n%s", err, exported)
	}
	if got != orderedContent {
		t.Errorf("uploaded content =\n%s\nwant\n%s\nYAML input:\n%s", got, orderedContent, exported)
	}
}

// TestApply_DocumentYAMLInput_PreservesContentKeyOrder covers a hand-written
// YAML file: keys are uploaded in the order the file lists them.
func TestApply_DocumentYAMLInput_PreservesContentKeyOrder(t *testing.T) {
	const in = `type: notebook
name: NB
content:
  version: "7"
  sections:
    - type: dql
      state:
        result:
          value:
            records:
              - dt.entity.host: HOST-1
                avg: 2.5
                max: 4
                cpu: [1, 4]
            types:
              - mappings:
                  dt.entity.host: {type: string}
                  avg: {type: double}
                  max: {type: double}
                  cpu: {type: array}
`
	var got string
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents": func(w http.ResponseWriter, r *http.Request) {
			got = readContentPart(t, r)
			boundary := "resp-boundary"
			w.Header().Set("Content-Type", fmt.Sprintf("multipart/form-data; boundary=%s", boundary))
			fmt.Fprintf(w,
				"--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n"+
					"{\"id\":\"nb-new\",\"name\":\"NB\",\"type\":\"notebook\",\"version\":1}\r\n--%s--\r\n",
				boundary, boundary)
		},
		"/platform/metadata/v1/user": func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		},
	})
	defer srv.Close()

	if _, err := NewApplier(c).Apply([]byte(in), ApplyOptions{}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if got != orderedContent {
		t.Errorf("uploaded content =\n%s\nwant\n%s", got, orderedContent)
	}
}
