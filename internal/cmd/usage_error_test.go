package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
)

// TestCommandLineErrorsAreUsageErrors holds every refusal of the command line
// itself to exit 2. Cobra returns the required-flag, argument-count and
// flag-group errors untyped; before #846 they fell through to exit 1 and the
// generic "error" code. The message stays cobra's.
func TestCommandLineErrorsAreUsageErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		argv    []string
		code    string
		message string
	}{
		"required flag missing": {[]string{"apply"}, "validation_error", `required flag(s) "file" not set`},
		"too few arguments":     {[]string{"describe", "workflow"}, "validation_error", "accepts 1 arg(s), received 0"},
		"flag group":            {[]string{"commands", "--brief", "--full"}, "validation_error", "if any flags in the group [brief full] are set none of the others can be; [brief full] were all set"},
		"stray argument":        {[]string{"version", "extra"}, "validation_error", ""},
		// A typed usage error keeps its type whatever its message quotes.
		"typed error quoting cobra": {[]string{"commands", "howto", "unknown command"}, "validation_error", `"dtctl commands howto" takes no arguments (got "unknown command")`},
		"invalid flag value":        {[]string{"query", "fetch logs", "--max-output-tokens=bad"}, "validation_error", ""},
		"flag missing value":        {[]string{"--agent", "query", "fetch logs", "--width"}, "validation_error", ""},
		// Unchanged rows.
		"unknown command":  {[]string{"bogusverb"}, "unknown_command", ""},
		"unknown flag":     {[]string{"get", "workflows", "--bogus-flag"}, "unknown_command", ""},
		"empty flag value": {[]string{"query", "--file="}, "validation_error", ""},
	} {
		t.Run(name, func(t *testing.T) {
			argv := append(append([]string{}, tc.argv...), "--agent")
			var stdout, stderr bytes.Buffer
			code := Run(argv, RunOptions{
				Concurrent: true,
				Session:    &Session{EnvironmentURL: "https://env.example.test", Token: "dt0c01.T.T"},
				Stdout:     &stdout,
				Stderr:     &stderr,
			})
			var envelope struct {
				OK    bool `json:"ok"`
				Error struct{ Code, Message string }
			}
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &envelope), "stdout: %s", stdout.String())
			assert.False(t, envelope.OK)
			assert.Equal(t, client.ExitUsageError, code)
			assert.Equal(t, tc.code, envelope.Error.Code)
			if tc.message != "" {
				assert.Equal(t, tc.message, envelope.Error.Message)
			}

			// Parse shares the classification, so it reports the same.
			_, err := Parse(tc.argv, ParseOptions{})
			var pe *ParseError
			require.ErrorAs(t, err, &pe)
			assert.Equal(t, tc.code, pe.Code)
			assert.Equal(t, client.ExitUsageError, pe.ExitCode)
		})
	}
}

// TestIsCobraUsageErrorIsStructural: an error is a usage error only when cobra's
// own check, run again on the resolved command, reproduces it. A command body
// that happens to return cobra's wording is not one, because the command line
// passed that check before the body ran.
func TestIsCobraUsageErrorIsStructural(t *testing.T) {
	newCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "x", Args: cobra.ExactArgs(1), RunE: func(*cobra.Command, []string) error { return nil }}
		c.Flags().String("file", "", "")
		c.Flags().Bool("a", false, "")
		c.Flags().Bool("b", false, "")
		_ = c.MarkFlagRequired("file")
		c.MarkFlagsMutuallyExclusive("a", "b")
		return c
	}
	run := func(c *cobra.Command, args ...string) error {
		c.SetArgs(args)
		c.SetOut(&bytes.Buffer{})
		c.SetErr(&bytes.Buffer{})
		c.SilenceUsage, c.SilenceErrors = true, true
		_, err := c.ExecuteContextC(context.Background())
		return err
	}

	for name, args := range map[string][]string{
		"required flag": {"id"},
		"arg count":     {"--file", "f"},
		"flag group":    {"id", "--file", "f", "--a", "--b"},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCmd()
			err := run(c, args...)
			require.Error(t, err)
			assert.True(t, isCobraUsageError(c, err))
			assert.Equal(t, client.ExitUsageError, exitCodeForError(classifyCommandLineError(c, c, err, false)))
		})
	}

	t.Run("body error with cobra's wording", func(t *testing.T) {
		c := newCmd()
		require.NoError(t, run(c, "id", "--file", "f"))
		for _, msg := range []string{`required flag(s) "file" not set`, "accepts 1 arg(s), received 0"} {
			assert.False(t, isCobraUsageError(c, errors.New(msg)), msg)
		}
	})
	// cobra.NoArgs words an extra argument "unknown command"; on a leaf no
	// subcommand can be meant, so it is an argument-count error.
	t.Run("leaf NoArgs", func(t *testing.T) {
		root := &cobra.Command{Use: "dtctl"}
		leaf := &cobra.Command{Use: "leaf", Args: cobra.NoArgs, RunE: func(*cobra.Command, []string) error { return nil }}
		root.AddCommand(leaf)
		executed, err := func() (*cobra.Command, error) {
			root.SetArgs([]string{"leaf", "extra"})
			root.SetOut(&bytes.Buffer{})
			root.SetErr(&bytes.Buffer{})
			root.SilenceUsage, root.SilenceErrors = true, true
			return root.ExecuteC()
		}()
		require.Error(t, err)
		got := classifyCommandLineError(root, executed, err, false)
		assert.Equal(t, client.ExitUsageError, exitCodeForError(got))
		assert.Equal(t, "validation_error", errorToDetail(context.Background(), got).Code)
		assert.Equal(t, err.Error(), got.Error(), "the message stays cobra's")
	})
	t.Run("no resolved command", func(t *testing.T) {
		assert.False(t, isCobraUsageError(nil, errors.New("x")))
	})
}

// TestRawModeFlagOn: the error-path scan for --agent/-A reads the line the way
// pflag does. A flag's value is not a flag, and nothing after "--" is one.
func TestRawModeFlagOn(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	root.PersistentFlags().BoolP("agent", "A", false, "")
	root.PersistentFlags().Bool("plain", false, "")
	root.PersistentFlags().StringP("output", "o", "", "")
	root.PersistentFlags().CountP("verbose", "v", "")
	leaf := &cobra.Command{Use: "query", RunE: func(*cobra.Command, []string) error { return nil }}
	leaf.Flags().String("dql", "", "")
	root.AddCommand(leaf)

	for name, tc := range map[string]struct {
		args []string
		want bool
	}{
		"short":                 {[]string{"query", "-A"}, true},
		"in a cluster":          {[]string{"query", "-vA"}, true},
		"long":                  {[]string{"query", "--agent"}, true},
		"plain":                 {[]string{"query", "--plain"}, true},
		"opted out":             {[]string{"query", "--agent=false"}, false},
		"after the terminator":  {[]string{"query", "--", "-A"}, false},
		"long flag's value":     {[]string{"query", "--dql", "-A"}, false},
		"short flag's value":    {[]string{"query", "-o", "-A"}, false},
		"value in the cluster":  {[]string{"query", "-oA"}, false},
		"after a flag's value":  {[]string{"query", "-o", "json", "-A"}, true},
		"long value with equal": {[]string{"query", "--dql=-A"}, false},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, rawModeFlagOn(leaf, tc.args, "agent", "plain"))
		})
	}
}

// TestFlagErrorEnvelopeIgnoresPositionalA: -A after "--" is a positional, so a
// flag error before it is reported as human text under --no-agent.
func TestFlagErrorEnvelopeIgnoresPositionalA(t *testing.T) {
	isolatedConfig(t, "contexts: []\n")
	_, out := captureRun(t, []string{"--no-agent", "query", "fetch logs", "--max-output-tokens=bad", "--", "-A"}, RunOptions{})
	assert.False(t, strings.HasPrefix(strings.TrimSpace(out), "{"), "got a structured envelope: %s", out)
	_, out = captureRun(t, []string{"--no-agent", "query", "fetch logs", "--max-output-tokens=bad", "-A"}, RunOptions{})
	assert.True(t, strings.HasPrefix(strings.TrimSpace(out), "{"), "want a structured envelope: %s", out)
}
