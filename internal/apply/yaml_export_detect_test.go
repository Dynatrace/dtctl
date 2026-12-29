package apply

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/bucket"
	"github.com/Dynatrace/dtctl/internal/resources/slo"
	"github.com/Dynatrace/dtctl/internal/util/format"
)

// exportYAML renders v the way `dtctl get <resource> -o yaml` does and reads it
// back the way `apply -f` does.
func exportYAML(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := output.NewPrinterWithWriter("yaml", &buf).Print(v); err != nil {
		t.Fatalf("yaml print: %v", err)
	}
	data, err := format.ValidateAndConvert(buf.Bytes())
	if err != nil {
		t.Fatalf("apply could not read the yaml back: %v\n%s", err, buf.String())
	}
	return data
}

// TestYAMLExportRoundTripDetection: what `get -o yaml` prints is recognized by
// apply's type detection. YAML omits empty fields as JSON does (#623), so an
// SLO without criteria must be recognized from its SLI alone.
func TestYAMLExportRoundTripDetection(t *testing.T) {
	cases := map[string]struct {
		value any
		want  ResourceType
	}{
		"slo without criteria": {
			value: slo.SLO{
				ID:        "a1b2c3d4-0003-4000-8000-000000000003",
				Name:      "Error Rate",
				Version:   "5",
				CustomSli: map[string]interface{}{"indicator": "fetch logs | summarize count()"},
			},
			want: ResourceSLO,
		},
		"slo with criteria": {
			value: slo.SLO{
				ID:       "a1b2c3d4-0001-4000-8000-000000000001",
				Name:     "API Availability",
				Criteria: []slo.Criteria{{TimeframeFrom: "-7d", Target: 99.9}},
			},
			want: ResourceSLO,
		},
		"bucket": {
			value: bucket.Bucket{BucketName: "custom_logs", Table: "logs", DisplayName: "Custom Logs", RetentionDays: 35},
			want:  ResourceBucket,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			data := exportYAML(t, tc.value)
			got, _, err := detectResourceType(data)
			if err != nil {
				t.Fatalf("detect: %v\n%s", err, data)
			}
			if got != tc.want {
				t.Fatalf("detected %q, want %q\n%s", got, tc.want, data)
			}
		})
	}
}

// TestLegacyLowercaseYAMLDetection: YAML saved before 1.0, when `-o yaml`
// lowercased field names, is still recognized, and the typed appliers read the
// lowercase keys (encoding/json matches names case-insensitively).
func TestLegacyLowercaseYAMLDetection(t *testing.T) {
	cases := map[string]struct {
		yaml string
		want ResourceType
	}{
		"bucket": {
			yaml: "bucketname: custom_logs\ntable: logs\ndisplayname: Custom Logs\nstatus: active\nretentiondays: 35\nincludedquerylimitdays: 0\nmetricinterval: \"\"\nversion: 1\nupdatable: true\n",
			want: ResourceBucket,
		},
		"slo without criteria": {
			yaml: "id: a1b2c3d4-0003-4000-8000-000000000003\nname: Error Rate\nversion: \"5\"\ncustomsli:\n  indicator: fetch logs\nexternalid: \"\"\n",
			want: ResourceSLO,
		},
		"settings": {
			yaml: "objectid: obj-1\nschemaid: builtin:alerting.profile\nschemaversion: 1.0.5\nscope: environment\nvalue:\n  name: Default\n",
			want: ResourceSettings,
		},
		"segment": {
			yaml: "uid: seg-1\nname: Production\nispublic: true\nincludes:\n  items: []\n",
			want: ResourceSegment,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			data, err := format.ValidateAndConvert([]byte(tc.yaml))
			if err != nil {
				t.Fatal(err)
			}
			got, _, err := detectResourceType(data)
			if err != nil {
				t.Fatalf("detect: %v", err)
			}
			if got != tc.want {
				t.Fatalf("detected %q, want %q", got, tc.want)
			}
		})
	}

	// The bucket applier decodes into the typed model, so the legacy keys fill
	// its fields.
	data, err := format.ValidateAndConvert([]byte(cases["bucket"].yaml))
	if err != nil {
		t.Fatal(err)
	}
	var b bucket.BucketCreate
	if err := json.Unmarshal(data, &b); err != nil {
		t.Fatal(err)
	}
	if b.BucketName != "custom_logs" || b.DisplayName != "Custom Logs" || b.RetentionDays != 35 {
		t.Fatalf("legacy keys not read: %+v", b)
	}
}

// TestSLIHeuristicYieldsToDocumentType: a custom document whose root carries
// name, an explicit type and a customSli stays a document; recognizing an SLO
// from its SLI alone must not override an explicit document type.
func TestSLIHeuristicYieldsToDocumentType(t *testing.T) {
	data := []byte(`{"name":"thresholds","type":"acme:config","customSli":{"indicator":"x"}}`)
	got, _, err := detectResourceType(data)
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if got != ResourceDocument {
		t.Fatalf("detected %q, want %q", got, ResourceDocument)
	}
}
