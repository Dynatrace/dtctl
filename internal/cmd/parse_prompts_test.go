package cmd

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

// TestPromptCallSitesAreKnown pins the places internal/cmd/ asks for confirmation on
// stdin. A command that asks reads stdin, so Parse has to report it as
// RequiresInput (markPrompts); a new call site fails here until the command
// that reaches it is declared and the site is listed.
func TestPromptCallSitesAreKnown(t *testing.T) {
	known := map[string]string{
		"auth.go:authConfirmFunc": "auth login's consent prompt: asks only when stdin is a terminal file, which a service never has, and auth is blocked in the engine",
		"usage.go:runUsageReset":  "usage reset --yes",
		"featuremanagement_targeting_write.go:newDeleteFMTargetingRuleCmd": "delete fm feature-targeting-rule --all --yes",
		"featuremanagement_write.go:confirmFMDelete":                       "delete fm <resource> --yes",
		"featuremanagement_write.go:confirmFMDataDeletion":                 "delete fm project|release-stage|sdk-key --yes",
		"create_breakpoints.go:newCreateBreakpointCmd":                     "--yes",
		"update_breakpoints.go:newUpdateBreakpointCmd":                     "--yes",
		"delete_breakpoints.go:runDeleteAllBreakpointsWithOps":             "delete breakpoint --yes",
		"delete_breakpoints.go:runDeleteBreakpointRowsWithOps":             "delete breakpoint --yes",
		"get_anomalydetector.go:newDeleteAnomalyDetectorCmd":               "--yes",
		"get_apps.go:newDeleteAppCmd":                                      "--yes",
		"get_buckets.go:newDeleteBucketCmd":                                "--yes",
		"get_documents.go:newDeleteDashboardCmd":                           "--yes",
		"get_documents.go:newDeleteNotebookCmd":                            "--yes",
		"get_documents.go:newDeleteTrashCmd":                               "--yes",
		"get_documents.go:newDeleteDocumentCmd":                            "--yes",
		"get_edgeconnects.go:newDeleteEdgeConnectCmd":                      "--yes",
		"get_lookups.go:newDeleteLookupCmd":                                "--yes",
		"get_notifications.go:newDeleteNotificationCmd":                    "--yes",
		"get_scheduling_rules.go:newDeleteSchedulingRuleCmd":               "--yes",
		"get_segments.go:newDeleteSegmentCmd":                              "--yes",
		"get_settings.go:newDeleteSettingsCmd":                             "--yes",
		"get_slos.go:newDeleteSLOCmd":                                      "--yes",
		"get_workflows.go:newDeleteWorkflowCmd":                            "--yes",
		"restore.go:newRestoreWorkflowCmd":                                 "--yes",
		"restore.go:newRestoreDashboardCmd":                                "--yes",
		"restore.go:newRestoreNotebookCmd":                                 "--yes",
		"restore.go:newRestoreDocumentCmd":                                 "--yes",
		"restore.go:newRestoreTrashCmd":                                    "--yes or --force",
	}
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	fset := token.NewFileSet()
	found := map[string]bool{}
	for _, name := range files {
		// confirm.go holds the helpers themselves; their callers are the sites.
		if strings.HasSuffix(name, "_test.go") || name == "confirm.go" {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err)
		for _, decl := range f.Decls {
			ast.Inspect(decl, func(n ast.Node) bool {
				var at ast.Node
				switch n := n.(type) {
				case *ast.CallExpr:
					if isConfirmCall(n) {
						at = n
					}
				case *ast.ValueSpec:
					// A hook bound to a helper (authConfirmFunc = confirm)
					// asks wherever it is called.
					for _, v := range n.Values {
						if isConfirmHelper(v) {
							at = v
						}
					}
				}
				if at == nil {
					return true
				}
				site := name + ":" + declName(decl, at.Pos())
				found[site] = true
				if _, ok := known[site]; !ok {
					t.Errorf("%q: %s asks for confirmation", site, fset.Position(at.Pos()))
				}
				return true
			})
		}
	}
	for site := range known {
		if !found[site] {
			t.Errorf("%s no longer asks for confirmation: remove its entry", site)
		}
	}
}

// isConfirmCall reports whether call asks for confirmation: one of the internal/cmd/
// helpers in confirm.go, or internal/prompt directly (which
// TestConfirmPromptsUseSharedHelpers refuses outside confirm.go).
func isConfirmCall(call *ast.CallExpr) bool {
	if isConfirmHelper(call.Fun) {
		return true
	}
	fn, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	id, ok := fn.X.(*ast.Ident)
	return ok && id.Name == "prompt" && strings.HasPrefix(fn.Sel.Name, "Confirm")
}

// isConfirmHelper reports whether e names one of the helpers in confirm.go.
func isConfirmHelper(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	if !ok {
		return false
	}
	switch id.Name {
	case "confirm", "confirmDeletion", "confirmDataDeletion":
		return true
	}
	return false
}

// declName names the function, or the var of a var block, that holds pos.
func declName(decl ast.Decl, pos token.Pos) string {
	switch d := decl.(type) {
	case *ast.FuncDecl:
		return d.Name.Name
	case *ast.GenDecl:
		for _, spec := range d.Specs {
			if v, ok := spec.(*ast.ValueSpec); ok && len(v.Names) > 0 && v.Pos() <= pos && pos < v.End() {
				return v.Names[0].Name
			}
		}
	}
	return ""
}

// TestPromptingCommandsAreDeclared pins which commands carry markPrompts, and
// the flags that skip each one's question, so a rename or a dropped
// declaration cannot quietly make Parse report that a command which asks for
// confirmation needs no input. "dry-run" is listed only where the dry run
// returns before the question: delete scheduling-rule asks first. A
// "+one-argument" suffix is markPromptsOneArgument.
func TestPromptingCommandsAreDeclared(t *testing.T) {
	want := map[string]string{
		"dtctl create breakpoint":       "yes,dry-run",
		"dtctl delete anomaly-detector": "yes,dry-run",
		"dtctl delete app":              "yes,dry-run",
		"dtctl delete breakpoint":       "yes,dry-run",
		"dtctl delete bucket":           "yes,confirm,dry-run",
		"dtctl delete dashboard":        "yes,dry-run",
		"dtctl delete document":         "yes,dry-run",
		"dtctl delete edgeconnect":      "yes,dry-run",
		"dtctl delete lookup":           "yes,dry-run",
		"dtctl delete notebook":         "yes,dry-run",
		"dtctl delete notification":     "yes,dry-run",
		"dtctl delete scheduling-rule":  "yes",
		"dtctl delete segment":          "yes,confirm,dry-run",
		"dtctl delete settings":         "yes,dry-run",
		"dtctl delete slo":              "yes,dry-run",
		"dtctl delete trash":            "yes,dry-run",
		"dtctl delete workflow":         "yes,dry-run",
		"dtctl restore dashboard":       "yes,dry-run",
		"dtctl restore document":        "yes,dry-run",
		"dtctl restore notebook":        "yes,dry-run",
		"dtctl restore trash":           "yes,force,dry-run+one-argument",
		"dtctl restore workflow":        "yes,dry-run",
		"dtctl update breakpoint":       "yes,dry-run",
		"dtctl usage reset":             "yes",
	}
	got := map[string]string{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		if skips := c.Annotations[annotationPrompts]; skips != "" {
			if c.Annotations[annotationPromptsOneArgument] == "true" {
				skips += "+one-argument"
			}
			got[c.CommandPath()] = skips
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root)
	require.Equal(t, want, got)
}

// TestParseKeepsAGroupsDeclaredRefusal: a group whose own RunE refuses an
// unknown subcommand (skills) is refused by Parse as Run refuses it, not
// recorded as a run.
func TestParseKeepsAGroupsDeclaredRefusal(t *testing.T) {
	for _, argv := range [][]string{{"skills", "bogus"}, {"skills"}} {
		_, err := Parse(argv, ParseOptions{})
		var pe *ParseError
		require.ErrorAs(t, err, &pe, "%v", argv)
	}
	res, err := Parse([]string{"skills", "status"}, ParseOptions{})
	require.NoError(t, err)
	require.Equal(t, "skills", res.Verb)
}
