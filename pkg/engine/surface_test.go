package engine_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/version"
	"github.com/Dynatrace/dtctl/pkg/engine"
)

// TestExitCodes pins the exit codes a host compares Result.ExitCode with.
// They are dtctl's process exit codes, so a change here changes the CLI too.
func TestExitCodes(t *testing.T) {
	require.Equal(t, 0, engine.ExitSuccess)
	require.Equal(t, 1, engine.ExitError)
	require.Equal(t, 2, engine.ExitUsageError)
	require.Equal(t, 3, engine.ExitAuthError)
	require.Equal(t, 4, engine.ExitNotFoundError)
	require.Equal(t, 5, engine.ExitPermissionError)
}

// TestUsageErrorExitCode: a command line Parse refuses carries the exit code
// a host reads as engine.ExitUsageError.
func TestUsageErrorExitCode(t *testing.T) {
	_, err := engine.Parse(context.Background(), engine.ParseRequest{Command: "get workflows --no-such-flag"})
	var usage *engine.UsageError
	require.ErrorAs(t, err, &usage)
	require.Equal(t, engine.ExitUsageError, usage.ExitCode)
}

// TestFileKey: the spellings of one path are one key, and it is the key Parse
// reports a file under.
func TestFileKey(t *testing.T) {
	for _, spelling := range []string{"x.yaml", "./x.yaml", "/x.yaml", "dir/../x.yaml"} {
		require.Equal(t, "x.yaml", engine.FileKey(spelling), spelling)
	}
	require.Equal(t, "dir/x.yaml", engine.FileKey("./dir/x.yaml"))

	parsed, err := engine.Parse(context.Background(), engine.ParseRequest{Command: "apply -f ./dir/x.yaml"})
	require.NoError(t, err)
	require.Equal(t, []string{engine.FileKey("./dir/x.yaml")}, parsed.InputFiles)
}

// TestVersion: built as part of the dtctl module, as this test is, Version is
// the version dtctl names for itself. A program that imports the module gets
// the module version its build selected instead, which a test inside the
// module cannot observe.
func TestVersion(t *testing.T) {
	require.Equal(t, version.Version, engine.Version())
	require.NotEmpty(t, engine.Version())
}
