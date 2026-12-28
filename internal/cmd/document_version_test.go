package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
			// The live content, which a stale update diffs against.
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

// TestApply_StaleDocumentExport covers a stale export end to end: written over
// the live version, as before, with a warning that shows what it replaced and
// that a future release will refuse it, and written without the warning with
// --overwrite.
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

			var err error
			stderr := captureDocStderr(t, func() {
				rootCmd.SetArgs(command)
				err = rootCmd.Execute()
			})
			if err != nil {
				t.Fatalf("the stale export: %v", err)
			}
			if got := patches(); len(got) != 1 || got[0] != "3" {
				t.Errorf("optimistic-locking-version sent = %v, want [3] (the live version)", got)
			}
			for _, want := range []string{
				`Warning: dashboard "dash-1" changed since the file's version 2`,
				"applying the file replaced those changes",
				"A future release of dtctl will refuse such an update as a conflict",
				"To replace the live version on purpose, pass --overwrite",
				"\n-  \"1\": {}\n", // the live tile the file removed
			} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr =\n%s\nwant it to contain %q", stderr, want)
				}
			}

			stderr = captureDocStderr(t, func() {
				rootCmd.SetArgs(append(command, "--overwrite"))
				err = rootCmd.Execute()
			})
			if err != nil {
				t.Fatalf("with --overwrite: %v", err)
			}
			if got := patches(); len(got) != 2 || got[1] != "3" {
				t.Errorf("with --overwrite, optimistic-locking-version sent = %v, want a second [3]", got)
			}
			if strings.Contains(stderr, "Warning:") {
				t.Errorf("with --overwrite, stderr = %q, want no warning", stderr)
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

// TestStaleDocument_ShowsDiff: an apply or update document over changes made
// since its file's version shows how the file's content differs from the live
// version's, what it replaced: under the warning for a person, and in the
// warning in the envelope's context.warnings for an agent.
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

	for _, tc := range []struct {
		command []string
		mode    string
	}{
		{[]string{"apply"}, "--no-agent"},
		{[]string{"apply"}, "--agent"},
		{[]string{"update", "document"}, "--no-agent"},
		{[]string{"update", "document"}, "--agent"},
	} {
		mode := tc.mode
		t.Run(strings.Join(tc.command, " ")+" "+mode, func(t *testing.T) {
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
			m.respond(http.MethodPatch, "/platform/document/v1/documents/dash-1", updatedDash)

			var stdout, stderr bytes.Buffer
			code := Run(append(tc.command, "-f", file, mode), RunOptions{Stdout: &stdout, Stderr: &stderr})
			if code != 0 {
				t.Fatalf("exit code = %d, want 0\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
			}
			if !m.called(http.MethodPatch, "/platform/document/v1/documents/dash-1") {
				t.Error("the update was not sent")
			}

			// The warning line, a blank line, then the diff.
			if !strings.Contains(stderr.String(), "Warning: dashboard \"dash-1\" changed since the file's version 2") || !strings.Contains(stderr.String(), "\n\n"+wantDiff) {
				t.Errorf("stderr =\n%s\nwant the warning, then\n%s", stderr.String(), wantDiff)
			}
			if mode == "--no-agent" {
				return
			}
			var envelope struct {
				OK      bool `json:"ok"`
				Context struct {
					Warnings []string `json:"warnings"`
				} `json:"context"`
			}
			if err := json.Unmarshal(stdout.Bytes(), &envelope); err != nil {
				t.Fatalf("stdout is not an envelope: %v\n%s", err, stdout.String())
			}
			if !envelope.OK || !slices.ContainsFunc(envelope.Context.Warnings, func(w string) bool {
				return strings.Contains(w, "A future release of dtctl will refuse such an update") && strings.HasSuffix(w, "\n\n"+wantDiff)
			}) {
				t.Errorf("ok = %v, warnings = %q; want the warning with\n%s", envelope.OK, envelope.Context.Warnings, wantDiff)
			}
		})
	}
}

// TestStaleDocument_NamesModifier: the warning of an apply over changes made
// since names who last modified the document when IAM can tell, and keeps
// the user id when it cannot.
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
			m.respond(http.MethodPatch, "/platform/document/v1/documents/dash-1", updatedDash)

			var stdout, stderr bytes.Buffer
			if code := Run([]string{"apply", "-f", file, "--no-agent"}, RunOptions{Stdout: &stdout, Stderr: &stderr}); code != 0 {
				t.Fatalf("exit code = %d, want 0\nstderr: %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.want) {
				t.Errorf("stderr =\n%s\nwant it to contain %q", stderr.String(), tt.want)
			}
		})
	}
}

// updatedDash answers the update of dash-1: it is at version 4 now.
var updatedDash = mockResponse{status: http.StatusOK, contentType: "application/json",
	body: `{"id":"dash-1","name":"Dash","type":"dashboard","version":4}`}
