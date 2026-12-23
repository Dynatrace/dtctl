package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/aidetect"
	"github.com/Dynatrace/dtctl/internal/config"
)

const agentSafetyTestEnv = "https://abc12345.apps.dynatrace.com"

// agentSafetyTestConfig returns a config with a readonly context prod and a
// readwrite-all context staging; preference is preferences.agent-safety.
func agentSafetyTestConfig(preference string) string {
	s := `current-context: prod
contexts:
  - name: prod
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: prod-token
      safety-level: readonly
  - name: staging
    context:
      environment: https://abc12345.apps.dynatrace.com
      token-ref: staging-token
      safety-level: readwrite-all
`
	if preference != "" {
		s += "preferences:\n  agent-safety: " + preference + "\n"
	}
	return s
}

// setupAgentSafety writes the test config and sets DTCTL_AGENT_SAFETY to env
// ("" leaves it unset, so the config decides).
func setupAgentSafety(t *testing.T, preference, env string) {
	t.Helper()
	isolatedConfig(t, agentSafetyTestConfig(preference))
	t.Setenv(envAgentSafety, env)
}

// runAgentSafety runs one invocation and returns its exit code, stdout and
// stderr.
func runAgentSafety(t *testing.T, argv ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(argv, RunOptions{Stdout: &out, Stderr: &errOut})
	return code, out.String(), errOut.String()
}

func storedSafetyLevel(t *testing.T, name string) config.SafetyLevel {
	t.Helper()
	cfg := storedConfig(t)
	nc, err := cfg.GetContext(name)
	require.NoError(t, err)
	return nc.Context.SafetyLevel
}

func storedConfig(t *testing.T) config.Config {
	t.Helper()
	data, err := os.ReadFile(os.Getenv(config.EnvConfig))
	require.NoError(t, err)
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	return cfg
}

// TestAgentSafetyIsOffByDefault: without the opt-in, an agent raises a level
// and creates a context exactly as before, and nothing is said about it.
func TestAgentSafetyIsOffByDefault(t *testing.T) {
	for _, preference := range []string{"", "off"} {
		t.Run("preference="+preference, func(t *testing.T) {
			setupAgentSafety(t, preference, "")

			code, out, stderr := runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "dangerously-unrestricted", "--agent")
			require.Zero(t, code, out)
			require.NotContains(t, out, "warnings")
			require.NotContains(t, stderr, "agent safety")
			require.Equal(t, config.SafetyLevelDangerouslyUnrestricted, storedSafetyLevel(t, "prod"))

			code, out, stderr = runAgentSafety(t, "ctx", "set", "new", "--environment", agentSafetyTestEnv, "--agent")
			require.Zero(t, code, out)
			require.NotContains(t, stderr, "agent safety")
			require.Empty(t, storedSafetyLevel(t, "new"), "a new context keeps the normal default")
		})
	}
}

// TestAgentSafetyOutsideAgentChangesNothing: the opt-in concerns commands an
// agent runs; the user's own are unaffected.
func TestAgentSafetyOutsideAgentChangesNothing(t *testing.T) {
	setupAgentSafety(t, "strict", "strict")

	code, out, _ := runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "dangerously-unrestricted")
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelDangerouslyUnrestricted, storedSafetyLevel(t, "prod"))

	code, out, _ = runAgentSafety(t, "ctx", "set", "new", "--environment", agentSafetyTestEnv)
	require.Zero(t, code, out)
	require.Empty(t, storedSafetyLevel(t, "new"))
}

func TestAgentSafetyRefusesRaise(t *testing.T) {
	tests := []struct {
		name, preference, env string
	}{
		{"environment variable", "", "strict"},
		{"config preference", "strict", ""},
		{"variable is case-insensitive", "", "Strict"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupAgentSafety(t, tt.preference, tt.env)

			code, out, _ := runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "readwrite-mine", "--agent")

			require.NotZero(t, code)
			env := parseErrorEnvelope(t, out)
			require.Equal(t, "safety_blocked", env.Error.Code)
			require.Contains(t, env.Error.Message, "from readonly to readwrite-mine")
			require.Len(t, env.Error.Suggestions, 1)
			require.Contains(t, env.Error.Suggestions[0], "dtctl ctx set prod --safety-level readwrite-mine")
			require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "prod"))
		})
	}
}

// TestAgentSafetyVariableOverridesConfig: DTCTL_AGENT_SAFETY decides when it
// is set, in both directions.
func TestAgentSafetyVariableOverridesConfig(t *testing.T) {
	setupAgentSafety(t, "strict", "off")
	code, out, _ := runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "readwrite-all", "--agent")
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "prod"))

	setupAgentSafety(t, "off", "strict")
	code, out, _ = runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "readwrite-all", "--agent")
	require.NotZero(t, code)
	require.Equal(t, "safety_blocked", parseErrorEnvelope(t, out).Error.Code)
}

// TestAgentSafetyRejectsUnknownVariableValue: a mistyped value would
// otherwise turn the guard off without a word.
func TestAgentSafetyRejectsUnknownVariableValue(t *testing.T) {
	setupAgentSafety(t, "", "strcit")

	code, out, _ := runAgentSafety(t, "ctx", "set", "prod", "--safety-level", "readwrite-all", "--agent")

	require.NotZero(t, code)
	env := parseErrorEnvelope(t, out)
	require.Equal(t, "validation_error", env.Error.Code)
	require.Contains(t, env.Error.Message, envAgentSafety)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "prod"))
}

// TestAgentSafetyIgnoresAgentOptOut: --no-agent and -o choose the output
// shape; under a detected agent they do not switch the guard off.
func TestAgentSafetyIgnoresAgentOptOut(t *testing.T) {
	for _, extra := range [][]string{{"--no-agent"}, {"-o", "table"}} {
		t.Run(extra[0], func(t *testing.T) {
			setupAgentSafety(t, "", "strict")
			t.Setenv("CLAUDECODE", "1")

			args := append([]string{"config", "set-context", "staging", "--safety-level", "dangerously-unrestricted"}, extra...)
			code, _, _ := runAgentSafety(t, args...)

			require.NotZero(t, code)
			require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "staging"))
		})
	}
}

func TestAgentSafetyAllowsLoweringAndKeeping(t *testing.T) {
	setupAgentSafety(t, "", "strict")

	for _, level := range []string{"readwrite-all", "readwrite-mine", "readonly"} {
		code, out, _ := runAgentSafety(t, "ctx", "set", "staging", "--safety-level", level, "--agent")
		require.Zero(t, code, out)
		require.Equal(t, config.SafetyLevel(level), storedSafetyLevel(t, "staging"))
	}

	code, out, _ := runAgentSafety(t, "ctx", "set", "staging", "--description", "no level change", "--agent")
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "staging"))
}

func TestAgentSafetyNewContextDefaultsReadonly(t *testing.T) {
	setupAgentSafety(t, "", "strict")

	code, out, stderr := runAgentSafety(t, "ctx", "set", "new", "--environment", agentSafetyTestEnv, "--agent")
	require.Zero(t, code, out)
	require.Contains(t, stderr, `Context "new" gets safety level readonly`)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "new"))

	code, out, _ = runAgentSafety(t, "ctx", "set", "explicit", "--environment", agentSafetyTestEnv, "--safety-level", "readwrite-all", "--agent")
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "explicit"))
}

func TestAgentSafetyAuthLoginRefusesRaise(t *testing.T) {
	setupAgentSafety(t, "", "strict")

	code, out, _ := runAgentSafety(t, "auth", "login", "--context", "prod", "--safety-level", "readwrite-all", "--agent")

	require.NotZero(t, code)
	require.Equal(t, "safety_blocked", parseErrorEnvelope(t, out).Error.Code)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "prod"))
}

// TestAgentSafetyAuthLoginKeepsASharedTokensScopes: a login that agent safety
// gives readonly must not replace the token of a more permissive context with
// a readonly one. A token of its own, or no peer that loses scopes, is fine.
func TestAgentSafetyAuthLoginKeepsASharedTokensScopes(t *testing.T) {
	t.Run("shared with a more permissive context", func(t *testing.T) {
		setupAgentSafety(t, "", "strict")
		built := stubBrowserLogin(t, nil)

		code, out, _ := runAgentSafety(t, "auth", "login", "--context", "new", "--environment", agentSafetyTestEnv, "--token-name", "staging-token", "--agent")

		require.NotZero(t, code)
		env := parseErrorEnvelope(t, out)
		require.Equal(t, "safety_blocked", env.Error.Code)
		require.Contains(t, env.Error.Message, `token "staging-token"`)
		require.Contains(t, env.Error.Message, `"staging"`)
		require.NotEmpty(t, env.Error.Suggestions)
		require.Contains(t, env.Error.Suggestions[0], "--token-name <new-token-name>")
		require.Empty(t, *built, "refused before the OAuth flow starts")
		cfg := storedConfig(t)
		_, err := cfg.GetContext("new")
		require.Error(t, err, "no context is written")
	})

	t.Run("shared with a readonly context", func(t *testing.T) {
		setupAgentSafety(t, "", "strict")
		built := stubBrowserLogin(t, nil)

		code, out, _ := runAgentSafety(t, "auth", "login", "--context", "new", "--environment", agentSafetyTestEnv, "--token-name", "prod-token", "--agent")

		require.Zero(t, code, out)
		require.Len(t, *built, 1)
		require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "new"))
	})

	t.Run("a token of its own", func(t *testing.T) {
		setupAgentSafety(t, "", "strict")
		built := stubBrowserLogin(t, nil)

		code, out, _ := runAgentSafety(t, "auth", "login", "--context", "new", "--environment", agentSafetyTestEnv, "--agent")

		require.Zero(t, code, out)
		require.Len(t, *built, 1)
		require.Equal(t, config.SafetyLevelReadOnly, (*built)[0].SafetyLevel)
		require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "new"))
	})

	t.Run("an explicit level is the caller's choice", func(t *testing.T) {
		setupAgentSafety(t, "", "strict")
		built := stubBrowserLogin(t, nil)

		code, out, _ := runAgentSafety(t, "auth", "login", "--context", "new", "--environment", agentSafetyTestEnv, "--token-name", "staging-token", "--safety-level", "readonly", "--agent")

		require.Zero(t, code, out)
		require.Len(t, *built, 1)
	})
}

func TestAgentSafetyConfigInitDefaultsReadonly(t *testing.T) {
	isolatedConfig(t, "contexts: []\n")
	t.Setenv(envAgentSafety, "strict")
	dir := t.TempDir()
	t.Chdir(dir)

	code, out, _ := runAgentSafety(t, "config", "init", "--agent")
	require.Zero(t, code, out)

	data, err := os.ReadFile(filepath.Join(dir, config.LocalConfigName))
	require.NoError(t, err)
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	require.Equal(t, config.SafetyLevelReadOnly, cfg.Contexts[0].Context.SafetyLevel)
}

func TestAgentSafetyConfigSet(t *testing.T) {
	t.Run("turns it on", func(t *testing.T) {
		setupAgentSafety(t, "", "")
		code, out, _ := runAgentSafety(t, "config", "set", agentSafetyConfigKey, "strict", "--agent")
		require.Zero(t, code, out)
		require.Equal(t, "strict", storedConfig(t).Preferences.AgentSafety)
	})

	t.Run("an agent cannot turn it off", func(t *testing.T) {
		setupAgentSafety(t, "strict", "")
		code, out, _ := runAgentSafety(t, "config", "set", agentSafetyConfigKey, "off", "--agent")
		require.NotZero(t, code)
		require.Equal(t, "safety_blocked", parseErrorEnvelope(t, out).Error.Code)
		require.Equal(t, "strict", storedConfig(t).Preferences.AgentSafety)
	})

	t.Run("the user can turn it off", func(t *testing.T) {
		setupAgentSafety(t, "strict", "")
		code, out, _ := runAgentSafety(t, "config", "set", agentSafetyConfigKey, "off")
		require.Zero(t, code, out)
		require.Equal(t, "off", storedConfig(t).Preferences.AgentSafety)
	})

	t.Run("an unknown value is refused", func(t *testing.T) {
		setupAgentSafety(t, "", "")
		code, out, _ := runAgentSafety(t, "config", "set", agentSafetyConfigKey, "on", "--agent")
		require.NotZero(t, code)
		require.Equal(t, "validation_error", parseErrorEnvelope(t, out).Error.Code)
		require.Empty(t, storedConfig(t).Preferences.AgentSafety)
	})
}

// TestAgentSafetyProjectConfigCannotTurnItOff: in a project directory strict
// in the global config holds, whatever the .dtctl.yaml says.
func TestAgentSafetyProjectConfigCannotTurnItOff(t *testing.T) {
	global := loginConfigYAML("prod", loginTestContext{"prod", agentSafetyTestEnv, "prod-oauth", config.SafetyLevelReadOnly}) +
		"preferences:\n  agent-safety: strict\n"
	project := loginConfigYAML("project", loginTestContext{"project", agentSafetyTestEnv, "prod-oauth", config.SafetyLevelReadOnly}) +
		"preferences:\n  agent-safety: \"off\"\n"
	localPath := setupLoginProject(t, global, project)
	for _, v := range aidetect.EnvVars() {
		t.Setenv(v, "")
	}
	t.Setenv(envAgentSafety, "")

	code, out, _ := runAgentSafety(t, "ctx", "set", "project", "--safety-level", "readwrite-all", "--agent")

	require.NotZero(t, code)
	require.Equal(t, "safety_blocked", parseErrorEnvelope(t, out).Error.Code)
	data, err := os.ReadFile(localPath)
	require.NoError(t, err)
	require.NotContains(t, string(data), "readwrite-all")
}
