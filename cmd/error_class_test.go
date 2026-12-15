package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/auth"
	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/diagnostic"
	"github.com/Dynatrace/dtctl/internal/suggest"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// TestClassifyGenericError_ByTypeNotMessage: a name or value quoted in the
// message does not decide the code (#818); the type set where the failure
// happened does.
func TestClassifyGenericError_ByTypeNotMessage(t *testing.T) {
	deadline := fmt.Errorf("failed to list documents: %w",
		&url.Error{Op: "Get", URL: "https://env.example.test", Err: context.DeadlineExceeded})

	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		// Quoted names that used to pick the code.
		"name with config":      {fmt.Errorf("workflow %q not found", "team-config-sync"), "error"},
		"name with timeout":     {fmt.Errorf("dashboard %q not found", "timeout-overview"), "error"},
		"name with invalid":     {fmt.Errorf("bucket %q not found", "invalid-logs"), "error"},
		"name with no context":  {fmt.Errorf("notebook %q is empty", "no context here"), "error"},
		"monitoring config":     {fmt.Errorf("monitoring config %q not found", "x"), "error"},
		"wrapped invalid":       {fmt.Errorf("failed to get workflow: %w", errors.New("server said invalid")), "error"},
		"plain timeout wording": {errors.New("request timeout after 30s"), "error"},

		// Typed at the origin.
		"no current context":       {config.ErrNoCurrentContext, "context_error"},
		"no context specified":     {fmt.Errorf("no context specified and %w", config.ErrNoCurrentContext), "context_error"},
		"context not found":        {&config.ContextNotFoundError{Name: "prod"}, "context_error"},
		"config file missing":      {fmt.Errorf("config file not found at /x: %w", config.ErrConfigNotFound), "config_error"},
		"config load failure":      {configFileErr(errors.New("failed to parse config file: yaml: line 3")), "config_error"},
		"deadline exceeded":        {deadline, "timeout"},
		"dtctl wait timed out":     {httpclient.Timeoutf("timeout waiting for SLO evaluation to complete"), "timeout"},
		"wrapped dtctl timeout":    {fmt.Errorf("exec: %w", httpclient.Timeoutf("analyzer execution timed out after 5 seconds")), "timeout"},
		"network timeout":          {&net.OpError{Op: "dial", Err: timeoutErr{}}, "timeout"},
		"url error not a timeout":  {&url.Error{Op: "Get", URL: "https://x.example.test", Err: errors.New("EOF")}, "error"},
		"dtctl validation wording": {fmt.Errorf("invalid --spill value %q (use auto, always, or never)", "x"), "validation_error"},
		"validation failed":        {fmt.Errorf("validation failed: %w", errors.New("missing name")), "validation_error"},
		"unusable local config":    {fmt.Errorf("create client: %w", &config.ConfigError{Err: errors.New(`local config ".dtctl.yaml": environment did not resolve`)}), "config_error"},
		"wrapped JSON syntax":      {fmt.Errorf("failed to parse input JSON: %w", jsonErr(`{bad`, &map[string]any{})), "validation_error"},
		"wrapped JSON type":        {fmt.Errorf("failed to parse file: %w", jsonErr(`{"a":1}`, &struct{ A string }{})), "validation_error"},
		"wrapped YAML syntax":      {fmt.Errorf("failed to parse file: %w", yamlErr("a: [", &map[string]any{})), "validation_error"},
		"wrapped YAML type":        {fmt.Errorf("failed to parse file: %w", yamlErr("a: [1]", &struct{ A string }{})), "validation_error"},
		"session validation":       {&invalidInputError{err: fmt.Errorf("session: invalid safety level %q", "x")}, "validation_error"},
		"server text quoting yaml": {fmt.Errorf("failed to get workflow: %w", fmt.Errorf("server said %q", "yaml: oops")), "error"},
		"generic":                  {errors.New("something went wrong"), "error"},
		"empty":                    {errors.New(""), "error"},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, errorToDetail(context.Background(), tc.err).Code)
		})
	}
}

func jsonErr(doc string, into any) error {
	err := json.Unmarshal([]byte(doc), into)
	if err == nil {
		panic("want a JSON error for " + doc)
	}
	return err
}

func yamlErr(doc string, into any) error {
	err := yaml.Unmarshal([]byte(doc), into)
	if err == nil {
		panic("want a YAML error for " + doc)
	}
	return err
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

// TestIsURLRelatedError_ByType: only a 401/403 or a failure to reach the host
// earns the wrong-URL hints, not a "403" inside a name.
func TestIsURLRelatedError_ByType(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"entity id with 403":     {fmt.Errorf("entity %q has no samples", "HOST-403"), false},
		"name with forbidden":    {fmt.Errorf("workflow %q not found", "forbidden-zone"), false},
		"name with unauthorized": {fmt.Errorf("dashboard %q not found", "unauthorized-401"), false},
		"API 403":                {httpclient.NewAPIError(403, "forbidden", ""), true},
		"wrapped API 401":        {fmt.Errorf("access denied to extension %q: %w", "x", httpclient.NewAPIError(401, "no", "")), true},
		"diagnostic 403":         {&diagnostic.Error{StatusCode: 403}, true},
		"API 404":                {httpclient.NewAPIError(404, "not found", ""), false},
		"no such host":           {&url.Error{Op: "Get", URL: "https://x.example.test", Err: &net.DNSError{Err: "no such host", Name: "x.example.test", IsNotFound: true}}, true},
		"connection refused":     {&url.Error{Op: "Get", URL: "https://x.example.test", Err: &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}}, true},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, isURLRelatedError(tc.err))
		})
	}
}

// TestIsTokenRefreshError_ByType: the re-login hint follows the token
// manager's typed error, not the words "failed to refresh token".
func TestIsTokenRefreshError_ByType(t *testing.T) {
	assert.True(t, isTokenRefreshError(&auth.TokenRefreshError{Op: "failed to refresh token", Err: errors.New("invalid_grant")}))
	assert.True(t, isTokenRefreshError(fmt.Errorf("execute returned 401 and token refresh failed: %w",
		&auth.TokenRefreshError{Op: "token expired and refresh failed", Err: errors.New("x")})))
	assert.False(t, isTokenRefreshError(fmt.Errorf("workflow %q not found", "failed to refresh token")))
	assert.False(t, isTokenRefreshError(nil))
}

// TestClassifyCommandLineError_OnlyCobrasOwnErrors (#829): an error a command
// returned is not rewritten as cobra's unknown command or unknown flag error
// because its message quotes those words.
func TestClassifyCommandLineError_OnlyCobrasOwnErrors(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	get := &cobra.Command{Use: "get"}
	leaf := &cobra.Command{Use: "workflows", RunE: func(*cobra.Command, []string) error { return nil }}
	get.AddCommand(leaf)
	root.AddCommand(get)

	notFound := &diagnostic.Error{StatusCode: 404, Message: `workflow "unknown command" not found`}
	for name, err := range map[string]error{
		"plain quoting unknown command": fmt.Errorf("workflow %q not found", "unknown command"),
		"plain quoting unknown flag":    fmt.Errorf("workflow %q not found", "unknown flag: --x"),
		"typed not found":               notFound,
		"wrapped cobra wording":         fmt.Errorf("query failed: %w", errors.New(`unknown command "x" for "dtctl"`)),
		"cobra wording, other path":     errors.New(`unknown command "x" for "dtctl get"`),
		"untyped unknown flag wording":  errors.New("unknown flag: --nope"),
	} {
		t.Run(name, func(t *testing.T) {
			got := classifyCommandLineError(root, leaf, err, false)
			assert.Same(t, err, got, "the error keeps its identity")
		})
	}
	assert.Equal(t, client.ExitNotFoundError, exitCodeForError(classifyCommandLineError(root, leaf, notFound, false)))

	t.Run("cobra's unknown command", func(t *testing.T) {
		got := classifyCommandLineError(root, root, fmt.Errorf("unknown command %q for %q\n\nDid you mean this?\n\tget\n", "gte", "dtctl"), false)
		var cmdErr *suggest.CommandError
		require.ErrorAs(t, got, &cmdErr)
		assert.Equal(t, "gte", cmdErr.Command)
		assert.Equal(t, client.ExitUsageError, exitCodeForError(got))
	})
	t.Run("cobra's unknown command on a group", func(t *testing.T) {
		got := classifyCommandLineError(root, get, fmt.Errorf("unknown command %q for %q", "wf", "dtctl get"), false)
		var cmdErr *suggest.CommandError
		require.ErrorAs(t, got, &cmdErr)
	})
	t.Run("pflag's unknown flag", func(t *testing.T) {
		fs := pflag.NewFlagSet("x", pflag.ContinueOnError)
		fs.SetOutput(&strings.Builder{})
		perr := fs.Parse([]string{"--nope"})
		require.Error(t, perr)
		got := classifyCommandLineError(root, leaf, perr, false)
		var flagErr *suggest.FlagError
		require.ErrorAs(t, got, &flagErr)
		assert.Equal(t, "nope", flagErr.Flag)
	})
}

// TestInvalidFlagValueBeforeAgent (#819): a flag value pflag refuses stops the
// parse before a later --agent, and the error is still an envelope.
func TestInvalidFlagValueBeforeAgent(t *testing.T) {
	isolatedConfig(t, "contexts: []\n")
	for _, argv := range [][]string{
		{"get", "workflows", "--chunk-size", "x", "--agent"},
		{"get", "workflows", "--chunk-size=x", "-A"},
		{"get", "workflows", "--plain=maybe", "--agent"},
	} {
		code, out := runCLI(t, argv...)
		assert.Equal(t, client.ExitUsageError, code, "%v", argv)
		assert.True(t, strings.HasPrefix(strings.TrimSpace(out), `{"ok":false`), "%v: want an envelope, got %s", argv, out)
		assert.Contains(t, out, `"code":"validation_error"`, "%v", argv)
	}
}
