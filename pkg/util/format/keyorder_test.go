package format

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// legacyYAMLToJSON is the conversion before key order was preserved. The new
// one must produce the same values; only the key order may differ.
func legacyYAMLToJSON(t *testing.T, in string) []byte {
	t.Helper()
	var v interface{}
	if err := yaml.Unmarshal([]byte(in), &v); err != nil {
		t.Fatalf("yaml.Unmarshal: %v", err)
	}
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return out
}

func sameJSONValue(t *testing.T, a, b []byte) bool {
	t.Helper()
	var va, vb interface{}
	if err := json.Unmarshal(a, &va); err != nil {
		t.Fatalf("unmarshal %s: %v", a, err)
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		t.Fatalf("unmarshal %s: %v", b, err)
	}
	ca, _ := json.Marshal(va)
	cb, _ := json.Marshal(vb)
	return bytes.Equal(ca, cb)
}

func TestYAMLToJSON_PreservesKeyOrder(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "nested mappings and sequences",
			in: "records:\n- dt.entity.host: HOST-1\n  avg: 2.5\n  max: 4\n  cpu: [1, 4]\n" +
				"types:\n- mappings:\n    dt.entity.host: {type: string}\n    avg: {type: double}\n",
			want: `{"records":[{"dt.entity.host":"HOST-1","avg":2.5,"max":4,"cpu":[1,4]}],` +
				`"types":[{"mappings":{"dt.entity.host":{"type":"string"},"avg":{"type":"double"}}}]}`,
		},
		{
			name: "flow mapping",
			in:   "{z: 1, a: 2, m: 3}",
			want: `{"z":1,"a":2,"m":3}`,
		},
		{
			name: "alias keeps the anchored order",
			in:   "base: &b {z: 1, a: 2}\ncopy: *b\n",
			want: `{"base":{"z":1,"a":2},"copy":{"z":1,"a":2}}`,
		},
		{
			name: "merge key expands in place, explicit key wins",
			in:   "base: &b {z: 1, a: 2}\nout:\n  first: 0\n  <<: *b\n  a: 9\n  last: 3\n",
			want: `{"base":{"z":1,"a":2},"out":{"first":0,"z":1,"a":9,"last":3}}`,
		},
		{
			name: "merge of a sequence of mappings",
			in:   "x: &x {q: 1}\ny: &y {p: 2}\nout:\n  <<: [*x, *y]\n  k: 3\n",
			want: `{"x":{"q":1},"y":{"p":2},"out":{"q":1,"p":2,"k":3}}`,
		},
		{
			name: "quoted and special keys",
			in:   "\"y\": 1\n'b c': 2\n\"1\": 3\nn: null\n",
			want: `{"y":1,"b c":2,"1":3,"n":null}`,
		},
		{
			name: "scalar document",
			in:   "hello",
			want: `"hello"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := YAMLToJSON([]byte(tt.in))
			if err != nil {
				t.Fatalf("YAMLToJSON() error = %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("YAMLToJSON() =\n%s\nwant\n%s", got, tt.want)
			}
			if legacy := legacyYAMLToJSON(t, tt.in); !sameJSONValue(t, got, legacy) {
				t.Errorf("value differs from the legacy conversion:\n got %s\nlegacy %s", got, legacy)
			}
		})
	}
}

func TestYAMLToJSON_ErrorsUnchanged(t *testing.T) {
	for _, in := range []string{
		"a: 1\na: 2\n",    // duplicate key
		"a: [1, 2\n",      // syntax error
		"? [1, 2]\n: x\n", // non-string key: json.Marshal refuses it
	} {
		if _, err := YAMLToJSON([]byte(in)); err == nil {
			t.Errorf("YAMLToJSON(%q) succeeded, want an error", in)
		}
	}
}

func TestJSONToYAML_PreservesKeyOrder(t *testing.T) {
	in := `{"version":"7","sections":[{"records":[{"dt.entity.host":"HOST-1","avg":2.5,"max":4}]}],` +
		`"big":12345678901234567890,"flag":true,"none":null,"num":"10","multi":"a\nb","empty":{},"list":[]}`
	got, err := JSONToYAML([]byte(in))
	if err != nil {
		t.Fatalf("JSONToYAML() error = %v", err)
	}
	want := `version: "7"
sections:
  - records:
      - dt.entity.host: HOST-1
        avg: 2.5
        max: 4
big: 12345678901234567890
flag: true
none: null
num: "10"
multi: |-
  a
  b
empty: {}
list: []
`
	if string(got) != want {
		t.Errorf("JSONToYAML() =\n%s\nwant\n%s", got, want)
	}

	// And back: the round trip reproduces the input exactly.
	back, err := YAMLToJSON(got)
	if err != nil {
		t.Fatalf("YAMLToJSON() error = %v", err)
	}
	if !strings.HasPrefix(string(back), `{"version":"7","sections":[{"records":[{"dt.entity.host":"HOST-1","avg":2.5,"max":4}]}]`) {
		t.Errorf("round trip lost key order: %s", back)
	}
}

func TestJSONToYAML_RejectsInvalidJSON(t *testing.T) {
	for _, in := range []string{``, `{"a":`, `{"a":1} {"b":2}`, `{"a":1},`} {
		if _, err := JSONToYAML([]byte(in)); err == nil {
			t.Errorf("JSONToYAML(%q) succeeded, want an error", in)
		}
	}
}

func TestJSONToYAML_DuplicateKeysLastValueWins(t *testing.T) {
	got, err := JSONToYAML([]byte(`{"a":1,"b":{"x":1,"x":2},"a":3}`))
	if err != nil {
		t.Fatalf("JSONToYAML() error = %v", err)
	}
	if want := "a: 3\nb:\n  x: 2\n"; string(got) != want {
		t.Errorf("JSONToYAML() =\n%s\nwant\n%s", got, want)
	}
	if _, err := YAMLToJSON(got); err != nil {
		t.Errorf("output does not parse back: %v", err)
	}
}

func TestJSONToYAML_RejectsExcessiveNesting(t *testing.T) {
	// json.Unmarshal's limit is 10,000 levels; the conversion must not recurse
	// past it.
	in := strings.Repeat("[", 10001) + strings.Repeat("]", 10001)
	if _, err := JSONToYAML([]byte(in)); err == nil {
		t.Error("JSONToYAML() accepted 10,001 nesting levels, want an error")
	}
	ok := strings.Repeat("[", 100) + strings.Repeat("]", 100)
	if _, err := JSONToYAML([]byte(ok)); err != nil {
		t.Errorf("JSONToYAML() rejected 100 nesting levels: %v", err)
	}
}
