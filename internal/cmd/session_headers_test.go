package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestReservedSessionHeadersCoverDtctlsOwn fails when non-test code in either
// module sets a literal request header (SetHeader, Header.Set/Add, or a
// WithHeaders/SetHeaders map) that reservedSessionHeaders does not list.
// Names built at run time are not detected.
func TestReservedSessionHeadersCoverDtctlsOwn(t *testing.T) {
	found := requestHeaderLiterals(t, "../..")

	// Sanity check: the scan finds headers dtctl is known to set.
	for _, known := range []string{"Content-Type", "Dt-Client-Context", "If-Match", "User-Agent"} {
		require.Contains(t, found, known, "the scan no longer finds a header dtctl is known to set")
	}
	for name, where := range found {
		_, reserved := reservedSessionHeaders[name]
		require.True(t, reserved, "%s sets the %s header; add it to reservedSessionHeaders", where, name)
	}
}

// requestHeaderLiterals maps each literal request header name under root to
// where it is first set.
func requestHeaderLiterals(t *testing.T, root string) map[string]string {
	t.Helper()
	skip := map[string]bool{".git": true, "docs": true, "test": true, "testdata": true, "dist": true, "node_modules": true}
	found := map[string]string{}
	record := func(fset *token.FileSet, lit ast.Expr) {
		basic, ok := lit.(*ast.BasicLit)
		if !ok || basic.Kind != token.STRING {
			return
		}
		name, err := strconv.Unquote(basic.Value)
		if err != nil || name == "" {
			return
		}
		name = normalizeHeaderName(name)
		if _, seen := found[name]; !seen {
			found[name] = fset.Position(basic.Pos()).String()
		}
	}

	require.NoError(t, filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skip[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch sel.Sel.Name {
			case "SetHeader":
				record(fset, call.Args[0])
			case "Set", "Add":
				// req.Header.Set, not w.Header().Set (a response header).
				if recv, ok := sel.X.(*ast.SelectorExpr); ok && recv.Sel.Name == "Header" {
					record(fset, call.Args[0])
				}
			case "WithHeaders", "SetHeaders":
				if lit, ok := call.Args[0].(*ast.CompositeLit); ok {
					for _, elt := range lit.Elts {
						if kv, ok := elt.(*ast.KeyValueExpr); ok {
							record(fset, kv.Key)
						}
					}
				}
			}
			return true
		})
		return nil
	}))
	return found
}

// TestSameOrigin: scheme, host (any case) and port (default filled in) must
// all match.
func TestSameOrigin(t *testing.T) {
	env, err := url.Parse("https://abc12345.apps.example.invalid")
	require.NoError(t, err)
	for raw, want := range map[string]bool{
		"https://abc12345.apps.example.invalid/platform/x":     true,
		"https://abc12345.apps.example.invalid:443/platform/x": true,
		"https://ABC12345.Apps.Example.Invalid/platform/x":     true,
		"http://abc12345.apps.example.invalid/platform/x":      false,
		"https://abc12345.apps.example.invalid:8443/x":         false,
		"https://other.apps.example.invalid/platform/x":        false,
		"https://abc12345.apps.example.invalid.evil.invalid/x": false,
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.Equal(t, want, sameOrigin(u, env), raw)
	}
}
