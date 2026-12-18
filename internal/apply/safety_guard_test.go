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

var writeMethod = regexp.MustCompile(`^(Create|Update|Upsert|Delete|Put|Post|Patch)`)

// TestEveryApplyWriteIsSafetyChecked requires each tenant write to be preceded
// by a safety check on every path to it: an earlier statement of an enclosing
// block must call a.checkSafety. A check in a sibling branch does not count.
// Dry-run functions are exempt.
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
			var stack []ast.Node
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if n == nil {
					stack = stack[:len(stack)-1]
					return true
				}
				stack = append(stack, n)
				sel := writeCall(n)
				if sel == nil {
					return true
				}
				checked++
				if !dominatedByCheck(stack) {
					t.Errorf("%s: %s calls %s without a preceding a.checkSafety on its path",
						fset.Position(sel.Pos()), fn.Name.Name, sel.Sel.Name)
				}
				return true
			})
		}
	}
	if checked == 0 {
		t.Fatal("found no tenant writes; the guard is not looking at the handlers")
	}
}

// writeCall returns the selector of a tenant write call. Calls on the applier
// itself (a.createX) are helpers, not writes; a.client.HTTP().R().Post is one.
func writeCall(n ast.Node) *ast.SelectorExpr {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !writeMethod.MatchString(sel.Sel.Name) {
		return nil
	}
	if id, ok := sel.X.(*ast.Ident); ok && id.Name == "a" {
		return nil
	}
	return sel
}

func dominatedByCheck(stack []ast.Node) bool {
	for i := len(stack) - 2; i >= 0; i-- {
		var stmts []ast.Stmt
		switch b := stack[i].(type) {
		case *ast.BlockStmt:
			stmts = b.List
		case *ast.CaseClause:
			stmts = b.Body
		case *ast.CommClause:
			stmts = b.Body
		default:
			continue
		}
		for _, s := range stmts {
			if s == stack[i+1] {
				break
			}
			if callsCheck(s) {
				return true
			}
		}
	}
	return false
}

// callsCheck reports whether a statement unconditionally calls a.checkSafety:
// directly, in an assignment, or in an if statement's init clause.
func callsCheck(s ast.Stmt) bool {
	switch s := s.(type) {
	case *ast.IfStmt:
		return s.Init != nil && callsCheck(s.Init)
	case *ast.ExprStmt, *ast.AssignStmt:
		found := false
		ast.Inspect(s, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "checkSafety" {
					found = true
				}
			}
			return !found
		})
		return found
	}
	return false
}
