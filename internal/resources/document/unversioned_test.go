package document

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/util/format"
)

func unversionedTestDoc() Document {
	return Document{
		ID:      "dash-1",
		Name:    "Ops",
		Type:    "dashboard",
		Owner:   "owner-a",
		Version: 7,
		// The content's own "version" is the dashboard schema's, not the
		// document's: it stays.
		Content: []byte(`{"version":21,"tiles":{}}`),
	}
}

// TestUnversioned_MarshalJSON: the export has no root version, and every
// other key in the order Document writes them.
func TestUnversioned_MarshalJSON(t *testing.T) {
	doc := unversionedTestDoc()
	full, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(Unversioned{doc})
	if err != nil {
		t.Fatal(err)
	}

	var m map[string]json.RawMessage
	if err := json.Unmarshal(got, &m); err != nil {
		t.Fatalf("output is not a JSON object: %v\n%s", err, got)
	}
	if _, ok := m["version"]; ok {
		t.Errorf("output has a version: %s", got)
	}
	if string(m["content"]) != `{"version":21,"tiles":{}}` {
		t.Errorf("content = %s, want the content unchanged", m["content"])
	}
	// The same output as Document's, less the version.
	if want := strings.Replace(string(full), `"version":7,`, "", 1); string(got) != want {
		t.Errorf("MarshalJSON() =\n%s\nwant\n%s", got, want)
	}
}

// TestUnversioned_YAML: -o yaml goes through the JSON encoding, and a direct
// YAML encoding drops the version too.
func TestUnversioned_YAML(t *testing.T) {
	var viaJSON bytes.Buffer
	if err := format.EncodeJSONShapedYAML(&viaJSON, Unversioned{unversionedTestDoc()}); err != nil {
		t.Fatal(err)
	}
	direct, err := yaml.Marshal(Unversioned{unversionedTestDoc()})
	if err != nil {
		t.Fatal(err)
	}
	for name, out := range map[string]string{"JSON-shaped": viaJSON.String(), "direct": string(direct)} {
		var m map[string]interface{}
		if err := yaml.Unmarshal([]byte(out), &m); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, ok := m["version"]; ok {
			t.Errorf("%s YAML has a version:\n%s", name, out)
		}
		content, _ := m["content"].(map[string]interface{})
		if content["version"] != 21 {
			t.Errorf("%s YAML content = %v, want its own version kept", name, m["content"])
		}
		if m["id"] != "dash-1" {
			t.Errorf("%s YAML id = %v", name, m["id"])
		}
	}
}
