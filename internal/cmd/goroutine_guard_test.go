package cmd

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// goStatementAllowed lists the files that may hold a go statement, each with
// the reason a panic on that goroutine cannot take down a process that serves
// many tenants. Everything else starts its goroutines with goroutine.Group.
var goStatementAllowed = map[string]string{
	"internal/goroutine/goroutine.go": "goroutine.Group itself: it recovers on the goroutine and Wait returns the panic as an error",
	"internal/cmd/stdio.go":           "the serialized path's stream copies: a concurrent invocation returns before it starts them",
	"internal/output/live.go":         "query --live: the engine refuses it unless the host grants LongRunningStreams; the keyboard reader needs a terminal on the process's stdin, and the signal goroutine only cancels a context",
	"internal/output/progress.go":     "the progress animation runs only on a terminal and outside agent mode, which an invocation's writer never is",
	"internal/serve/http.go":          "dtctl serve: a server process of its own, not a command",
	"sdk/session/oauth_flow.go":       "auth login's callback server: a host-local command the engine refuses",
}

// TestEveryGoStatementIsDecided keeps the goroutines a command starts from
// taking down the process. A panic ends the process unless a recover on its
// own goroutine stops it, and nothing on another goroutine can: the
// invocation goroutine recovers its own (Run), but under concurrent execution
// one process runs many tenants' commands, so a panic on a goroutine a command
// started would end all of them. Start such goroutines with goroutine.Group,
// which returns the panic to the command's goroutine as an error. A go statement outside
// goStatementAllowed fails here; add it there only with the reason a panic on
// it cannot reach a concurrent invocation.
func TestEveryGoStatementIsDecided(t *testing.T) {
	fileSet := token.NewFileSet()
	seen := map[string]bool{}
	for _, dir := range append(guardRoots, "../../sdk") {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" || isThisPackage(path) {
					return filepath.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			rel := repoRelative(path)
			parsed, err := parser.ParseFile(fileSet, path, nil, parser.SkipObjectResolution)
			require.NoError(t, err)
			ast.Inspect(parsed, func(node ast.Node) bool {
				if _, ok := node.(*ast.GoStmt); !ok {
					return true
				}
				seen[rel] = true
				if _, ok := goStatementAllowed[rel]; !ok {
					t.Errorf("%s:%d starts a goroutine with a go statement; start it with goroutine.Group, "+
						"so a panic on it fails the command and not every tenant's", rel, fileSet.Position(node.Pos()).Line)
				}
				return true
			})
			return nil
		})
		require.NoError(t, err)
	}
	for rel := range goStatementAllowed {
		require.True(t, seen[rel], "%s holds no go statement any more; remove it from goStatementAllowed", rel)
	}
}
