package apply

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// Tests for ApplyOptions.Resource: `apply <type> -f`, where the command line
// names the resource type instead of leaving it to content detection.

// newExplicitResourceApplier returns an applier whose server fails the test on
// any request: every case here is decided before the API is reached.
func newExplicitResourceApplier(t *testing.T) *Applier {
	t.Helper()
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/": func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		},
	})
	t.Cleanup(srv.Close)
	return NewApplier(c)
}

// newLookupOnlyApplier returns an applier whose server answers every lookup
// with 404 and fails the test on any write: a dry run may look a resource up,
// as the segment and bucket dry runs do, but never change one.
func newLookupOnlyApplier(t *testing.T) *Applier {
	t.Helper()
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
		},
	})
	t.Cleanup(srv.Close)
	return NewApplier(c)
}

func dryRunResourceTypes(t *testing.T, results []ApplyResult) []string {
	t.Helper()
	var types []string
	for _, r := range results {
		dr, ok := r.(*DryRunResult)
		if !ok {
			t.Fatalf("result is %T, want *DryRunResult", r)
		}
		types = append(types, dr.ResourceType)
	}
	return types
}

func TestApply_ExplicitResource_OverridesDetection(t *testing.T) {
	cases := []struct {
		name     string
		resource ResourceType
		payload  string
		want     string
	}{
		{
			// Detection calls anything with "tasks" a workflow.
			name:     "slo with a tasks field",
			resource: ResourceSLO,
			payload:  `{"name":"availability","tasks":{}}`,
			want:     "slo",
		},
		{
			// Detection cannot place this at all.
			name:     "workflow detection cannot recognize",
			resource: ResourceWorkflow,
			payload:  `{"title":"nightly"}`,
			want:     "workflow",
		},
		{
			name:     "bucket",
			resource: ResourceBucket,
			payload:  `{"bucketName":"synthetic_bucket","displayName":"Synthetic"}`,
			want:     "bucket",
		},
		{
			name:     "segment without isPublic",
			resource: ResourceSegment,
			payload:  `{"name":"synthetic segment"}`,
			want:     "segment",
		},
		{
			// A custom document whose content looks like a workflow. A
			// document's dry run reports its own document type.
			name:     "document with a tasks field",
			resource: ResourceDocument,
			payload:  `{"type":"acme:config","name":"cfg","tasks":{}}`,
			want:     "acme:config",
		},
		{
			name:     "dashboard in direct content form",
			resource: ResourceDashboard,
			payload:  `{"name":"d","content":{"version":15,"tiles":{}}}`,
			want:     "dashboard",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newLookupOnlyApplier(t)
			results, err := a.Apply([]byte(tc.payload), ApplyOptions{DryRun: true, Resource: tc.resource})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			got := dryRunResourceTypes(t, results)
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("resource types = %v, want [%s]", got, tc.want)
			}
		})
	}
}

func TestApply_ExplicitResource_ArrayAppliesEveryElementAsTheType(t *testing.T) {
	a := newExplicitResourceApplier(t)
	payload := `[{"name":"one","tasks":{}},{"name":"two","criteria":[]}]`
	results, err := a.Apply([]byte(payload), ApplyOptions{DryRun: true, Resource: ResourceSLO})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	got := dryRunResourceTypes(t, results)
	if len(got) != 2 || got[0] != "slo" || got[1] != "slo" {
		t.Errorf("resource types = %v, want [slo slo]", got)
	}
}

func TestApply_ExplicitResource_RefusesAnotherDocumentKind(t *testing.T) {
	cases := []struct {
		name     string
		resource ResourceType
		payload  string
		want     []string
	}{
		{
			name:     "notebook as dashboard",
			resource: ResourceDashboard,
			payload:  `{"type":"notebook","name":"n","content":{"sections":[]}}`,
			want:     []string{`"notebook" document, not a dashboard`, "dtctl apply notebook"},
		},
		{
			name:     "custom document as notebook",
			resource: ResourceNotebook,
			payload:  `{"type":"acme:config","name":"cfg","content":{}}`,
			want:     []string{`"acme:config" document, not a notebook`, "dtctl apply document"},
		},
		{
			name:     "markdown wrapper as dashboard",
			resource: ResourceDashboard,
			payload:  `{"type":"markdown","content":"# Notes"}`,
			want:     []string{`"markdown" document, not a dashboard`, "dtctl apply document"},
		},
		{
			name:     "second array element",
			resource: ResourceDashboard,
			payload:  `[{"type":"dashboard","content":{"tiles":{}}},{"type":"notebook","content":{"sections":[]}}]`,
			want:     []string{"item 2:", `"notebook" document, not a dashboard`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newExplicitResourceApplier(t)
			_, err := a.Apply([]byte(tc.payload), ApplyOptions{DryRun: true, Resource: tc.resource})
			if err == nil {
				t.Fatal("Apply succeeded, want an error")
			}
			for _, w := range tc.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("error %q does not contain %q", err, w)
				}
			}
		})
	}
}

func TestApply_ExplicitResource_RejectsTypeOutsideDocument(t *testing.T) {
	a := newExplicitResourceApplier(t)
	_, err := a.Apply([]byte(`{"name":"x"}`), ApplyOptions{DryRun: true, Resource: ResourceSLO, Type: "acme:config"})
	if err == nil || !strings.Contains(err.Error(), "--type cannot be used with apply slo") {
		t.Errorf("err = %v, want the --type refusal", err)
	}
}

func TestApply_ExplicitResource_RejectsUnsupportedType(t *testing.T) {
	a := newExplicitResourceApplier(t)
	_, err := a.Apply([]byte(`{"name":"x"}`), ApplyOptions{DryRun: true, Resource: ResourceExtensionConfig})
	if err == nil || !strings.Contains(err.Error(), "unsupported resource type") {
		t.Errorf("err = %v, want unsupported resource type", err)
	}
}

// `apply document` still reads a markdown wrapper as a raw document.
func TestApply_ExplicitResource_DocumentKeepsMarkdown(t *testing.T) {
	a := newExplicitResourceApplier(t)
	results, err := a.Apply([]byte(`{"type":"markdown","name":"Notes","content":"# Notes"}`), ApplyOptions{DryRun: true, Resource: ResourceDocument})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want 1", len(results))
	}
}

func TestExplicitResourceTypes(t *testing.T) {
	want := []string{"anomaly_detector", "bucket", "dashboard", "document", "notebook", "segment", "settings", "slo", "workflow"}
	if len(ExplicitResourceTypes) != len(want) {
		t.Fatalf("ExplicitResourceTypes = %v, want %v", ExplicitResourceTypes, want)
	}
	for i, w := range want {
		if string(ExplicitResourceTypes[i]) != w {
			t.Errorf("ExplicitResourceTypes[%d] = %s, want %s", i, ExplicitResourceTypes[i], w)
		}
	}
}

// Review findings on #931: what `apply <type>` refuses, and where --id goes.

func TestApply_ExplicitResource_RefusesEmptyArray(t *testing.T) {
	for _, r := range ExplicitResourceTypes {
		t.Run(string(r), func(t *testing.T) {
			a := newExplicitResourceApplier(t)
			results, err := a.Apply([]byte(`[]`), ApplyOptions{Resource: r})
			if err == nil || !strings.Contains(err.Error(), "empty array") {
				t.Errorf("err = %v, results = %v; want the empty-array refusal", err, results)
			}
		})
	}
}

func TestApply_ExplicitResource_RefusesWriteIDWithArray(t *testing.T) {
	a := newExplicitResourceApplier(t)
	_, err := a.Apply([]byte(`[{"title":"one","tasks":{}},{"title":"two","tasks":{}}]`), ApplyOptions{Resource: ResourceWorkflow, WriteID: true})
	if err == nil || !strings.Contains(err.Error(), "--write-id cannot be used with array input") {
		t.Errorf("err = %v, want the --write-id refusal", err)
	}
}

func TestApply_ExplicitResource_DocumentArrayRefusesRawDocument(t *testing.T) {
	a := newExplicitResourceApplier(t)
	payload := `[{"type":"acme:config","name":"cfg","content":{}},{"type":"markdown","name":"Notes","content":"# Notes"}]`
	_, err := a.Apply([]byte(payload), ApplyOptions{DryRun: true, Resource: ResourceDocument})
	if err == nil || !strings.Contains(err.Error(), "item 2:") || !strings.Contains(err.Error(), `"markdown" document is uploaded from a file of its own`) {
		t.Errorf("err = %v, want the raw-document refusal for item 2", err)
	}
}

// --id names the resource by the field its handler reads, and wins over the
// identity the file carries.
func TestApply_ExplicitResource_IDGoesToTheIdentityField(t *testing.T) {
	cases := []struct {
		resource ResourceType
		payload  string
		field    string
		dropped  []string
	}{
		{ResourceSettings, `{"objectId":"from-file","objectid":"older","schemaId":"builtin:synthetic","scope":"environment","value":{}}`, "objectId", []string{"objectid"}},
		{ResourceAnomalyDetector, `{"objectId":"from-file","title":"t"}`, "objectId", nil},
		{ResourceSegment, `{"uid":"from-file","name":"s"}`, "uid", nil},
		{ResourceBucket, `{"bucketname":"from_file","table":"logs"}`, "bucketName", []string{"bucketname"}},
		{ResourceSLO, `{"id":"from-file","name":"s"}`, "id", nil},
		{ResourceDashboard, `{"id":"from-file","type":"dashboard"}`, "id", nil},
	}
	for _, tc := range cases {
		t.Run(string(tc.resource), func(t *testing.T) {
			if got := identityField(tc.resource); got != tc.field {
				t.Fatalf("identityField = %q, want %q", got, tc.field)
			}
			out, err := injectIdentity([]byte(tc.payload), tc.field, "from-flag")
			if err != nil {
				t.Fatalf("injectIdentity: %v", err)
			}
			var doc map[string]interface{}
			if err := json.Unmarshal(out, &doc); err != nil {
				t.Fatalf("result is not JSON: %v\n%s", err, out)
			}
			if doc[tc.field] != "from-flag" {
				t.Errorf("%s = %v, want from-flag (%s)", tc.field, doc[tc.field], out)
			}
			for _, k := range tc.dropped {
				if _, ok := doc[k]; ok {
					t.Errorf("%s survived: %s", k, out)
				}
			}
		})
	}
}

func TestInjectIdentity_KeepsFieldOrder(t *testing.T) {
	out, err := injectIdentity([]byte(`{"name":"s","uid":"old","includes":[]}`), "uid", "new")
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"uid":"new","name":"s","includes":[]}`; string(out) != want {
		t.Errorf("got %s, want %s", out, want)
	}
}

// `apply dashboard --id <notebook-id>` must not replace a notebook's content.
func TestApply_ExplicitResource_RefusesStoredDocumentOfAnotherKind(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/nb-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected %s", r.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"nb-1","name":"A notebook","type":"notebook","version":1,"owner":"someone"}`))
		},
		"/": func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		},
	})
	t.Cleanup(srv.Close)

	for _, dryRun := range []bool{true, false} {
		a := NewApplier(c)
		a.resolveUser = func() string { return "someone" }
		_, err := a.Apply([]byte(`{"name":"d","content":{"tiles":{}}}`), ApplyOptions{DryRun: dryRun, Resource: ResourceDashboard, OverrideID: "nb-1"})
		if err == nil || !strings.Contains(err.Error(), `document "nb-1" is a "notebook", not a dashboard`) {
			t.Errorf("dryRun=%v: err = %v, want the stored-kind refusal", dryRun, err)
		}
	}
}

// SLO and bucket apply are refused in a readonly context, whether the command
// names the type (`apply slo`) or detects it (`apply -f`) — threat model E8,
// upstream issue #940.
func TestApply_ExplicitResource_SafetyForSLOAndBucket(t *testing.T) {
	cases := []struct {
		resource ResourceType
		payload  string
	}{
		{ResourceSLO, `{"name":"availability","criteria":[]}`},
		{ResourceBucket, `{"bucketName":"synthetic_bucket","table":"logs","retentionDays":35}`},
	}
	for _, tc := range cases {
		t.Run(string(tc.resource), func(t *testing.T) {
			srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
				"/": func(w http.ResponseWriter, r *http.Request) {
					if r.Method != http.MethodGet {
						t.Errorf("readonly apply sent %s %s", r.Method, r.URL.Path)
					}
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusNotFound)
					w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
				},
			})
			t.Cleanup(srv.Close)
			a := NewApplier(c).WithSafetyChecker(safety.NewChecker("test", &config.Context{SafetyLevel: config.SafetyLevelReadOnly}))
			for _, named := range []ResourceType{tc.resource, ""} {
				_, err := a.Apply([]byte(tc.payload), ApplyOptions{Resource: named})
				if err == nil || !strings.Contains(strings.ToLower(err.Error()), "readonly") {
					t.Errorf("resource %q: err = %v, want a readonly refusal", named, err)
				}
			}
		})
	}
}

// A stored document whose metadata names no type cannot be shown to be a
// dashboard, so `apply dashboard` refuses to update it.
func TestApply_ExplicitResource_RefusesStoredDocumentOfUnknownKind(t *testing.T) {
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/document/v1/documents/doc-1/metadata": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"id":"doc-1","name":"Untyped","version":1,"owner":"someone"}`))
		},
		"/": func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusInternalServerError)
		},
	})
	t.Cleanup(srv.Close)

	for _, dryRun := range []bool{true, false} {
		a := NewApplier(c)
		a.resolveUser = func() string { return "someone" }
		_, err := a.Apply([]byte(`{"name":"d","content":{"tiles":{}}}`), ApplyOptions{DryRun: dryRun, Resource: ResourceDashboard, OverrideID: "doc-1"})
		if err == nil || !strings.Contains(err.Error(), `cannot verify that document "doc-1" is a dashboard`) {
			t.Errorf("dryRun=%v: err = %v, want the unknown-kind refusal", dryRun, err)
		}
	}
}

// `apply document --type markdown --id <id>` with a list of wrappers would
// upload the whole list as the target's body.
func TestApply_ExplicitResource_RawDocumentRefusesListOfDocuments(t *testing.T) {
	payloads := map[string]string{
		"typed":        `[{"type":"markdown","name":"A","content":"# A"},{"type":"markdown","name":"B","content":"# B"}]`,
		"content only": `[{"content":"# A"},{"content":"# B"}]`,
		"indented":     "\n  [\n    {\"content\": \"# A\"}\n  ]\n",
	}
	for name, payload := range payloads {
		t.Run(name, func(t *testing.T) {
			a := newExplicitResourceApplier(t)
			_, err := a.Apply([]byte(payload), ApplyOptions{Resource: ResourceDocument, Type: "markdown", OverrideID: "md-1"})
			if err == nil || !strings.Contains(err.Error(), "the file is a list of documents") {
				t.Errorf("err = %v, want the list refusal", err)
			}
		})
	}
}

// Markdown text that parses as a YAML list (a bullet list) is still markdown,
// whatever fields its items look like: a YAML block list and a bullet list are
// the same text.
func TestCheckRawDocumentInput_KeepsMarkdownBulletList(t *testing.T) {
	for _, body := range []string{"- one\n- two\n", "# Title\n\n- a\n- b\n", "[link](https://example.invalid)\n", "- type: bug\n- type: enhancement\n", "- content: bug\n- content: enhancement\n",
		"- type: bug\n  content: crash\n- type: enhancement\n  content: reporting\n",
		"- type: markdown\n  name: A\n  content: \"# A\"\n"} {
		if err := checkRawDocumentInput([]byte(body), "notes.txt"); err != nil {
			t.Errorf("%q: %v", body, err)
		}
	}
	list := `[{"type":"markdown","content":"# A"}]`
	if err := checkRawDocumentInput([]byte(list), "notes.md"); err != nil {
		t.Errorf(".md file refused: %v", err)
	}
	if err := checkRawDocumentInput([]byte(list), "notes.json"); err == nil {
		t.Error("list of documents accepted")
	}
	// The type can come from --type alone: an envelope need not name it.
	untyped := `[{"name":"A","content":"# A"},{"name":"B","content":"# B"}]`
	if err := checkRawDocumentInput([]byte(untyped), "-"); err == nil {
		t.Error("list of untyped envelopes accepted")
	}
}

// The list check sees the input as it will be uploaded: a template that
// renders to a list of envelopes is refused like a literal one.
func TestApply_ExplicitResource_RawDocumentChecksRenderedInput(t *testing.T) {
	a := newExplicitResourceApplier(t)
	_, err := a.Apply([]byte("{{ .docs }}\n"), ApplyOptions{
		Resource:     ResourceDocument,
		Type:         "markdown",
		OverrideID:   "md-1",
		TemplateVars: map[string]interface{}{"docs": `[{"name":"A","content":"# A"},{"name":"B","content":"# B"}]`},
	})
	if err == nil || !strings.Contains(err.Error(), "the file is a list of documents") {
		t.Errorf("err = %v, want the list refusal", err)
	}
}

// A .yaml, .yml or .json file is structured data, so a YAML list of envelopes
// in one is a list of documents; the same text from stdin is a bullet list.
func TestCheckRawDocumentInput_StructuredFileRefusesYAMLList(t *testing.T) {
	yamlList := "- type: markdown\n  name: A\n  content: \"# A\"\n- content: \"# B\"\n"
	for _, name := range []string{"docs.yaml", "docs.YML", "docs.json"} {
		if err := checkRawDocumentInput([]byte(yamlList), name); err == nil || !strings.Contains(err.Error(), "the file is a list of documents") {
			t.Errorf("%s: err = %v, want the list refusal", name, err)
		}
	}
	for _, name := range []string{"<stdin>", "notes.txt", "notes.md"} {
		if err := checkRawDocumentInput([]byte(yamlList), name); err != nil {
			t.Errorf("%s: %v, want it uploaded as markdown", name, err)
		}
	}
	// A single envelope in a YAML file is not a list.
	if err := checkRawDocumentInput([]byte("type: markdown\ncontent: \"# A\"\n"), "doc.yaml"); err != nil {
		t.Errorf("single envelope refused: %v", err)
	}
}

func TestApply_ExplicitResource_RawDocumentRefusesYAMLListFile(t *testing.T) {
	a := newExplicitResourceApplier(t).WithSourceFile("docs.yaml")
	payload := "- name: A\n  content: \"# A\"\n- name: B\n  content: \"# B\"\n"
	_, err := a.Apply([]byte(payload), ApplyOptions{Resource: ResourceDocument, Type: "markdown", OverrideID: "md-1"})
	if err == nil || !strings.Contains(err.Error(), "the file is a list of documents") {
		t.Errorf("err = %v, want the list refusal", err)
	}
}

// applyBase is the action and id an apply or dry-run result reports.
func applyBase(t *testing.T, r ApplyResult) ApplyResultBase {
	t.Helper()
	switch v := r.(type) {
	case *DryRunResult:
		return v.ApplyResultBase
	case *SegmentApplyResult:
		return v.ApplyResultBase
	case *BucketApplyResult:
		return v.ApplyResultBase
	}
	t.Fatalf("unexpected result %T", r)
	return ApplyResultBase{}
}

// `apply segment` and `apply bucket` put --id into uid and bucketName, so the
// dry run must resolve create vs update from those fields, as the real run
// does, rather than guess from "id".
func TestApply_ExplicitResource_DryRunMatchesRealRunForSegmentAndBucket(t *testing.T) {
	notFound := func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte(`{"error":{"code":404,"message":"not found"}}`))
	}
	srv, c := newApplyTestServer(t, map[string]http.HandlerFunc{
		"/platform/storage/filter-segments/v1/filter-segments/seg-1": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"uid":"seg-1","name":"Existing segment","version":3,"owner":"someone"}`))
		},
		"/platform/storage/filter-segments/v1/filter-segments": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"uid":"seg-new","name":"New segment","version":1}`))
		},
		"/platform/storage/management/v1/bucket-definitions/existing_bucket": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"bucketName":"existing_bucket","table":"logs","status":"active","version":2}`))
		},
		"/platform/storage/management/v1/bucket-definitions": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"bucketName":"new_bucket","table":"logs","status":"creating","version":1}`))
		},
		"/": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			}
			notFound(w)
		},
	})
	t.Cleanup(srv.Close)

	cases := []struct {
		name     string
		resource ResourceType
		payload  string
		id       string
		want     string
	}{
		{"segment --id existing", ResourceSegment, `{"name":"S","includes":[]}`, "seg-1", ActionUpdated},
		{"segment uid existing", ResourceSegment, `{"uid":"seg-1","name":"S","includes":[]}`, "", ActionUpdated},
		{"segment uid missing", ResourceSegment, `{"uid":"seg-gone","name":"S","includes":[]}`, "", ActionCreated},
		{"segment no uid", ResourceSegment, `{"name":"S","includes":[]}`, "", ActionCreated},
		{"bucket existing", ResourceBucket, `{"bucketName":"existing_bucket","table":"logs","retentionDays":35}`, "", ActionUpdated},
		{"bucket --id existing", ResourceBucket, `{"table":"logs","retentionDays":35}`, "existing_bucket", ActionUpdated},
		{"bucket BucketName existing", ResourceBucket, `{"BucketName":"existing_bucket","table":"logs","retentionDays":35}`, "", ActionUpdated},
		{"bucket missing", ResourceBucket, `{"bucketName":"new_bucket","table":"logs","retentionDays":35}`, "", ActionCreated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got [2]ApplyResultBase
			for i, dryRun := range []bool{true, false} {
				a := NewApplier(c)
				a.resolveUser = func() string { return "someone" }
				results, err := a.Apply([]byte(tc.payload), ApplyOptions{DryRun: dryRun, Resource: tc.resource, OverrideID: tc.id})
				if err != nil {
					t.Fatalf("dryRun=%v: %v", dryRun, err)
				}
				got[i] = applyBase(t, results[0])
			}
			if got[0].Action != tc.want || got[1].Action != tc.want {
				t.Errorf("dry run %q, real run %q, want %q for both", got[0].Action, got[1].Action, tc.want)
			}
			if tc.want == ActionUpdated && got[0].ID != got[1].ID {
				t.Errorf("dry run names %q, real run updated %q", got[0].ID, got[1].ID)
			}
		})
	}
}

// `apply bucket` skips the detection that guaranteed a bucketName, so a file
// without one is refused in words about the file, before any request.
func TestApply_ExplicitResource_BucketRequiresBucketName(t *testing.T) {
	a := newExplicitResourceApplier(t)
	for _, payload := range []string{
		`{"table":"logs","retentionDays":35}`,
		`{"bucketName":"","table":"logs"}`,
		`[{"bucketName":"a","table":"logs"},{"table":"logs"}]`,
	} {
		for _, dryRun := range []bool{true, false} {
			_, err := a.Apply([]byte(payload), ApplyOptions{DryRun: dryRun, Resource: ResourceBucket})
			if err == nil || !strings.Contains(err.Error(), "bucketName is required") {
				t.Errorf("%s (dryRun=%v): err = %v, want bucketName is required", payload, dryRun, err)
			}
		}
	}
}
