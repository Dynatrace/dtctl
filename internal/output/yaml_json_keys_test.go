package output

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/resources/copilot"
)

// TestYAMLMatchesJSON guards #623: `-o yaml` names every field exactly as
// `-o json` does, for every resource. yaml.v3 reflection ignores json tags, so
// a YAML path that bypasses the JSON shape prints bucketname for bucketName,
// prints json:"-" fields and drops omitempty. The fixtures are the real
// production structs the golden tests use.
func TestYAMLMatchesJSON(t *testing.T) {
	cases := map[string]any{
		"workflows":            workflowFixtures(),
		"workflow":             describeWorkflowFixture(),
		"slos":                 sloFixtures(),
		"slo":                  describeSLOFixture(),
		"buckets":              bucketFixtures(),
		"documents":            documentFixtures(),
		"documents-generic":    genericDocumentFixtures(),
		"document-metadata":    describeDocumentFixture(),
		"dashboard-content":    dashboardWithContentFixture(),
		"snapshot":             snapshotFixture(),
		"settings":             settingsFixtures(),
		"settings-object":      describeSettingsFixture(),
		"executions":           executionFixtures(),
		"execution":            describeExecutionFixture(),
		"task-executions":      taskExecutionFixtures(),
		"extensions":           extensionFixtures(),
		"extension-versions":   extensionVersionFixtures(),
		"extension-configs":    monitoringConfigFixtures(),
		"segments":             segmentFixtures(),
		"anomaly-detectors":    anomalyDetectorFixtures(),
		"analyzer-definition":  analyzerDefinitionFixture(),
		"analyzer-description": analyzerDescriptionFixture(),
		"app":                  describeAppFixture(),
		"app-actions":          actionFixtures(),
		"app-action-extra":     actionWithExtraFixture(),
		"intents":              intentFixtures(),
		"edgeconnect":          describeEdgeConnectFixture(),
		"user":                 describeUserFixture(),
		"group":                describeGroupFixture(),
		"azure-connection":     describeAzureConnectionFixture(),
		"azure-monitoring":     describeAzureMonitoringConfigFixture(),
		"gcp-connection":       describeGCPConnectionFixture(),
		"gcp-monitoring":       describeGCPMonitoringConfigFixture(),
		"hub-extensions":       hubExtensionFixtures(),
		"platform-tokens":      platformTokenFixtures(),
		"scheduling-rules":     schedulingRuleFixtures(),
		"service-users":        serviceUserFixtures(),
		"query-metadata":       metadataFixture(),
		"dql-records":          dqlRecordsFixture(),
		"copilot-skills":       []copilot.Skill{{Name: "conversation"}, {Name: "nl2dql"}},
		"copilot-documents": []copilot.ScoredDocument{{
			DocumentID: "doc-1", RelevanceScore: 0.92, Name: "Service health", Type: "notebook",
			DocumentMetadata: copilot.DocumentMetadata{Name: "Service health", Type: "notebook"},
		}},
		"large-integer-is-exact":   map[string]any{"id": int64(1) << 62},
		"strings-that-look-typed":  map[string]string{"a": "yes", "b": "1", "c": "null", "d": "2025-03-15T10:30:00Z"},
		"empty-collections-intact": map[string]any{"list": []string{}, "object": map[string]any{}},
	}

	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			var jsonOut, yamlOut bytes.Buffer
			if err := NewPrinterWithWriter("json", &jsonOut).Print(value); err != nil {
				t.Fatalf("json: %v", err)
			}
			if err := NewPrinterWithWriter("yaml", &yamlOut).Print(value); err != nil {
				t.Fatalf("yaml: %v", err)
			}

			var fromJSON any
			dec := json.NewDecoder(&jsonOut)
			dec.UseNumber()
			if err := dec.Decode(&fromJSON); err != nil {
				t.Fatalf("decode json: %v", err)
			}
			var fromYAML any
			if err := yaml.Unmarshal(yamlOut.Bytes(), &fromYAML); err != nil {
				t.Fatalf("decode yaml: %v\n%s", err, yamlOut.String())
			}
			fromYAML = normalizeViaJSON(t, fromYAML)

			jsonKeys, yamlKeys := keyPaths(fromJSON), keyPaths(fromYAML)
			if !reflect.DeepEqual(jsonKeys, yamlKeys) {
				t.Fatalf("YAML keys differ from JSON keys\njson: %s\nyaml: %s",
					strings.Join(jsonKeys, " "), strings.Join(yamlKeys, " "))
			}
			if !reflect.DeepEqual(fromJSON, fromYAML) {
				t.Fatalf("YAML values differ from JSON\njson:\n%s\nyaml:\n%s", jsonOut.String(), yamlOut.String())
			}
		})
	}
}

// TestYAMLKeepsJSONFieldOrder pins that YAML lists struct fields in the order
// JSON does, rather than yaml.v3's sorted map order.
func TestYAMLKeepsJSONFieldOrder(t *testing.T) {
	type item struct {
		Zeta  string `json:"zeta"`
		Alpha string `json:"alphaField"`
	}
	var out bytes.Buffer
	if err := NewPrinterWithWriter("yaml", &out).Print(item{Zeta: "z", Alpha: "a"}); err != nil {
		t.Fatal(err)
	}
	if got, want := out.String(), "zeta: z\nalphaField: a\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

// normalizeViaJSON re-reads a YAML-decoded value as JSON would, so integers
// and floats compare as json.Number on both sides.
func normalizeViaJSON(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("re-encode yaml value: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("re-decode yaml value: %v", err)
	}
	return out
}

// keyPaths lists every object key in v as a dotted path, with [] for list
// elements, sorted and de-duplicated.
func keyPaths(v any) []string {
	seen := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch t := v.(type) {
		case map[string]any:
			for k, child := range t {
				p := prefix + "." + k
				seen[p] = true
				walk(p, child)
			}
		case []any:
			for _, child := range t {
				walk(prefix+"[]", child)
			}
		}
	}
	walk("", v)
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestDisplayTypesTagEveryField: a struct that reaches the printer must give
// every exported field a json tag, or -o json and -o yaml both print the Go
// field name (Name, ObjectID). A struct counts as printed when any field has a
// table tag (the table printer reads it) or a json tag (it is serialized), so
// a field without a json tag next to tagged ones is almost always a mistake.
// Types the table printer alone renders are exempt by name.
func TestDisplayTypesTagEveryField(t *testing.T) {
	tableOnly := map[string]bool{
		// Rendered only by the table view of `get <cloud> connections`;
		// -o json/yaml print the underlying connection objects.
		"cmd.awsConnectionTableRow":   true,
		"cmd.azureConnectionTableRow": true,
		"cmd.gcpConnectionTableRow":   true,
	}
	var problems []string
	for _, root := range []string{"../../cmd", "../resources", "../../sdk/session"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			ast.Inspect(file, func(n ast.Node) bool {
				spec, ok := n.(*ast.TypeSpec)
				if !ok {
					return true
				}
				st, ok := spec.Type.(*ast.StructType)
				if !ok || tableOnly[file.Name.Name+"."+spec.Name.Name] {
					return true
				}
				printed := false
				var untagged []string
				for _, f := range st.Fields.List {
					if f.Tag != nil {
						tags := reflect.StructTag(strings.Trim(f.Tag.Value, "`"))
						_, hasTable := tags.Lookup("table")
						if _, hasJSON := tags.Lookup("json"); hasJSON || hasTable {
							printed = true
						}
						if tags.Get("json") != "" {
							continue
						}
					}
					for _, name := range f.Names {
						if name.IsExported() {
							untagged = append(untagged, name.Name)
						}
					}
				}
				if printed && len(untagged) > 0 {
					problems = append(problems, path+": "+spec.Name.Name+" "+strings.Join(untagged, ","))
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(problems)
	if len(problems) > 0 {
		t.Fatalf("exported fields without a json tag in printed types:\n%s", strings.Join(problems, "\n"))
	}
}
