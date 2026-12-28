package format

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// oneParseCases are inputs on which one parse could decide differently from
// DetectFormat followed by a conversion: numbers beyond float64, whitespace
// that JSON or YAML does not allow around a document, indentation, byte order
// marks, and documents the two steps refuse with their own messages.
var oneParseCases = []struct{ name, in string }{
	{"JSON", `{"a":1,"b":[1,2,{"c":null}]}`},
	{"JSON array", `[{"x":"y"}]`},
	{"JSON number beyond float64", `{"a": 1e400}`},
	{"JSON array of a number beyond float64", `[1e400]`},
	{"JSON in plain whitespace", " {\"a\":1}  \n\t"},
	{"JSON before a no-break space", "[1, 2]\n\u00a0"},
	{"JSON before a vertical tab", "{\"a\":1}\v"},
	{"JSON after a byte order mark", "\ufeff{\"a\":1}"},
	{"JSON with a duplicate key", `{"a":1,"a":2}`},
	{"JSON with invalid UTF-8", "{\"a\": \"\xff\"}"},
	{"JSON with a trailing comma", `{"a": 1,}`},
	{"unterminated JSON", "[1,2"},
	{"YAML", "name: x\ntype: dashboard\ncontent:\n  tiles: {}\n"},
	{"YAML flow mapping", "{a: 1}"},
	{"YAML number beyond float64", "a: 1e400\n"},
	{"indented YAML", "  a: 1\n  b: 2\n"},
	{"YAML after a tab", "\ta: 1\n"},
	{"YAML after blank lines", "\n\na: 1\n"},
	{"YAML before a tab", "a: 1\n\t"},
	{"YAML before a vertical tab", "a: 'x'\n\v"},
	{"YAML before a no-break space", "a: b\u00a0\n"},
	{"YAML before a next line", "a: 1\u0085"},
	{"YAML before a line separator", "a: 1\n\u2028"},
	{"YAML after an ideographic space", "\u3000a: 1"},
	{"YAML with CRLF", "a: 1\r\nb: 2\r\n"},
	{"YAML kept block scalar", "a: |+\n  x\n\n\n"},
	{"YAML block scalar before a tab", "a: |\n  x\n\t\n"},
	{"YAML after a byte order mark", "\ufeffa: 1\n"},
	{"UTF-16 byte order mark", "\xfe\xff0 "},
	{"UTF-16 little-endian YAML", "\xff\xfea\x00:\x00 \x001\x00"},
	{"YAML with a duplicate key", "a: 1\na: 2\n"},
	{"YAML with an alias and a merge key", "base: &b {k: 1}\nderived:\n  <<: *b\n  j: 2\n"},
	{"YAML with two documents", "a: 1\n---\nb: 2\n"},
	{"YAML with a complex key", "? [a, b]\n: complex\n"},
	{"YAML with tags", "a: !!binary aGk=\nb: !!str 123\n"},
	{"YAML syntax error", "a: b: c\n"},
	{"unterminated YAML string", "key: \"unterminated\n"},
	{"scalar", "plain scalar"},
	{"null", "null"},
	{"comment only", "# only a comment\n"},
	{"document marker only", "---\n"},
	{"whitespace only", "   \n"},
	{"empty", ""},
}

// ValidateAndConvert parses its input once where detecting the format and then
// converting it would parse it twice. It must still decide every input as the
// two steps do, with the same output and the same message.
func TestValidateAndConvertDecidesAsDetectThenConvert(t *testing.T) {
	for _, tc := range oneParseCases {
		t.Run(tc.name, func(t *testing.T) {
			assertDecidesAsDetectThenConvert(t, []byte(tc.in))
		})
	}
}

func FuzzValidateAndConvert(f *testing.F) {
	for _, tc := range oneParseCases {
		f.Add([]byte(tc.in))
	}
	f.Fuzz(assertDecidesAsDetectThenConvert)
}

func assertDecidesAsDetectThenConvert(t *testing.T, in []byte) {
	t.Helper()
	got, gotErr := ValidateAndConvert(in)
	want, wantErr := detectThenConvert(in)
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !bytes.Equal(got, want) {
		t.Errorf("ValidateAndConvert(%q) = %q, %v\nwant %q, %v", in, got, gotErr, want, wantErr)
	}
}

// yamlToJSONInTwoParses is YAMLToJSON before it parsed its input once: one
// parse for the values, and a second one, into a node tree, for the key order.
func yamlToJSONInTwoParses(yamlData []byte) ([]byte, error) {
	var data interface{}
	if err := yaml.Unmarshal(yamlData, &data); err != nil {
		return nil, fmt.Errorf("invalid YAML: %w", err)
	}
	var node yaml.Node
	_ = yaml.Unmarshal(yamlData, &node)
	var buf bytes.Buffer
	if err := orderedJSONFromYAML(&buf, data, &node); err != nil {
		return nil, fmt.Errorf("failed to convert to JSON: %w", err)
	}
	return buf.Bytes(), nil
}

// YAMLToJSON decodes the values from the node tree it parses for the key
// order, rather than parsing the text a second time. Its output and its
// messages stay those of the two parses.
func TestYAMLToJSONDecidesAsTwoParses(t *testing.T) {
	for _, tc := range oneParseCases {
		t.Run(tc.name, func(t *testing.T) {
			assertDecidesAsTwoParses(t, []byte(tc.in))
		})
	}
}

func FuzzYAMLToJSON(f *testing.F) {
	for _, tc := range oneParseCases {
		f.Add([]byte(tc.in))
	}
	f.Fuzz(assertDecidesAsTwoParses)
}

func assertDecidesAsTwoParses(t *testing.T, in []byte) {
	t.Helper()
	got, gotErr := YAMLToJSON(in)
	want, wantErr := yamlToJSONInTwoParses(in)
	if fmt.Sprint(gotErr) != fmt.Sprint(wantErr) || !bytes.Equal(got, want) {
		t.Errorf("YAMLToJSON(%q) = %q, %v\nwant %q, %v", in, got, gotErr, want, wantErr)
	}
}

// BenchmarkValidateAndConvert converts a dashboard manifest of about 1 MiB,
// the kind of file apply reads.
func BenchmarkValidateAndConvert(b *testing.B) {
	var manifest strings.Builder
	manifest.WriteString("name: bench\ntype: dashboard\ncontent:\n  version: 19\n  tiles:\n")
	for i := 0; manifest.Len() < 1<<20; i++ {
		fmt.Fprintf(&manifest, "    %q:\n      type: markdown\n      content: \"%s\"\n", fmt.Sprint(i), strings.Repeat("tile text ", 50))
	}
	data := []byte(manifest.String())
	b.SetBytes(int64(len(data)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ValidateAndConvert(data); err != nil {
			b.Fatal(err)
		}
	}
}
