package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/commands"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// withScopeState overrides grantedScopesFunc and the relevant global flags for a
// test, restoring them afterwards.
func withScopeState(t *testing.T, check, agent bool, format string, granted []string, known bool) {
	t.Helper()
	origCheck, origAgent, origFormat, origFunc := gFlags.checkScopes, agentMode(context.Background()), outputFormat(context.Background()), grantedScopesFunc
	gFlags.checkScopes, gFlags.agentMode, gFlags.outputFormat = check, agent, format
	grantedScopesFunc = func(context.Context) ([]string, bool) { return granted, known }
	t.Cleanup(func() {
		gFlags.checkScopes, gFlags.agentMode, gFlags.outputFormat, grantedScopesFunc = origCheck, origAgent, origFormat, origFunc
	})
}

// captureStdout runs fn while capturing everything written to os.Stdout.
func captureScopeStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	require.NoError(t, err)
	os.Stdout = w
	done := make(chan string, 1)
	go func() {
		var buf bytes.Buffer
		_, _ = io.Copy(&buf, r)
		done <- buf.String()
	}()
	fn()
	_ = w.Close()
	os.Stdout = orig
	return <-done
}

func TestSubtractScopes(t *testing.T) {
	got := subtractScopes(
		[]string{"a", "b", "c"},
		[]string{"b"},
	)
	require.Equal(t, []string{"a", "c"}, got)

	require.Empty(t, subtractScopes([]string{"a"}, []string{"a", "x"}))
	require.Empty(t, subtractScopes(nil, []string{"a"}))
}

// TestMutatingCommandsUseRunE guards the auto-preflight's coverage: it wraps
// only commands with a non-nil RunE (see installScopePreflight). A mutating
// command implemented with Run instead of RunE would silently bypass the
// scope preflight, so fail the build if one ever appears.
func TestMutatingCommandsUseRunE(t *testing.T) {
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		// Only runnable leaves matter.
		if c.Run == nil && c.RunE == nil {
			return
		}
		verb, _ := verbResource(c)
		if _, mutating := commands.MutatingVerbs[verb]; !mutating {
			return
		}
		require.Nil(t, c.Run,
			"mutating command %q uses Run; it must use RunE so installScopePreflight covers it", c.CommandPath())
		require.NotNil(t, c.RunE,
			"mutating command %q has no RunE; the scope preflight cannot wrap it", c.CommandPath())
	}
	walk(rootCmd)
}

func TestVerbResource(t *testing.T) {
	cases := []struct {
		args     []string
		wantVerb string
		wantRes  string
	}{
		{[]string{"delete", "workflow"}, "delete", "workflow"},
		{[]string{"get", "workflows"}, "get", "workflows"},
		{[]string{"query"}, "query", ""},
		{[]string{"wait", "query"}, "wait", "query"},
	}
	for _, c := range cases {
		cmd, _, err := rootCmd.Find(c.args)
		require.NoError(t, err, "find %v", c.args)
		verb, res := verbResource(cmd)
		require.Equal(t, c.wantVerb, verb, "verb for %v", c.args)
		require.Equal(t, c.wantRes, res, "resource for %v", c.args)
	}
}

func TestRequiredScopesFor(t *testing.T) {
	got, req := requiredScopesFor("delete", "workflow")
	require.Equal(t, scopeRequirementKnown, req)
	require.Equal(t, []string{"automation:workflows:write"}, got)

	got, req = requiredScopesFor("get", "workflows")
	require.Equal(t, scopeRequirementKnown, req)
	require.Equal(t, []string{"automation:workflows:read"}, got)

	// DQL verbs carry flat scopes at the verb level.
	got, req = requiredScopesFor("query", "")
	require.Equal(t, scopeRequirementKnown, req)
	require.Contains(t, got, "storage:logs:read")

	got, req = requiredScopesFor("wait", "query")
	require.Equal(t, scopeRequirementKnown, req)
	require.Contains(t, got, "storage:logs:read")

	// Local commands have no scope requirement.
	_, req = requiredScopesFor("ctx", "set")
	require.Equal(t, scopeRequirementNone, req)

	// `exec api` can reach any endpoint the environment publishes, each declaring
	// its own scope, so the catalog cannot hold the answer. This must be a distinct
	// verdict from "needs nothing" — see TestComputeScopeVerdict.
	_, req = requiredScopesFor("exec", "api")
	require.Equal(t, scopeRequirementPerCall, req)
}

// TestBucketCommandsRequireBucketDefinitionScopes holds the bucket commands to
// the scopes their endpoints declare: /platform/storage/management/v1/
// bucket-definitions takes storage:bucket-definitions:*, not the
// storage:buckets:* scopes a query or an ingest needs for a bucket's data.
// delete bucket also reads, because it gets the bucket before it deletes it.
func TestBucketCommandsRequireBucketDefinitionScopes(t *testing.T) {
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"get", "buckets"}, []string{"storage:bucket-definitions:read"}},
		{[]string{"describe", "bucket"}, []string{"storage:bucket-definitions:read"}},
		{[]string{"create", "bucket"}, []string{"storage:bucket-definitions:write"}},
		{[]string{"delete", "bucket"}, []string{"storage:bucket-definitions:delete", "storage:bucket-definitions:read"}},
	} {
		cmd, _, err := rootCmd.Find(c.args)
		require.NoError(t, err, "find %v", c.args)
		got, req := requiredScopesFor(verbResource(cmd))
		require.Equal(t, scopeRequirementKnown, req, "%v", c.args)
		require.Equal(t, c.want, got, "%v", c.args)
	}
}

// TestBucketCommandsFitTheLoginScopesOfEveryLevelThatAllowsThem holds login to
// the bucket commands: for every safety level, a bucket command the level
// allows must find all its required scopes in the scopes that level's login
// requests. Otherwise the safety check lets the command run and the API
// refuses it. create and delete use the operation each passes to
// setupWithSafety; get and describe run without a safety check, so
// OperationRead stands for "allowed at every level".
func TestBucketCommandsFitTheLoginScopesOfEveryLevelThatAllowsThem(t *testing.T) {
	bucketCommands := []struct {
		args []string
		op   safety.Operation
	}{
		{[]string{"get", "buckets"}, safety.OperationRead},
		{[]string{"describe", "bucket"}, safety.OperationRead},
		{[]string{"create", "bucket"}, safety.OperationCreate},
		{[]string{"delete", "bucket"}, safety.OperationDeleteBucket},
	}
	for _, level := range config.ValidSafetyLevels() {
		checker := safety.NewCheckerWithLevel("test", level)
		login := map[string]bool{}
		for _, s := range auth.GetScopesForSafetyLevel(level) {
			login[s] = true
		}
		for _, c := range bucketCommands {
			if !checker.Check(c.op, safety.OwnershipUnknown).Allowed {
				continue
			}
			cmd, _, err := rootCmd.Find(c.args)
			require.NoError(t, err, "find %v", c.args)
			required, req := requiredScopesFor(verbResource(cmd))
			require.Equal(t, scopeRequirementKnown, req, "%v", c.args)
			for _, s := range required {
				assert.True(t, login[s], "%s allows %v, but its login does not request %s", level, c.args, s)
			}
		}
	}
}

func TestComputeScopeVerdict(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		withScopeState(t, true, false, "json", []string{"automation:workflows:write", "x"}, true)
		r := computeScopeVerdict(context.Background(), "delete", "workflow", []string{"automation:workflows:write"}, nil, scopeRequirementKnown)
		require.Equal(t, scopeStatusOK, r.Status)
		require.Empty(t, r.MissingScopes)
	})

	t.Run("insufficient", func(t *testing.T) {
		withScopeState(t, true, false, "json", []string{"automation:workflows:read"}, true)
		r := computeScopeVerdict(context.Background(), "delete", "workflow", []string{"automation:workflows:write"}, nil, scopeRequirementKnown)
		require.Equal(t, scopeStatusInsufficient, r.Status)
		require.Equal(t, []string{"automation:workflows:write"}, r.MissingScopes)
		require.NotEmpty(t, r.Suggestions)
	})

	t.Run("unknown", func(t *testing.T) {
		withScopeState(t, true, false, "json", nil, false)
		r := computeScopeVerdict(context.Background(), "delete", "workflow", []string{"automation:workflows:write"}, nil, scopeRequirementKnown)
		require.Equal(t, scopeStatusUnknown, r.Status)
		require.Empty(t, r.GrantedScopes)
		require.NotEmpty(t, r.Suggestions)
	})

	t.Run("no scopes required", func(t *testing.T) {
		withScopeState(t, true, false, "json", nil, false)
		r := computeScopeVerdict(context.Background(), "ctx", "set", nil, nil, scopeRequirementNone)
		require.Equal(t, scopeStatusOK, r.Status)
		require.Empty(t, r.RequiredScopes)
	})

	// A per-call requirement must not borrow the "no scopes required" verdict. The
	// two are indistinguishable to a caller reading `status: ok` — and for the one
	// command that can reach any endpoint the environment publishes, an ok verdict
	// that checked nothing is an assurance dtctl has no basis to give.
	t.Run("per-call requirement is unknown, never ok", func(t *testing.T) {
		withScopeState(t, true, false, "json", []string{"automation:workflows:write"}, true)
		r := computeScopeVerdict(context.Background(), "exec", "api", nil, nil, scopeRequirementPerCall)
		require.Equal(t, scopeStatusUnknown, r.Status,
			"a check that did not happen must not report ok")
		require.Empty(t, r.RequiredScopes)
		require.NotEmpty(t, r.Suggestions, "an unknown verdict must say how to find the answer")
		require.Contains(t, strings.Join(r.Suggestions, "\n"), "describe api")
	})

	// apply reads its resource kinds from the file, so a verdict on the command
	// line has nothing to check. Before the requirement existed, apply resolved
	// to the verb alone and was told "no platform scopes required".
	t.Run("input-dependent requirement is unknown, never ok", func(t *testing.T) {
		withScopeState(t, true, false, "json", []string{"automation:workflows:write"}, true)
		r := computeScopeVerdict(context.Background(), "apply", "", nil, nil, scopeRequirementInputDependent)
		require.Equal(t, scopeStatusUnknown, r.Status,
			"a check that did not happen must not report ok")
		require.Empty(t, r.RequiredScopes)
		require.Contains(t, strings.Join(r.Suggestions, "\n"), "input file")
	})
}

// TestRequiredScopesIn_DevelopmentVerbs: a development-tier verb is not in
// the shared catalog, which is built from a fresh tree, so its scopes come from
// the catalog of the tree it is attached to, as they did before the shared
// catalog existed.
func TestRequiredScopesIn_DevelopmentVerbs(t *testing.T) {
	applyDevelopmentRegistration(map[string]bool{config.DevelopmentAll: true})
	t.Cleanup(func() { applyDevelopmentRegistration(nil) })

	listing := commands.Build(rootCmd)
	seen := 0
	for _, dc := range developmentCommands {
		if dc.cmd.Parent() != rootCmd {
			continue
		}
		verb := dc.cmd.Name()
		v, ok := listing.Verbs[verb]
		require.True(t, ok, "%s is attached but not in the singleton's catalog", verb)
		seen++
		for resource, want := range v.RequiredScopesByResource {
			got, _ := requiredScopesIn(rootCmd, verb, resource)
			assert.Equal(t, want, got, "%s %s", verb, resource)
		}
		got, _ := requiredScopesIn(rootCmd, verb, "")
		if len(v.RequiredScopes) > 0 {
			assert.Equal(t, v.RequiredScopes, got, verb)
		}
	}
	require.NotZero(t, seen, "no development-tier verb attached; the test checks nothing")
}

// TestScopesForInvocation_InputDependentCommands holds the commands whose
// resource kind comes from their input file to the input-dependent
// requirement, end to end through --check-scopes.
func TestScopesForInvocation_InputDependentCommands(t *testing.T) {
	for _, argv := range [][]string{
		{"apply", "-f", "dashboard.yaml"},
		{"diff", "-f", "dashboard.yaml"},
	} {
		t.Run(argv[0], func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(append(argv, "--check-scopes", "--agent"), RunOptions{
				Concurrent: true,
				Session:    &Session{EnvironmentURL: "https://env.example.test", Token: "dt0c01.T.T"},
				Stdout:     &stdout,
				Stderr:     &stderr,
			})
			require.Equal(t, 0, code, "stderr: %s", stderr.String())
			var envelope struct {
				Result ScopeCheckResult `json:"result"`
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &envelope), "stdout: %s", stdout.String())
			require.Equal(t, scopeStatusUnknown, envelope.Result.Status)
		})
	}
}

// TestExecSLORequiresSLORead holds exec slo to the scope its endpoints
// declare: evaluation:start and evaluation:poll take slo:slos:read and read
// no objective template.
func TestExecSLORequiresSLORead(t *testing.T) {
	got, req := requiredScopesFor("exec", "slo")
	require.Equal(t, scopeRequirementKnown, req)
	require.Equal(t, []string{"slo:slos:read"}, got)
}

func TestScopePreflight_CheckScopes_OKSkipsAndPrints(t *testing.T) {
	withScopeState(t, true, false, "json", []string{"automation:workflows:write"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	var skip bool
	var preErr error
	out := captureScopeStdout(t, func() { skip, preErr = scopePreflight(cmd, nil) })

	require.True(t, skip, "command body must be skipped")
	require.NoError(t, preErr)

	var res ScopeCheckResult
	require.NoError(t, json.Unmarshal([]byte(out), &res))
	require.Equal(t, scopeStatusOK, res.Status)
	require.Equal(t, "delete", res.Verb)
	require.Equal(t, "workflow", res.Resource)
}

func TestScopePreflight_CheckScopes_MissingExitsNonZero(t *testing.T) {
	withScopeState(t, true, false, "json", []string{"automation:workflows:read"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	var skip bool
	var preErr error
	_ = captureScopeStdout(t, func() { skip, preErr = scopePreflight(cmd, nil) })

	require.True(t, skip)
	var silent *silentExitError
	require.ErrorAs(t, preErr, &silent)
	require.Equal(t, client.ExitPermissionError, silent.code)
}

func TestScopePreflight_AgentBlocksMutatingWhenMissing(t *testing.T) {
	withScopeState(t, false, true, "json", []string{"automation:workflows:read"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	var scopeErr *ScopeError
	require.ErrorAs(t, preErr, &scopeErr)
	require.Equal(t, []string{"automation:workflows:write"}, scopeErr.Missing)

	// And it maps to the insufficient_scope envelope + ExitPermissionError.
	detail := errorToDetail(context.Background(), preErr)
	require.Equal(t, "insufficient_scope", detail.Code)
	require.Equal(t, []string{"automation:workflows:write"}, detail.MissingScopes)
	require.Equal(t, client.ExitPermissionError, exitCodeForError(preErr))
}

func TestScopePreflight_AgentProceedsWhenScopePresent(t *testing.T) {
	withScopeState(t, false, true, "json", []string{"automation:workflows:write"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	require.NoError(t, preErr, "command should proceed when scope is present")
}

func TestScopePreflight_AgentProceedsWhenUnknown(t *testing.T) {
	// Opaque token: granted scopes not introspectable -> do not block.
	withScopeState(t, false, true, "json", nil, false)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	require.NoError(t, preErr)
}

func TestScopePreflight_AgentIgnoresReadVerbs(t *testing.T) {
	// get is non-mutating: agent auto-preflight must not block it even if a
	// (hypothetical) scope were missing.
	withScopeState(t, false, true, "json", []string{}, true)
	cmd, _, err := rootCmd.Find([]string{"get", "workflows"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	require.NoError(t, preErr)
}

func TestScopePreflight_CheckScopes_AgentWrapsOKInEnvelope(t *testing.T) {
	// --check-scopes in agent mode must emit the standard {ok,result,context}
	// envelope, not a bare verdict object.
	withScopeState(t, true, true, "json", []string{"automation:workflows:write"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	var skip bool
	var preErr error
	out := captureScopeStdout(t, func() { skip, preErr = scopePreflight(cmd, nil) })
	require.True(t, skip)
	require.NoError(t, preErr)

	var resp struct {
		OK     bool             `json:"ok"`
		Result ScopeCheckResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &resp))
	require.True(t, resp.OK)
	require.Equal(t, scopeStatusOK, resp.Result.Status)
	require.Equal(t, "delete", resp.Result.Verb)
}

func TestScopePreflight_CheckScopes_AgentMissingUsesErrorEnvelope(t *testing.T) {
	// --check-scopes in agent mode with a missing scope must route through the
	// ScopeError path: insufficient_scope error envelope + ExitPermissionError,
	// identical to the auto-preflight contract.
	withScopeState(t, true, true, "json", []string{"automation:workflows:read"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	var scopeErr *ScopeError
	require.ErrorAs(t, preErr, &scopeErr)
	require.Equal(t, []string{"automation:workflows:write"}, scopeErr.Missing)

	detail := errorToDetail(context.Background(), preErr)
	require.Equal(t, "insufficient_scope", detail.Code)
	require.Equal(t, client.ExitPermissionError, exitCodeForError(preErr))
}

func TestScopePreflight_DisabledIsNoOp(t *testing.T) {
	withScopeState(t, false, false, "json", []string{"automation:workflows:read"}, true)
	cmd, _, err := rootCmd.Find([]string{"delete", "workflow"})
	require.NoError(t, err)

	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	require.NoError(t, preErr)
}

// withFlagSet sets a flag on one of rootCmd's real commands for the duration of
// a test and restores it afterwards. rootCmd is shared package state, so a flag
// left set here would silently change the requirement every later test resolves.
func withFlagSet(t *testing.T, cmd *cobra.Command, name, value string) {
	t.Helper()
	f := cmd.Flags().Lookup(name)
	require.NotNil(t, f, "flag %q is not registered on %q", name, cmd.CommandPath())
	// A list flag's Set appends, and its String() does not parse back, so it
	// is replaced and restored as a list.
	if sv, ok := f.Value.(pflag.SliceValue); ok {
		orig, origChanged := sv.GetSlice(), f.Changed
		require.NoError(t, sv.Replace(strings.Split(value, ",")))
		f.Changed = true
		t.Cleanup(func() {
			require.NoError(t, sv.Replace(orig))
			f.Changed = origChanged
		})
		return
	}
	origValue, origChanged := f.Value.String(), f.Changed
	require.NoError(t, cmd.Flags().Set(name, value))
	t.Cleanup(func() {
		require.NoError(t, f.Value.Set(origValue))
		f.Changed = origChanged
	})
}

func TestScopesForInvocation_FlagAddsScope(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"get", "dashboards"})
	require.NoError(t, err)

	base, req := scopesForInvocation(cmd, "get", "dashboards")
	require.Equal(t, scopeRequirementKnown, req)
	require.NotContains(t, base, "document:documents:admin",
		"a plain get dashboards does not use admin access")

	// --admin-access lists documents as their effective owner. Without
	// document:documents:admin the API answers 403 "Insufficient permissions to
	// request admin-access", so the scope is a certainty whenever the flag is set.
	withFlagSet(t, cmd, "admin-access", "true")
	got, req := scopesForInvocation(cmd, "get", "dashboards")
	require.Equal(t, scopeRequirementKnown, req)
	require.Contains(t, got, "document:documents:admin")
	require.Subset(t, got, base, "flag scopes are additive, not a replacement")
}

func TestScopesForInvocation_FlagOffAddsNothing(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"get", "dashboards"})
	require.NoError(t, err)
	base, _ := scopesForInvocation(cmd, "get", "dashboards")

	// An explicit --admin-access=false is a set flag that is nonetheless off; it
	// must be treated like omitting it.
	withFlagSet(t, cmd, "admin-access", "false")
	got, _ := scopesForInvocation(cmd, "get", "dashboards")
	require.Equal(t, base, got)
}

// TestScopesForInvocation_FlagValueSelectsScopes: a `<flag>=<value>` entry
// applies only to that value. `share --environment link` works on environment
// shares; `--environment public` only sets isPrivate, so demanding the
// environment-share scopes there would block a call that does not need them.
func TestScopesForInvocation_FlagValueSelectsScopes(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"share", "document"})
	require.NoError(t, err)
	base, _ := scopesForInvocation(cmd, "share", "document")

	withFlagSet(t, cmd, "environment", "public")
	got, _ := scopesForInvocation(cmd, "share", "document")
	require.Equal(t, base, got)

	withFlagSet(t, cmd, "environment", "link")
	got, _ = scopesForInvocation(cmd, "share", "document")
	require.Contains(t, got, "document:environment-shares:write")
	require.Subset(t, got, base)

	// --environment is a list: link counts wherever it appears in it.
	withFlagSet(t, cmd, "environment", "public,link")
	got, _ = scopesForInvocation(cmd, "share", "document")
	require.Contains(t, got, "document:environment-shares:write")
}

// TestScopesForInvocation_WorkflowAdminAccess pins #700: the workflow
// commands' --admin-access sends adminAccess=true, which the Automation API
// refuses with 403 "Only admins can request admin access." unless the token
// carries automation:workflows:admin.
func TestScopesForInvocation_WorkflowAdminAccess(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"edit", "workflow"})
	require.NoError(t, err)

	base, req := scopesForInvocation(cmd, "edit", "workflow")
	require.Equal(t, scopeRequirementKnown, req)
	require.NotContains(t, base, auth.WorkflowAdminScope,
		"a plain edit workflow does not use admin access")

	withFlagSet(t, cmd, "admin-access", "true")
	got, req := scopesForInvocation(cmd, "edit", "workflow")
	require.Equal(t, scopeRequirementKnown, req)
	require.Contains(t, got, auth.WorkflowAdminScope)
	require.Subset(t, got, base, "flag scopes are additive, not a replacement")
}

func TestScopesForInvocation_UnlistedCommandIsUnchanged(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"delete", "slo"})
	require.NoError(t, err)
	got, req := scopesForInvocation(cmd, "delete", "slo")
	want, wantReq := requiredScopesFor("delete", "slo")
	require.Equal(t, want, got)
	require.Equal(t, wantReq, req)
}

// TestCopilotChatRequiresConversationScope holds exec copilot, which runs a
// call itself, to its own scope although its resource is not in the verb's
// resource list; a group that only asks for a subcommand stays scope-free.
func TestCopilotChatRequiresConversationScope(t *testing.T) {
	for args, want := range map[string][]string{
		"exec copilot": {"davis-copilot:conversations:execute"},
		"create aws":   nil,
		"get gcp":      nil,
	} {
		cmd, _, err := rootCmd.Find(strings.Fields(args))
		require.NoError(t, err, args)
		verb, resource := verbResource(cmd)
		got, req := scopesForInvocation(cmd, verb, resource)
		if want == nil {
			require.Equal(t, scopeRequirementNone, req, args)
			continue
		}
		require.Equal(t, scopeRequirementKnown, req, args)
		require.Equal(t, want, got, args)
	}
}

// TestCopilotSkillsRequireTheirOwnScope holds the CoPilot skills under exec
// copilot to the scope each operation declares, not the conversation scope
// of their parent: --check-scopes finds a command nested below a resource by
// its whole path.
func TestCopilotSkillsRequireTheirOwnScope(t *testing.T) {
	for skill, want := range map[string]string{
		"nl2dql":          "davis-copilot:nl2dql:execute",
		"dql2nl":          "davis-copilot:dql2nl:execute",
		"document-search": "davis-copilot:document-search:execute",
	} {
		cmd, _, err := rootCmd.Find([]string{"exec", "copilot", skill})
		require.NoError(t, err, skill)
		verb, resource := verbResource(cmd)
		got, req := scopesForInvocation(cmd, verb, resource)
		require.Equal(t, scopeRequirementKnown, req, skill)
		require.Equal(t, []string{want}, got, skill)
	}
}

func TestScopePreflight_FlagScopeReachesTheVerdict(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"get", "dashboards"})
	require.NoError(t, err)

	// A token with the read scope only is sufficient for get dashboards...
	withScopeState(t, true, true, "json", []string{"document:documents:read"}, true)
	out := captureScopeStdout(t, func() {
		skip, preErr := scopePreflight(cmd, nil)
		require.True(t, skip)
		require.NoError(t, preErr)
	})
	require.Contains(t, out, `"status":"ok"`)

	// ...and insufficient for the same command with --admin-access.
	withFlagSet(t, cmd, "admin-access", "true")
	skip, preErr := scopePreflight(cmd, nil)
	require.False(t, skip)
	var scopeErr *ScopeError
	require.ErrorAs(t, preErr, &scopeErr)
	require.Equal(t, []string{"document:documents:admin"}, scopeErr.Missing)
}

func TestFlagScopeRequirementsAreWellFormed(t *testing.T) {
	for key, byFlag := range flagScopeRequirements {
		path := strings.Fields(key)
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err, "key %q does not resolve to a command", key)
		require.Equal(t, "dtctl "+key, cmd.CommandPath(),
			"key %q must name the leaf command exactly, not an alias or a parent", key)

		// scopesForInvocation only augments a catalog-known requirement, so an
		// entry on a command without one would be silently dropped.
		verb, resource := verbResource(cmd)
		_, req := requiredScopesFor(verb, resource)
		require.Equal(t, scopeRequirementKnown, req,
			"%q has no catalog scopes, so a flag scope on it would never be reported", key)

		for flagKey, scopes := range byFlag {
			name, _, _ := strings.Cut(flagKey, "=")
			require.NotNil(t, cmd.Flags().Lookup(name),
				"%q has no flag %q — the flag was renamed or removed", key, name)
			require.NotEmpty(t, scopes, "%q flag %q lists no scopes", key, name)
		}
	}
}

// TestFlagScopesAreRequestedAtLogin guards #375: `--admin-access` needed
// document:documents:admin, the preflight knew it, and yet no safety level asked
// for it at `dtctl auth login` — so an OAuth session could never carry it, however
// the user's IAM policy was set up. A flag scope that no login requests is a flag
// that cannot work with OAuth at all.
func TestFlagScopesAreRequestedAtLogin(t *testing.T) {
	requested := map[string]bool{}
	for _, level := range []config.SafetyLevel{
		config.SafetyLevelReadOnly,
		config.SafetyLevelReadWriteMine,
		config.SafetyLevelReadWriteAll,
		config.SafetyLevelDangerouslyUnrestricted,
	} {
		for _, s := range auth.GetScopesForSafetyLevel(level) {
			requested[s] = true
		}
	}
	for key, byFlag := range flagScopeRequirements {
		for name, scopes := range byFlag {
			for _, scope := range scopes {
				require.True(t, requested[scope],
					"%q --%s needs %q, but no safety level requests it at login", key, name, scope)
			}
		}
	}
}

// TestCommandScopesAreWellFormed holds auth.CommandScopes: every key names a
// command of the tree, and every safety level that allows the command's
// operation requests all of its scopes and its flags' scopes at login.
// Otherwise a user of that level logs in, runs the command, and the scope
// check refuses it. No key may name a resource with alternative scopes: an
// alternative stands in for the resource's scopes, which such a command does
// not require, so alternativesForInvocation would accept it wrongly.
func TestCommandScopesAreWellFormed(t *testing.T) {
	root := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root
	paths := map[string]bool{}
	walkCommands(root, func(c *cobra.Command) {
		if verb, resource := verbResource(c); resource != "" {
			paths[verb+" "+resource] = true
			paths[verb+" "+strings.TrimSuffix(resource, "s")] = true
		}
	})
	operations := map[string]safety.Operation{
		"":                safety.OperationRead,
		"OperationCreate": safety.OperationCreate,
		"OperationUpdate": safety.OperationUpdate,
		"OperationDelete": safety.OperationDelete,
	}
	levels := []config.SafetyLevel{
		config.SafetyLevelReadOnly,
		config.SafetyLevelReadWriteMine,
		config.SafetyLevelReadWriteAll,
		config.SafetyLevelDangerouslyUnrestricted,
	}
	for key, scopes := range auth.CommandScopes {
		require.True(t, paths[key], "auth.CommandScopes names %q, which is not a command", key)
		verb, resource, _ := strings.Cut(key, " ")
		op, ok := operations[commands.MutatingVerbs[verb]]
		require.True(t, ok, "%q: no operation for verb %q", key, verb)
		require.Empty(t, auth.AlternativeScopesForResource(resource, auth.AccessForVerb(verb, commands.MutatingVerbs[verb])),
			"%q: its resource has alternative scopes, which would satisfy the command in place of its own", key)
		for _, flagScopes := range flagScopeRequirements[key] {
			scopes = append(slices.Clone(scopes), flagScopes...)
		}
		for _, level := range levels {
			if !safety.NewCheckerWithLevel("test", level).Check(op, safety.OwnershipOwn).Allowed {
				continue
			}
			requested := map[string]bool{}
			for _, s := range auth.GetScopesForSafetyLevel(level) {
				requested[s] = true
			}
			for _, scope := range scopes {
				require.True(t, requested[scope], "%q is allowed at %s and needs %q, but login at %s does not request it", key, level, scope, level)
			}
		}
	}
}

// TestCommandScopesReachTheCatalog holds that a command with an
// auth.CommandScopes entry reports that entry as its requirement, in the
// catalog and so in --check-scopes, in place of its resource's scopes.
func TestCommandScopesReachTheCatalog(t *testing.T) {
	for _, c := range []struct {
		verb, resource string
		want           []string
	}{
		{"verify", "analyzer", []string{"davis:analyzers:execute"}},
		{"share", "dashboard", []string{"document:direct-shares:read", "document:direct-shares:write", "document:documents:read"}},
		{"unshare", "notebook", []string{"document:direct-shares:read", "document:documents:read"}},
	} {
		got, req := requiredScopesFor(c.verb, c.resource)
		require.Equal(t, scopeRequirementKnown, req, "%s %s", c.verb, c.resource)
		require.ElementsMatch(t, c.want, got, "%s %s", c.verb, c.resource)
	}
}

// TestUnshareScopesFollowItsFlags holds that unshare requires the direct-share
// scope its flags use: removing recipients writes the share, --all deletes it.
// The agent-mode preflight refuses a mutating command on a missing required
// scope, so requiring both would refuse a call that needs only one.
func TestUnshareScopesFollowItsFlags(t *testing.T) {
	base := []string{"document:direct-shares:read", "document:documents:read"}
	for _, c := range []struct {
		flag, value, extra string
	}{
		{"all", "true", "document:direct-shares:delete"},
		{"user", "user-id", "document:direct-shares:write"},
		{"group", "group-id", "document:direct-shares:write"},
	} {
		root := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root
		cmd, _, err := root.Find([]string{"unshare", "notebook"})
		require.NoError(t, err)
		require.NoError(t, cmd.Flags().Set(c.flag, c.value))
		got, req := scopesForInvocation(cmd, "unshare", "notebook")
		require.Equal(t, scopeRequirementKnown, req, "--%s", c.flag)
		require.ElementsMatch(t, append(slices.Clone(base), c.extra), got, "--%s", c.flag)
	}
}

// TestLoginScopeAdvice_ProjectLoginLeavesTheScopeOut: in a project directory
// the login requests only the scopes of the enforced level that the token's
// global binding requests too. For a scope it leaves out, "log in again" is
// advice that never works: every login there leaves it out again.
func TestLoginScopeAdvice_ProjectLoginLeavesTheScopeOut(t *testing.T) {
	const (
		envURL  = "https://abc12345.apps.dynatrace.com"
		leftOut = "storage:user.events:read" // readonly requests it, readwrite-mine does not
		kept    = "storage:logs:read"        // both request it
	)
	load := func(t *testing.T, bound, declared config.SafetyLevel) *config.Config {
		t.Helper()
		setupLoginProject(t,
			loginConfigYAML("prod", loginTestContext{"prod", envURL, "prod-oauth", bound}),
			loginConfigYAML("project", loginTestContext{"project", envURL, "prod-oauth", declared}))
		cfg, err := config.Load()
		if err != nil {
			t.Fatalf("load: %v", err)
		}
		if !cfg.IsLocal() {
			t.Fatal("the project config was not picked up")
		}
		return cfg
	}

	t.Run("a scope the login leaves out", func(t *testing.T) {
		cfg := load(t, config.SafetyLevelReadWriteMine, config.SafetyLevelReadOnly)
		advice := strings.Join(loginScopeAdvice(cfg, []string{leftOut}), "\n")
		if strings.Contains(advice, "run 'dtctl auth login' again") {
			t.Errorf("the advice says to log in again:\n%s", advice)
		}
		want := `OAuth login: in this project directory 'dtctl auth login' does not request ` + leftOut + `, because the global binding of token "prod-oauth" (readwrite-mine) does not. Logging in again here does not add it`
		if advice != want {
			t.Errorf("advice = %q\nwant     %q", advice, want)
		}
	})

	t.Run("a left-out scope next to a requested one names the left-out one only", func(t *testing.T) {
		cfg := load(t, config.SafetyLevelReadWriteMine, config.SafetyLevelReadOnly)
		advice := strings.Join(loginScopeAdvice(cfg, []string{kept, leftOut}), "\n")
		if !strings.Contains(advice, "does not request "+leftOut+",") || strings.Contains(advice, "run 'dtctl auth login' again") {
			t.Errorf("advice = %q", advice)
		}
	})

	t.Run("a scope the login requests", func(t *testing.T) {
		cfg := load(t, config.SafetyLevelReadWriteMine, config.SafetyLevelReadOnly)
		advice := strings.Join(loginScopeAdvice(cfg, []string{kept}), "\n")
		if !strings.Contains(advice, "run 'dtctl auth login' again") {
			t.Errorf("advice = %q, want the log-in-again advice", advice)
		}
	})

	t.Run("under a readonly binding nothing is left out", func(t *testing.T) {
		cfg := load(t, config.SafetyLevelReadOnly, config.SafetyLevelReadOnly)
		advice := strings.Join(loginScopeAdvice(cfg, []string{leftOut}), "\n")
		if !strings.Contains(advice, "run 'dtctl auth login' again") {
			t.Errorf("advice = %q, want the log-in-again advice", advice)
		}
	})

	t.Run("a scope the level does not request keeps its own advice", func(t *testing.T) {
		cfg := load(t, config.SafetyLevelReadWriteMine, config.SafetyLevelReadOnly)
		advice := strings.Join(loginScopeAdvice(cfg, []string{"document:documents:write"}), "\n")
		if !strings.Contains(advice, `the readonly safety level of context "project" does not request document:documents:write`) {
			t.Errorf("advice = %q", advice)
		}
	})
}
