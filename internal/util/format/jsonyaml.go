package format

import (
	"encoding/json"
	"fmt"
	"io"

	"gopkg.in/yaml.v3"
)

// JSONShapedYAML renders v as the YAML node tree of its JSON encoding: the
// same keys, in the same order, with the same values that json.Marshal(v)
// produces. It is what makes `-o yaml` and `-o json` agree on field names:
// yaml.v3 reflection ignores json tags (it lowercases field names, skips
// omitempty and leaks json:"-" fields), so dtctl encodes every value through
// its JSON form instead.
//
// Object members keep the order json.Marshal wrote them in (struct field
// order; sorted keys for maps; stored order for raw JSON), and numbers keep
// their JSON token (see OrderedYAMLNodeFromJSON).
func JSONShapedYAML(v any) (*yaml.Node, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	node, err := OrderedYAMLNodeFromJSON(data)
	if err != nil {
		return nil, fmt.Errorf("convert JSON to YAML: %w", err)
	}
	return node, nil
}

// EncodeJSONShapedYAML writes v to w as a YAML document whose keys match its
// JSON encoding (see JSONShapedYAML), indented by two spaces.
func EncodeJSONShapedYAML(w io.Writer, v any) error {
	node, err := JSONShapedYAML(v)
	if err != nil {
		return err
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	if err := enc.Encode(node); err != nil {
		return err
	}
	return enc.Close()
}
