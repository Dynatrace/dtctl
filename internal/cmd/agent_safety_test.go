package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/config"
)

const agentSafetyTestConfig = `current-context: prod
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

const agentSafetyTestEnv = "https://abc12345.apps.dynatrace.com"

// pinAgentSafetyVersion makes the run see dtctl version v, so the tests do not
// change meaning when the tree's version reaches the enforcement release.
func pinAgentSafetyVersion(t *testing.T, v string) {
	t.Helper()
	prev := agentSafetyVersion
	agentSafetyVersion = func() string { return v }
	t.Cleanup(func() { agentSafetyVersion = prev })
}

func storedSafetyLevel(t *testing.T, name string) config.SafetyLevel {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("DTCTL_CONFIG"))
	require.NoError(t, err)
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	nc, err := cfg.GetContext(name)
	require.NoError(t, err)
	return nc.Context.SafetyLevel
}

type agentSuccessEnvelope struct {
	OK      bool `json:"ok"`
	Context struct {
		Warnings []string `json:"warnings"`
	} `json:"context"`
}

func parseAgentSuccess(t *testing.T, out string) agentSuccessEnvelope {
	t.Helper()
	var env agentSuccessEnvelope
	require.NoError(t, json.Unmarshal([]byte(out), &env), "stdout is not one envelope:\n%s", out)
	require.True(t, env.OK)
	return env
}

func TestAgentSafetyOutsideAgentChangesNothing(t *testing.T) {
	isolatedConfig(t, agentSafetyTestConfig)
	pinAgentSafetyVersion(t, agentSafetyEnforcedIn)
	t.Setenv(envAgentSafety, "strict")

	code, _ := captureRun(t, []string{"ctx", "set", "prod", "--safety-level", "dangerously-unrestricted"}, RunOptions{})
	require.Zero(t, code)
	require.Equal(t, config.SafetyLevelDangerouslyUnrestricted, storedSafetyLevel(t, "prod"))

	code, _ = captureRun(t, []string{"ctx", "set", "new", "--environment", agentSafetyTestEnv}, RunOptions{})
	require.Zero(t, code)
	require.Empty(t, storedSafetyLevel(t, "new"), "a new context keeps the normal default")
}

func TestAgentSafetyWarnsBeforeEnforcement(t *testing.T) {
	isolatedConfig(t, agentSafetyTestConfig)
	pinAgentSafetyVersion(t, agentSafetyDeprecatedSince)

	code, out := captureRun(t, []string{"ctx", "set", "prod", "--safety-level", "readwrite-all", "--agent"}, RunOptions{})
	require.Zero(t, code)
	env := parseAgentSuccess(t, out)
	require.Len(t, env.Context.Warnings, 1)
	require.Contains(t, env.Context.Warnings[0], "will be refused from "+agentSafetyEnforcedIn)
	require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "prod"))

	code, out = captureRun(t, []string{"config", "set-context", "new", "--environment", agentSafetyTestEnv, "--agent"}, RunOptions{})
	require.Zero(t, code)
	env = parseAgentSuccess(t, out)
	require.Len(t, env.Context.Warnings, 1)
	require.Contains(t, env.Context.Warnings[0], "without --safety-level gets readonly")
	require.Empty(t, storedSafetyLevel(t, "new"))
}

func TestAgentSafetyRefusesRaise(t *testing.T) {
	tests := []struct {
		name    string
		version string
		strict  bool
		args    []string
	}{
		{"enforcement release", agentSafetyEnforcedIn, false, []string{"--agent"}},
		{"later release", "v1.0.0", false, []string{"--agent"}},
		{"strict before enforcement", agentSafetyDeprecatedSince, true, []string{"--agent"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolatedConfig(t, agentSafetyTestConfig)
			pinAgentSafetyVersion(t, tt.version)
			if tt.strict {
				t.Setenv(envAgentSafety, "strict")
			}

			args := append([]string{"ctx", "set", "prod", "--safety-level", "readwrite-mine"}, tt.args...)
			code, out := captureRun(t, args, RunOptions{})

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

// TestAgentSafetyIgnoresAgentOptOut: --no-agent and -o choose the output
// shape; under a detected agent they do not switch the guard off.
func TestAgentSafetyIgnoresAgentOptOut(t *testing.T) {
	for _, extra := range [][]string{{"--no-agent"}, {"-o", "table"}} {
		t.Run(extra[0], func(t *testing.T) {
			isolatedConfig(t, agentSafetyTestConfig)
			pinAgentSafetyVersion(t, agentSafetyEnforcedIn)
			t.Setenv("CLAUDECODE", "1")

			args := append([]string{"config", "set-context", "staging", "--safety-level", "dangerously-unrestricted"}, extra...)
			code, _ := captureRun(t, args, RunOptions{})

			require.NotZero(t, code)
			require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "staging"))
		})
	}
}

func TestAgentSafetyAllowsLoweringAndKeeping(t *testing.T) {
	isolatedConfig(t, agentSafetyTestConfig)
	pinAgentSafetyVersion(t, agentSafetyEnforcedIn)

	for _, level := range []string{"readwrite-all", "readwrite-mine", "readonly"} {
		code, out := captureRun(t, []string{"ctx", "set", "staging", "--safety-level", level, "--agent"}, RunOptions{})
		require.Zero(t, code, out)
		require.Empty(t, parseAgentSuccess(t, out).Context.Warnings)
		require.Equal(t, config.SafetyLevel(level), storedSafetyLevel(t, "staging"))
	}

	code, out := captureRun(t, []string{"ctx", "set", "staging", "--description", "no level change", "--agent"}, RunOptions{})
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "staging"))
}

func TestAgentSafetyNewContextDefaultsReadonly(t *testing.T) {
	isolatedConfig(t, agentSafetyTestConfig)
	pinAgentSafetyVersion(t, agentSafetyEnforcedIn)

	code, out := captureRun(t, []string{"ctx", "set", "new", "--environment", agentSafetyTestEnv, "--agent"}, RunOptions{})
	require.Zero(t, code, out)
	env := parseAgentSuccess(t, out)
	require.Len(t, env.Context.Warnings, 1)
	require.Contains(t, env.Context.Warnings[0], "gets safety level readonly")
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "new"))

	code, out = captureRun(t, []string{"ctx", "set", "explicit", "--environment", agentSafetyTestEnv, "--safety-level", "readwrite-all", "--agent"}, RunOptions{})
	require.Zero(t, code, out)
	require.Equal(t, config.SafetyLevelReadWriteAll, storedSafetyLevel(t, "explicit"))
}

func TestAgentSafetyAuthLoginRefusesRaise(t *testing.T) {
	isolatedConfig(t, agentSafetyTestConfig)
	pinAgentSafetyVersion(t, agentSafetyEnforcedIn)

	code, out := captureRun(t, []string{"auth", "login", "--context", "prod", "--safety-level", "readwrite-all", "--agent"}, RunOptions{})

	require.NotZero(t, code)
	require.Equal(t, "safety_blocked", parseErrorEnvelope(t, out).Error.Code)
	require.Equal(t, config.SafetyLevelReadOnly, storedSafetyLevel(t, "prod"))
}

func TestAgentSafetyConfigInitDefaultsReadonly(t *testing.T) {
	isolatedConfig(t, "contexts: []\n")
	pinAgentSafetyVersion(t, agentSafetyEnforcedIn)
	dir := t.TempDir()
	t.Chdir(dir)

	code, out := captureRun(t, []string{"config", "init", "--agent"}, RunOptions{})
	require.Zero(t, code, out)

	data, err := os.ReadFile(filepath.Join(dir, config.LocalConfigName))
	require.NoError(t, err)
	var cfg config.Config
	require.NoError(t, yaml.Unmarshal(data, &cfg))
	require.Equal(t, config.SafetyLevelReadOnly, cfg.Contexts[0].Context.SafetyLevel)
}

func TestVersionAtLeast(t *testing.T) {
	tests := []struct {
		v    string
		want bool
	}{
		{"0.52.9", false},
		{"0.53.0", true},
		{"v0.53.1", true},
		{"0.54.0-rc.1", true},
		{"1.0.0", true},
		{"dev", false},
		{"", false},
	}
	for _, tt := range tests {
		require.Equal(t, tt.want, versionAtLeast(tt.v, "0.53.0"), tt.v)
	}
}
