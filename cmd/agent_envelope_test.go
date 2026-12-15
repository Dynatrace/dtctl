package cmd

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/vfs"
)

const envelopeTestConfig = `apiVersion: v1
kind: Config
current-context: dev
contexts:
    - name: dev
      context:
        environment: https://dev.example.invalid
        token-ref: dev-token
    - name: prod
      context:
        environment: https://prod.example.invalid
        token-ref: prod-token
        safety-level: readonly
tokens:
    - name: dev-token
      token: dt0c01.DEV
    - name: prod-token
      token: dt0c01.PROD
`

// agentEnvelope is the decoded shape of one agent-mode stdout.
type agentEnvelope struct {
	OK      bool            `json:"ok"`
	Result  json.RawMessage `json:"result"`
	Context struct {
		Verb     string `json:"verb"`
		Resource string `json:"resource"`
	} `json:"context"`
}

func runAgent(t *testing.T, argv ...string) agentEnvelope {
	t.Helper()
	code, stdout := captureRun(t, append(argv, "--agent"), RunOptions{})
	require.Zero(t, code, stdout)
	var env agentEnvelope
	require.NoError(t, json.Unmarshal([]byte(stdout), &env), "stdout must be one envelope:\n%s", stdout)
	require.True(t, env.OK, stdout)
	return env
}

// `ctx -A` used to marshal ContextListItem, which has no json tags, so the
// keys came out as Go field names.
func TestCtxList_AgentModeHasJSONKeys(t *testing.T) {
	isolatedConfig(t, envelopeTestConfig)

	env := runAgent(t, "ctx")

	require.Equal(t, "ctx", env.Context.Verb)
	var rows []map[string]any
	require.NoError(t, json.Unmarshal(env.Result, &rows))
	require.Len(t, rows, 2)
	require.Equal(t, map[string]any{
		"current": true, "name": "dev",
		"environment": "https://dev.example.invalid", "safety_level": "readwrite-all",
	}, rows[0])
	require.Equal(t, false, rows[1]["current"])
	require.Equal(t, "readonly", rows[1]["safety_level"])
}

// A command that reports only an "OK ..." line on stderr still gives agent
// mode its envelope: ok with no result, naming what ran.
func TestAgentMode_MutationWithoutResultIsAcknowledged(t *testing.T) {
	isolatedConfig(t, envelopeTestConfig)

	env := runAgent(t, "ctx", "prod")

	require.JSONEq(t, "null", string(env.Result))
	require.Equal(t, "ctx", env.Context.Verb)
}

func TestCtxCurrentAndVersion_AgentModeAreData(t *testing.T) {
	isolatedConfig(t, envelopeTestConfig)

	require.JSONEq(t, `{"name":"dev"}`, string(runAgent(t, "ctx", "current").Result))
	require.JSONEq(t, `{"name":"dev"}`, string(runAgent(t, "config", "current-context").Result))

	var v map[string]string
	require.NoError(t, json.Unmarshal(runAgent(t, "version").Result, &v))
	require.Contains(t, v, "version")
}

// runAgentAgainst runs argv in agent mode against a mock answering every
// request with body, and returns the exit code, the decoded single envelope,
// and how many requests reached the server.
func runAgentAgainst(t *testing.T, body string, files map[string][]byte, argv ...string) (int, output.Response, int32) {
	t.Helper()
	return runAgentWithCaps(t, &Capabilities{}, body, files, argv...)
}

func runAgentWithCaps(t *testing.T, caps *Capabilities, body string, files map[string][]byte, argv ...string) (int, output.Response, int32) {
	t.Helper()
	clearAgentEnvVars(t)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	var stdout, stderr bytes.Buffer
	code := Run(append(argv, "--agent"), RunOptions{
		Concurrent:   true,
		Session:      &Session{EnvironmentURL: srv.URL, Token: "t", MinStability: "experimental"},
		Capabilities: caps,
		FS:           vfs.NewMapFS(files),
		Stdin:        strings.NewReader(""),
		Stdout:       &stdout,
		Stderr:       &stderr,
	})
	require.Empty(t, decodeOneEnvelope(stdout.String()), "stdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	var resp output.Response
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &resp))
	return code, resp, requests.Load()
}

// `diff -A` used to print the patch and then an envelope after it.
func TestDiff_AgentModeIsOneEnvelope(t *testing.T) {
	files := map[string][]byte{"a.yaml": []byte("title: a\n"), "b.yaml": []byte("title: b\n")}

	code, resp, _ := runAgentAgainst(t, `{}`, files, "diff", "-f", "a.yaml", "-f", "b.yaml")

	require.Equal(t, ExitCodeHasDiff, code, "differences still exit 1, as diff(1) does")
	require.True(t, resp.OK)
	result := resp.Result.(map[string]any)
	require.Equal(t, true, result["has_changes"])
	require.Contains(t, result["patch"], "title")

	code, resp, _ = runAgentAgainst(t, `{}`, files, "diff", "-f", "a.yaml", "-f", "b.yaml", "-o", "json")
	require.Equal(t, ExitCodeHasDiff, code)
	require.IsType(t, []any{}, resp.Result.(map[string]any)["patch"], "a JSON patch is data, not text")
}

// `verify analyzer -A -o json` used to print bare JSON and then an envelope.
func TestVerifyAnalyzer_AgentModeIsOneEnvelope(t *testing.T) {
	files := map[string][]byte{"in.json": []byte(`{"timeSeriesData":"x"}`)}

	code, resp, _ := runAgentAgainst(t, `{"valid":true}`, files, "verify", "analyzer", "a.b", "-f", "in.json", "-o", "json")

	require.Zero(t, code)
	require.True(t, resp.OK)
	require.Equal(t, true, resp.Result.(map[string]any)["valid"])
}

// A failing verdict is one ok:false envelope carrying the verification
// result, and the verify exit code is kept.
func TestVerify_FailingVerdictIsOneErrorEnvelope(t *testing.T) {
	cases := []struct {
		name string
		body string
		argv []string
	}{
		{"query", `{"valid":false,"notifications":[{"severity":"ERROR","message":"bad"}]}`, []string{"verify", "query", "fetch nope"}},
		{"query --fail-on-warn", `{"valid":true,"notifications":[{"severity":"WARN","message":"meh"}]}`, []string{"verify", "query", "fetch logs", "--fail-on-warn"}},
		{"analyzer", `{"valid":false}`, []string{"verify", "analyzer", "a.b", "--input", `{"x":1}`}},
		{"openpipeline matcher", `{"valid":false}`, []string{"verify", "openpipeline-matcher", "true"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, resp, _ := runAgentAgainst(t, tc.body, nil, tc.argv...)

			require.Equal(t, 1, code)
			require.False(t, resp.OK)
			require.Equal(t, "verification_failed", resp.Error.Code)
			require.Contains(t, resp.Result, "valid", "the verdict travels with the error")
		})
	}
}

// Every streaming mode is a usage error in agent mode, before any request.
func TestAgentMode_StreamingFlagsAreUsageErrors(t *testing.T) {
	for _, argv := range [][]string{
		{"get", "workflows", "--watch"},
		{"query", "fetch logs", "--live"},
		{"exec", "copilot", "hi", "--stream"},
		{"logs", "workflow-execution", "exec-1", "--follow"},
	} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			// A host that grants long-running streams still gets no stream
			// in agent mode; one that withholds them gets its own
			// capability_disabled refusal (pkg/engine).
			code, resp, requests := runAgentWithCaps(t, &Capabilities{LongRunningStreams: true}, `{}`, nil, argv...)

			require.Equal(t, client.ExitUsageError, code)
			require.False(t, resp.OK)
			require.Equal(t, "validation_error", resp.Error.Code)
			require.Contains(t, resp.Error.Message, argv[len(argv)-1])
			require.Zero(t, requests, "rejected before anything is requested")
		})
	}
}

func TestAliasList_AgentModeHasJSONKeys(t *testing.T) {
	isolatedConfig(t, envelopeTestConfig+"aliases:\n    wf: get workflows\n")

	env := runAgent(t, "alias", "list")

	require.JSONEq(t, `[{"name":"wf","expansion":"get workflows"}]`, string(env.Result))
	isolatedConfig(t, envelopeTestConfig)
	require.JSONEq(t, `[]`, string(runAgent(t, "alias", "list").Result))
}

// A failing verdict honours --jq and -o toon, as a passing one does.
func TestVerify_FailingVerdictKeepsJQAndFormat(t *testing.T) {
	const invalid = `{"valid":false,"notifications":[{"severity":"ERROR","message":"bad"}]}`

	code, resp, _ := runAgentAgainst(t, invalid, nil, "verify", "query", "fetch nope", "--jq", ".valid")
	require.Equal(t, 1, code)
	require.False(t, resp.OK)
	require.Equal(t, "verification_failed", resp.Error.Code)
	require.Equal(t, false, resp.Result, "--jq applies to the result")

	code, resp, _ = runAgentAgainst(t, invalid, nil, "verify", "query", "fetch nope", "-o", "toon")
	require.Equal(t, 1, code)
	require.False(t, resp.OK)
	toon, ok := resp.Result.(string)
	require.True(t, ok, "-o toon encodes the result as a TOON string, got %#v", resp.Result)
	require.Contains(t, toon, "valid: false")
}
