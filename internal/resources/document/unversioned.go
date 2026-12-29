package document

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Unversioned is a document printed without its version, as 'get <resource>
// <id> --no-version' prints it. The version is the server's count of the
// document's updates, and a file that carries it is applied only over that
// version: what an export to edit and apply back wants, not a file kept in git,
// used as a template, or applied to other environments, where the document is
// at some other version.
type Unversioned struct{ Document }

// MarshalJSON is the document's JSON without its root "version", the other
// keys in the order Document writes them.
func (d Unversioned) MarshalJSON() ([]byte, error) {
	data, err := d.Document.MarshalJSON()
	if err != nil {
		return nil, err
	}
	return withoutKey(data, "version")
}

// MarshalYAML is the document's YAML without its root "version".
func (d Unversioned) MarshalYAML() (any, error) {
	out, err := d.Document.MarshalYAML()
	if m, ok := out.(map[string]interface{}); ok {
		delete(m, "version")
	}
	return out, err
}

// withoutKey returns the JSON object data without its key, the other keys and
// their values as they were.
func withoutKey(data []byte, key string) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, fmt.Errorf("document JSON is not an object")
	}
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		name, _ := tok.(string)
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		if name == key {
			continue
		}
		if !first {
			out.WriteByte(',')
		}
		first = false
		encoded, err := json.Marshal(name)
		if err != nil {
			return nil, err
		}
		out.Write(encoded)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}
