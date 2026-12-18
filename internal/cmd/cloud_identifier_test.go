package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/shlex"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/resources/gcpconnection"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

type cloudIdentifierFixture struct{ id, name, schema string }

func resolveFixture(ident string, byID func(string) (*cloudIdentifierFixture, error), items ...cloudIdentifierFixture) (*cloudIdentifierFixture, error) {
	return resolveCloudObjectByIDOrName("GCP connection", "schema:gcp", ident, byID,
		func() ([]cloudIdentifierFixture, error) { return items, nil },
		func(f *cloudIdentifierFixture) string { return f.id },
		func(f *cloudIdentifierFixture) string { return f.name },
		func(f *cloudIdentifierFixture) string { return f.schema })
}

func TestResolveCloudObjectByIDOrName(t *testing.T) {
	obj := cloudIdentifierFixture{id: "obj-1", name: "my-conn", schema: "schema:gcp"}
	other := cloudIdentifierFixture{id: "obj-2", name: "other", schema: "schema:gcp"}
	byID := func(s string) (*cloudIdentifierFixture, error) {
		if s == obj.id {
			return &obj, nil
		}
		return nil, fmt.Errorf("failed to get: %w", httpclient.NewAPIError(404, "Not Found", ""))
	}

	got, err := resolveFixture("obj-1", byID, obj, other)
	require.NoError(t, err)
	require.Equal(t, "obj-1", got.id)

	got, err = resolveFixture("my-conn", byID, obj, other)
	require.NoError(t, err)
	require.Equal(t, "obj-1", got.id)

	_, err = resolveFixture("nope", byID, obj, other)
	require.EqualError(t, err, `GCP connection with name or ID "nope" not found`)

	// A 400 ("not an ID") also falls back to the name.
	badRequest := func(string) (*cloudIdentifierFixture, error) {
		return nil, httpclient.NewAPIError(400, "invalid id", "")
	}
	got, err = resolveFixture("my-conn", badRequest, obj, other)
	require.NoError(t, err)
	require.Equal(t, "obj-1", got.id)
}

// "", "." and ".." cannot be sent as a path segment (the request guard refuses
// them), so they are looked up as names without an ID request.
func TestResolveCloudObjectByIDOrNameUnsafeSpellingsAreNames(t *testing.T) {
	for _, name := range []string{".", ".."} {
		called := false
		got, err := resolveFixture(name, func(string) (*cloudIdentifierFixture, error) {
			called = true
			return nil, errors.New("invalid request path")
		}, cloudIdentifierFixture{id: "obj-dot", name: name, schema: "schema:gcp"})
		require.NoError(t, err, name)
		require.False(t, called, "%q must not be sent as an ID", name)
		require.Equal(t, "obj-dot", got.id)
	}
}

// The Settings objects endpoint serves every schema, so an ID that belongs to
// another schema's object is not a match; the identifier resolves as a name.
func TestResolveCloudObjectByIDOrNameChecksSchema(t *testing.T) {
	foreign := cloudIdentifierFixture{id: "my-conn", name: "unrelated", schema: "builtin:something-else"}
	ours := cloudIdentifierFixture{id: "obj-1", name: "my-conn", schema: "schema:gcp"}
	got, err := resolveFixture("my-conn", func(string) (*cloudIdentifierFixture, error) { return &foreign, nil }, ours)
	require.NoError(t, err)
	require.Equal(t, "obj-1", got.id)

	_, err = resolveFixture("my-conn", func(string) (*cloudIdentifierFixture, error) { return &foreign, nil })
	require.EqualError(t, err, `GCP connection with name or ID "my-conn" not found`)
}

// An ID lookup that fails for any reason other than "no such ID" must not fall
// back to a name search: another object named like the ID could be updated.
func TestResolveCloudObjectByIDOrNamePropagatesOtherErrors(t *testing.T) {
	for _, status := range []int{401, 403, 500, 503} {
		named := cloudIdentifierFixture{id: "obj-9", name: "obj-1", schema: "schema:gcp"}
		_, err := resolveFixture("obj-1", func(string) (*cloudIdentifierFixture, error) {
			return nil, fmt.Errorf("failed to get: %w", httpclient.NewAPIError(status, "boom", ""))
		}, named)
		var apiErr *httpclient.APIError
		require.ErrorAs(t, err, &apiErr, "status %d", status)
		require.Equal(t, status, apiErr.StatusCode)
	}
	transport := errors.New("connection refused")
	_, err := resolveFixture("x", func(string) (*cloudIdentifierFixture, error) { return nil, transport },
		cloudIdentifierFixture{id: "obj-9", name: "x", schema: "schema:gcp"})
	require.ErrorIs(t, err, transport)
}

// Names are not unique: two matches is an error naming both IDs, never an
// arbitrary pick.
func TestResolveCloudObjectByIDOrNameAmbiguous(t *testing.T) {
	notFound := func(string) (*cloudIdentifierFixture, error) {
		return nil, httpclient.NewAPIError(404, "Not Found", "")
	}
	_, err := resolveFixture("dup", notFound,
		cloudIdentifierFixture{id: "obj-a", name: "dup", schema: "schema:gcp"},
		cloudIdentifierFixture{id: "obj-b", name: "dup", schema: "schema:gcp"},
		cloudIdentifierFixture{id: "obj-c", name: "other", schema: "schema:gcp"})
	require.Error(t, err)
	msg := err.Error()
	require.Contains(t, msg, `ambiguous GCP connection name "dup"`)
	require.Contains(t, msg, "ID: obj-a")
	require.Contains(t, msg, "ID: obj-b")
	require.NotContains(t, msg, "obj-c")
	require.Contains(t, msg, "use the exact ID")
}

// TestCreateConnectionHintsParse runs every `dtctl update ... connection` line
// the create commands print through the real command tree, so a hint can
// never again name a flag the command no longer has (#848).
func TestCreateConnectionHintsParse(t *testing.T) {
	principal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"objectId":"principal-1","value":{"principal":"dt@example.invalid"}}],"totalCount":1}`))
	}))
	defer principal.Close()
	pc, err := client.NewForTesting(principal.URL, "test-token")
	require.NoError(t, err)

	out := capturePlatformStdout(t, func() {
		ctx := context.Background()
		printAWSConnectionInstructions(ctx, "https://env.example.invalid", "aws-obj-1", "my aws")
		printFederatedCreateInstructions(ctx, "https://env.example.invalid", "azure-obj-1", "my azure", "")
		printGCPPrincipalHint(ctx, gcpconnection.NewHandler(pc), "gcp-obj-1", "my gcp", "")
	})

	var lines []string
	for _, l := range strings.Split(out, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "dtctl update ") {
			lines = append(lines, l)
		}
	}
	require.Len(t, lines, 3, "expected one update hint per cloud, got:\n%s", out)
	for _, want := range []string{
		`dtctl update aws connection aws-obj-1 --role-arn`,
		`dtctl update azure connection azure-obj-1 --directory-id`,
		`dtctl update gcp connection gcp-obj-1 --service-account-id`,
	} {
		require.Contains(t, out, want)
	}

	for _, line := range lines {
		args := hintArgs(t, line)
		root := newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root
		cmd, rest, err := root.Find(args)
		require.NoError(t, err, line)
		require.Contains(t, []string{"connection"}, cmd.Name(), line)
		require.NoError(t, cmd.ParseFlags(rest), line)
		require.NoError(t, cmd.ValidateArgs(cmd.Flags().Args()), line)
	}
}

// hintArgs splits a printed hint into argv after "dtctl", honouring double
// quotes; shell variables stay literal, which is all flag parsing needs.
func hintArgs(t *testing.T, line string) []string {
	t.Helper()
	var args []string
	var cur strings.Builder
	inQuote, have := false, false
	for _, r := range line {
		switch {
		case r == '"':
			inQuote, have = !inQuote, true
		case r == ' ' && !inQuote:
			if have {
				args = append(args, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteRune(r)
			have = true
		}
	}
	if have {
		args = append(args, cur.String())
	}
	require.Equal(t, "dtctl", args[0], line)
	return args[1:]
}

// TestDescribeCloudConnectionAcceptsName: describe azure|gcp connection take
// <id-or-name> like describe aws connection does (#848).
func TestDescribeCloudConnectionAcceptsName(t *testing.T) {
	srv := newCloudMockServer(t)
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"azure", func() error {
			return describeAzureConnectionCmd.RunE(describeAzureConnectionCmd, []string{mockAzureConnectionName})
		}},
		{"gcp", func() error {
			return describeGCPConnectionCmd.RunE(describeGCPConnectionCmd, []string{mockGCPConnectionName})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setupPlatformCmdTest(t, srv.Server, "json")
			var runErr error
			out := capturePlatformStdout(t, func() { runErr = tc.run() })
			require.NoError(t, runErr, out)
		})
	}
}

// TestCloudNameSelectorRemoved: on the commands where --name only selected the
// object, it is gone and the error names the positional form instead (#848;
// on the stable monitoring commands after their deprecation, #869).
func TestCloudNameSelectorRemoved(t *testing.T) {
	cases := [][]string{
		{"update", "aws", "connection", "--name", "c", "--role-arn", "arn:aws:iam::123456789012:role/r"},
		{"update", "azure", "connection", "--name", "c", "--client-secret", "s"},
		{"update", "gcp", "connection", "--name", "c", "--service-account-id", "a@example.invalid"},
		{"update", "azure", "monitoring", "--name", "c", "--locations", "eastus"},
		{"update", "gcp", "monitoring", "--name", "c", "--locations", "all"},
		{"update", "aws", "monitoring", "--name", "c", "--regions", "us-east-1"},
		{"enable", "aws", "monitoring", "--name", "c"},
		{"enable", "azure", "monitoring", "--name", "c"},
		{"enable", "gcp", "monitoring", "--name", "c"},
		{"disable", "aws", "monitoring", "--name", "c"},
		{"disable", "azure", "monitoring", "--name", "c"},
		{"disable", "gcp", "monitoring", "--name", "c"},
		{"edit", "aws", "monitoring", "--name", "c"},
		{"edit", "azure", "monitoring", "--name", "c"},
		{"edit", "gcp", "monitoring", "--name", "c"},
	}
	for _, args := range cases {
		t.Run(strings.Join(args[:3], " "), func(t *testing.T) {
			isolatedConfig(t, "contexts: []\n")
			var stderr bytes.Buffer
			code := Run(append(args, "--no-agent"), RunOptions{Stderr: &stderr})
			require.Equal(t, 2, code, stderr.String())
			require.Contains(t, stderr.String(),
				"unknown flag: --name (select by argument instead: dtctl "+args[0]+" "+args[1]+" "+args[2]+" <id-or-name>)")
		})
	}
}

// TestEnableMonitoringHintRuns: create <cloud> monitoring tells the caller how
// to enable the config it just created. That line has to stay a command a
// shell hands to dtctl intact, whatever the ID: it once named --name after
// enable had stopped taking it (#869).
func TestEnableMonitoringHintRuns(t *testing.T) {
	for _, id := range []string{
		"vu9U3hXa3q0AAAABABhidWlsdGluOmNsb3VkLmF3cy5tb25pdG9yaW5n",
		"-starts_with-a-dash",
		"it's $(not) a `word`",
	} {
		for _, cloud := range []string{"aws", "azure", "gcp"} {
			t.Run(cloud+" "+id, func(t *testing.T) {
				hint := enableMonitoringHint(cloud, id)
				line, ok := strings.CutPrefix(hint, "To enable it, run: ")
				require.True(t, ok, hint)
				words, err := shlex.Split(line)
				require.NoError(t, err, hint)
				require.Equal(t, []string{"dtctl", "enable", cloud, "monitoring"}, words[:4], hint)
				require.Equal(t, id, words[len(words)-1], hint)

				// Flags go before the argument: after "--" they would be arguments too.
				argv := append(append(words[1:4:4], "--dry-run", "--no-agent"), words[4:]...)
				newMockEnvironmentAt(t, "readonly")
				code, _, errOut := runDryRun(t, nil, argv...)
				require.Zero(t, code, errOut)
				require.Contains(t, errOut, fmt.Sprintf("monitoring config %q", id))
			})
		}
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"abc-DEF_1.2": "abc-DEF_1.2",
		"a b":         "'a b'",
		"it's":        `'it'\''s'`,
		"":            "''",
	} {
		require.Equal(t, want, shellQuote(in), in)
	}
}
