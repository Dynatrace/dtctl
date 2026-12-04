package format

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"

	"gopkg.in/yaml.v3"
)

// Format represents the data format
type Format string

const (
	FormatJSON Format = "json"
	FormatYAML Format = "yaml"
)

// DetectFormat auto-detects whether the data is JSON or YAML
func DetectFormat(data []byte) (Format, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("empty data")
	}

	// Trim whitespace for detection
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return "", fmt.Errorf("empty data")
	}

	// JSON typically starts with { or [
	firstChar := trimmed[0]
	if firstChar == '{' || firstChar == '[' {
		// Try to parse as JSON to confirm
		var js interface{}
		if err := json.Unmarshal(trimmed, &js); err == nil {
			return FormatJSON, nil
		}
	}

	// Try parsing as YAML (YAML is a superset of JSON, so also validates JSON)
	var y interface{}
	if err := yaml.Unmarshal(trimmed, &y); err == nil {
		// It's valid YAML (could also be JSON)
		// If we got here and it's not JSON, it's YAML
		return FormatYAML, nil
	}

	return "", fmt.Errorf("could not detect format: invalid JSON or YAML")
}

// YAMLToJSON converts YAML data to JSON. Object keys keep the order they have
// in the YAML document (see keyorder.go).
func YAMLToJSON(yamlData []byte) ([]byte, error) {
	// Parse YAML once, into the node tree that supplies the key order, and
	// decode the values from that tree rather than parsing the text again.
	var node yaml.Node
	if err := yaml.Unmarshal(yamlData, &node); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	// An empty document leaves the tree empty, and its value nil, as before.
	var data interface{}
	if node.Kind != 0 {
		if err := node.Decode(&data); err != nil {
			return nil, fmt.Errorf("invalid YAML: %w", err)
		}
	}

	// Convert to JSON
	var buf bytes.Buffer
	if err := orderedJSONFromYAML(&buf, data, &node); err != nil {
		return nil, fmt.Errorf("failed to convert to JSON: %w", err)
	}

	return buf.Bytes(), nil
}

// JSONToYAML converts JSON data to YAML. Object keys keep their JSON order and
// numbers keep their JSON token (see keyorder.go).
func JSONToYAML(jsonData []byte) ([]byte, error) {
	// Parse JSON
	data, err := OrderedYAMLNodeFromJSON(jsonData)
	if err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}

	// Convert to YAML
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(data); err != nil {
		return nil, fmt.Errorf("failed to convert to YAML: %w", err)
	}

	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("failed to close YAML encoder: %w", err)
	}

	return buf.Bytes(), nil
}

// YAMLNodeFromJSON renders a value through its JSON representation so that
// yaml.Marshal produces output structurally identical to json.Marshal.
//
// It is the canonical implementation for a type's MarshalYAML when the type
// relies on JSON struct tags for its wire shape (json:"-" to hide display-only
// fields, omitempty, camelCase keys) and/or embeds []byte or json.RawMessage
// fields. Without it, yaml.v3 falls back to reflection: struct tags are ignored
// (keys are lowercased, omitempty is not honored, json:"-" fields leak in) and
// []byte/json.RawMessage fields are emitted as a sequence of raw byte values.
//
// Numbers keep their JSON token: decoding them into float64 would round an
// integer above 2^53, and a document printed with `-o yaml` and applied back
// must carry the value the server sent.
//
// json.Marshal never invokes MarshalYAML, so calling this from a MarshalYAML
// method does not recurse.
func YAMLNodeFromJSON(v any) (any, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return exactNumbers(out), nil
}

// exactNumbers replaces every json.Number in a decoded JSON value with a YAML
// scalar node carrying the original token. Maps and slices stay plain Go
// values, so yaml.v3 orders and lays them out exactly as before.
func exactNumbers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			t[k] = exactNumbers(child)
		}
		return t
	case []any:
		for i, child := range t {
			t[i] = exactNumbers(child)
		}
		return t
	case json.Number:
		tag := "!!int"
		if strings.ContainsAny(string(t), ".eE") {
			tag = "!!float"
		}
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: tag, Value: string(t)}
	default:
		return v
	}
}

// ValidateAndConvert validates input data and converts it to JSON
// It auto-detects the format and converts YAML to JSON if needed
//
// It decides every input as detectThenConvert does, with the same output and
// the same message, but parses it once where the two steps cannot disagree:
// DetectFormat judges the input without the whitespace around it, and the
// conversion parses all of it again.
//
// YAML input must hold one document: yaml.Unmarshal silently drops the rest.
func ValidateAndConvert(data []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("empty data")
	}
	lead := len(data) - len(bytes.TrimLeftFunc(data, unicode.IsSpace))
	before, after := data[:lead], data[lead+len(trimmed):]

	if trimmed[0] == '{' || trimmed[0] == '[' {
		// DetectFormat's own test for JSON: a decode, not json.Valid, which
		// also accepts what does not decode, such as a number beyond float64.
		var js interface{}
		if err := json.Unmarshal(trimmed, &js); err == nil {
			// Around plain whitespace, all of data decodes as trimmed did.
			// Around other whitespace, such as a no-break space, it is decoded
			// again to keep its refusal.
			if !onlyOf(before, plainSpace) || !onlyOf(after, plainSpace) {
				if err := json.Unmarshal(data, &js); err != nil {
					return nil, fmt.Errorf("invalid JSON: %w", err)
				}
			}
			return data, nil
		}
	}

	// YAML. With nothing before the text and only plain whitespace after it,
	// the trimmed text and all of data are the same document, so one parse
	// decides. That holds for UTF-8 only: after a UTF-16 byte order mark, a
	// trailing byte belongs to a character. Otherwise, and whenever the parse
	// fails, the two steps run, so that every refusal keeps its message.
	utf16 := bytes.HasPrefix(data, []byte{0xfe, 0xff}) || bytes.HasPrefix(data, []byte{0xff, 0xfe})
	if utf16 || len(before) > 0 || !onlyOf(after, plainSpace) {
		return detectThenConvert(data)
	}
	if err := oneYAMLDocument(data); err != nil {
		return nil, err
	}
	var node yaml.Node
	if err := yaml.Unmarshal(data, &node); err != nil {
		return detectThenConvert(data)
	}
	var value interface{}
	if node.Kind != 0 {
		if err := node.Decode(&value); err != nil {
			return detectThenConvert(data)
		}
	}
	var buf bytes.Buffer
	if err := orderedJSONFromYAML(&buf, value, &node); err != nil {
		return nil, fmt.Errorf("failed to convert to JSON: %w", err)
	}
	return buf.Bytes(), nil
}

// detectThenConvert is ValidateAndConvert in two steps: DetectFormat, then
// the conversion of the format it detected. ValidateAndConvert runs it
// wherever one parse could decide differently.
func detectThenConvert(data []byte) ([]byte, error) {
	format, err := DetectFormat(data)
	if err != nil {
		return nil, err
	}

	switch format {
	case FormatJSON:
		// Already JSON, just validate and return
		var js interface{}
		if err := json.Unmarshal(data, &js); err != nil {
			return nil, fmt.Errorf("invalid JSON: %w", err)
		}
		return data, nil

	case FormatYAML:
		if err := oneYAMLDocument(data); err != nil {
			return nil, err
		}
		// Convert YAML to JSON
		jsonData, err := YAMLToJSON(data)
		if err != nil {
			return nil, err
		}
		return jsonData, nil

	default:
		return nil, fmt.Errorf("unsupported format: %s", format)
	}
}

// plainSpace is the whitespace JSON and YAML both allow around a document.
const plainSpace = " \t\n\r"

// onlyOf reports whether every byte of b is one of set.
func onlyOf(b []byte, set string) bool {
	for _, c := range b {
		if strings.IndexByte(set, c) < 0 {
			return false
		}
	}
	return true
}

// oneYAMLDocument refuses a YAML stream of more than one document.
func oneYAMLDocument(data []byte) error {
	if n := CountYAMLDocuments(data); n > 1 {
		return &InputError{Message: fmt.Sprintf(
			"input contains %d YAML documents; only one is allowed", n),
			Hint: "dtctl reads one JSON/YAML document per file; put each resource in a file of its own"}
	}
	return nil
}

// InputError is input that parses but that dtctl cannot use. Agent mode
// reports it as validation_error.
type InputError struct {
	Message string
	Hint    string // what would be accepted instead
}

func (e *InputError) Error() string { return e.Message }

// ConvertObject is ValidateAndConvert for input that must be one
// JSON/YAML object, as a document's is.
func ConvertObject(data []byte) ([]byte, error) {
	jsonData, err := ValidateAndConvert(data)
	if err != nil {
		var inputErr *InputError
		if errors.As(err, &inputErr) {
			return nil, err
		}
		return nil, &InputError{Message: fmt.Sprintf(
			"input is not a JSON/YAML object (it parses as neither JSON nor YAML: %v)", err),
			Hint: objectHint}
	}
	if err := RequireObject(jsonData); err != nil {
		return nil, err
	}
	return jsonData, nil
}

const objectHint = "dtctl uploads a document as one JSON/YAML object; pass a file that holds a single object"

// RequireObject returns an InputError unless jsonData is one object.
func RequireObject(jsonData []byte) error {
	kind := jsonKind(jsonData)
	if kind == "object" {
		return nil
	}
	return &InputError{Message: fmt.Sprintf(
		"input is not a JSON/YAML object (it is %s)", kind),
		Hint: objectHint}
}

// jsonKind names the kind of a JSON value in words that fit JSON and YAML
// input alike.
func jsonKind(jsonData []byte) string {
	trimmed := bytes.TrimSpace(jsonData)
	if len(trimmed) == 0 {
		return "empty"
	}
	switch trimmed[0] {
	case '{':
		return "object"
	case '[':
		return "a list"
	case '"':
		return "a string"
	case 't', 'f':
		return "a boolean"
	case 'n':
		return "null"
	default:
		return "a number"
	}
}

// CountYAMLDocuments returns the number of documents in a YAML stream,
// ignoring empty documents at its end. A document that fails to parse counts.
func CountYAMLDocuments(data []byte) int {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	seen, lastNonEmpty := 0, 0
	for {
		var doc yaml.Node
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			return lastNonEmpty
		}
		seen++
		if err != nil || !emptyYAMLDocument(&doc) {
			lastNonEmpty = seen
		}
		if err != nil {
			return lastNonEmpty
		}
	}
}

// emptyYAMLDocument reports whether a document is only the implicit null of
// a bare "---".
func emptyYAMLDocument(doc *yaml.Node) bool {
	if len(doc.Content) == 0 {
		return true
	}
	c := doc.Content[0]
	return c.Kind == yaml.ScalarNode && c.Tag == "!!null" && c.Value == ""
}

// PrettyJSON formats JSON with indentation
func PrettyJSON(jsonData []byte) ([]byte, error) {
	var prettyJSON bytes.Buffer
	if err := json.Indent(&prettyJSON, jsonData, "", "  "); err != nil {
		return nil, fmt.Errorf("failed to format JSON: %w", err)
	}
	return prettyJSON.Bytes(), nil
}

// PrettyYAML formats YAML with proper indentation
func PrettyYAML(yamlData []byte) ([]byte, error) {
	// Parse YAML
	var data interface{}
	if err := yaml.Unmarshal(yamlData, &data); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}

	// Re-encode with proper formatting
	var buf bytes.Buffer
	encoder := yaml.NewEncoder(&buf)
	encoder.SetIndent(2)

	if err := encoder.Encode(data); err != nil {
		return nil, fmt.Errorf("failed to format YAML: %w", err)
	}

	if err := encoder.Close(); err != nil {
		return nil, fmt.Errorf("failed to close YAML encoder: %w", err)
	}

	return buf.Bytes(), nil
}

// GetExtension returns the file extension for the format
func GetExtension(format string) string {
	switch strings.ToLower(format) {
	case "yaml", "yml":
		return ".yaml"
	case "json":
		return ".json"
	default:
		return ".txt"
	}
}
