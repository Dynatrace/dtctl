package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/resources/document"
)

// editServer describes the document doc-1 an edit test serves.
type editServer struct {
	docType string
	// read is the version until the marker file exists, the editor's sign
	// that someone changed the document while it was open; after is the
	// version from then on.
	read, after int
	marker      string
	// race refuses every update as a change that landed after the check.
	race bool
	// reject refuses every update as content the API does not accept.
	reject bool
	// noVersion serves the content without its version.
	noVersion bool
	// modifiedBy is the user id the live version was last modified by;
	// "user-b", not a user id, when empty. IAM knows only editModifier.
	modifiedBy string
}

// editModifier is the one user the edit server's IAM knows: Jane Doe.
const editModifier = "11111111-2222-4333-8444-555555555555"

// editDocServer serves an editServer. An update is accepted only at the
// version the document is at then, and the optimistic-locking-version of
// every update is recorded.
type editDocServer struct {
	*httptest.Server
	mu      sync.Mutex
	patches []string
}

func newEditDocServer(t *testing.T, cfg editServer) *editDocServer {
	t.Helper()
	s := &editDocServer{}
	live := func() int {
		if _, err := os.Stat(cfg.marker); err == nil {
			return cfg.after
		}
		return cfg.read
	}
	modifiedBy := cfg.modifiedBy
	if modifiedBy == "" {
		modifiedBy = "user-b"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents/doc-1/metadata", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "doc-1", "name": "Doc", "type": cfg.docType, "version": live(), "owner": "owner-a",
			"modificationInfo": map[string]interface{}{"lastModifiedBy": modifiedBy, "lastModifiedTime": "2026-10-20T10:02:00Z"},
		})
	})
	// The server's host is 127.0.0.1, so its environment id is "127".
	mux.HandleFunc("/platform/iam/v1/organizational-levels/environment/127/users/"+editModifier, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"uid":"`+editModifier+`","email":"jane@example.com","name":"Jane","surname":"Doe"}`)
	})
	mux.HandleFunc("/platform/document/v1/documents/doc-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			metadata := map[string]interface{}{"id": "doc-1", "name": "Doc", "type": cfg.docType, "version": live()}
			if cfg.noVersion {
				delete(metadata, "version")
			}
			meta, _ := json.Marshal(metadata)
			const boundary = "resp-boundary"
			w.Header().Set("Content-Type", "multipart/form-data; boundary="+boundary)
			fmt.Fprintf(w, "--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n%s"+
				"\r\n--%s\r\nContent-Disposition: form-data; name=\"content\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"version":21,"title":"Old"}`+
				"\r\n--%s--\r\n", boundary, meta, boundary, boundary)
			return
		}
		lock := r.URL.Query().Get("optimistic-locking-version")
		s.mu.Lock()
		s.patches = append(s.patches, lock)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if cfg.reject {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprint(w, `{"error":{"code":400,"message":"Invalid dashboard content"}}`)
			return
		}
		if cfg.race || lock != fmt.Sprint(live()) {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":{"code":409,"message":"Document version mismatch"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"id": "doc-1", "name": "Doc", "type": cfg.docType, "version": live() + 1})
	})
	mux.HandleFunc("/platform/metadata/v1/user", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func (s *editDocServer) updates() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.patches...)
}

// fakeEditorEnv makes the test binary run as the editor (see TestMain). Its
// value is the marker file to create, or "-" for none.
const fakeEditorEnv = "CMD_TEST_FAKE_EDITOR"

// fakeEditorBreakEnv makes the fake editor save text that is neither YAML nor
// JSON instead of changing the title.
const fakeEditorBreakEnv = "CMD_TEST_FAKE_EDITOR_BREAK"

// runFakeEditor is the editor fakeEditor launches: it changes the title in
// path, and creates the marker file named by fakeEditorEnv, if any. It is Go,
// not a shell script, so that it runs on every platform the tests run on.
func runFakeEditor(path string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	edited := strings.ReplaceAll(string(data), "Old", "New")
	if os.Getenv(fakeEditorBreakEnv) == "1" {
		edited = "title: [New\n"
	}
	if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if marker := os.Getenv(fakeEditorEnv); marker != "-" {
		if err := os.WriteFile(marker, nil, 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	return 0
}

// fakeEditor sets $EDITOR to the test binary, which then changes the title,
// and, if changeLive, also creates marker: someone changed the document while
// it was open.
func fakeEditor(t *testing.T, marker string, changeLive bool) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if strings.ContainsAny(exe, " \t") {
		t.Skipf("the test binary's path %q has a space, and $EDITOR is split on spaces", exe)
	}
	t.Setenv("EDITOR", exe)
	if !changeLive {
		marker = "-"
	}
	t.Setenv(fakeEditorEnv, marker)
}

// useTempDir points the temp directory at dir, on every platform.
func useTempDir(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, dir)
	}
}

// editTempFiles lists the temp files an edit of resource left in dir.
func editTempFiles(t *testing.T, dir, resource string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "dtctl-"+resource+"-*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// TestEdit_VersionLock covers edit's save end to end: over the version the
// editor opened when nothing changed meanwhile; over the live version, as
// before, with a warning that shows what it replaced and that a future release
// will refuse it, when something did; without the warning with --overwrite;
// and kept in its temp file when the save itself fails.
func TestEdit_VersionLock(t *testing.T) {
	for _, resource := range []struct{ name, docType string }{
		{"dashboard", "dashboard"}, {"notebook", "notebook"}, {"document", "acme:config"},
	} {
		t.Run(resource.name, func(t *testing.T) {
			tests := []struct {
				name       string
				changeLive bool
				overwrite  bool
				race       bool
				wantLocks  []string
				wantWarn   bool
				wantErr    bool
				json       bool // edit with --format=json
			}{
				{name: "unchanged while open", wantLocks: []string{"3"}},
				{name: "changed while open", changeLive: true, wantLocks: []string{"4"}, wantWarn: true},
				{name: "changed while open, edited as JSON", changeLive: true, wantLocks: []string{"4"}, wantWarn: true, json: true},
				{name: "changed while open, --overwrite", changeLive: true, overwrite: true, wantLocks: []string{"4"}},
				{name: "changed after the check", race: true, wantLocks: []string{"3"}, wantErr: true},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					tmp := t.TempDir()
					useTempDir(t, tmp)
					marker := filepath.Join(t.TempDir(), "changed")
					srv := newEditDocServer(t, editServer{docType: resource.docType, read: 3, after: 4, marker: marker, race: tt.race})
					setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
					gFlags.plainMode = true
					fakeEditor(t, marker, tt.changeLive)

					args := []string{"edit", resource.name, "doc-1"}
					if tt.overwrite {
						args = append(args, "--overwrite")
					}
					if tt.json {
						args = append(args, "--format=json")
					}
					var err error
					stderr := captureDocStderr(t, func() {
						rootCmd.SetArgs(args)
						err = rootCmd.Execute()
					})

					if got := srv.updates(); strings.Join(got, ",") != strings.Join(tt.wantLocks, ",") {
						t.Errorf("optimistic-locking-version sent = %v, want %v", got, tt.wantLocks)
					}
					kept := editTempFiles(t, tmp, resource.name)
					if tt.wantErr {
						// A change that landed after the check: the API refuses
						// the save, and the edit stays in its temp file.
						if err == nil {
							t.Fatal("expected the save to fail")
						}
						if code := exitCodeForError(err); code != 1 {
							t.Errorf("exit code = %d, want 1", code)
						}
						if len(kept) != 1 || !strings.Contains(err.Error(), "it is kept in "+kept[0]) {
							t.Fatalf("temp files left = %v, error = %q; want the edit kept", kept, err)
						}
						if data, _ := os.ReadFile(kept[0]); !strings.Contains(string(data), "New") {
							t.Errorf("kept file = %q, want the edit", data)
						}
						return
					}
					if err != nil {
						t.Fatalf("edit: %v", err)
					}
					if len(kept) != 0 {
						t.Errorf("temp files left = %v, want none", kept)
					}
					if !tt.wantWarn {
						if strings.Contains(stderr, "Warning:") {
							t.Errorf("stderr = %q, want no warning", stderr)
						}
						return
					}

					want := fmt.Sprintf("Warning: %s \"doc-1\" changed while it was open in the editor (you opened version 3, it is at version 4 now, "+
						"last modified by user-b at 2026-10-20T10:02:00Z): saving the edit replaced that change. "+
						"A future release of dtctl will refuse such a save as a conflict", resource.name)
					if !strings.Contains(stderr, want) || !strings.Contains(stderr, "To save over such a change on purpose, pass --overwrite") {
						t.Errorf("stderr =\n%s\nwant it to contain\n%s", stderr, want)
					}
					// Under the warning, the diff, in the format of the edit.
					wantDiff := fmt.Sprintf("--- live %s (version 4)\n+++ your edit\n@@ -1,2 +1,2 @@\n-title: Old\n+title: New\n version: 21\n", resource.name)
					if tt.json {
						wantDiff = fmt.Sprintf("--- live %s (version 4)\n+++ your edit\n@@ -1,4 +1,4 @@\n {\n-  \"title\": \"Old\",\n+  \"title\": \"New\",\n   \"version\": 21\n }\n", resource.name)
					}
					if !strings.Contains(stderr, "\n\n"+wantDiff) {
						t.Errorf("stderr =\n%s\nwant the diff\n%s", stderr, wantDiff)
					}
				})
			}
		})
	}
}

// TestEdit_NoReadVersion: content served without its version cannot lock the
// edit, so the edit warns that a change made while it is open would be saved
// over, and goes ahead over the live version, as before; --overwrite edits it
// without the warning.
func TestEdit_NoReadVersion(t *testing.T) {
	for _, overwrite := range []bool{false, true} {
		t.Run(fmt.Sprintf("overwrite=%v", overwrite), func(t *testing.T) {
			tmp := t.TempDir()
			useTempDir(t, tmp)
			marker := filepath.Join(t.TempDir(), "changed")
			srv := newEditDocServer(t, editServer{docType: "dashboard", read: 3, after: 4, marker: marker, noVersion: true})
			setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
			gFlags.plainMode = true
			fakeEditor(t, marker, false)

			args := []string{"edit", "dashboard", "doc-1"}
			if overwrite {
				args = append(args, "--overwrite")
			}
			var err error
			stderr := captureDocStderr(t, func() {
				rootCmd.SetArgs(args)
				err = rootCmd.Execute()
			})
			if err != nil {
				t.Fatalf("edit: %v", err)
			}
			if got := srv.updates(); len(got) != 1 || got[0] != "3" {
				t.Errorf("optimistic-locking-version sent = %v, want [3] (the live version)", got)
			}
			warned := strings.Contains(stderr, `Warning: the content of "doc-1" came without its version`) &&
				strings.Contains(stderr, "A future release of dtctl will refuse to edit it without --overwrite")
			if warned == overwrite {
				t.Errorf("stderr = %q; want the warning only without --overwrite", stderr)
			}
		})
	}
}

// TestEditOverwriteFlag: every edit command offers --overwrite, off by default.
func TestEditOverwriteFlag(t *testing.T) {
	for _, resource := range []string{"dashboard", "notebook", "document"} {
		c, _, err := rootCmd.Find([]string{"edit", resource})
		if err != nil {
			t.Fatalf("find edit %s: %v", resource, err)
		}
		f := c.Flags().Lookup("overwrite")
		if f == nil || f.Value.Type() != "bool" || f.DefValue != "false" {
			t.Errorf("edit %s --overwrite = %+v, want a bool flag, off by default", resource, f)
		}
	}
}

// TestEdit_KeptOnFailedSave: an edit that cannot be saved for any reason, not
// only a conflict, stays in its temp file, and the error says where.
func TestEdit_KeptOnFailedSave(t *testing.T) {
	tests := []struct {
		name    string
		reject  bool
		broken  bool
		wantErr string
	}{
		{name: "content the API refuses", reject: true, wantErr: "Invalid dashboard content"},
		{name: "edited into neither YAML nor JSON", broken: true, wantErr: "invalid format"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tmp := t.TempDir()
			useTempDir(t, tmp)
			marker := filepath.Join(t.TempDir(), "changed")
			srv := newEditDocServer(t, editServer{docType: "dashboard", read: 3, after: 3, marker: marker, reject: tt.reject})
			setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
			gFlags.plainMode = true
			fakeEditor(t, marker, false)
			if tt.broken {
				t.Setenv(fakeEditorBreakEnv, "1")
			}

			rootCmd.SetArgs([]string{"edit", "dashboard", "doc-1"})
			err := rootCmd.Execute()
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("edit: error = %v, want %q", err, tt.wantErr)
			}
			kept := editTempFiles(t, tmp, "dashboard")
			if len(kept) != 1 {
				t.Fatalf("temp files left = %v, want the edit kept", kept)
			}
			if !strings.Contains(err.Error(), "The edit was not saved: it is kept in "+kept[0]) {
				t.Errorf("error = %q, want the kept file's path", err)
			}
			if data, _ := os.ReadFile(kept[0]); !strings.Contains(string(data), "New") {
				t.Errorf("kept file = %q, want the edit", data)
			}
		})
	}
}

// TestEdit_ConflictNamesModifier: the warning of an edit saved over a change
// made while it was open names who changed the document when IAM can tell,
// and keeps the user id when it cannot.
func TestEdit_ConflictNamesModifier(t *testing.T) {
	const unknown = "99999999-2222-4333-8444-555555555555"
	for _, tt := range []struct{ name, modifiedBy, want string }{
		{"found", editModifier, "last modified by Jane Doe (11111111) at 2026-10-20T10:02:00Z"},
		{"not found", unknown, "last modified by " + unknown + " at 2026-10-20T10:02:00Z"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useTempDir(t, t.TempDir())
			marker := filepath.Join(t.TempDir(), "changed")
			srv := newEditDocServer(t, editServer{docType: "dashboard", read: 3, after: 4, marker: marker, modifiedBy: tt.modifiedBy})
			setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
			gFlags.plainMode = true
			fakeEditor(t, marker, true)

			var err error
			stderr := captureDocStderr(t, func() {
				rootCmd.SetArgs([]string{"edit", "dashboard", "doc-1"})
				err = rootCmd.Execute()
			})
			if err != nil {
				t.Fatalf("edit: %v", err)
			}
			if !strings.Contains(stderr, "Warning: ") || !strings.Contains(stderr, tt.want) {
				t.Errorf("stderr = %q, want the warning to contain %q", stderr, tt.want)
			}
		})
	}
}

// TestEditConflictError pins the refusal a future release will make in place
// of the edit's warning: a 409 conflict that says where the edit is kept, and
// advice that leads back to a fresh edit, never to apply or update.
func TestEditConflictError(t *testing.T) {
	live := &document.DocumentMetadata{Version: 4}
	live.ModificationInfo.LastModifiedBy = "user-b"
	live.ModificationInfo.LastModifiedTime = time.Date(2026, 10, 20, 10, 2, 0, 0, time.UTC)
	const kept = "/tmp/dtctl-dashboard-123.yaml"
	var err error = editConflict("dashboard", "dashboard", "doc-1", 3, live, kept, nil)

	want := `dashboard "doc-1" changed while it was open in the editor (you opened version 3, it is at version 4 now, ` +
		"last modified by user-b at 2026-10-20T10:02:00Z): saving the edit would undo that change. The edit was not saved: it is kept in " + kept
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error = %q, want it to contain %q", err, want)
	}
	detail := errorToDetail(context.Background(), err)
	if detail.Code != "conflict" || detail.StatusCode != http.StatusConflict {
		t.Errorf("error code = %q, status = %d; want conflict, 409", detail.Code, detail.StatusCode)
	}
	if code := exitCodeForError(err); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if len(detail.Suggestions) != 2 || !strings.Contains(detail.Suggestions[0], "'dtctl edit dashboard doc-1' again") {
		t.Errorf("suggestions = %v, want the edit conflict's own advice", detail.Suggestions)
	}
	// The kept file is content, which apply or update could misread as an
	// envelope.
	for _, s := range append(detail.Suggestions, detail.Message) {
		if strings.Contains(s, "update document") || strings.Contains(s, "apply") {
			t.Errorf("advice %q sends the kept content through update or apply", s)
		}
	}
	// The warning a save over the change makes today starts the same way.
	if w := err.(*EditConflictError).Warning(); !strings.HasPrefix(w, strings.SplitN(want, ":", 2)[0]) {
		t.Errorf("Warning() = %q", w)
	}
}
