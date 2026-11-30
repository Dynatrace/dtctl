package cmd

import (
	"bytes"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

type cloudIdentifierFixture struct{ id, name string }

func TestResolveCloudObjectByIDOrName(t *testing.T) {
	obj := &cloudIdentifierFixture{id: "obj-1", name: "my-conn"}
	byID := func(s string) (*cloudIdentifierFixture, error) {
		if s == obj.id {
			return obj, nil
		}
		return nil, errors.New("API error (404)")
	}
	byName := func(s string) (*cloudIdentifierFixture, error) {
		if s == obj.name {
			return obj, nil
		}
		return nil, errors.New("connection with name \"" + s + "\" not found")
	}

	for _, ident := range []string{"obj-1", "my-conn"} {
		got, err := resolveCloudObjectByIDOrName("GCP connection", ident, byID, byName)
		require.NoError(t, err, ident)
		require.Same(t, obj, got, ident)
	}

	_, err := resolveCloudObjectByIDOrName("GCP connection", "nope", byID, byName)
	require.EqualError(t, err, `GCP connection with name or ID "nope" not found`)

	denied := errors.New("access denied")
	_, err = resolveCloudObjectByIDOrName("GCP connection", "nope", byID,
		func(string) (*cloudIdentifierFixture, error) { return nil, denied })
	require.ErrorIs(t, err, denied, "a failure other than a miss must not be reported as not found")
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
// object, it is gone and the error names the positional form instead (#848).
func TestCloudNameSelectorRemoved(t *testing.T) {
	cases := [][]string{
		{"update", "aws", "connection", "--name", "c", "--role-arn", "arn:aws:iam::123456789012:role/r"},
		{"update", "azure", "connection", "--name", "c", "--client-secret", "s"},
		{"update", "gcp", "connection", "--name", "c", "--service-account-id", "a@example.invalid"},
		{"update", "azure", "monitoring", "--name", "c", "--locations", "eastus"},
		{"update", "gcp", "monitoring", "--name", "c", "--locations", "all"},
	}
	for _, args := range cases {
		t.Run(args[1]+" "+args[2], func(t *testing.T) {
			isolatedConfig(t, "contexts: []\n")
			var stderr bytes.Buffer
			code := Run(append(args, "--no-agent"), RunOptions{Stderr: &stderr})
			require.Equal(t, 2, code, stderr.String())
			require.Contains(t, stderr.String(),
				"unknown flag: --name (select by argument instead: dtctl "+args[0]+" "+args[1]+" "+args[2]+" <id-or-name>)")
		})
	}
}

// TestCloudNameSelectorDeprecatedOnStableCommands: where the command is
// stable, --name keeps working through a deprecation cycle instead (#848).
func TestCloudNameSelectorDeprecatedOnStableCommands(t *testing.T) {
	for path, cmd := range map[string]*cobra.Command{
		"update aws monitoring":    updateAWSMonitoringConfigCmd,
		"enable aws monitoring":    enableAWSMonitoringCmd,
		"enable azure monitoring":  enableAzureMonitoringCmd,
		"enable gcp monitoring":    enableGCPMonitoringCmd,
		"disable aws monitoring":   disableAWSMonitoringCmd,
		"disable azure monitoring": disableAzureMonitoringCmd,
		"disable gcp monitoring":   disableGCPMonitoringCmd,
		"edit aws monitoring":      editAWSMonitoringCmd,
		"edit azure monitoring":    editAzureMonitoringCmd,
		"edit gcp monitoring":      editGCPMonitoringCmd,
	} {
		f := cmd.Flags().Lookup("name")
		require.NotNil(t, f, path)
		require.Equal(t, monitoringNameSelectorDeprecation, f.Deprecated, path)
	}
}
