package apply

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// writeMethod matches the handler methods that write to the tenant.
var writeMethod = regexp.MustCompile(`^(Create|Update|Upsert|Delete|Put|Post|Patch)`)

// TestEveryApplyWriteIsSafetyChecked walks every apply handler and requires a
// safety check ahead of each tenant write in the same function. Safety used to
// be each handler's own decision, and five of them (SLOs, buckets, AWS, Azure,
// GCP) wrote without one, so a readonly context could still write through
// `apply -f` (threat model E8). Dry-run functions are exempt: they write
// nothing and CheckSafety exempts dry runs anyway.
func TestEveryApplyWriteIsSafetyChecked(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	checked := 0
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil || strings.HasPrefix(fn.Name.Name, "dryRun") {
				continue
			}
			firstCheck := token.NoPos
			var writes []*ast.SelectorExpr
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch {
				case sel.Sel.Name == "checkSafety":
					if firstCheck == token.NoPos || sel.Pos() < firstCheck {
						firstCheck = sel.Pos()
					}
				case writeMethod.MatchString(sel.Sel.Name):
					// a.client.HTTP().R().Post(...) style raw calls count too;
					// only calls on the applier itself are internal helpers.
					if id, ok := sel.X.(*ast.Ident); ok && id.Name == "a" {
						return true
					}
					writes = append(writes, sel)
				}
				return true
			})
			for _, w := range writes {
				checked++
				if firstCheck == token.NoPos || firstCheck > w.Pos() {
					t.Errorf("%s: %s calls %s without a preceding a.checkSafety",
						fset.Position(w.Pos()), fn.Name.Name, w.Sel.Name)
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("found no tenant writes; the guard is not looking at the handlers")
	}
}
