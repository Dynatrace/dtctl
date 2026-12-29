package apply

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/vfs"
)

func TestSetRootVersion(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr string
	}{
		{
			name: "YAML export: only the root version changes",
			in:   "# my dashboard\nid: dash-1\nname: Dash\nversion: 3 # exported\ncontent:\n  version: 21\n  tiles: {}\n",
			want: "# my dashboard\nid: dash-1\nname: Dash\nversion: 4 # exported\ncontent:\n  version: 21\n  tiles: {}\n",
		},
		{
			name: "YAML quoted version",
			in:   "id: dash-1\nversion: \"3\"\ncontent:\n  tiles: {}\n",
			want: "id: dash-1\nversion: 4\ncontent:\n  tiles: {}\n",
		},
		{
			name: "YAML single-quoted version",
			in:   "id: dash-1\nversion: '3'\ncontent: {}\n",
			want: "id: dash-1\nversion: 4\ncontent: {}\n",
		},
		{
			name: "YAML version on its own line",
			in:   "id: dash-1\nversion:\n  3\ncontent: {}\n",
			want: "id: dash-1\nversion:\n  4\ncontent: {}\n",
		},
		{
			name: "YAML without a version: inserted before the first key",
			in:   "# header\n---\nid: dash-1\ncontent:\n  version: 21\n",
			want: "# header\n---\nversion: 4\nid: dash-1\ncontent:\n  version: 21\n",
		},
		{
			name: "YAML comment after a tab is kept",
			in:   "id: dash-1\nversion: 3\t# exported from prod\ncontent: {}\n",
			want: "id: dash-1\nversion: 4\t# exported from prod\ncontent: {}\n",
		},
		{
			name: "YAML with a byte order mark, version on the first line",
			in:   "\ufeffversion: 3\nid: dash-1\ncontent: {}\n",
			want: "\ufeffversion: 4\nid: dash-1\ncontent: {}\n",
		},
		{
			name: "YAML with a byte order mark, no version",
			in:   "\ufeffid: dash-1\ncontent: {}\n",
			want: "\ufeffversion: 4\nid: dash-1\ncontent: {}\n",
		},
		{
			name: "JSON with a byte order mark",
			in:   "\ufeff{\"id\": \"dash-1\", \"version\": 3, \"content\": {}}\n",
			want: "\ufeff{\"id\": \"dash-1\", \"version\": 4, \"content\": {}}\n",
		},
		{
			name: "YAML with CRLF line ends",
			in:   "id: dash-1\r\nversion: 3\r\ncontent: {}\r\n",
			want: "id: dash-1\r\nversion: 4\r\ncontent: {}\r\n",
		},
		{
			name:    "YAML flow mapping",
			in:      "{id: dash-1, version: 3, content: {}}\n",
			wantErr: "not in block style",
		},
		{
			name:    "YAML block scalar version",
			in:      "id: dash-1\nversion: |\n  3\ncontent: {}\n",
			wantErr: "can be rewritten in place",
		},
		{
			name:    "YAML list",
			in:      "- id: dash-1\n",
			wantErr: "not a YAML mapping",
		},
		{
			name: "JSON export: only the root version changes",
			in:   "{\n  \"id\": \"dash-1\",\n  \"version\": 3,\n  \"content\": {\"version\": 21, \"tiles\": {}}\n}\n",
			want: "{\n  \"id\": \"dash-1\",\n  \"version\": 4,\n  \"content\": {\"version\": 21, \"tiles\": {}}\n}\n",
		},
		{
			name: "JSON version after the content",
			in:   `{"id":"dash-1","content":{"version":21},"version":"3"}`,
			want: `{"id":"dash-1","content":{"version":21},"version":4}`,
		},
		{
			name: "JSON without a version: inserted first",
			in:   "{\n    \"id\": \"dash-1\",\n    \"content\": {}\n}\n",
			want: "{\n    \"version\": 4,\n    \"id\": \"dash-1\",\n    \"content\": {}\n}\n",
		},
		{
			name:    "malformed JSON",
			in:      `{"id": `,
			wantErr: "parse YAML",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := setRootVersion([]byte(tt.in), 4)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("setRootVersion() error = %v, want %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("setRootVersion() error = %v", err)
			}
			if string(got) != tt.want {
				t.Errorf("setRootVersion() =\n%q\nwant\n%q", got, tt.want)
			}
		})
	}
}

// TestApply_WriteVersion: after a successful write the file carries the new
// version, so the same file applies again; nothing is written to the file on
// a refusal or a dry run.
func TestApply_WriteVersion(t *testing.T) {
	const export = "id: dash-1\ntype: dashboard\nversion: 3\ncontent:\n  version: 21\n  tiles: {}\n"
	const stale = "id: dash-1\ntype: dashboard\nversion: 2\ncontent:\n  version: 21\n  tiles: {}\n"
	tests := []struct {
		name     string
		file     string
		opts     ApplyOptions
		wantFile string
		wantErr  bool
	}{
		{name: "update at the live version", file: export, opts: ApplyOptions{WriteVersion: true},
			wantFile: strings.Replace(export, "version: 3", "version: 4", 1)},
		// For now a stale file is written, with a warning, and so is its new version.
		{name: "stale", file: stale, opts: ApplyOptions{WriteVersion: true},
			wantFile: strings.Replace(stale, "version: 2", "version: 4", 1)},
		{name: "stale with --overwrite", file: stale, opts: ApplyOptions{WriteVersion: true, Overwrite: true},
			wantFile: strings.Replace(stale, "version: 2", "version: 4", 1)},
		{name: "dry run", file: export, opts: ApplyOptions{WriteVersion: true, DryRun: true}, wantFile: export},
		{name: "without the flag", file: export, wantFile: export},
		{name: "file without a version", file: "id: dash-1\ntype: dashboard\ncontent:\n  version: 21\n  tiles: {}\n", opts: ApplyOptions{WriteVersion: true},
			wantFile: "version: 4\nid: dash-1\ntype: dashboard\ncontent:\n  version: 21\n  tiles: {}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
			defer done()
			fs := vfs.NewMapFS(map[string][]byte{"dash.yaml": []byte(tt.file)})
			a = a.WithVFS(vfs.Env{FS: fs}).WithSourceFile("dash.yaml")

			_, err := a.Apply([]byte(tt.file), tt.opts)
			if (err != nil) != tt.wantErr {
				t.Fatalf("Apply() error = %v, wantErr %v", err, tt.wantErr)
			}
			if got := string(fs.Files()["dash.yaml"]); got != tt.wantFile {
				t.Errorf("file =\n%s\nwant\n%s", got, tt.wantFile)
			}
			if tt.wantErr && len(srv.sent("dash-1")) != 0 {
				t.Errorf("updates sent = %v, want none", srv.sent("dash-1"))
			}
		})
	}
}

// TestApply_WriteVersion_Refusals: --write-version is refused, before any
// request, where there is no single document version to write back.
func TestApply_WriteVersion_Refusals(t *testing.T) {
	tests := []struct {
		name    string
		source  string
		file    string
		opts    ApplyOptions
		wantErr string
	}{
		{name: "content-only dashboard", source: "dash.json", file: `{"id":"dash-1","version":21,"tiles":{}}`,
			wantErr: "--write-version needs a file that wraps the content under \"content\""},
		{name: "content-only dashboard, dry run", source: "dash.json", file: `{"id":"dash-1","version":21,"tiles":{}}`,
			opts:    ApplyOptions{DryRun: true},
			wantErr: "--write-version needs a file that wraps the content under \"content\""},
		{name: "custom document body with its own content and version", source: "cfg.json", file: `{"content":"hello","version":7}`,
			opts:    ApplyOptions{Type: "acme:config", OverrideID: "dash-1"},
			wantErr: "--write-version needs a file that wraps the content under \"content\""},
		{name: "array", source: "dashes.json", file: `[{"id":"dash-1","type":"dashboard","version":3,"content":{"tiles":{}}}]`,
			wantErr: "--write-version cannot be used with array input"},
		{name: "not a document", source: "wf.yaml", file: "title: wf\ntasks: {}\ntrigger: {}\n",
			wantErr: "--write-version applies to dashboards, notebooks and documents"},
		{name: "markdown body", source: "notes.md", file: "# Notes\n", opts: ApplyOptions{Type: "markdown", OverrideID: "dash-1"},
			wantErr: "--write-version needs a YAML or JSON file"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
			defer done()
			fs := vfs.NewMapFS(map[string][]byte{tt.source: []byte(tt.file)})
			a = a.WithVFS(vfs.Env{FS: fs}).WithSourceFile(tt.source)

			tt.opts.WriteVersion = true
			_, err := a.Apply([]byte(tt.file), tt.opts)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Apply() error = %v, want %q", err, tt.wantErr)
			}
			if sent := srv.sent("dash-1"); len(sent) != 0 {
				t.Errorf("updates sent = %v, want none", sent)
			}
			if got := string(fs.Files()[tt.source]); got != tt.file {
				t.Errorf("file changed to %q", got)
			}
		})
	}
}

// TestApply_WriteVersion_Markdown: a markdown export gets its version
// written back like any other document.
func TestApply_WriteVersion_Markdown(t *testing.T) {
	_, a, done := newVersionDocServer(t, 3, map[string]string{"md-1": "markdown"})
	defer done()
	const export = "id: md-1\ntype: markdown\nversion: 3\ncontent: |\n  # Notes\n"
	fs := vfs.NewMapFS(map[string][]byte{"doc.yaml": []byte(export)})
	a = a.WithVFS(vfs.Env{FS: fs}).WithSourceFile("doc.yaml")

	if _, err := a.Apply([]byte(export), ApplyOptions{WriteVersion: true}); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if got, want := string(fs.Files()["doc.yaml"]), strings.Replace(export, "version: 3", "version: 4", 1); got != want {
		t.Errorf("file =\n%s\nwant\n%s", got, want)
	}
}

// TestApply_WriteVersion_TwoRounds: with --write-version the same file can
// be applied again after the document moved to the version it wrote; without
// it the second round warns that it went over the first round's own write.
func TestApply_WriteVersion_TwoRounds(t *testing.T) {
	const export = "id: dash-1\ntype: dashboard\nversion: 3\ncontent:\n  version: 21\n  tiles: {}\n"
	for _, writeVersion := range []bool{true, false} {
		fs := vfs.NewMapFS(map[string][]byte{"dash.yaml": []byte(export)})
		opts := ApplyOptions{WriteVersion: writeVersion}
		var warning string
		for live := 3; live <= 4; live++ { // round 1 writes version 4
			_, a, done := newVersionDocServer(t, live, map[string]string{"dash-1": "dashboard"})
			results, err := a.WithVFS(vfs.Env{FS: fs}).WithSourceFile("dash.yaml").Apply(fs.Files()["dash.yaml"], opts)
			done()
			if err != nil {
				t.Fatalf("round %d (--write-version %v): %v", live-2, writeVersion, err)
			}
			warning = staleWarning(resultWarnings(t, results[0]))
			if live == 3 && warning != "" {
				t.Fatalf("round 1 (--write-version %v) warns: %s", writeVersion, warning)
			}
		}
		if writeVersion && warning != "" {
			t.Errorf("round 2 with --write-version warns: %s", warning)
		}
		if !writeVersion && warning == "" {
			t.Errorf("round 2 without --write-version: no warning, want one that it went over round 1's write")
		}
	}
}

// TestApply_WriteVersion_OtherDocument: the version is written back only into
// a file that names the document written, or names none. A file whose id is
// another document's keeps its version, with a warning: the new version is
// not its document's.
func TestApply_WriteVersion_OtherDocument(t *testing.T) {
	tests := []struct {
		name      string
		file      string
		wantFile  string
		wantWarns bool
	}{
		{name: "the file names another document",
			file:      "id: dash-other\ntype: dashboard\nversion: 3\ncontent:\n  tiles: {}\n",
			wantWarns: true},
		{name: "the file names the document written",
			file:     "id: dash-1\ntype: dashboard\nversion: 3\ncontent:\n  tiles: {}\n",
			wantFile: "id: dash-1\ntype: dashboard\nversion: 4\ncontent:\n  tiles: {}\n"},
		{name: "the file names no document",
			file:     "type: dashboard\nversion: 3\ncontent:\n  tiles: {}\n",
			wantFile: "type: dashboard\nversion: 4\ncontent:\n  tiles: {}\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, a, done := newVersionDocServer(t, 3, map[string]string{"dash-1": "dashboard"})
			defer done()
			fs := vfs.NewMapFS(map[string][]byte{"dash.yaml": []byte(tt.file)})
			a = a.WithVFS(vfs.Env{FS: fs}).WithSourceFile("dash.yaml")

			results, err := a.Apply([]byte(tt.file), ApplyOptions{WriteVersion: true, OverrideID: "dash-1"})
			if err != nil {
				t.Fatalf("Apply() error = %v", err)
			}
			want := tt.wantFile
			if want == "" {
				want = tt.file
			}
			if got := string(fs.Files()["dash.yaml"]); got != want {
				t.Errorf("file =\n%s\nwant\n%s", got, want)
			}
			res := results[0].(*DashboardApplyResult)
			warned := false
			for _, w := range res.Warnings {
				if strings.Contains(w, `the file's id "dash-other" names another document than the one written, "dash-1"`) {
					warned = true
				}
			}
			if warned != tt.wantWarns {
				t.Errorf("warnings = %v, want the mismatch named: %v", res.Warnings, tt.wantWarns)
			}
		})
	}
}

// TestWrapsContent: the check made before the hook agrees with what the
// payload extractor later reads as an envelope.
func TestWrapsContent(t *testing.T) {
	for _, file := range []string{
		`{"id":"d","type":"dashboard","version":3,"content":{"tiles":{}}}`,
		`{"type":"dashboard","content":{"tiles":{}}}`,
		`{"id":"d","version":21,"tiles":{}}`,
		`{"content":"hello","version":7}`,
		`{"id":"n","type":"acme:notes","owner":"o","isPrivate":false,"content":"hello","contentType":"text/plain"}`,
		`{"id":"n","type":"acme:any","owner":"o","isPrivate":false,"content":"hello","contentType":"text/plain"}`,
		`{"id":"n","type":"acme:list","owner":"o","isPrivate":false,"version":2,"content":[1,2]}`,
		`{"content":[1,2]}`,
		`{"tiles":{}}`,
	} {
		var doc map[string]interface{}
		if err := json.Unmarshal([]byte(file), &doc); err != nil {
			t.Fatal(err)
		}
		p, err := ExtractDocumentPayload([]byte(file), doc, "acme:any")
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if got := wrapsContent(doc, "acme:any"); got != p.Envelope {
			t.Errorf("%s: wrapsContent() = %v, the extractor's Envelope = %v", file, got, p.Envelope)
		}
	}
}
