package engine

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/sdk/agentmode"
)

// jsonFields maps a struct type's JSON field names to their field types.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = f.Type
	}
	return fields
}

// assertCovers fails when a field of public is missing from, or typed
// differently in, impl. A json.RawMessage in public matches any type in impl:
// it is how a reader takes a value the writer builds as interface{}.
func assertCovers(t *testing.T, path string, public, impl reflect.Type) {
	t.Helper()
	have := jsonFields(impl)
	for name, pub := range jsonFields(public) {
		got, ok := have[name]
		if !ok {
			t.Errorf("%s%s: %s has no such field", path, name, impl)
			continue
		}
		if pub == reflect.TypeOf(json.RawMessage(nil)) {
			continue
		}
		pubElem, gotElem := pub, got
		if pub.Kind() == reflect.Pointer && got.Kind() == reflect.Pointer {
			pubElem, gotElem = pub.Elem(), got.Elem()
		}
		if pubElem.Kind() == reflect.Struct && gotElem.Kind() == reflect.Struct {
			assertCovers(t, path+name+".", pubElem, gotElem)
			continue
		}
		if pub != got {
			t.Errorf("%s%s: %s in %s, %s in Envelope", path, name, got, impl, pub)
		}
	}
}

// The envelope dtctl writes carries every field of Envelope, with the same
// name and type, so a stable field cannot drift from what is printed.
func TestEnvelopeMatchesTheEnvelopeDtctlWrites(t *testing.T) {
	assertCovers(t, "", reflect.TypeOf(Envelope{}), reflect.TypeOf(output.Response{}))
}

// sdk/agentmode is the envelope for sibling CLIs. It may carry more, but not
// less than the stable part.
func TestSDKAgentModeCarriesTheStableEnvelope(t *testing.T) {
	assertCovers(t, "", reflect.TypeOf(Envelope{}), reflect.TypeOf(agentmode.Response{}))
}

// Real agent-mode output decodes into Envelope without losing a stable value.
func TestEnvelopeDecodesAgentOutput(t *testing.T) {
	files, err := filepath.Glob("../../internal/output/testdata/golden/*/*-agent.golden")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no agent-mode golden files found")
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var env Envelope
		if err := json.Unmarshal(data, &env); err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		var raw, decoded map[string]any
		if err := json.Unmarshal(data, &raw); err != nil {
			t.Fatal(err)
		}
		again, err := json.Marshal(env)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(again, &decoded); err != nil {
			t.Fatal(err)
		}
		for key, value := range decoded {
			if inner, ok := value.(map[string]any); ok {
				for k, v := range inner {
					if !reflect.DeepEqual(raw[key].(map[string]any)[k], v) {
						t.Errorf("%s: %s.%s decoded as %v, printed as %v", file, key, k, v, raw[key].(map[string]any)[k])
					}
				}
				continue
			}
			if !reflect.DeepEqual(raw[key], value) {
				t.Errorf("%s: %s decoded as %v, printed as %v", file, key, value, raw[key])
			}
		}
	}
}

// TestEnvelopeDecodesPagingAndFormat decodes what dtctl writes for a paged list
// and for an -o auto result.
func TestEnvelopeDecodesPagingAndFormat(t *testing.T) {
	total := 120
	for _, tc := range []struct {
		name string
		in   output.ResponseContext
		want EnvelopeContext
	}{
		{
			name: "paged list",
			in: output.ResponseContext{Verb: "get", Resource: "dashboards", Total: &total, HasMore: true,
				NextPageKey: "eyJ2Ijox", Next: "dtctl get dashboards --page-key eyJ2Ijox"},
			want: EnvelopeContext{Verb: "get", Resource: "dashboards", Total: &total, HasMore: true,
				NextPageKey: "eyJ2Ijox", Next: "dtctl get dashboards --page-key eyJ2Ijox"},
		},
		{
			name: "auto format",
			in:   output.ResponseContext{Verb: "query", Resource: "logs", Format: "csv"},
			want: EnvelopeContext{Verb: "query", Resource: "logs", Format: "csv"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := tc.in
			raw, err := json.Marshal(output.Response{OK: true, Result: "a,b\n1,2\n", Context: &ctx})
			if err != nil {
				t.Fatal(err)
			}
			var env Envelope
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatal(err)
			}
			if env.Context == nil || !reflect.DeepEqual(*env.Context, tc.want) {
				t.Fatalf("context decoded as %+v, want %+v", env.Context, tc.want)
			}
		})
	}
}
