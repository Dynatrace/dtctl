package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/resources/livedebugger"
)

// TestConfirmPromptsUseSharedHelpers guards #813: every confirmation prompt in
// internal/cmd/ goes through confirm, confirmDeletion or confirmDataDeletion, which
// write the question to stderr. A direct internal/prompt call is where a caller
// passed stdout and put the question in front of the -o json result.
func TestConfirmPromptsUseSharedHelpers(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)

	fset := token.NewFileSet()
	scanned := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "confirm.go" {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, perr)
		scanned++
		ast.Inspect(file, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if ok && pkg.Name == "prompt" && strings.HasPrefix(sel.Sel.Name, "Confirm") {
				t.Errorf("%s: calls prompt.%s directly — use confirm/confirmDeletion/confirmDataDeletion so the prompt goes to stderr",
					fset.Position(sel.Pos()), sel.Sel.Name)
			}
			return true
		})
	}
	require.NotZero(t, scanned, "the scan found no files; it is not looking where the code is")
}

func TestConfirmHelpersWriteOnlyToStderr(t *testing.T) {
	cases := map[string]struct {
		answer string
		ask    func(ctx context.Context) bool
	}{
		"confirm":             {"y\n", func(ctx context.Context) bool { return confirm(ctx, "Proceed?") }},
		"confirmDeletion":     {"y\n", func(ctx context.Context) bool { return confirmDeletion(ctx, "SLO", "my-slo", "id-1") }},
		"confirmDataDeletion": {"my-bucket\n", func(ctx context.Context) bool { return confirmDataDeletion(ctx, "bucket", "my-bucket") }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var out, errOut bytes.Buffer
			ctx := withInvocation(context.Background(), &invocation{
				stdin:  strings.NewReader(tc.answer),
				stdout: &out,
				stderr: &errOut,
			})
			require.True(t, tc.ask(ctx))
			require.Empty(t, out.String(), "a prompt must not reach stdout")
			require.NotEmpty(t, errOut.String(), "the prompt belongs on stderr")
		})
	}
}

// withBreakpointFlags sets the global flags the breakpoint delete helpers read
// and restores them when the test ends.
func withBreakpointFlags(t *testing.T, agent, dry bool) {
	t.Helper()
	origAgent, origDry, origPlain, origFormat := gFlags.agentMode, gFlags.dryRun, gFlags.plainMode, gFlags.outputFormat
	t.Cleanup(func() {
		gFlags.agentMode, gFlags.dryRun, gFlags.plainMode, gFlags.outputFormat = origAgent, origDry, origPlain, origFormat
	})
	gFlags.agentMode, gFlags.dryRun, gFlags.plainMode, gFlags.outputFormat = agent, dry, agent, "json"
}

// TestDeleteBreakpointRows_DryRunAgentIsOneEnvelope guards #812: a location
// matching several breakpoints used to print one envelope per breakpoint.
func TestDeleteBreakpointRows_DryRunAgentIsOneEnvelope(t *testing.T) {
	withBreakpointFlags(t, true, true)

	var out, errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{stdout: &out, stderr: &errOut, stdin: strings.NewReader("")})
	rows := []breakpointRow{
		{ID: "bp-1", Filename: "OrderController.java", Line: 306},
		{ID: "bp-2", Filename: "OrderController.java", Line: 306},
	}
	ops := breakpointDeleteOps{
		deleteOne: func(*livedebugger.Handler, string, string) (map[string]interface{}, error) {
			t.Fatal("a dry run must not delete")
			return nil, nil
		},
	}
	// yes=false: a dry run must not prompt either.
	require.NoError(t, runDeleteBreakpointRowsWithOps(ctx, nil, "ws", rows, false, false, ops))

	var resp struct {
		OK     bool `json:"ok"`
		Result struct {
			DryRun  bool              `json:"dry_run"`
			Verb    string            `json:"verb"`
			Details map[string]string `json:"details"`
			Message string            `json:"message"`
		} `json:"result"`
	}
	dec := json.NewDecoder(&out)
	require.NoError(t, dec.Decode(&resp))
	require.False(t, dec.More(), "stdout must hold exactly one envelope, got more after the first")
	require.True(t, resp.OK)
	require.True(t, resp.Result.DryRun)
	require.Equal(t, "delete", resp.Result.Verb)
	require.Equal(t, "bp-1,bp-2", resp.Result.Details["ids"])
	require.Contains(t, resp.Result.Message, "bp-1 (OrderController.java:306)")
	require.Contains(t, resp.Result.Message, "bp-2 (OrderController.java:306)")
	require.Empty(t, errOut.String(), "a dry run asks nothing")
}

// TestDeleteBreakpointRows_VerboseDumpGoesToStderr guards the second half of
// #813: the raw GraphQL response printed by --verbose preceded the envelope.
func TestDeleteBreakpointRows_VerboseDumpGoesToStderr(t *testing.T) {
	withBreakpointFlags(t, true, false)

	var out, errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{stdout: &out, stderr: &errOut})
	ops := breakpointDeleteOps{
		deleteOne: func(*livedebugger.Handler, string, string) (map[string]interface{}, error) {
			return map[string]interface{}{"data": map[string]interface{}{"deleteRuleV2": "bp-1"}}, nil
		},
	}
	rows := []breakpointRow{{ID: "bp-1", Filename: "A.java", Line: 10}}
	require.NoError(t, runDeleteBreakpointRowsWithOps(ctx, nil, "ws", rows, true, true, ops))

	var resp map[string]interface{}
	dec := json.NewDecoder(&out)
	require.NoError(t, dec.Decode(&resp))
	require.False(t, dec.More(), "stdout must hold only the envelope")
	require.NotContains(t, resp, "operation", "the GraphQL dump must not be what stdout decodes to")
	require.Contains(t, errOut.String(), `"operation": "deleteRuleV2"`)
}

// TestDeleteAllBreakpoints_DryRunAgentIsOneEnvelope: the --all dry run returns
// before the prompt (markPrompts lists dry-run for the whole command), prints
// one envelope and deletes nothing.
func TestDeleteAllBreakpoints_DryRunAgentIsOneEnvelope(t *testing.T) {
	withBreakpointFlags(t, true, true)

	var out, errOut bytes.Buffer
	ctx := withInvocation(context.Background(), &invocation{stdout: &out, stderr: &errOut, stdin: strings.NewReader("")})
	rows := []breakpointRow{
		{ID: "bp-1", Filename: "A.java", Line: 1},
		{ID: "bp-2", Filename: "B.java", Line: 2},
	}
	ops := breakpointDeleteOps{
		deleteAll: func(*livedebugger.Handler, string) (map[string]interface{}, error) {
			t.Fatal("a dry run must not delete")
			return nil, nil
		},
	}
	// yes=false and an empty stdin: a prompt would read EOF and cancel.
	require.NoError(t, runDeleteAllBreakpointsWithOps(ctx, nil, "ws", rows, false, false, ops))

	var resp struct {
		OK     bool `json:"ok"`
		Result struct {
			DryRun  bool              `json:"dry_run"`
			Details map[string]string `json:"details"`
		} `json:"result"`
	}
	dec := json.NewDecoder(&out)
	require.NoError(t, dec.Decode(&resp))
	require.False(t, dec.More(), "stdout must hold exactly one envelope")
	require.True(t, resp.OK)
	require.True(t, resp.Result.DryRun)
	require.Equal(t, "2", resp.Result.Details["count"])
	require.Empty(t, errOut.String(), "a dry run asks nothing")
}
