package apply

import (
	"os"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/vfs"
)

func TestInjectIDIntoFileContent(t *testing.T) {
	tests := []struct {
		name        string
		content     string
		id          string
		wantNil     bool   // expect no-op (already has id)
		wantContain string // substring the result must contain
		wantFirst   bool   // id line should be near the top
	}{
		// ── YAML ──────────────────────────────────────────────────────────────────
		{
			name: "yaml: injects id as first content line",
			content: `name: My Dashboard
type: dashboard
content:
  tiles: []
`,
			id:          "abc-123",
			wantContain: `id: abc-123`,
			wantFirst:   true,
		},
		{
			name: "yaml: no-op when id already present",
			content: `id: existing-id
name: My Dashboard
`,
			id:      "new-id",
			wantNil: true,
		},
		{
			name: "yaml: preserves leading comments",
			content: `# This is a comment
# Another comment
name: My Workflow
`,
			id:          "wf-456",
			wantContain: `id: wf-456`,
		},
		{
			name: "yaml: empty file gets id prepended",
			content: `name: Minimal
`,
			id:          "min-001",
			wantContain: `id: min-001`,
		},
		// ── JSON ──────────────────────────────────────────────────────────────────
		{
			name:        "json: injects id as first key",
			content:     "{\n  \"name\": \"My Dashboard\",\n  \"type\": \"dashboard\"\n}\n",
			id:          "dash-789",
			wantContain: `"id": "dash-789"`,
		},
		{
			name: "json: no-op when id already present",
			content: `{
  "id": "existing",
  "name": "test"
}
`,
			id:      "new-id",
			wantNil: true,
		},
		{
			name:        "json: handles compact object",
			content:     `{"name":"test","type":"dashboard"}`,
			id:          "compact-1",
			wantContain: `"id": "compact-1"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := injectIDIntoFileContent([]byte(tt.content), tt.id)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if tt.wantNil {
				if result != nil {
					t.Errorf("expected nil (no-op), got:\n%s", result)
				}
				return
			}

			if result == nil {
				t.Fatal("expected non-nil result, got nil")
			}

			out := string(result)
			if !strings.Contains(out, tt.wantContain) {
				t.Errorf("result missing %q:\n%s", tt.wantContain, out)
			}

			if tt.wantFirst {
				// The id line should appear before any other key
				idIdx := strings.Index(out, tt.id)
				nameIdx := strings.Index(out, "name:")
				if nameIdx >= 0 && idIdx > nameIdx {
					t.Errorf("id line appears after 'name:' line; full output:\n%s", out)
				}
			}
		})
	}
}

func TestWriteIDToFile_roundtrip(t *testing.T) {
	t.Run("yaml file gets id stamped and re-read correctly", func(t *testing.T) {
		dir := t.TempDir()
		f := dir + "/dashboard.yaml"

		original := `name: Test Dashboard
type: dashboard
content:
  tiles: []
`
		if err := writeFileForTest(f, original); err != nil {
			t.Fatal(err)
		}

		if err := (&Applier{}).writeIDToFile(f, "dash-abc-123"); err != nil {
			t.Fatalf("writeIDToFile: %v", err)
		}

		got := readFileForTest(t, f)
		if !strings.Contains(got, `id: dash-abc-123`) {
			t.Errorf("id not found in file:\n%s", got)
		}
		if !strings.Contains(got, "name: Test Dashboard") {
			t.Errorf("original content lost:\n%s", got)
		}

		// Running again must be a no-op (file already has id)
		if err := (&Applier{}).writeIDToFile(f, "different-id"); err != nil {
			t.Fatalf("second writeIDToFile: %v", err)
		}
		got2 := readFileForTest(t, f)
		if strings.Contains(got2, "different-id") {
			t.Error("second call should not overwrite existing id")
		}
	})

	t.Run("json file gets id stamped", func(t *testing.T) {
		dir := t.TempDir()
		f := dir + "/workflow.json"

		original := "{\n  \"name\": \"My Workflow\",\n  \"type\": \"workflow\"\n}\n"
		if err := writeFileForTest(f, original); err != nil {
			t.Fatal(err)
		}

		if err := (&Applier{}).writeIDToFile(f, "wf-xyz-999"); err != nil {
			t.Fatalf("writeIDToFile: %v", err)
		}

		got := readFileForTest(t, f)
		if !strings.Contains(got, `"id": "wf-xyz-999"`) {
			t.Errorf("id not found in file:\n%s", got)
		}
	})

	t.Run("empty filename returns error", func(t *testing.T) {
		err := (&Applier{}).writeIDToFile("", "some-id")
		if err == nil {
			t.Error("expected error for empty filename")
		}
	})

	t.Run("nonexistent file returns error", func(t *testing.T) {
		err := (&Applier{}).writeIDToFile("/nonexistent/path/file.yaml", "some-id")
		if err == nil {
			t.Error("expected error for nonexistent file")
		}
	})
}

func TestInjectID(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		id      string
		wantID  string
		wantErr bool
	}{
		{
			name:   "injects id into object without id",
			input:  `{"name":"test","type":"dashboard"}`,
			id:     "new-id",
			wantID: "new-id",
		},
		{
			name:   "overwrites existing id",
			input:  `{"id":"old-id","name":"test"}`,
			id:     "new-id",
			wantID: "new-id",
		},
		{
			name:    "invalid json returns error",
			input:   `{not json}`,
			id:      "some-id",
			wantErr: true,
		},
		{
			name:    "trailing data after object returns error",
			input:   `{"name":"test"},"content":{"tiles":[]}}`,
			id:      "some-id",
			wantErr: true,
		},
		{
			name:    "second object after object returns error",
			input:   `{"name":"test"} {"name":"other"}`,
			id:      "some-id",
			wantErr: true,
		},
		{
			name:   "trailing whitespace is accepted",
			input:  "{\"name\":\"test\"}\n",
			id:     "new-id",
			wantID: "new-id",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := injectID([]byte(tt.input), tt.id)
			if tt.wantErr {
				if err == nil {
					t.Error("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !strings.Contains(string(result), `"`+tt.wantID+`"`) {
				t.Errorf("want id %q in output, got: %s", tt.wantID, result)
			}
		})
	}
}

// helpers

func writeFileForTest(path, content string) error {
	return os.WriteFile(path, []byte(content), 0o644)
}

func readFileForTest(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// An applier given a vfs.Env writes ids back through it: into the invocation's
// own filesystem, and not onto the host's disk.
func TestWriteIDToFile_UsesTheAppliersEnv(t *testing.T) {
	fs := vfs.NewMapFS(map[string][]byte{"dash.yaml": []byte("name: My Dashboard\ntype: dashboard\n")})
	a := (&Applier{}).WithVFS(vfs.Env{FS: fs})

	if err := a.writeIDToFile("dash.yaml", "abc-123"); err != nil {
		t.Fatalf("writeIDToFile: %v", err)
	}
	if got := string(fs.Files()["dash.yaml"]); !strings.Contains(got, "id: abc-123") {
		t.Errorf("the env's file = %q, want the id written back", got)
	}
	if _, err := os.Stat("dash.yaml"); err == nil {
		t.Error("the id write-back created a file on the host's disk")
	}
}

// Where write-back cannot add the id it says so: the caller turns the error
// into a warning, instead of the file silently keeping no id and the next
// apply creating another resource.
func TestInjectIDIntoYAML_ReportsWhatItCannotWrite(t *testing.T) {
	for _, tc := range []struct{ name, in string }{
		{"unparseable", "title: [unclosed\n"},
		{"top level is a list", "- a\n"},
		{"empty block scalar", "id: |\ntitle: T\n"},
		{"null tag", "id: !!null\ntitle: T\n"},
		{"flow key without a value indicator", "{id, title: T}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := injectIDIntoFileContent([]byte(tc.in), "wf-1")
			if err == nil {
				t.Errorf("got %q and no error, want an error", got)
			}
		})
	}
}

// An id that would read back as another type is quoted, so the file keeps a
// string id.
func TestYAMLIDScalar(t *testing.T) {
	for in, want := range map[string]string{
		"11111111-1111-4111-8111-111111111111": "11111111-1111-4111-8111-111111111111",
		"wf-1":                                 "wf-1",
		"123":                                  `"123"`,
		"true":                                 `"true"`,
		"null":                                 `"null"`,
		"a b":                                  `"a b"`,
	} {
		if got := yamlIDScalar(in); got != want {
			t.Errorf("yamlIDScalar(%q) = %s, want %s", in, got, want)
		}
	}
}

// Only a top-level id is the resource's identity. A nested "id:" (a task
// input, a list item) must not suppress the write-back, or the file stays
// without an id and the next apply creates another resource.
func TestInjectIDIntoYAML_OnlyTopLevelIDCounts(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"nested id in a task input", "title: T\ntasks:\n  fetch:\n    input:\n      id: other\n", "id: wf-1\ntitle: T\ntasks:\n  fetch:\n    input:\n      id: other\n"},
		{"id in a list item", "title: T\nitems:\n  - id: x\n", "id: wf-1\ntitle: T\nitems:\n  - id: x\n"},
		{"top-level id", "title: T\nid: existing\n", ""},
		{"document start marker", "# c\n---\ntitle: T\n", "# c\n---\nid: wf-1\ntitle: T\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := injectIDIntoYAML([]byte(tc.in), "wf-1")
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// An empty or null top-level id is one the apply ignores: write-back fills it
// in place (a second "id" key would make the file invalid), so the next apply
// updates instead of creating another resource. Anything else is kept.
func TestInjectID_FillsEmptyID(t *testing.T) {
	for _, tc := range []struct {
		name, in, want string
	}{
		{"yaml empty string", "title: T\nid: \"\"\n", "title: T\nid: wf-1\n"},
		{"yaml single-quoted empty", "id: ''\ntitle: T\n", "id: wf-1\ntitle: T\n"},
		{"yaml bare key", "id:\ntitle: T\n", "id: wf-1\ntitle: T\n"},
		{"yaml tilde", "id: ~\ntitle: T\n", "id: wf-1\ntitle: T\n"},
		{"yaml null keeps its comment", "id: null # set by apply\ntitle: T\n", "id: wf-1 # set by apply\ntitle: T\n"},
		{"yaml after document marker", "--- \nid: \"\"\n", "--- \nid: wf-1\n"},
		{"yaml non-empty id kept", "id: existing\ntitle: T\n", ""},
		{"yaml nested empty id is no identity", "title: T\ninput:\n  id: \"\"\n", "id: wf-1\ntitle: T\ninput:\n  id: \"\"\n"},
		{"yaml flow mapping", "{id: \"\", title: T}\n", "{id: wf-1, title: T}\n"},
		{"yaml flow mapping bare key", "{title: T, id: }\n", "{title: T, id: wf-1}\n"},
		{"yaml flow mapping null across lines", "{ title: T,\n  id: ~ }\n", "{ title: T,\n  id: wf-1 }\n"},
		{"yaml flow mapping without id", "{title: T}\n", "{id: wf-1, title: T}\n"},
		{"yaml empty flow mapping", "# c\n{}\n", "# c\n{id: wf-1}\n"},
		{"yaml anchor kept", "id: &wid \"\"\ntitle: T\nref: *wid\n", "id: &wid wf-1\ntitle: T\nref: *wid\n"},
		{"yaml anchor on bare key kept", "id: &wid\nref: *wid\n", "id: &wid wf-1\nref: *wid\n"},
		{"yaml flow anchor kept", "{id: &wid '', ref: *wid}\n", "{id: &wid wf-1, ref: *wid}\n"},
		{"yaml str tag kept", "id: !!str \"\"\n", "id: !!str wf-1\n"},
		{"yaml CRLF line ending kept", "id: \"\"\r\ntitle: T\r\n", "id: wf-1\r\ntitle: T\r\n"},
		{"yaml after a multi-byte key", "é: 1\nid: ''\n", "é: 1\nid: wf-1\n"},
		{"json empty string", "{\n  \"title\": \"T\",\n  \"id\": \"\"\n}\n", "{\n  \"title\": \"T\",\n  \"id\": \"wf-1\"\n}\n"},
		{"json null", "{\"id\" : null, \"title\": \"T\"}", "{\"id\" : \"wf-1\", \"title\": \"T\"}"},
		{"json nested empty id is no identity", "{\"input\": {\"id\": \"\"}}", "{\n\"id\": \"wf-1\",\"input\": {\"id\": \"\"}}"},
		{"json non-empty id kept", "{\"id\": \"x\"}", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := injectIDIntoFileContent([]byte(tc.in), "wf-1")
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
