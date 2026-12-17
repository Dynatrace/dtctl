package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Dynatrace/dtctl/pkg/config"
)

// editDocServer serves document doc-1 of docType at version read until the
// marker file exists, the editor's sign that someone changed it while it was
// open, and at version after from then on. An update is accepted only at the
// version the server is at then, unless race, when it is refused as a change
// that landed after the check. It records the optimistic-locking-version of
// every update.
type editDocServer struct {
	*httptest.Server
	mu      sync.Mutex
	patches []string
}

func newEditDocServer(t *testing.T, docType string, read, after int, marker string, race bool) *editDocServer {
	t.Helper()
	s := &editDocServer{}
	live := func() int {
		if _, err := os.Stat(marker); err == nil {
			return after
		}
		return read
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents/doc-1/metadata", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "doc-1", "name": "Doc", "type": docType, "version": live(), "owner": "owner-a",
			"modificationInfo": map[string]interface{}{"lastModifiedBy": "user-b", "lastModifiedTime": "2026-10-20T10:02:00Z"},
		})
	})
	mux.HandleFunc("/platform/document/v1/documents/doc-1", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			const boundary = "resp-boundary"
			w.Header().Set("Content-Type", "multipart/form-data; boundary="+boundary)
			fmt.Fprintf(w, "--%s\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"id":"doc-1","name":"Doc","type":%q,"version":%d}`+
				"\r\n--%s\r\nContent-Disposition: form-data; name=\"content\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"version":21,"title":"Old"}`+
				"\r\n--%s--\r\n", boundary, docType, live(), boundary, boundary)
			return
		}
		lock := r.URL.Query().Get("optimistic-locking-version")
		s.mu.Lock()
		s.patches = append(s.patches, lock)
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if race || lock != fmt.Sprint(live()) {
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"error":{"code":409,"message":"Document version mismatch"}}`)
			return
		}
		json.NewEncoder(w).Encode(map[string]interface{}{"id": "doc-1", "name": "Doc", "type": docType, "version": live() + 1})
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

// fakeEditor sets $EDITOR to a script that changes the title, and, if
// changeLive, also creates marker: someone changed the document meanwhile.
func fakeEditor(t *testing.T, marker string, changeLive bool) {
	t.Helper()
	script := "#!/bin/sh\nsed -i 's/Old/New/' \"$1\"\n"
	if changeLive {
		script += fmt.Sprintf("touch %q\n", marker)
	}
	path := filepath.Join(t.TempDir(), "editor.sh")
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("EDITOR", path)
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
// editor opened when nothing changed meanwhile, refused as a conflict that
// keeps the edit when something did, and over the live version with
// --overwrite.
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
				wantErr    bool
			}{
				{name: "unchanged while open", wantLocks: []string{"3"}},
				{name: "changed while open", changeLive: true, wantLocks: nil, wantErr: true},
				{name: "changed while open, --overwrite", changeLive: true, overwrite: true, wantLocks: []string{"4"}},
				{name: "changed after the check", race: true, wantLocks: []string{"3"}, wantErr: true},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					tmp := t.TempDir()
					t.Setenv("TMPDIR", tmp)
					marker := filepath.Join(t.TempDir(), "changed")
					srv := newEditDocServer(t, resource.docType, 3, 4, marker, tt.race)
					setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
					gFlags.plainMode = true
					fakeEditor(t, marker, tt.changeLive)

					args := []string{"edit", resource.name, "doc-1"}
					if tt.overwrite {
						args = append(args, "--overwrite")
					}
					rootCmd.SetArgs(args)
					err := rootCmd.Execute()

					if got := srv.updates(); strings.Join(got, ",") != strings.Join(tt.wantLocks, ",") {
						t.Errorf("optimistic-locking-version sent = %v, want %v", got, tt.wantLocks)
					}
					kept := editTempFiles(t, tmp, resource.name)
					if !tt.wantErr {
						if err != nil {
							t.Fatalf("edit: %v", err)
						}
						if len(kept) != 0 {
							t.Errorf("temp files left = %v, want none", kept)
						}
						return
					}

					if err == nil {
						t.Fatal("expected the edit to be refused")
					}
					detail := errorToDetail(context.Background(), err)
					if detail.Code != "conflict" || detail.StatusCode != http.StatusConflict {
						t.Errorf("error code = %q, status = %d; want conflict, 409", detail.Code, detail.StatusCode)
					}
					if code := exitCodeForError(err); code != 1 {
						t.Errorf("exit code = %d, want 1", code)
					}
					if len(kept) != 1 {
						t.Fatalf("temp files left = %v, want the edit kept", kept)
					}
					if !strings.Contains(err.Error(), "it is kept in "+kept[0]) {
						t.Errorf("error = %q, want the kept file's path", err)
					}
					data, readErr := os.ReadFile(kept[0])
					if readErr != nil || !strings.Contains(string(data), "New") {
						t.Errorf("kept file = %q (%v), want the edit", data, readErr)
					}
					if tt.race {
						return
					}

					var conflict *EditConflictError
					if !errors.As(err, &conflict) {
						t.Fatalf("error %T is not an EditConflictError", err)
					}
					want := fmt.Sprintf("%s \"doc-1\" changed while it was open in the editor (you opened version 3, it is at version 4 now, last modified by user-b at 2026-10-20T10:02:00Z)", resource.name)
					if !strings.Contains(detail.Message, want) {
						t.Errorf("message = %q, want it to contain %q", detail.Message, want)
					}
					if len(detail.Suggestions) != 2 || !strings.Contains(detail.Suggestions[0], "dtctl edit "+resource.name+" doc-1") {
						t.Errorf("suggestions = %v, want the edit conflict's own advice", detail.Suggestions)
					}

					// The suggested update saves the kept edit over the live version.
					update := fmt.Sprintf("update document -f %s --type %s --id doc-1", kept[0], resource.docType)
					if !strings.Contains(detail.Suggestions[1], "'dtctl "+update+"'") {
						t.Fatalf("suggestion = %q, want %q", detail.Suggestions[1], update)
					}
					rootCmd.SetArgs(strings.Fields(update))
					if err := rootCmd.Execute(); err != nil {
						t.Fatalf("%s: %v", update, err)
					}
					if got := srv.updates(); len(got) != 1 || got[0] != "4" {
						t.Errorf("suggested update sent optimistic-locking-version %v, want [4]", got)
					}
				})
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
