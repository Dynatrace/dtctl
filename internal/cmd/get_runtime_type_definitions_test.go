package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/internal/cmd/testutil"
)

// A negative major version is a usage error (exit 2, validation_error), like
// a blank --package-name, which the flag itself refuses at parse time.
func TestGetRuntimeTypeDefinitions_InvalidInput(t *testing.T) {
	c := newGetRuntimeTypeDefinitionsCmd()
	c.SetArgs([]string{"--package-name", "@x/y", "--major-version", "-1"})
	c.SilenceUsage, c.SilenceErrors = true, true
	err := c.Execute()
	var invalid *invalidInputError
	if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "--major-version must be a non-negative integer") {
		t.Errorf("want an invalidInputError for --major-version, got %v", err)
	}
}

func runRuntimeTypeDefinitions(t *testing.T, format string, agent bool) string {
	t.Helper()
	return runRuntimeTypeDefinitionsWith(t, format, agent, "@x/y")
}

// runRuntimeTypeDefinitionsWith runs the command against a mock server that
// expects packageName @x/y, so a pkg with surrounding spaces checks the trim.
func runRuntimeTypeDefinitionsWith(t *testing.T, format string, agent bool, pkg string) string {
	t.Helper()
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/app-engine/function-executor/v1/runtime-type-definitions": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("packageName") != "@x/y" || r.URL.Query().Get("majorVersion") != "2" {
				t.Errorf("unexpected query: %v", r.URL.Query())
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"packageName": "@x/y", "version": "2.1.0", "fileName": "y.d.ts",
				"typeDefinitions": "declare module '@x/y' {\n  export const a: number;\n}",
			})
		},
	})
	defer ms.Close()
	configPath, cleanup := testutil.SetupTestConfig(t, ms.URL)
	defer cleanup()

	origCfg, origFmt, origPlain, origAgent := gFlags.cfgFile, gFlags.outputFormat, gFlags.plainMode, gFlags.agentMode
	defer func() {
		gFlags.cfgFile, gFlags.outputFormat, gFlags.plainMode, gFlags.agentMode = origCfg, origFmt, origPlain, origAgent
	}()
	gFlags.cfgFile, gFlags.outputFormat, gFlags.plainMode, gFlags.agentMode = configPath, format, true, agent

	c := newGetRuntimeTypeDefinitionsCmd()
	var out bytes.Buffer
	c.SetOut(&out)
	_ = c.Flags().Set("package-name", pkg)
	_ = c.Flags().Set("major-version", "2")
	// The raw-text view writes to the command's writer; the printers write to
	// the process stdout. Collect both.
	stdout := captureStdout(t, func() {
		if err := c.RunE(c, nil); err != nil {
			t.Errorf("RunE: %v", err)
		}
	})
	return out.String() + stdout
}

// The default view must be the declaration itself, not a summary table.
func TestGetRuntimeTypeDefinitions_DefaultPrintsDeclaration(t *testing.T) {
	want := "declare module '@x/y' {\n  export const a: number;\n}\n"
	for _, format := range []string{"table", ""} {
		if got := runRuntimeTypeDefinitions(t, format, false); got != want {
			t.Errorf("format %q: got %q, want %q", format, got, want)
		}
	}
}

// Agent mode leaves the format at "table"; it must still get the envelope, not raw text.
func TestGetRuntimeTypeDefinitions_AgentModeKeepsEnvelope(t *testing.T) {
	var got struct {
		OK     bool                   `json:"ok"`
		Result map[string]interface{} `json:"result"`
	}
	out := runRuntimeTypeDefinitions(t, "table", true)
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("agent output is not JSON: %v\n%s", err, out)
	}
	if !got.OK || got.Result["version"] != "2.1.0" {
		t.Errorf("unexpected envelope: %s", out)
	}
}

func TestGetRuntimeTypeDefinitions_JSONHasFullResponse(t *testing.T) {
	var got map[string]any
	if err := json.Unmarshal([]byte(runRuntimeTypeDefinitions(t, "json", false)), &got); err != nil {
		t.Fatalf("output is not JSON: %v", err)
	}
	if got["version"] != "2.1.0" || got["fileName"] != "y.d.ts" || got["typeDefinitions"] == "" {
		t.Errorf("unexpected JSON: %v", got)
	}
}

// -o wide prints the declaration as well: the summary columns would drop it.
func TestGetRuntimeTypeDefinitions_WidePrintsDeclaration(t *testing.T) {
	if got := runRuntimeTypeDefinitions(t, "wide", false); !strings.HasPrefix(got, "declare module '@x/y'") {
		t.Errorf("wide: got %q, want the declaration", got)
	}
}

// A pasted package name with surrounding spaces is sent trimmed; the mock
// server fails the test on any other packageName.
func TestGetRuntimeTypeDefinitions_TrimsPackageName(t *testing.T) {
	if got := runRuntimeTypeDefinitionsWith(t, "", false, "  @x/y  "); !strings.HasPrefix(got, "declare module") {
		t.Errorf("got %q", got)
	}
}

// csv prints columns, not the printer's opaque single-value fallback.
func TestGetRuntimeTypeDefinitions_CSVHasColumns(t *testing.T) {
	got := runRuntimeTypeDefinitions(t, "csv", false)
	if !strings.HasPrefix(got, "PACKAGE,VERSION,FILE NAME\n@x/y,2.1.0,y.d.ts") {
		t.Errorf("csv: got %q", got)
	}
}

// --fields selects fields of the response, so it goes through the printer
// rather than printing the whole declaration. Run through the whole CLI so the
// get-wide --fields flag is wired as in production.
func TestGetRuntimeTypeDefinitions_FieldsUsesPrinter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"packageName": "@x/y", "version": "2.1.0", "fileName": "y.d.ts",
			"typeDefinitions": "declare module '@x/y' {}",
		})
	}))
	t.Cleanup(srv.Close)
	code, out := runListShape(t, srv, "get", "runtime-type-definitions",
		"--package-name", "@x/y", "--major-version", "2", "--fields", "version")
	if code != 0 || strings.Contains(out, "declare module") || !strings.Contains(out, "2.1.0") {
		t.Errorf("--fields: exit %d, got %q, want the version only", code, out)
	}
}

// The agent envelope names the verb and the resource.
func TestGetRuntimeTypeDefinitions_AgentContext(t *testing.T) {
	var got struct {
		Context struct {
			Verb     string `json:"verb"`
			Resource string `json:"resource"`
		} `json:"context"`
	}
	out := runRuntimeTypeDefinitions(t, "table", true)
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("agent output is not JSON: %v\n%s", err, out)
	}
	if got.Context.Verb != "get" || got.Context.Resource != "runtime-type-definition" {
		t.Errorf("unexpected context: %s", out)
	}
}
