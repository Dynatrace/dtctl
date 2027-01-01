package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/cmd/testutil"
	sdkworkflow "github.com/Dynatrace/dtctl/sdk/api/workflow"
)

const automationBase = "/platform/automation/v1"

// request is one call the mock server saw.
type request struct{ method, path, query, body string }

// authoringServer serves handlers (keyed by path) and records every request.
func authoringServer(t *testing.T, handlers map[string]http.HandlerFunc, cmds ...*cobra.Command) *[]request {
	t.Helper()
	var mu sync.Mutex
	seen := &[]request{}
	wrapped := map[string]http.HandlerFunc{}
	for p, h := range handlers {
		wrapped[p] = func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			*seen = append(*seen, request{r.Method, r.URL.Path, r.URL.RawQuery, string(b)})
			mu.Unlock()
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			h(w, r)
		}
	}
	ms := testutil.NewMockServer(t, wrapped)
	t.Cleanup(ms.Close)
	configPath, cleanup := testutil.SetupTestConfig(t, ms.URL)
	t.Cleanup(cleanup)
	restore := pinVerifyGlobals(t, configPath)
	t.Cleanup(func() {
		restore()
		for _, c := range cmds {
			testutil.ResetCommandFlags(c)
		}
	})
	for _, c := range cmds {
		testutil.ResetCommandFlags(c)
	}
	return seen
}

func jsonReply(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}
}

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const eventWorkflow = `
title: W
tasks: {}
trigger:
  eventTrigger:
    triggerConfiguration:
      type: event
      value:
        query: 'event.type == "x"'
`

func TestVerifyEventTrigger_WorkflowSourceExtractsTriggerConfiguration(t *testing.T) {
	c := verifyEventTriggerCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/event-triggers/validate": jsonReply(200, `{"valid":true}`),
	}, c)
	_ = c.Flags().Set("workflow", writeTemp(t, "wf.yaml", eventWorkflow))

	if err := c.RunE(c, nil); err != nil {
		t.Fatalf("RunE() = %v", err)
	}
	var body struct {
		TriggerConfiguration map[string]any `json:"triggerConfiguration"`
	}
	_ = json.Unmarshal([]byte((*seen)[0].body), &body)
	if body.TriggerConfiguration["type"] != "event" {
		t.Errorf("sent body %s, want the trigger configuration", (*seen)[0].body)
	}
}

func TestVerifyEventTrigger_InvalidExitsNonZeroAndInlineIsParsed(t *testing.T) {
	c := verifyEventTriggerCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/event-triggers/validate": jsonReply(200, `{"valid":false,"details":{"errorCode":"E","matcherErrors":["bad"]}}`),
	}, c)

	err := c.RunE(c, []string{`{"type":"event"}`})
	var silent *silentExitError
	if !errors.As(err, &silent) {
		t.Fatalf("RunE() = %v, want a silent non-zero exit for valid:false", err)
	}
	if !strings.Contains((*seen)[0].body, `"triggerConfiguration":{"type":"event"}`) {
		t.Errorf("body = %s", (*seen)[0].body)
	}
}

func TestVerifyEventTrigger_InputSources(t *testing.T) {
	c := verifyEventTriggerCmd
	authoringServer(t, map[string]http.HandlerFunc{}, c)

	if err := c.RunE(c, nil); err == nil || !strings.Contains(err.Error(), "exactly one of") {
		t.Errorf("no source: err = %v", err)
	}
	_ = c.Flags().Set("file", writeTemp(t, "t.yaml", "type: event"))
	if err := c.RunE(c, []string{"type: event"}); err == nil || !strings.Contains(err.Error(), "exactly one of") {
		t.Errorf("two sources: err = %v", err)
	}

	testutil.ResetCommandFlags(c)
	_ = c.Flags().Set("workflow", writeTemp(t, "wf.yaml", "title: W\ntasks: {}\n"))
	err := c.RunE(c, nil)
	var in *invalidInputError
	if !errors.As(err, &in) || !strings.Contains(err.Error(), "no event trigger") {
		t.Errorf("workflow without trigger: err = %v, want an input error", err)
	}
}

func TestPreviewScheduleTrigger_WorkflowSourceAndOutput(t *testing.T) {
	c := execPreviewScheduleTriggerCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/schedules/preview": jsonReply(200, `{"nextExecutions":["2026-01-01T00:00:00Z","2026-01-02T00:00:00Z"]}`),
	}, c)
	_ = c.Flags().Set("workflow", writeTemp(t, "wf.yaml", "title: W\ntasks: {}\ntrigger:\n  schedule:\n    trigger:\n      type: interval\n      intervalMinutes: 30\n"))

	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, nil) })
	if runErr != nil {
		t.Fatalf("RunE() = %v", runErr)
	}
	if out != "2026-01-01T00:00:00Z\n2026-01-02T00:00:00Z\n" {
		t.Errorf("stdout = %q, want one timestamp per line", out)
	}
	if !strings.Contains((*seen)[0].body, `"intervalMinutes":30`) {
		t.Errorf("body = %s", (*seen)[0].body)
	}
}

func TestPreviewScheduleTrigger_BadRequestDetailsReachTheAgentEnvelopeInFull(t *testing.T) {
	c := execPreviewScheduleTriggerCmd
	long := strings.Repeat("y", 3000)
	authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/schedules/preview": jsonReply(400, `{"error":{"code":400,"message":"Invalid schedule","details":{"schedule":{"trigger":["`+long+`"]}}}}`),
	}, c)

	err := c.RunE(c, []string{`{"trigger":{}}`})
	if err == nil {
		t.Fatal("want the 400")
	}
	if msg := errorToDetail(context.Background(), err).Message; !strings.Contains(msg, long) {
		t.Errorf("error message lacks the full details (%d bytes)", len(msg))
	}
}

func TestPreviewExpression_WorkflowRequiredTaskPassedAndStringPrintedRaw(t *testing.T) {
	c := execPreviewExpressionCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/expressions/preview": jsonReply(200, `{"value":"hello"}`),
	}, c)

	if err := c.RunE(c, []string{"{{ 1 }}"}); err == nil {
		t.Error("a missing --workflow must be rejected")
	}

	_ = c.Flags().Set("workflow", writeTemp(t, "wf.yaml", "title: W\ntasks: {}\nowner: me\nisDeployed: true\n"))
	_ = c.Flags().Set("task", "t1")
	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, []string{"{{ 1 }}"}) })
	if runErr != nil {
		t.Fatalf("RunE() = %v", runErr)
	}
	if out != "hello\n" {
		t.Errorf("stdout = %q, want the raw string", out)
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte((*seen)[len(*seen)-1].body), &body)
	if string(body["task"]) != `"t1"` || string(body["expression"]) != `"{{ 1 }}"` {
		t.Errorf("body = %v", body)
	}
	var wf map[string]any
	_ = json.Unmarshal(body["workflow"], &wf)
	if wf["owner"] != "me" || wf["title"] != "W" {
		t.Errorf("workflow sent = %v, want the file unchanged", wf)
	}
}

func TestGetWorkflow_Draft(t *testing.T) {
	c := getWorkflowsCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111":       jsonReply(200, `{"id":"x","title":"Live","tasks":{}}`),
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft": jsonReply(200, `{"id":"x","title":"Draft","isDeployed":false,"tasks":{}}`),
	}, c)

	if err := c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}); err != nil {
		t.Fatalf("plain: %v", err)
	}
	_ = c.Flags().Set("draft", "true")
	if err := c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}); err != nil {
		t.Fatalf("--draft: %v", err)
	}
	if got := (*seen)[len(*seen)-1].path; got != automationBase+"/workflows/11111111-1111-4111-8111-111111111111/draft" {
		t.Errorf("last call = %s, want the draft endpoint", got)
	}

	if err := c.RunE(c, nil); err == nil || !strings.Contains(err.Error(), "--draft requires a workflow id") {
		t.Errorf("--draft without id: err = %v", err)
	}
}

func TestDeleteWorkflow_Draft(t *testing.T) {
	for _, tc := range []struct {
		name       string
		deployed   bool
		wantStatus string
	}{
		{"deployed keeps the live workflow", true, "draft_deleted"},
		{"undeployed deletes the workflow", false, "deleted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := deleteWorkflowCmd
			deployed := "false"
			if tc.deployed {
				deployed = "true"
			}
			seen := authoringServer(t, map[string]http.HandlerFunc{
				automationBase + "/workflows/11111111-1111-4111-8111-111111111111": jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":`+deployed+`}`),
				automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft": func(w http.ResponseWriter, r *http.Request) {
					if r.Method == http.MethodGet {
						jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","tasks":{}}`)(w, r)
						return
					}
					w.WriteHeader(http.StatusNoContent)
				},
			}, c)
			gFlags.agentMode = true
			t.Cleanup(func() { gFlags.agentMode = false })
			_ = c.Flags().Set("draft", "true")
			_ = c.Flags().Set("yes", "true")

			var runErr error
			out := captureStdout(t, func() { runErr = c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}) })
			if runErr != nil {
				t.Fatalf("RunE() = %v", runErr)
			}
			last := (*seen)[len(*seen)-1]
			if last.method != http.MethodDelete || last.path != automationBase+"/workflows/11111111-1111-4111-8111-111111111111/draft" {
				t.Errorf("last call = %+v, want DELETE on /draft", last)
			}
			if !strings.Contains(out, tc.wantStatus) {
				t.Errorf("output lacks status %q:\n%s", tc.wantStatus, out)
			}
		})
	}
}

func TestDeployWorkflow(t *testing.T) {
	c := deployWorkflowCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111":              jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":false}`),
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft":        jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T2","tasks":{"a":{"action":"dynatrace.automations:run-javascript","input":{"script":"x()","n":0.10}},"b":{}},"trigger":{"schedule":{"rule":"r1"}}}`),
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft/deploy": jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":true}`),
	}, c)

	_ = c.Flags().Set("dry-run", "true")
	gFlags.dryRun = true
	var dryErr error
	dryOut := captureStdout(t, func() { dryErr = c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}) })
	if dryErr != nil {
		t.Fatalf("dry run: %v", dryErr)
	}
	readDraft := false
	for _, r := range *seen {
		if r.method == http.MethodPost {
			t.Fatalf("--dry-run must not POST, saw %+v", r)
		}
		readDraft = readDraft || (r.method == http.MethodGet && strings.HasSuffix(r.path, "/draft"))
	}
	if !readDraft {
		t.Errorf("--dry-run must read the draft, saw %+v", *seen)
	}
	for _, want := range []string{`"T2"`, "Tasks: 2", "first deploy",
		// The configuration that goes live, not only the task names.
		`+ tasks.a.action: "dynatrace.automations:run-javascript"`,
		`+ tasks.a.input.n: 0.1`,
		`+ tasks.a.input.script: "x()"`,
		`+ tasks.b: {}`,
		`+ trigger.schedule.rule: "r1"`,
		`+ title: "T2"`,
	} {
		if !strings.Contains(dryOut, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, dryOut)
		}
	}
	gFlags.dryRun = false
	t.Cleanup(func() { gFlags.dryRun = false })
	testutil.ResetCommandFlags(c)

	gFlags.agentMode = true
	t.Cleanup(func() { gFlags.agentMode = false })
	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}) })
	if runErr != nil {
		t.Fatalf("RunE() = %v", runErr)
	}
	if last := (*seen)[len(*seen)-1]; last.method != http.MethodPost || !strings.HasSuffix(last.path, "/draft/deploy") {
		t.Errorf("last call = %+v", last)
	}
	if !strings.Contains(out, `"status":"deployed"`) && !strings.Contains(out, `"status": "deployed"`) {
		t.Errorf("output lacks status deployed:\n%s", out)
	}
}

// describe and history show the live workflow, so a draft apply points at the
// draft commands instead.
func TestApplySuggestions_DraftPointsAtDraftCommands(t *testing.T) {
	got := buildApplySuggestions([]apply.ApplyResult{&apply.WorkflowApplyResult{
		ApplyResultBase: apply.ApplyResultBase{Action: apply.ActionCreated, ResourceType: "workflow", ID: "wf-1"},
		Draft:           true,
	}})
	joined := strings.Join(got, "\n")
	for _, want := range []string{"get workflow wf-1 --draft", "exec workflow wf-1 --draft", "deploy workflow wf-1"} {
		if !strings.Contains(joined, want) {
			t.Errorf("suggestions lack %q:\n%s", want, joined)
		}
	}
}

// The agent envelope's error message names the cause; the full response stays
// in result.
func TestEventTriggerFailureReason(t *testing.T) {
	for _, tc := range []struct {
		details map[string]any
		want    string
	}{
		{map[string]any{"errorCode": "InvalidQueryMatcher", "matcherErrors": []any{
			map[string]any{"field": "query", "message": "`bizevents` isn't allowed here"},
			map[string]any{"field": "query", "message": "second"},
		}}, "verification failed: InvalidQueryMatcher - query: `bizevents` isn't allowed here (and 1 more)"},
		{map[string]any{"errorCode": "InvalidEventTrigger", "triggerConfiguration": []any{"bad tag"}}, "verification failed: InvalidEventTrigger - bad tag"},
		{nil, "verification failed"},
	} {
		if got := eventTriggerFailureReason(&sdkworkflow.EventTriggerValidation{Details: tc.details}); got != tc.want {
			t.Errorf("got %q, want %q", got, tc.want)
		}
	}
}

// A deployed workflow without a draft has nothing to deploy: the preview must
// fail like the deploy would, not report success.
func TestDeployWorkflow_DryRunWithoutDraftFails(t *testing.T) {
	c := deployWorkflowCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111":       jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":true}`),
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft": jsonReply(404, `{"error":{"code":404,"message":"no draft"}}`),
	}, c)
	_ = c.Flags().Set("dry-run", "true")
	gFlags.dryRun = true
	t.Cleanup(func() { gFlags.dryRun = false })

	if err := c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}); err == nil {
		t.Fatal("dry run without a draft succeeded, want the 404")
	}
	for _, r := range *seen {
		if r.method == http.MethodPost {
			t.Fatalf("--dry-run must not POST, saw %+v", r)
		}
	}
}

// DTCTL_OUTPUT is folded into the output format by initConfig without marking
// -o changed; it must select the printer like an explicit -o does.
func TestWorkflowAuthoring_OutputDefaultSelectsPrinter(t *testing.T) {
	t.Run("preview-schedule-trigger", func(t *testing.T) {
		c := execPreviewScheduleTriggerCmd
		authoringServer(t, map[string]http.HandlerFunc{
			automationBase + "/schedules/preview": jsonReply(200, `{"nextExecutions":["2026-01-01T00:00:00Z"]}`),
		}, c)
		gFlags.outputFormat = "json"
		_ = c.Flags().Set("file", writeTemp(t, "s.yaml", "trigger:\n  type: interval\n  intervalMinutes: 30\n"))

		var runErr error
		out := captureStdout(t, func() { runErr = c.RunE(c, nil) })
		if runErr != nil {
			t.Fatalf("RunE() = %v", runErr)
		}
		if !strings.Contains(out, `"nextExecutions"`) {
			t.Errorf("stdout = %q, want the JSON response", out)
		}
	})
	t.Run("verify event-trigger", func(t *testing.T) {
		c := verifyEventTriggerCmd
		authoringServer(t, map[string]http.HandlerFunc{
			automationBase + "/event-triggers/validate": jsonReply(200, `{"valid":true}`),
		}, c)
		gFlags.outputFormat = "yaml"

		var runErr error
		out := captureStdout(t, func() { runErr = c.RunE(c, []string{`{"type":"event"}`}) })
		if runErr != nil {
			t.Fatalf("RunE() = %v", runErr)
		}
		if !strings.Contains(out, "valid: true") {
			t.Errorf("stdout = %q, want the YAML response", out)
		}
	})
	t.Run("table keeps the human rendering", func(t *testing.T) {
		authoringServer(t, map[string]http.HandlerFunc{})
		gFlags.outputFormat = "table"
		if structuredOutputRequested(context.Background()) {
			t.Error("a table default selected the printer")
		}
	})
}

// A deployed workflow without a draft has nothing to delete: the dry run and
// the real run both fail before any prompt, and nothing is deleted.
func TestDeleteWorkflow_DraftWithoutDraftFails(t *testing.T) {
	for _, dry := range []bool{true, false} {
		t.Run(map[bool]string{true: "dry run", false: "real run"}[dry], func(t *testing.T) {
			c := deleteWorkflowCmd
			seen := authoringServer(t, map[string]http.HandlerFunc{
				automationBase + "/workflows/11111111-1111-4111-8111-111111111111":       jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":true}`),
				automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft": jsonReply(404, `{"error":{"code":404,"message":"no draft"}}`),
			}, c)
			gFlags.dryRun = dry
			t.Cleanup(func() { gFlags.dryRun = false })
			_ = c.Flags().Set("draft", "true")
			if dry {
				_ = c.Flags().Set("dry-run", "true")
			}

			err := c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"})
			if err == nil || !strings.Contains(err.Error(), "has no draft") {
				t.Fatalf("RunE() = %v, want a no-draft error", err)
			}
			for _, r := range *seen {
				if r.method == http.MethodDelete {
					t.Fatalf("nothing may be deleted, saw %+v", r)
				}
			}
		})
	}
}

func TestPreviewExpression_ExpressionContext(t *testing.T) {
	c := execPreviewExpressionCmd
	seen := authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/expressions/preview": jsonReply(200, `{"value":3}`),
	}, c)
	_ = c.Flags().Set("workflow", writeTemp(t, "wf.yaml", "title: W\ntasks: {}\n"))

	_ = c.Flags().Set("expression-context", writeTemp(t, "ctx.yaml", "- not\n- an object\n"))
	var in *invalidInputError
	if err := c.RunE(c, []string{`{{ result("fetch").count }}`}); !errors.As(err, &in) {
		t.Fatalf("a non-object --expression-context: err = %v, want an input error", err)
	}
	if len(*seen) != 0 {
		t.Fatalf("a rejected --expression-context must not reach the API, saw %+v", *seen)
	}

	_ = c.Flags().Set("expression-context", writeTemp(t, "ctx.yaml", "taskResults:\n  fetch:\n    count: 3\n"))
	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, []string{`{{ result("fetch").count }}`}) })
	if runErr != nil {
		t.Fatalf("RunE() = %v", runErr)
	}
	if out != "3\n" {
		t.Errorf("stdout = %q", out)
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal([]byte((*seen)[0].body), &body)
	if string(body["context"]) != `{"taskResults":{"fetch":{"count":3}}}` {
		t.Errorf("context sent = %s", body["context"])
	}

	_ = c.Flags().Set("workflow", "-")
	_ = c.Flags().Set("expression-context", "-")
	if err := c.RunE(c, []string{"x"}); err == nil || !strings.Contains(err.Error(), "can read stdin") {
		t.Errorf("two stdin flags: err = %v", err)
	}
}

// A draft dry run wrote nothing; its suggestion must not claim a create or an
// update, nor point at the live workflow.
func TestApplySuggestions_DraftDryRun(t *testing.T) {
	got := buildApplySuggestions([]apply.ApplyResult{&apply.DryRunResult{
		ApplyResultBase: apply.ApplyResultBase{Action: apply.ActionCreated, ResourceType: "workflow"},
		Draft:           true,
	}})
	if len(got) != 1 || !strings.Contains(got[0], "nothing was written") || !strings.Contains(got[0], "draft") {
		t.Errorf("suggestions = %v", got)
	}
}

// On a deployed workflow the deploy preview lists what the draft changes,
// field by field, and ignores the fields the server sets.
func TestDeployWorkflow_DryRunShowsChanges(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	plainLive := `{"id":"` + id + `","title":"T","isDeployed":true,"owner":"u1","tasks":{"a":{"input":{"x":1}}}}`
	for _, tc := range []struct {
		name, live, draft string
		want              []string
		dontWant          []string
	}{
		{
			// Both decode to the same float64; only exact numbers tell them apart.
			name:  "change beyond float64 precision",
			live:  `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"ts":9007199254740992}}}}`,
			draft: `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"ts":9007199254740993}}}}`,
			want:  []string{"Changes: 1 modified", "~ tasks.a.input.ts: 9007199254740992 → 9007199254740993"},
		},
		{
			name:  "same number spelled differently",
			live:  `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"x":1.0,"y":2.50}}}}`,
			draft: `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"x":1,"y":25e-1}}}}`,
			want:  []string{"Changes: none"},
		},
		{
			// Neither 0.1 nor 2.675 is a float64; equal values are no change,
			// and a change past float64 precision still is one.
			name:  "same fraction spelled differently",
			live:  `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"x":0.1,"y":2.675,"z":0.3}}}}`,
			draft: `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"x":0.10,"y":2675e-3,"z":0.30000000000000001}}}}`,
			want:  []string{"Changes: 1 modified", "~ tasks.a.input.z: 0.3 → 0.30000000000000001"},
		},
		{
			// The live GET carries fields the draft never does, some empty
			// (description, input, throttle, guide, version, ...): they are
			// not changes the deploy makes, so they must not read as removed.
			name: "fields only the live response carries are no change",
			live: `{"id":"` + id + `","title":"T","isDeployed":true,"description":"","input":{},"result":null,"trigger":{},` +
				`"throttle":{"isLimitHit":false,"limitEvents":[]},"version":1,"workflowLimit":{"isActive":false},"guide":null,` +
				`"unacknowledgedSkippedScheduleAt":null,"tasks":{"a":{"input":{"x":1}}}}`,
			draft: `{"id":"` + id + `","title":"T","isDeployed":true,"tasks":{"a":{"input":{"x":1}}}}`,
			want:  []string{"Changes: none"},
		},
		{
			name:     "changed draft",
			draft:    `{"id":"` + id + `","title":"T","isDeployed":true,"owner":"u1","modificationInfo":{"lastModifiedBy":"u2"},"lastExecution":{"id":"e"},"tasks":{"a":{"input":{"x":2}},"b":{"action":"y"}}}`,
			want:     []string{"Changes: 1 modified, 1 added, 0 removed", "~ tasks.a.input.x: 1 → 2", `+ tasks.b: {"action":"y"}`, "the live workflow"},
			dontWant: []string{"modificationInfo", "lastExecution", "isDeployed"},
		},
		{
			name:  "draft equal to live",
			draft: `{"id":"` + id + `","title":"T","isDeployed":true,"owner":"u1","modificationInfo":{"lastModifiedBy":"u2"},"tasks":{"a":{"input":{"x":1}}}}`,
			want:  []string{"Changes: none"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := deployWorkflowCmd
			live := tc.live
			if live == "" {
				live = plainLive
			}
			authoringServer(t, map[string]http.HandlerFunc{
				automationBase + "/workflows/" + id:            jsonReply(200, live),
				automationBase + "/workflows/" + id + "/draft": jsonReply(200, tc.draft),
			}, c)
			_ = c.Flags().Set("dry-run", "true")
			gFlags.dryRun = true
			t.Cleanup(func() { gFlags.dryRun = false })

			var runErr error
			out := captureStdout(t, func() { runErr = c.RunE(c, []string{id}) })
			if runErr != nil {
				t.Fatalf("dry run: %v", runErr)
			}
			for _, w := range tc.want {
				if !strings.Contains(out, w) {
					t.Errorf("preview lacks %q:\n%s", w, out)
				}
			}
			for _, w := range tc.dontWant {
				if strings.Contains(out, w) {
					t.Errorf("preview shows read-only field %q:\n%s", w, out)
				}
			}
		})
	}
}

// In agent mode the preview's payload is the whole draft that would go live.
func TestDeployWorkflow_DryRunAgentPayloadIsTheDraft(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	c := deployWorkflowCmd
	authoringServer(t, map[string]http.HandlerFunc{
		automationBase + "/workflows/" + id:            jsonReply(200, `{"id":"`+id+`","title":"T","isDeployed":true,"tasks":{}}`),
		automationBase + "/workflows/" + id + "/draft": jsonReply(200, `{"id":"`+id+`","title":"T","tasks":{"a":{"input":{"ts":9007199254740993}}}}`),
	}, c)
	_ = c.Flags().Set("dry-run", "true")
	gFlags.dryRun = true
	gFlags.agentMode = true
	t.Cleanup(func() { gFlags.dryRun, gFlags.agentMode = false, false })

	var runErr error
	out := captureStdout(t, func() { runErr = c.RunE(c, []string{id}) })
	if runErr != nil {
		t.Fatalf("dry run: %v", runErr)
	}
	var env struct {
		Result struct {
			Payload json.RawMessage `json:"payload"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("envelope %q: %v", out, err)
	}
	if !strings.Contains(string(env.Result.Payload), `"ts":9007199254740993`) {
		t.Errorf("payload = %s, want the draft with its exact numbers", env.Result.Payload)
	}
}
