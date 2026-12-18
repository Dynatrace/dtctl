package cmd

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Dynatrace/dtctl/internal/config"
)

// TestOverwriteFlagRegistered: every command that updates a document from a
// file offers --overwrite, off by default.
func TestOverwriteFlagRegistered(t *testing.T) {
	for _, args := range [][]string{
		{"apply"}, {"apply", "dashboard"}, {"apply", "notebook"}, {"apply", "document"}, {"update", "document"},
	} {
		c, _, err := rootCmd.Find(args)
		if err != nil {
			t.Fatalf("find %v: %v", args, err)
		}
		f := c.Flags().Lookup("overwrite")
		if f == nil {
			t.Errorf("%s has no --overwrite flag", strings.Join(args, " "))
			continue
		}
		if f.Value.Type() != "bool" || f.DefValue != "false" {
			t.Errorf("%s --overwrite: type %s, default %s; want bool, false", strings.Join(args, " "), f.Value.Type(), f.DefValue)
		}
	}
}

// staleDocServer serves dashboard dash-1 at version 3 and records the
// optimistic-locking-version of every update.
func staleDocServer(t *testing.T) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var patches []string
	mux := http.NewServeMux()
	mux.HandleFunc("/platform/document/v1/documents/dash-1/metadata", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{
			"id": "dash-1", "name": "Dash", "type": "dashboard", "version": 3, "owner": "owner-a",
			"modificationInfo": map[string]interface{}{"lastModifiedBy": "user-b", "lastModifiedTime": "2026-10-20T10:02:00Z"},
		})
	})
	mux.HandleFunc("/platform/document/v1/documents/dash-1", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		patches = append(patches, r.URL.Query().Get("optimistic-locking-version"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]interface{}{"id": "dash-1", "name": "Dash", "type": "dashboard", "version": 4})
	})
	mux.HandleFunc("/platform/metadata/v1/user", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), patches...)
	}
}

// TestApply_StaleDocumentExport covers a stale export end to end: refused as a
// 409 conflict with advice of its own and exit code 1, and written over the
// live version with --overwrite.
func TestApply_StaleDocumentExport(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dashboard.yaml")
	export := "id: dash-1\ntype: dashboard\nname: Dash\nversion: 2\ncontent:\n  version: 21\n  tiles: {}\n"
	if err := os.WriteFile(file, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, command := range [][]string{{"apply", "-f", file}, {"update", "document", "-f", file}} {
		name := strings.Join(command[:len(command)-2], " ")
		t.Run(name, func(t *testing.T) {
			srv, patches := staleDocServer(t)
			setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
			gFlags.plainMode = true

			rootCmd.SetArgs(command)
			err := rootCmd.Execute()
			if err == nil {
				t.Fatal("expected the stale export to be refused")
			}
			if got := patches(); len(got) != 0 {
				t.Errorf("updates sent = %v, want none", got)
			}
			detail := errorToDetail(context.Background(), err)
			if detail.Code != "conflict" || detail.StatusCode != http.StatusConflict {
				t.Errorf("error code = %q, status = %d; want conflict, 409", detail.Code, detail.StatusCode)
			}
			if len(detail.Suggestions) != 2 || !strings.Contains(detail.Suggestions[1], "--overwrite") {
				t.Errorf("suggestions = %v, want the stale document's own advice", detail.Suggestions)
			}
			if !strings.Contains(detail.Message, "changed since the file's version 2") {
				t.Errorf("message = %q", detail.Message)
			}
			if code := exitCodeForError(err); code != 1 {
				t.Errorf("exit code = %d, want 1", code)
			}

			rootCmd.SetArgs(append(command, "--overwrite"))
			if err := rootCmd.Execute(); err != nil {
				t.Fatalf("with --overwrite: %v", err)
			}
			if got := patches(); len(got) != 1 || got[0] != "3" {
				t.Errorf("with --overwrite, optimistic-locking-version sent = %v, want [3]", got)
			}
		})
	}
}

// TestWriteVersionFlag: every command that updates a document from a file
// offers --write-version, declared as writing to --file, and refuses it with
// stdin, which has no file to write back to.
func TestWriteVersionFlag(t *testing.T) {
	for _, args := range [][]string{
		{"apply"}, {"apply", "dashboard"}, {"apply", "notebook"}, {"apply", "document"}, {"update", "document"},
	} {
		c, _, err := rootCmd.Find(args)
		if err != nil {
			t.Fatalf("find %v: %v", args, err)
		}
		f := c.Flags().Lookup("write-version")
		if f == nil {
			t.Errorf("%s has no --write-version flag", strings.Join(args, " "))
			continue
		}
		if f.DefValue != "false" {
			t.Errorf("%s --write-version defaults to %s, want false", strings.Join(args, " "), f.DefValue)
		}
		if got := f.Annotations[annotationWritesTo]; len(got) != 1 || got[0] != "file" {
			t.Errorf("%s --write-version writes-to = %v, want [file]", strings.Join(args, " "), got)
		}
	}

	srv, patches := staleDocServer(t)
	setupDocumentCmdTest(t, srv.URL, config.SafetyLevelReadWriteAll)
	gFlags.plainMode = true
	for _, command := range [][]string{{"apply", "-f", "-", "--write-version"}, {"update", "document", "-f", "-", "--write-version"}} {
		rootCmd.SetArgs(command)
		err := rootCmd.Execute()
		if err == nil || !strings.Contains(err.Error(), "--write-version cannot be used with -f - (stdin)") {
			t.Errorf("%v: error = %v, want the stdin refusal", command, err)
		}
	}
	if got := patches(); len(got) != 0 {
		t.Errorf("updates sent = %v, want none", got)
	}
}
