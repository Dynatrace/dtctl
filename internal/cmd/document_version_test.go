package cmd

import (
	"bytes"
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
		if r.Method == http.MethodGet {
			// The live content, which a refused update diffs against.
			w.Header().Set("Content-Type", "multipart/form-data; boundary=b")
			fmt.Fprint(w, "--b\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"id":"dash-1","name":"Dash","type":"dashboard","version":3}`+
				"\r\n--b\r\nContent-Disposition: form-data; name=\"content\"\r\nContent-Type: application/json\r\n\r\n"+
				`{"version":21,"tiles":{"1":{}}}`+"\r\n--b--\r\n")
			return
		}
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
			if !strings.Contains(detail.Diff, "\n-  \"1\": {}\n") {
				t.Errorf("diff = %q, want the live tile the file would remove", detail.Diff)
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

// TestStaleDocument_ShowsDiff: a refused apply shows how the file's content
// differs from the live version's, under the error for a person and as the
// envelope's diff for an agent, and writes nothing.
func TestStaleDocument_ShowsDiff(t *testing.T) {
	file := filepath.Join(t.TempDir(), "dashboard.yaml")
	export := "id: dash-1\ntype: dashboard\nname: Dash\nversion: 2\ncontent:\n  version: 21\n  title: Mine\n"
	if err := os.WriteFile(file, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NO_COLOR", "1")
	// The file is YAML, so its content is shown in YAML.
	wantDiff := "--- live dashboard (version 3)\n+++ " + file + " (version 2)\n" +
		"@@ -1,2 +1,2 @@\n-title: Theirs\n+title: Mine\n version: 21\n"

	for _, mode := range []string{"--no-agent", "--agent"} {
		t.Run(mode, func(t *testing.T) {
			m := newMockEnvironmentAt(t, "readwrite-all")
			m.respond(http.MethodGet, "/platform/document/v1/documents/dash-1/metadata", mockResponse{
				status: http.StatusOK, contentType: "application/json",
				body: `{"id":"dash-1","name":"Dash","type":"dashboard","version":3,"owner":"owner-a",` +
					`"modificationInfo":{"lastModifiedBy":"user-b","lastModifiedTime":"2026-10-20T10:02:00Z"}}`,
			})
			m.respond(http.MethodGet, "/platform/document/v1/documents/dash-1", mockResponse{
				status: http.StatusOK, contentType: "multipart/form-data; boundary=b",
				body: "--b\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n" +
					`{"id":"dash-1","name":"Dash","type":"dashboard","version":3}` +
					"\r\n--b\r\nContent-Disposition: form-data; name=\"content\"\r\nContent-Type: application/json\r\n\r\n" +
					`{"version":21,"title":"Theirs"}` + "\r\n--b--\r\n",
			})
			m.respond(http.MethodGet, "/platform/metadata/v1/user", mockResponse{status: http.StatusUnauthorized})

			var stdout, stderr bytes.Buffer
			code := Run([]string{"apply", "-f", file, mode}, RunOptions{Stdout: &stdout, Stderr: &stderr})
			if code != 1 {
				t.Fatalf("exit code = %d, want 1\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
			}
			if m.called(http.MethodPatch, "/platform/document/v1/documents/dash-1") {
				t.Error("the refused update was sent")
			}

			if mode == "--no-agent" {
				// The error line, a blank line, then the diff.
				if !strings.Contains(stderr.String(), "would undo those changes") || !strings.Contains(stderr.String(), "\n\n"+wantDiff) {
					t.Errorf("stderr =\n%s\nwant the error, then\n%s", stderr.String(), wantDiff)
				}
				return
			}
			var envelope struct {
				Error struct {
					Code string `json:"code"`
					Diff string `json:"diff"`
				} `json:"error"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
				t.Fatalf("stdout is not an envelope: %v\n%s", err, stdout.String())
			}
			if envelope.Error.Code != "conflict" || envelope.Error.Diff != wantDiff {
				t.Errorf("error code = %q, diff =\n%s\nwant conflict and\n%s", envelope.Error.Code, envelope.Error.Diff, wantDiff)
			}
		})
	}
}

// TestStaleDocument_NamesModifier: a refused apply names who last modified the
// document when IAM can tell, and keeps the user id when it cannot.
func TestStaleDocument_NamesModifier(t *testing.T) {
	const modifier = "11111111-2222-4333-8444-555555555555"
	file := filepath.Join(t.TempDir(), "dashboard.yaml")
	export := "id: dash-1\ntype: dashboard\nname: Dash\nversion: 2\ncontent:\n  version: 21\n  title: Mine\n"
	if err := os.WriteFile(file, []byte(export), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NO_COLOR", "1")

	tests := []struct {
		name string
		iam  mockResponse
		want string
	}{
		{
			name: "found",
			iam: mockResponse{status: http.StatusOK, contentType: "application/json",
				body: `{"uid":"` + modifier + `","email":"jane@example.com","name":"Jane","surname":"Doe"}`},
			want: "last modified by Jane Doe (11111111) at 2026-10-20T10:02:00Z",
		},
		{
			name: "no IAM access",
			iam:  mockResponse{status: http.StatusForbidden, contentType: "application/json", body: `{"error":{"code":403,"message":"forbidden"}}`},
			want: "last modified by " + modifier + " at 2026-10-20T10:02:00Z",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newMockEnvironmentAt(t, "readwrite-all")
			m.respond(http.MethodGet, "/platform/document/v1/documents/dash-1/metadata", mockResponse{
				status: http.StatusOK, contentType: "application/json",
				body: `{"id":"dash-1","name":"Dash","type":"dashboard","version":3,"owner":"owner-a",` +
					`"modificationInfo":{"lastModifiedBy":"` + modifier + `","lastModifiedTime":"2026-10-20T10:02:00Z"}}`,
			})
			m.respond(http.MethodGet, "/platform/metadata/v1/user", mockResponse{status: http.StatusUnauthorized})
			// The test server's host is 127.0.0.1, so its environment id is "127".
			m.respond(http.MethodGet, "/platform/iam/v1/organizational-levels/environment/127/users/"+modifier, tt.iam)

			var stdout, stderr bytes.Buffer
			if code := Run([]string{"apply", "-f", file, "--no-agent"}, RunOptions{Stdout: &stdout, Stderr: &stderr}); code != 1 {
				t.Fatalf("exit code = %d, want 1\nstderr: %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr =\n%s\nwant it to contain %q", stderr.String(), tt.want)
			}
		})
	}
}
