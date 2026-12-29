package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/output"
)

// newTaskLogEnv serves execution exec-1 with tasks step1 and step2. step1's log
// is always fetched; step2's log answers with step2Status. The execution
// reports RUNNING for the first runningPolls state checks and SUCCESS after.
func newTaskLogEnv(t *testing.T, step2Status int, runningPolls int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	return newRecoveringTaskLogEnv(t, step2Status, runningPolls, -1)
}

// newRecoveringTaskLogEnv is newTaskLogEnv whose step2 log fails only for its
// first step2Failures fetches (-1: always) and then answers "step2 output".
func newRecoveringTaskLogEnv(t *testing.T, step2Status int, runningPolls, step2Failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var stateChecks, step2Fetches atomic.Int32
	now := time.Now().UTC().Format(time.RFC3339)
	later := time.Now().Add(time.Second).UTC().Format(time.RFC3339)
	const base = "/platform/automation/v1/executions/exec-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case base:
			state := "SUCCESS"
			if stateChecks.Add(1) <= runningPolls {
				state = "RUNNING"
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"id":"exec-1","state":%q,"startedAt":%q}`, state, now)
		case base + "/log":
			fmt.Fprint(w, `"workflow log\n"`)
		case base + "/tasks":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"step1":{"id":"t1","name":"step1","state":"SUCCESS","startedAt":%q},`+
				`"step2":{"id":"t2","name":"step2","state":"SUCCESS","startedAt":%q}}`, now, later)
		case base + "/tasks/step1/log":
			fmt.Fprint(w, `"step1 output\n"`)
		case base + "/tasks/step2/log":
			if n := step2Fetches.Add(1); step2Failures >= 0 && n > step2Failures {
				fmt.Fprint(w, `"step2 output\n"`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(step2Status)
			fmt.Fprint(w, `{"error":{"message":"step2 refused"}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &stateChecks
}

func runLogs(t *testing.T, srv *httptest.Server, argv ...string) (code int, stdout, stderr string) {
	t.Helper()
	clearAgentEnvVars(t)
	t.Cleanup(func() { restorePristineTree(context.Background()) })
	var errBuf bytes.Buffer
	code, stdout = captureRun(t, argv, RunOptions{
		Session: &Session{EnvironmentURL: srv.URL, Token: "t", MinStability: "experimental"},
		Stderr:  &errBuf,
	})
	return code, stdout, errBuf.String()
}

// A task log that cannot be fetched fails the command, but only after the logs
// that were fetched are printed: stdout is what it always was.
func TestLogsWorkflowExecution_TaskLogFailureFailsAfterPrinting(t *testing.T) {
	for _, flag := range []string{"--tasks", "--all"} {
		t.Run(flag, func(t *testing.T) {
			srv, _ := newTaskLogEnv(t, http.StatusForbidden, 0)

			code, stdout, stderr := runLogs(t, srv, "logs", "wfe", "exec-1", flag, "--no-agent")

			require.Equal(t, client.ExitError, code, stdout)
			require.Contains(t, stdout, "=== Task: step1 [SUCCESS] ===\nstep1 output\n")
			require.Contains(t, stdout, "=== Task: step2 [SUCCESS] ===\n(failed to fetch log:")
			require.Contains(t, stderr, "could not fetch the log of 1 of 2 tasks in execution exec-1")
			require.Contains(t, stderr, "step2")
		})
	}
}

// In agent mode a partial failure is one envelope: ok:false with the error,
// and result.tasks still carrying every log that was fetched.
func TestLogsWorkflowExecution_TaskLogFailureAgentEnvelope(t *testing.T) {
	srv, _ := newTaskLogEnv(t, http.StatusForbidden, 0)

	code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--tasks")

	require.Equal(t, client.ExitError, code, stdout)
	var resp struct {
		OK     bool                      `json:"ok"`
		Result map[string][]taskLogEntry `json:"result"`
		Error  *output.ErrorDetail       `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &resp), "stdout must be one envelope:\n%s", stdout)
	require.False(t, resp.OK)
	require.NotNil(t, resp.Error)
	require.Equal(t, "task_log_unavailable", resp.Error.Code)
	require.Contains(t, resp.Error.Message, "step2")
	require.NotEmpty(t, resp.Error.Suggestions)
	require.Equal(t, []taskLogEntry{
		{Name: "step1", State: "SUCCESS", Log: "step1 output\n"},
		{Name: "step2", State: "SUCCESS", Error: resp.Result["tasks"][1].Error},
	}, resp.Result["tasks"])
	require.Contains(t, resp.Result["tasks"][1].Error, "403")
}

// decodeLogsEnvelope asserts stdout is exactly one successful envelope and
// returns its result.
func decodeLogsEnvelope(t *testing.T, stdout string) map[string]json.RawMessage {
	t.Helper()
	var resp struct {
		OK      bool                       `json:"ok"`
		Result  map[string]json.RawMessage `json:"result"`
		Context map[string]any             `json:"context"`
	}
	require.NoError(t, json.Unmarshal([]byte(stdout), &resp), "stdout must be one envelope:\n%s", stdout)
	require.True(t, resp.OK, stdout)
	require.Equal(t, "logs", resp.Context["verb"])
	require.Equal(t, "workflow-execution", resp.Context["resource"])
	return resp.Result
}

func TestLogsWorkflowExecution_AgentEnvelope(t *testing.T) {
	srv, _ := newRecoveringTaskLogEnv(t, http.StatusOK, 0, 0)

	t.Run("execution log", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1")
		require.Zero(t, code, stdout)
		result := decodeLogsEnvelope(t, stdout)
		require.JSONEq(t, `"workflow log\n"`, string(result["log"]))
		require.NotContains(t, result, "tasks")
	})

	t.Run("one task", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--task", "step1")
		require.Zero(t, code, stdout)
		result := decodeLogsEnvelope(t, stdout)
		require.JSONEq(t, `"step1 output\n"`, string(result["log"]))
	})

	t.Run("--tasks has no header lines in the data", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--tasks")
		require.Zero(t, code, stdout)
		result := decodeLogsEnvelope(t, stdout)
		require.NotContains(t, result, "log")
		require.JSONEq(t, `[{"name":"step1","state":"SUCCESS","log":"step1 output\n"},`+
			`{"name":"step2","state":"SUCCESS","log":"step2 output\n"}]`, string(result["tasks"]))
		require.NotContains(t, stdout, "=== Task")
	})

	t.Run("--all carries the execution log and the tasks", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--all")
		require.Zero(t, code, stdout)
		result := decodeLogsEnvelope(t, stdout)
		require.JSONEq(t, `"workflow log\n"`, string(result["log"]))
		require.Contains(t, string(result["tasks"]), `"name":"step2"`)
		require.NotContains(t, stdout, "=== ")
	})
}

// newEmptyLogEnv serves execution exec-1 with an empty log and no tasks.
func newEmptyLogEnv(t *testing.T) *httptest.Server {
	t.Helper()
	const base = "/platform/automation/v1/executions/exec-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case base + "/log":
			fmt.Fprint(w, `""`)
		case base + "/tasks":
			fmt.Fprint(w, `{}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// No data is an empty value, not a sentence: "" for a log, [] for tasks.
func TestLogsWorkflowExecution_EmptyLog(t *testing.T) {
	srv := newEmptyLogEnv(t)

	t.Run("agent mode", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1")
		require.Zero(t, code, stdout)
		require.JSONEq(t, `""`, string(decodeLogsEnvelope(t, stdout)["log"]))
	})

	t.Run("agent mode, no tasks", func(t *testing.T) {
		code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--tasks")
		require.Zero(t, code, stdout)
		require.JSONEq(t, `[]`, string(decodeLogsEnvelope(t, stdout)["tasks"]))
	})

	t.Run("human mode", func(t *testing.T) {
		code, stdout, stderr := runLogs(t, srv, "logs", "wfe", "exec-1", "--no-agent")
		require.Zero(t, code, stderr)
		require.Empty(t, stdout, "stdout carries the log and nothing else")
		require.Contains(t, stderr, "No logs available.")
	})
}

// A stream cannot be one envelope, so --follow is a usage error in agent mode,
// before any request is sent.
func TestLogsWorkflowExecution_FollowIsAUsageErrorInAgentMode(t *testing.T) {
	srv, stateChecks := newTaskLogEnv(t, http.StatusOK, 0)

	code, stdout, _ := runLogs(t, srv, "-A", "logs", "wfe", "exec-1", "--follow")

	require.Equal(t, client.ExitUsageError, code, stdout)
	var resp output.Response
	require.NoError(t, json.Unmarshal([]byte(stdout), &resp), stdout)
	require.False(t, resp.OK)
	require.Equal(t, "validation_error", resp.Error.Code)
	require.Contains(t, resp.Error.Message, "--follow")
	require.Zero(t, stateChecks.Load(), "the usage error comes before any request")
}

// A 404 for one task, while another task's log was fetched, keeps today's
// behavior: marked inline, exit 0.
func TestLogsWorkflowExecution_LoneNotFoundStillSucceeds(t *testing.T) {
	srv, _ := newTaskLogEnv(t, http.StatusNotFound, 0)

	code, stdout, _ := runLogs(t, srv, "logs", "wfe", "exec-1", "--tasks", "--no-agent")

	require.Zero(t, code, stdout)
	require.Contains(t, stdout, "step1 output")
}

// Under --follow a failed task log is a warning, not the end of the stream;
// the command only fails if the log is still incomplete when the execution
// has finished.
func TestLogsWorkflowExecution_FollowWarnsAndKeepsStreaming(t *testing.T) {
	orig := followPollInterval
	followPollInterval = time.Millisecond
	t.Cleanup(func() { followPollInterval = orig })
	srv, stateChecks := newTaskLogEnv(t, http.StatusForbidden, 2)

	code, stdout, stderr := runLogs(t, srv, "logs", "wfe", "exec-1", "--tasks", "--follow", "--no-agent")

	require.Equal(t, int32(3), stateChecks.Load(), "the stream must survive the failed fetches")
	require.Contains(t, stdout, "step1 output")
	require.NotContains(t, stdout, "--- Execution", "the status line is for the person, on stderr")
	require.Contains(t, stderr, "--- Execution exec-1 (state: SUCCESS) ---")
	require.Equal(t, 1, strings.Count(stderr, "Warning:"), "one warning per distinct failure, not per poll:\n%s", stderr)
	require.Equal(t, client.ExitError, code, stdout)
	require.Contains(t, stderr, "could not fetch the log of 1 of 2 tasks")
}

// A task log that failed on an earlier poll and is fetched later changes the
// text in the middle. The stream cannot take back what it printed, so it prints
// the changed task again, header first, instead of a misaligned tail.
func TestLogsWorkflowExecution_FollowReprintsRecoveredTask(t *testing.T) {
	orig := followPollInterval
	followPollInterval = time.Millisecond
	t.Cleanup(func() { followPollInterval = orig })
	srv, _ := newRecoveringTaskLogEnv(t, http.StatusForbidden, 1, 1)

	code, stdout, _ := runLogs(t, srv, "logs", "wfe", "exec-1", "--tasks", "--follow", "--no-agent")

	require.Zero(t, code, stdout)
	require.Contains(t, stdout, "=== Task: step2 [SUCCESS] ===\n(failed to fetch log:")
	require.Contains(t, stdout, "=== Task: step2 [SUCCESS] ===\nstep2 output\n")
	require.Equal(t, 1, strings.Count(stdout, "step1 output"), "unchanged tasks are not printed again:\n%s", stdout)
}

func TestNextFollowChunk(t *testing.T) {
	const a = "=== Task: a [SUCCESS] ===\nA\n"
	const failedB = "\n=== Task: b [RUNNING] ===\n(failed to fetch log: boom)\n"
	const b = "\n=== Task: b [RUNNING] ===\nB\n"
	tests := []struct {
		name, printed, logs, want string
	}{
		{"first poll", "", a, a},
		{"appended", a, a + b, b},
		{"no change", a + b, a + b, ""},
		{"shorter, still a prefix", a + b, a, ""},
		{"task section replaced", a + failedB, a + b, "=== Task: b [RUNNING] ===\nB\n"},
		{"first section replaced", "=== Task: a [RUNNING] ===\nx\n", a, a},
		{"diverged in the first line", "=== Task: a", "xyz", "xyz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, nextFollowChunk(tt.printed, tt.logs))
		})
	}
}

func TestLogForTerminal(t *testing.T) {
	raw := "step \x1b]8;;https://example.invalid\x07link\x1b]8;;\x07\tdone\x1b[2J\n"

	require.Equal(t, raw, logForTerminal(raw, false))
	require.Equal(t,
		`step \x1b]8;;https://example.invalid\x07link\x1b]8;;\x07`+"\tdone"+`\x1b[2J`+"\n",
		logForTerminal(raw, true))
}

// Redirected logs keep the bytes the task wrote, control sequences included.
func TestLogsWorkflowExecution_NonTerminalKeepsRawBytes(t *testing.T) {
	const base = "/platform/automation/v1/executions/exec-1"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case base + "/tasks/step1/log":
			fmt.Fprint(w, `"\u001b[31mred\u001b[0m\u001b]0;title\u0007\n"`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	code, stdout, stderr := runLogs(t, srv, "logs", "wfe", "exec-1", "--task", "step1", "--no-agent")
	require.Zero(t, code, stderr)
	require.Equal(t, "\x1b[31mred\x1b[0m\x1b]0;title\x07\n", stdout)
}
