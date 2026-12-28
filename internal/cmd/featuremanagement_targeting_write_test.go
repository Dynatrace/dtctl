package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// fmWriteServer is a Feature Management backend with one feature's targeting
// in the production stage. It counts the targeting writes it receives.
type fmWriteServer struct {
	*httptest.Server
	puts []map[string]any
}

func newFMWriteServer(t *testing.T) *fmWriteServer {
	t.Helper()
	s := &fmWriteServer{}
	feature := sdkfm.BasePath + "/projects/checkout/features/new-checkout"
	ft := map[string]any{
		"projectKey": "checkout", "featureKey": "new-checkout", "releaseStageKey": "production",
		"enabled": true, "version": 4,
		"targeting": map[string]any{"rules": []any{
			map[string]any{"id": "6f1c2b9e-0000-4000-8000-000000000001", "serve": []any{map[string]any{"variantKey": "on", "percentage": 100}}},
		}},
	}
	mux := http.NewServeMux()
	mux.HandleFunc(feature, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.FeatureDetails{Key: "new-checkout", Variants: []sdkfm.Variant{{Key: "on"}, {Key: "off"}}})
	})
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ProjectDetails{Key: "checkout"})
	})
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout/release-stages", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ReleaseStageList{Items: []sdkfm.ReleaseStageDetails{{Key: "production", Type: "PRODUCTION"}}})
	})
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout/context-attributes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ContextAttributeList{})
	})
	mux.HandleFunc(feature+"/release-stage-targeting/production", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			var sent map[string]any
			_ = json.Unmarshal(body, &sent)
			s.puts = append(s.puts, sent)
			ft["enabled"], ft["targeting"] = sent["enabled"], sent["targeting"]
			ft["version"] = ft["version"].(int) + 1
		}
		_ = json.NewEncoder(w).Encode(ft)
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

// runFMWrite runs one fm write command against srv in a context at level,
// with --project checkout, and returns its stdout.
func runFMWrite(t *testing.T, srv *fmWriteServer, level config.SafetyLevel, group *cobra.Command, args ...string) (string, error) {
	t.Helper()
	return runFMWriteWith(t, srv, level, nil, group, args...)
}

// runFMWriteWith is runFMWrite with a change to the saved config, such as a
// configured apply hook.
func runFMWriteWith(t *testing.T, srv *fmWriteServer, level config.SafetyLevel, change func(*config.Config), group *cobra.Command, args ...string) (string, error) {
	t.Helper()
	setupPlatformCmdTest(t, srv.Server, "json")
	// The shell running the tests may be an AI agent's, which turns agent mode
	// on by detection; these tests read the plain -o json result.
	origNoAgent, origDryRun := gFlags.noAgent, gFlags.dryRun
	t.Cleanup(func() { gFlags.noAgent, gFlags.dryRun = origNoAgent, origDryRun })
	gFlags.noAgent = true
	// A dry-run test elsewhere in the package may leave the flag set; these
	// tests exercise the real writes.
	gFlags.dryRun = false
	cfg, err := LoadConfig()
	require.NoError(t, err)
	cur, err := cfg.CurrentContextObj()
	require.NoError(t, err)
	cfg.SetContextWithOptions(cfg.CurrentContext, cur.Environment, "", &config.ContextOptions{SafetyLevel: level})
	if change != nil {
		change(cfg)
	}
	require.NoError(t, cfg.SaveTo(cfgFile(context.Background())))

	group.SetArgs(append(args, "--project", "checkout"))
	group.SilenceUsage, group.SilenceErrors = true, true
	var runErr error
	out := capturePlatformStdout(t, func() { _, runErr = group.ExecuteC() })
	return out, runErr
}

func TestFMTargetingWrites_SafetyLevels(t *testing.T) {
	writes := []struct {
		name  string
		group func() *cobra.Command
		args  []string
	}{
		{"create", newCreateFMCmd, []string{"targeting-rule", "new-checkout", "-s", "production", "--variant", "off", "--position", "1"}},
		{"update", newUpdateFMCmd, []string{"targeting-rule", "new-checkout", "1", "-s", "production", "--variant", "off"}},
		{"delete", newDeleteFMCmd, []string{"feature-targeting-rule", "new-checkout", "1", "-s", "production"}},
		{"disable", newDisableFMCmd, []string{"feature-targeting", "new-checkout", "-s", "production"}},
	}
	for _, w := range writes {
		for _, level := range []config.SafetyLevel{config.SafetyLevelReadOnly, config.SafetyLevelReadWriteMine} {
			t.Run(w.name+" refused at "+string(level), func(t *testing.T) {
				srv := newFMWriteServer(t)
				_, err := runFMWrite(t, srv, level, w.group(), w.args...)
				require.Error(t, err)
				require.Empty(t, srv.puts, "a refused write reached the server")
			})
		}
		t.Run(w.name+" allowed at readwrite-all", func(t *testing.T) {
			srv := newFMWriteServer(t)
			_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, w.group(), w.args...)
			require.NoError(t, err)
			require.Len(t, srv.puts, 1)
		})
	}
}

func TestFMTargetingWrites_RequireTheStage(t *testing.T) {
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newEnableFMCmd(), "feature-targeting", "new-checkout")
	require.ErrorContains(t, err, "--stage is required")
	require.Empty(t, srv.puts)
}

func TestFMDisable_ResultAndNoOp(t *testing.T) {
	srv := newFMWriteServer(t)
	out, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDisableFMCmd(), "feature-targeting", "new-checkout", "-s", "production")
	require.NoError(t, err)
	var res fmTargetingWrite
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	require.True(t, res.Changed)
	require.Equal(t, "disable", res.Action)
	require.False(t, res.Targeting.Enabled)
	require.Equal(t, "6f1c2b9e-0000-4000-8000-000000000001", res.Targeting.Targeting.Rules[0].ID)

	out, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDisableFMCmd(), "feature-targeting", "new-checkout", "-s", "production")
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	require.False(t, res.Changed, "disabling a disabled stage must be a no-op")
	require.Len(t, srv.puts, 1)
}

func TestFMDeleteAll_NeedsConfirmationWithoutATerminal(t *testing.T) {
	origPlain := plainMode(context.Background())
	t.Cleanup(func() { gFlags.plainMode = origPlain })
	gFlags.plainMode = true

	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "targeting-rule", "new-checkout", "-s", "production", "--all")
	require.ErrorContains(t, err, "pass -y to confirm")
	require.Empty(t, srv.puts)

	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "targeting-rule", "new-checkout", "-s", "production", "--all", "-y")
	require.NoError(t, err)
	require.Len(t, srv.puts, 1)
	rules := srv.puts[0]["targeting"].(map[string]any)["rules"].([]any)
	require.Empty(t, rules)
	require.Equal(t, true, srv.puts[0]["enabled"], "--all must leave enabled as read")
}

func TestFMUpdate_NeedsSomethingToChange(t *testing.T) {
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), "targeting-rule", "new-checkout", "1", "-s", "production")
	require.Error(t, err)
	require.True(t, strings.HasPrefix(err.Error(), "nothing to update"), err.Error())
}

// Positions number from 1 on every rule command, and the old flags are gone.
func TestFMTargetingRule_OneBasedPositions(t *testing.T) {
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "targeting-rule", "new-checkout", "0", "-s", "production")
	require.ErrorContains(t, err, "positions are 1 to 1")
	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newCreateFMCmd(), "targeting-rule", "new-checkout", "-s", "production", "--variant", "off", "--position", "0")
	require.ErrorContains(t, err, "positions number from 1")
	_, err = runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newDeleteFMCmd(), "targeting-rule", "new-checkout", "1", "-s", "production", "--all")
	require.ErrorContains(t, err, "not both")
	require.Empty(t, srv.puts)

	out, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newCreateFMCmd(), "targeting-rule", "new-checkout", "-s", "production", "--variant", "off", "--position", "2")
	require.NoError(t, err)
	var res fmTargetingWrite
	require.NoError(t, json.Unmarshal([]byte(out), &res), out)
	require.NotNil(t, res.Position)
	require.Equal(t, 2, *res.Position, "the result reports the position from 1")

	for _, gone := range [][]string{
		{"targeting-rule", "new-checkout", "1", "-s", "production", "--move-position", "1"},
		{"targeting-rule", "new-checkout", "1", "-s", "production", "--version", "4", "--name", "x"},
		{"targeting-rule", "new-checkout", "-s", "production", "--rule", "1", "--name", "x"},
	} {
		_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(), gone...)
		require.ErrorContains(t, err, "unknown flag", gone)
	}
}

// The API's 404 for a stage that does not exist names its targeting entity;
// the command names the stage.
func TestFMTargetingWrites_UnknownStage(t *testing.T) {
	srv := newFMWriteServer(t)
	_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newEnableFMCmd(), "feature-targeting", "new-checkout", "-s", "nope")
	require.ErrorContains(t, err, `release stage "nope" not found in project checkout (stages: production)`)
	require.True(t, errors.Is(err, httpclient.ErrNotFound), "not a not-found: %v", err)
}

func TestFMUpdateRule_ClearConditionsCombinesOnlyWithAdd(t *testing.T) {
	for _, flag := range []string{"--remove-condition", "--add-condition-values", "--remove-condition-values"} {
		srv := newFMWriteServer(t)
		_, err := runFMWrite(t, srv, config.SafetyLevelReadWriteAll, newUpdateFMCmd(),
			"targeting-rule", "new-checkout", "1", "-s", "production", "--clear-conditions", flag, "country = us")
		require.ErrorContains(t, err, "--clear-conditions combines only with --add-condition", flag)
		require.Empty(t, srv.puts)
	}
}

// A flag spelled as other tools spell it names the one the command has.
func TestFMUpdateRule_FlagHints(t *testing.T) {
	update := newUpdateFMCmd()
	leaf, _, err := update.Find([]string{"feature-targeting-rule"})
	require.NoError(t, err)
	for flag, want := range map[string]string{"move-position": "move-to", "version": "expected-version"} {
		fe := adviseFlag(leaf, flag)
		require.NotNil(t, fe, flag)
		require.Equal(t, want, fe.Suggestion.Value)
	}
}

// A created rule shadowed by a catch-all above it gets the fix with the
// warning: move it there, or place it with --position next time.
func TestFMCreateRule_ShadowedWarningNamesTheFix(t *testing.T) {
	c := newCreateFMTargetingRuleCmd()
	c.Flags().String(fmProjectFlag, "", "")
	require.NoError(t, c.Flags().Set(fmProjectFlag, "checkout"))
	rules := []featuremanagement.TargetingRule{{ID: "6f1c2b9e-1"}, {ID: "a93d07e1-2"}}
	res := &featuremanagement.TargetingWriteResult{
		Targeting: &featuremanagement.FeatureTargeting{FeatureKey: "new-checkout", ReleaseStageKey: "production"},
		Position:  1, RuleID: "a93d07e1-2",
		Warnings: featuremanagement.ShadowedRules(rules),
	}
	res.Targeting.Targeting.Rules = rules
	adviseShadowedNewRule(c, res)
	require.Equal(t, []string{"rule 2 will not be evaluated: rule 1 matches all requests; move it above with " +
		"'dtctl update fm feature-targeting-rule new-checkout a93d07e1-2 -s production --project checkout --move-to 1', or create it with --position 1 next time"}, res.Warnings)
	require.Equal(t, "rule 2 (a93d07e1-2)", fullRuleRef(res.Position, res.RuleID))
}

// advisedAPIError is an API failure that carries its own advice.
type advisedAPIError struct{ api *httpclient.APIError }

func (e advisedAPIError) Error() string { return e.api.Error() }

func (e advisedAPIError) Unwrap() error { return e.api }

func (advisedAPIError) Suggestions() []string { return []string{"retry with --expected-version 1"} }

// An error that explains an API failure keeps its advice in the envelope in
// place of the generic advice for the status ("use 'dtctl apply'").
func TestErrorToDetail_AdvisedAPIError(t *testing.T) {
	d := errorToDetail(context.Background(), advisedAPIError{httpclient.NewAPIError(http.StatusConflict, "conflict", "")})
	require.Equal(t, "conflict", d.Code)
	require.Equal(t, []string{"retry with --expected-version 1"}, d.Suggestions)
}
