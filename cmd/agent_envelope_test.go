package cmd

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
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
