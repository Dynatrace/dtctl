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
		automationBase + "/workflows/11111111-1111-4111-8111-111111111111/draft/deploy": jsonReply(200, `{"id":"11111111-1111-4111-8111-111111111111","title":"T","isDeployed":true}`),
	}, c)

	_ = c.Flags().Set("dry-run", "true")
	gFlags.dryRun = true
	if err := c.RunE(c, []string{"11111111-1111-4111-8111-111111111111"}); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	for _, r := range *seen {
		if r.method == http.MethodPost {
			t.Fatalf("--dry-run must not POST, saw %+v", r)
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
