package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/pkg/vfs"
)

// envelopeGuardSkipped are the leaf commands the catalog-wide guard does not
// run, each with the reason. A command belongs here only when running it
// in-process proves nothing about its output or cannot finish; a command that
// merely prints something other than an envelope is a bug to fix, not an entry.
var envelopeGuardSkipped = map[string]string{
	"completion": "a shell completion script, exempt by markAgentRawOutput",
}

// requiredPositional matches a required positional placeholder in a Use string,
// "<execution-id>", as opposed to an optional "[id]".
var requiredPositional = regexp.MustCompile(`<[^>]+>`)

// guardArgv is the command line the guard runs for c: its path, a dummy value
// for each required positional, and --agent.
func guardArgv(c *cobra.Command) []string {
	path := strings.Fields(c.CommandPath())[1:]
	use := c.Use
	if i := strings.IndexByte(use, ' '); i >= 0 {
		for range requiredPositional.FindAllString(use[i:], -1) {
			path = append(path, "x")
		}
	}
	return append(path, "--agent")
}

// leafCommands returns every runnable command under root that the default
// surface registers, sorted by path.
func leafCommands(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			walk(sub)
		}
		if c != root && c.Runnable() && c.Name() != "help" {
			out = append(out, c)
		}
	}
	walk(root)
	sort.Slice(out, func(i, j int) bool { return out[i].CommandPath() < out[j].CommandPath() })
	return out
}

// decodeOneEnvelope reports why stdout is not exactly one agent envelope, or
// "" when it is.
func decodeOneEnvelope(stdout string) string {
	if strings.TrimSpace(stdout) == "" {
		return "stdout is empty"
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	var env map[string]json.RawMessage
	if err := dec.Decode(&env); err != nil {
		return "stdout is not a JSON object: " + err.Error()
	}
	if _, ok := env["ok"]; !ok {
		return "the JSON object has no \"ok\" key"
	}
	if _, ok := env["result"]; !ok {
		if _, isErr := env["error"]; !isErr {
			return "the envelope has neither \"result\" nor \"error\""
		}
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return "stdout holds more than one JSON value"
	}
	return ""
}

// TestAgentModeEveryCommandEmitsOneEnvelope runs every command in the catalog
// in agent mode against a mock environment and asserts stdout is exactly one
// {ok, result|error, context} envelope (breaking-changes/agent-output-envelope.md,
// rule 1). The mock answers every request with an empty JSON object, so most
// commands reach their success path with empty data, and the rest fail; both
// outcomes must arrive enveloped. A command that prints prose, a bare format,
// or a second document beside its envelope fails here.
func TestAgentModeEveryCommandEmitsOneEnvelope(t *testing.T) {
	if testing.Short() {
		t.Skip("runs every command in the catalog")
	}
	clearAgentEnvVars(t)
	// Commands that write host state (config init's .dtctl.yaml, the global
	// config, the skills directories) write it into a throwaway home.
	home := t.TempDir()
	t.Chdir(t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, ".local", "share"))
	t.Setenv("DTCTL_CONFIG", filepath.Join(home, "config.yaml"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { restorePristineTree(context.Background()) })

	// Each command runs with no -o, and with the two formats that used to
	// slip past the envelope (`query -A -o csv` printed bare CSV).
	formats := [][]string{nil, {"-o", "csv"}, {"-o", "yaml"}}
	for _, c := range leafCommands(rootCmd) {
		name := strings.Join(strings.Fields(c.CommandPath())[1:], " ")
		if why, ok := envelopeGuardSkipped[name]; ok {
			t.Logf("skip %s: %s", name, why)
			continue
		}
		for _, format := range formats {
			argv := append(guardArgv(c), format...)
			runEnvelopeGuard(t, srv.URL, strings.Join(append([]string{name}, format...), " "), argv)
		}
	}
}

// runEnvelopeGuard runs argv as a subtest named name and asserts its stdout
// is exactly one envelope.
func runEnvelopeGuard(t *testing.T, envURL, name string, argv []string) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var stdout, stderr bytes.Buffer
		Run(argv, RunOptions{
			Session:      &Session{EnvironmentURL: envURL, Token: "dt0c01.EXAMPLE", MinStability: "experimental"},
			Capabilities: &Capabilities{},
			FS:           vfs.NewMapFS(nil),
			Stdin:        strings.NewReader(""),
			Stdout:       &stdout,
			Stderr:       &stderr,
			Context:      ctx,
		})
		if why := decodeOneEnvelope(stdout.String()); why != "" {
			t.Errorf("dtctl %s: %s\nstdout:\n%s\nstderr:\n%s", strings.Join(argv, " "), why,
				clip(stdout.String()), clip(stderr.String()))
		}
	})
}

func clip(s string) string {
	if len(s) > 600 {
		return s[:600] + "…"
	}
	return s
}

func TestGuardArgv(t *testing.T) {
	c := &cobra.Command{Use: "workflow-execution <execution-id> [task]"}
	root := &cobra.Command{Use: "dtctl"}
	root.AddCommand(c)
	require.Equal(t, []string{"workflow-execution", "x", "--agent"}, guardArgv(c))
}

// TestEnvelopesGoThroughEncodeEnvelope is the static half of the guard: a
// function that builds an output.Response must not serialise it itself. The
// envelope's wire form (compact when piped, indented on a terminal) is decided
// in output.EncodeEnvelope alone, and the agent-mode fallback
// (ensureAgentEnvelope) knows a command printed its envelope only because
// EncodeEnvelope recorded it; `--check-scopes -A` once built its own indented
// encoder and got both wrong.
func TestEnvelopesGoThroughEncodeEnvelope(t *testing.T) {
	for _, dir := range []string{".", "../pkg"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			require.NoError(t, err)
			inOutput := file.Name.Name == "output"
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if buildsResponse(fn.Body, inOutput) && encodesJSON(fn.Body) {
					t.Errorf("%s: %s builds an output.Response and encodes JSON itself; "+
						"write the envelope with output.EncodeEnvelope (or an AgentPrinter)",
						filepath.ToSlash(path), fn.Name.Name)
				}
			}
			return nil
		})
		require.NoError(t, err)
	}
}

// buildsResponse reports whether body contains an output.Response literal
// (a bare Response{} inside package output).
func buildsResponse(body ast.Node, inOutput bool) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return !found
		}
		switch typ := lit.Type.(type) {
		case *ast.SelectorExpr:
			if pkg, ok := typ.X.(*ast.Ident); ok && pkg.Name == "output" && typ.Sel.Name == "Response" {
				found = true
			}
		case *ast.Ident:
			if inOutput && typ.Name == "Response" {
				found = true
			}
		}
		return !found
	})
	return found
}

// encodesJSON reports whether body calls json.NewEncoder, json.Marshal or
// json.MarshalIndent.
func encodesJSON(body ast.Node) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return !found
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return !found
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "json" {
			switch sel.Sel.Name {
			case "NewEncoder", "Marshal", "MarshalIndent":
				found = true
			}
		}
		return !found
	})
	return found
}
