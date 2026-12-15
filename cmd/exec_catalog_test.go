package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/commands"
)

// execInputDependentOps are the exec commands whose safety operation depends on
// their input, so they declare none and the catalog keeps the verb's
// OperationCreate: `exec function` is a delete with --code and a create
// without, `exec api` takes the operation from the API's specification.
var execInputDependentOps = map[string]bool{
	"dtctl exec function": true,
	"dtctl exec api":      true,
}

// TestExecCatalogMatchesSafetyCalls guards #827 from both ends. In source, an
// exec constructor's markSafetyOperation must name the operation its
// setupWithSafety call passes, and a file's declarations must cover every
// operation its calls pass. In the catalog, every exec command reports what it
// declares, so `mutating`/`safety_operation` say whether it runs in a
// readonly context.
func TestExecCatalogMatchesSafetyCalls(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	scanned := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "exec_") || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, perr)
		scanned++

		fileCalls, fileMarks := map[string]bool{}, map[string]bool{}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			calls, marks := safetyOpsIn(fn)
			for _, op := range calls {
				fileCalls[op] = true
			}
			for _, op := range marks {
				fileMarks[op] = true
				for _, call := range calls {
					require.Equal(t, op, call, "%s: %s declares %s but its setupWithSafety passes %s", name, fn.Name.Name, op, call)
				}
			}
		}
		require.Equal(t, sortedOps(fileCalls), sortedOps(fileMarks),
			"%s: the operations its commands declare (markSafetyOperation) must be the ones they pass to setupWithSafety", name)
	}
	require.NotZero(t, scanned, "the scan found no exec files; it is not looking where the code is")

	listing := commands.Build(rootCmd)
	exec := listing.Verbs["exec"]
	require.NotNil(t, exec)

	execCmd, _, err := rootCmd.Find([]string{"exec"})
	require.NoError(t, err)
	for _, sub := range execCmd.Commands() {
		if sub.Name() == "help" {
			continue
		}
		checkExecCatalogEntry(t, exec, sub)
	}

	// The reproduction from the issue.
	hotspots := exec.Subcommands["profiling"].Subcommands["hotspots"]
	require.False(t, hotspots.Mutating)
	require.Equal(t, "OperationRead", hotspots.SafetyOp)
	require.NotEmpty(t, hotspots.RequiredScopes, "a leaf of a scope group reports the group's scopes")
}

// checkExecCatalogEntry compares c, and its subcommands, with what the catalog
// says about it under parent.
func checkExecCatalogEntry(t *testing.T, parent *commands.Verb, c *cobra.Command) {
	t.Helper()
	declared := c.Annotations[commands.SafetyOperationAnnotation]
	if declared == "" {
		require.True(t, execInputDependentOps[c.CommandPath()],
			"%s declares no safety operation: add markSafetyOperation to its constructor", c.CommandPath())
	}

	if node, ok := parent.Subcommands[c.Name()]; ok {
		want := declared
		if want == "" {
			want = commands.MutatingVerbs["exec"]
		}
		require.Equal(t, want, node.SafetyOp, "%s", c.CommandPath())
		require.Equal(t, want != "OperationRead", node.Mutating, "%s", c.CommandPath())
		for _, sub := range c.Commands() {
			if sub.Name() != "help" {
				checkExecCatalogEntry(t, node, sub)
			}
		}
		return
	}

	require.Contains(t, parent.Resources, c.Name(), "%s is in the catalog", c.CommandPath())
	if declared == "" {
		require.NotContains(t, parent.ResourceSafetyOps, c.Name(), "%s", c.CommandPath())
		return
	}
	require.Equal(t, declared, parent.ResourceSafetyOps[c.Name()], "%s", c.CommandPath())
}

// safetyOpsIn returns the safety.OperationX literals fn passes to
// setupWithSafety / setupWithSafetyAndPrinter, and to markSafetyOperation, in
// the catalog's spelling.
func safetyOpsIn(fn *ast.FuncDecl) (calls, marks []string) {
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 2 {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok {
			return true
		}
		sel, ok := call.Args[1].(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "safety" {
			return true
		}
		switch id.Name {
		case "setupWithSafety", "setupWithSafetyAndPrinter":
			calls = append(calls, sel.Sel.Name)
		case "markSafetyOperation":
			marks = append(marks, sel.Sel.Name)
		}
		return true
	})
	return calls, marks
}

func sortedOps(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
