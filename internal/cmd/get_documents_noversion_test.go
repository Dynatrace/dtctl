package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestGetDocument_NoVersion: --no-version exports a dashboard, notebook or
// document without its root version, for a file that applies over whatever
// version the document is at; the content's own version stays. Without the
// flag the export keeps it.
func TestGetDocument_NoVersion(t *testing.T) {
	for _, resource := range []string{"dashboard", "notebook", "document"} {
		for _, format := range []string{"json", "yaml"} {
			for _, noVersion := range []bool{true, false} {
				name := resource + "/" + format
				if noVersion {
					name += "/--no-version"
				}
				t.Run(name, func(t *testing.T) {
					m := newMockEnvironmentAt(t, "readonly")
					m.respond(http.MethodGet, "/platform/document/v1/documents/doc-1", mockResponse{
						status: http.StatusOK, contentType: "multipart/form-data; boundary=b",
						body: "--b\r\nContent-Disposition: form-data; name=\"metadata\"\r\nContent-Type: application/json\r\n\r\n" +
							`{"id":"doc-1","name":"Doc","type":"` + resource + `","version":7,"owner":"owner-a"}` +
							"\r\n--b\r\nContent-Disposition: form-data; name=\"content\"\r\nContent-Type: application/json\r\n\r\n" +
							`{"version":21,"tiles":{}}` + "\r\n--b--\r\n",
					})
					argv := []string{"get", resource, "doc-1", "-o", format, "--no-agent"}
					if noVersion {
						argv = append(argv, "--no-version")
					}
					var stdout, stderr bytes.Buffer
					if code := Run(argv, RunOptions{Stdout: &stdout, Stderr: &stderr}); code != 0 {
						t.Fatalf("exit code = %d\nstderr: %s", code, stderr.String())
					}

					var out map[string]interface{}
					var err error
					if format == "json" {
						err = json.Unmarshal(stdout.Bytes(), &out)
					} else {
						err = yaml.Unmarshal(stdout.Bytes(), &out)
					}
					if err != nil {
						t.Fatalf("output does not parse: %v\n%s", err, stdout.String())
					}
					if _, has := out["version"]; has == noVersion {
						t.Errorf("root version present = %v, want %v:\n%s", has, !noVersion, stdout.String())
					}
					content, _ := out["content"].(map[string]interface{})
					if fmt.Sprint(content["version"]) != "21" {
						t.Errorf("content = %v, want its own version kept", out["content"])
					}
					if out["id"] != "doc-1" || out["name"] != "Doc" {
						t.Errorf("id, name = %v, %v", out["id"], out["name"])
					}
				})
			}
		}
	}
}

// TestGetDocument_NoVersionNeedsID: --no-version shapes one document's
// export, so a list refuses it as a usage error.
func TestGetDocument_NoVersionNeedsID(t *testing.T) {
	for _, resource := range []string{"dashboards", "notebooks", "documents"} {
		t.Run(resource, func(t *testing.T) {
			m := newMockEnvironmentAt(t, "readonly")
			var stdout, stderr bytes.Buffer
			code := Run([]string{"get", resource, "--no-version", "--no-agent"}, RunOptions{Stdout: &stdout, Stderr: &stderr})
			if code != 2 || !strings.Contains(stderr.String(), "--no-version shapes the export of one document: give its id") {
				t.Errorf("exit code = %d, stderr = %q; want 2 and the reason", code, stderr.String())
			}
			if n := m.requestCount(); n != 0 {
				t.Errorf("%d requests sent, want none", n)
			}
		})
	}
}
