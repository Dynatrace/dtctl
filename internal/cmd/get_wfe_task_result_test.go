package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/cmd/testutil"
	"github.com/Dynatrace/dtctl/internal/exec"
	"github.com/Dynatrace/dtctl/internal/output"
	workflowpkg "github.com/Dynatrace/dtctl/internal/resources/workflow"
)

func newExecWorkflowCmdForTest() *cobra.Command {
	cmd := &cobra.Command{PreRunE: execWorkflowCmd.PreRunE}
	registerWorkflowExecFlags(cmd)
	return cmd
}

func TestGetWfeTaskResult_RunE(t *testing.T) {
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/automation/v1/executions/exec-123/tasks/rca_analysis/result": func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				t.Errorf("unexpected method: %s", r.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"results": []any{
					map[string]any{"serviceId": "SVC-001", "score": 0.95},
				},
			})
		},
	})
	defer ms.Close()

	configPath, cleanup := testutil.SetupTestConfig(t, ms.URL)
	defer cleanup()

	origCfgFile := cfgFile(context.Background())
	origOutputFormat := outputFormat(context.Background())
	origPlainMode := plainMode(context.Background())
	defer func() {
		gFlags.cfgFile = origCfgFile
		gFlags.outputFormat = origOutputFormat
		gFlags.plainMode = origPlainMode
	}()

	gFlags.cfgFile = configPath
	gFlags.outputFormat = "json"
	gFlags.plainMode = true

	testutil.ResetCommandFlags(getWfeTaskResultCmd)
	_ = getWfeTaskResultCmd.Flags().Set("task", "rca_analysis")

	err := getWfeTaskResultCmd.RunE(getWfeTaskResultCmd, []string{"exec-123"})
	if err != nil {
		t.Fatalf("RunE returned error: %v", err)
	}

	if ms.RequestCount != 1 {
		t.Errorf("expected 1 request, got %d", ms.RequestCount)
	}
}

func TestGetWfeTaskResult_MissingTaskFlag(t *testing.T) {
	// PreRunE / MarkFlagRequired should reject calls without --task
	testutil.ResetCommandFlags(getWfeTaskResultCmd)

	// When the flag is marked required, Cobra enforces it during Execute.
	// Test the behavior by checking that the flag has no default.
	taskFlag := getWfeTaskResultCmd.Flags().Lookup("task")
	if taskFlag == nil {
		t.Fatal("expected --task flag to exist")
	}
	if taskFlag.DefValue != "" {
		t.Errorf("expected --task default to be empty, got %q", taskFlag.DefValue)
	}
}

func TestGetWfeTaskResult_AgentMode(t *testing.T) {
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/automation/v1/executions/exec-456/tasks/my_task/result": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"answer": 42})
		},
	})
	defer ms.Close()

	c, err := client.NewForTesting(ms.URL, "dt0c01.ST.test.secret")
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}

	handler := workflowpkg.NewExecutionHandler(c)
	result, err := handler.GetTaskResult("exec-456", "my_task")
	if err != nil {
		t.Fatalf("GetTaskResult: %v", err)
	}

	// Verify agent printer produces valid envelope
	var buf bytes.Buffer
	ctx := &output.ResponseContext{}
	ap := output.NewAgentPrinter(&buf, ctx)
	ap = enrichAgent(ap, "get", "workflow-execution-task-result")
	if ap == nil {
		t.Fatal("expected non-nil AgentPrinter")
	}
	ap.SetSuggestions([]string{
		"Run 'dtctl get wfe exec-456' to view the full execution",
	})

	if err := ap.Print(result); err != nil {
		t.Fatalf("AgentPrinter.Print: %v", err)
	}

	// Parse the agent envelope
	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to parse agent envelope: %v\nraw: %s", err, buf.String())
	}

	if envelope["ok"] != true {
		t.Errorf("expected ok=true, got %v", envelope["ok"])
	}

	resultData, ok := envelope["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result to be a map, got %T", envelope["result"])
	}
	if resultData["answer"] != float64(42) {
		t.Errorf("expected answer=42, got %v", resultData["answer"])
	}

	context, ok := envelope["context"].(map[string]any)
	if !ok {
		t.Fatalf("expected context to be a map, got %T", envelope["context"])
	}
	if context["verb"] != "get" {
		t.Errorf("expected verb=get, got %v", context["verb"])
	}
	if context["resource"] != "workflow-execution-task-result" {
		t.Errorf("expected resource=workflow-execution-task-result, got %v", context["resource"])
	}
}

func TestExecWorkflowAgent_Success(t *testing.T) {
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/automation/v1/executions/exec-789": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"id":       "exec-789",
				"workflow": "wf-abc",
				"state":    "SUCCESS",
				"runtime":  7,
			})
		},
		"/platform/automation/v1/executions/exec-789/tasks": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"js_task": map[string]any{
					"id": "t1", "name": "js_task", "state": "SUCCESS",
					"result": map[string]any{"value": 42},
				},
			})
		},
	})
	defer ms.Close()

	c, err := client.NewForTesting(ms.URL, "dt0c01.ST.test.secret")
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}

	executor := exec.NewWorkflowExecutor(c)

	// Build a mock execution response (as if Execute() just returned)
	execResult := &exec.WorkflowExecutionResponse{
		ID:       "exec-789",
		Workflow: "wf-abc",
		State:    "RUNNING",
	}

	// Set up a waiting command with --show-results
	cmd := newExecWorkflowCmdForTest()
	_ = cmd.Flags().Set("show-results", "true")

	var buf bytes.Buffer
	ctx := &output.ResponseContext{}
	ap := output.NewAgentPrinter(&buf, ctx)

	err = execWorkflowAgent(cmd, c, executor, execResult, ap, true)
	if err != nil {
		t.Fatalf("execWorkflowAgent: %v", err)
	}

	// Parse the agent envelope
	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to parse agent envelope: %v\nraw: %s", err, buf.String())
	}

	if envelope["ok"] != true {
		t.Errorf("expected ok=true, got %v", envelope["ok"])
	}

	resultData, ok := envelope["result"].(map[string]any)
	if !ok {
		t.Fatalf("expected result to be a map, got %T", envelope["result"])
	}

	if resultData["executionId"] != "exec-789" {
		t.Errorf("expected executionId=exec-789, got %v", resultData["executionId"])
	}
	if resultData["state"] != "SUCCESS" {
		t.Errorf("expected state=SUCCESS, got %v", resultData["state"])
	}

	// Verify tasks were included
	tasks, ok := resultData["tasks"].([]any)
	if !ok {
		t.Fatalf("expected tasks to be an array, got %T", resultData["tasks"])
	}
	if len(tasks) != 1 {
		t.Errorf("expected 1 task, got %d", len(tasks))
	}
	task0 := tasks[0].(map[string]any)
	if task0["name"] != "js_task" {
		t.Errorf("expected task name=js_task, got %v", task0["name"])
	}
	taskResult := task0["result"].(map[string]any)
	if taskResult["value"] != float64(42) {
		t.Errorf("expected task result value=42, got %v", taskResult["value"])
	}

	// Verify suggestions are set
	agentCtx, ok := envelope["context"].(map[string]any)
	if !ok {
		t.Fatalf("expected context to be a map, got %T", envelope["context"])
	}
	suggestions, ok := agentCtx["suggestions"].([]any)
	if !ok || len(suggestions) == 0 {
		t.Error("expected non-empty suggestions in agent context")
	}
}

func TestExecWorkflowAgent_NoWait(t *testing.T) {
	execResult := &exec.WorkflowExecutionResponse{
		ID:       "exec-no-wait",
		Workflow: "wf-xyz",
		State:    "RUNNING",
	}

	cmd := newExecWorkflowCmdForTest()

	var buf bytes.Buffer
	ctx := &output.ResponseContext{}
	ap := output.NewAgentPrinter(&buf, ctx)

	// No mock server needed — without waiting we don't poll
	err := execWorkflowAgent(cmd, nil, nil, execResult, ap, false)
	if err != nil {
		t.Fatalf("execWorkflowAgent: %v", err)
	}

	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	resultData := envelope["result"].(map[string]any)
	if resultData["state"] != "RUNNING" {
		t.Errorf("expected state=RUNNING, got %v", resultData["state"])
	}
	// tasks should be absent when not waiting
	if resultData["tasks"] != nil {
		t.Errorf("expected no tasks when not waiting, got %v", resultData["tasks"])
	}
}

func TestExecWorkflowAgent_ErrorState(t *testing.T) {
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/automation/v1/executions/exec-err": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"id":        "exec-err",
				"workflow":  "wf-err",
				"state":     "ERROR",
				"stateInfo": "task failed: timeout",
				"runtime":   3,
			})
		},
	})
	defer ms.Close()

	c, err := client.NewForTesting(ms.URL, "dt0c01.ST.test.secret")
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}

	executor := exec.NewWorkflowExecutor(c)
	execResult := &exec.WorkflowExecutionResponse{
		ID:       "exec-err",
		Workflow: "wf-err",
		State:    "RUNNING",
	}

	cmd := newExecWorkflowCmdForTest()

	var buf bytes.Buffer
	ctx := &output.ResponseContext{}
	ap := output.NewAgentPrinter(&buf, ctx)

	err = execWorkflowAgent(cmd, c, executor, execResult, ap, true)
	// The envelope stays ok:true with a warning; the exit code reports the failure.
	var silent *silentExitError
	if !errors.As(err, &silent) || silent.code != client.ExitError {
		t.Fatalf("execWorkflowAgent error = %v, want silentExitError with ExitError", err)
	}

	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	resultData := envelope["result"].(map[string]any)
	if resultData["state"] != "ERROR" {
		t.Errorf("expected state=ERROR, got %v", resultData["state"])
	}

	// Verify warnings are set for error state
	agentCtx := envelope["context"].(map[string]any)
	warnings, ok := agentCtx["warnings"].([]any)
	if !ok || len(warnings) == 0 {
		t.Error("expected warnings for ERROR state")
	}
}

func TestExecWorkflowAgent_CancelledState(t *testing.T) {
	ms := testutil.NewMockServer(t, map[string]http.HandlerFunc{
		"/platform/automation/v1/executions/exec-cxl": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"id":        "exec-cxl",
				"workflow":  "wf-cxl",
				"state":     "CANCELLED",
				"stateInfo": "cancelled by user",
				"runtime":   3,
			})
		},
	})
	defer ms.Close()

	c, err := client.NewForTesting(ms.URL, "dt0c01.ST.test.secret")
	if err != nil {
		t.Fatalf("NewForTesting: %v", err)
	}

	executor := exec.NewWorkflowExecutor(c)
	execResult := &exec.WorkflowExecutionResponse{
		ID:       "exec-cxl",
		Workflow: "wf-cxl",
		State:    "RUNNING",
	}

	cmd := newExecWorkflowCmdForTest()

	var buf bytes.Buffer
	ctx := &output.ResponseContext{}
	ap := output.NewAgentPrinter(&buf, ctx)

	err = execWorkflowAgent(cmd, c, executor, execResult, ap, true)
	// The envelope stays ok:true with a warning; the exit code reports the failure.
	var silent *silentExitError
	if !errors.As(err, &silent) || silent.code != client.ExitError {
		t.Fatalf("execWorkflowAgent error = %v, want silentExitError with ExitError", err)
	}

	var envelope map[string]any
	if err := json.Unmarshal(buf.Bytes(), &envelope); err != nil {
		t.Fatalf("failed to parse: %v", err)
	}

	resultData := envelope["result"].(map[string]any)
	if resultData["state"] != "CANCELLED" {
		t.Errorf("expected state=CANCELLED, got %v", resultData["state"])
	}

	// Verify warnings are set for error state
	agentCtx := envelope["context"].(map[string]any)
	warnings, ok := agentCtx["warnings"].([]any)
	if !ok || len(warnings) == 0 {
		t.Error("expected warnings for CANCELLED state")
	} else if warnings[0] != "workflow execution was cancelled" {
		t.Errorf("warning = %v", warnings[0])
	}
	if envelope["ok"] != true {
		t.Errorf("expected ok=true for a cancelled run, got %v", envelope["ok"])
	}
}

func TestExecWorkflowShowResults_PreRunE(t *testing.T) {
	// Waiting is the default, so --show-results is accepted on its own.
	cmd := newExecWorkflowCmdForTest()
	_ = cmd.Flags().Set("show-results", "true")
	if err := cmd.PreRunE(cmd, []string{"wf-123"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// --show-results with --no-wait is a validation error naming --no-wait.
	_ = cmd.Flags().Set("no-wait", "true")
	err := cmd.PreRunE(cmd, []string{"wf-123"})
	var invalid *invalidInputError
	if !errors.As(err, &invalid) {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if want := "--show-results needs the execution to complete and cannot be combined with --no-wait"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}
