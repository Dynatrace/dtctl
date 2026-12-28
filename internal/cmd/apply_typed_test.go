package cmd

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/apply"
	"github.com/Dynatrace/dtctl/internal/client"
)

// TestApplyTypedCoversExplicitResourceTypes holds that every type the applier
// accepts by name has its `apply <type>` subcommand, and no other.
func TestApplyTypedCoversExplicitResourceTypes(t *testing.T) {
	var specs []apply.ResourceType
	for _, s := range applyTypeSpecs {
		specs = append(specs, s.resource)
	}
	require.ElementsMatch(t, apply.ExplicitResourceTypes, specs)

	var names []string
	for _, c := range applyCmd.Commands() {
		names = append(names, c.Name())
	}
	for _, want := range []string{"anomaly-detector", "bucket", "dashboard", "document", "notebook", "segment", "settings", "slo", "workflow"} {
		require.Contains(t, names, want, "apply %s is not registered", want)
	}
}

// TestApplyTypedFlags: every `apply <type>` takes apply's common flags; the
// document-only and admin-only flags only where they apply, so a flag that
// would do nothing is refused instead of ignored.
func TestApplyTypedFlags(t *testing.T) {
	common := []string{"file", "set", "show-diff", "no-hooks", "id", "dry-run"}
	for _, c := range applyTypedCmds {
		spec := applyTypeSpecs[slices.IndexFunc(applyTypeSpecs, func(s applyTypeSpec) bool { return s.name == c.Name() })]
		for _, f := range common {
			require.NotNil(t, c.Flags().Lookup(f), "apply %s has no --%s", c.Name(), f)
		}
		has := func(f string) bool { return c.Flags().Lookup(f) != nil }
		require.Equal(t, spec.writeID, has("write-id"), "apply %s --write-id", c.Name())
		require.Equal(t, spec.docType, has("type"), "apply %s --type", c.Name())
		require.Equal(t, spec.document, has("label"), "apply %s --label", c.Name())
		require.Equal(t, spec.document, has("create-snapshot"), "apply %s --create-snapshot", c.Name())
		require.Equal(t, spec.document, has("snapshot-description"), "apply %s --snapshot-description", c.Name())
		require.Equal(t, spec.adminScope != "", has("admin-access"), "apply %s --admin-access", c.Name())
	}
}

// TestApplyKeepsItsFlags: adding `apply <type>` leaves `apply -f` as it was.
func TestApplyKeepsItsFlags(t *testing.T) {
	for _, f := range []string{"file", "set", "show-diff", "no-hooks", "id", "write-id", "type", "label", "create-snapshot", "snapshot-description", "admin-access", "dry-run"} {
		require.NotNil(t, applyCmd.Flags().Lookup(f), "apply lost --%s", f)
	}
	require.Equal(t, "apply -f <file>", applyCmd.Use)
}

// TestApplyTypedAliases: the aliases resolve to the subcommand.
func TestApplyTypedAliases(t *testing.T) {
	for alias, want := range map[string]string{
		"dashboards": "dashboard", "dash": "dashboard", "db": "dashboard",
		"wf": "workflow", "nb": "notebook", "doc": "document", "slos": "slo",
		"bkt": "bucket", "seg": "segment",
		"setting": "settings", "ad": "anomaly-detector",
	} {
		c, _, err := rootCmd.Find([]string{"apply", alias, "-f", "x.yaml"})
		require.NoError(t, err, alias)
		require.Equal(t, want, c.Name(), "apply %s", alias)
	}
}

// TestApplyTyped_DryRunAppliesAsNamedType: the named type wins over detection.
// The piped file has "tasks", so `apply -f` would call it a workflow.
func TestApplyTyped_DryRunAppliesAsNamedType(t *testing.T) {
	srv, mutating := newNoWriteServer(t)

	code, out, errOut := runWithStdin(t, srv.URL, "name: availability\ntasks: {}\n", "apply", "slo", "-f", "-", "--dry-run", "-o", "json")

	require.Zero(t, code, "stdout:\n%s\nstderr:\n%s", out, errOut)
	require.Contains(t, out, `"resourceType": "slo"`)
	require.Empty(t, mutating())

	code, out, errOut = runWithStdin(t, srv.URL, "name: availability\ntasks: {}\n", "apply", "-f", "-", "--dry-run", "-o", "json")
	require.Zero(t, code, "stdout:\n%s\nstderr:\n%s", out, errOut)
	require.Contains(t, out, `"resourceType": "workflow"`)
}

// TestApplyTyped_RefusesFlagOfAnotherType: a document-only flag on a
// non-document type is an unknown flag, not a silent no-op.
func TestApplyTyped_RefusesFlagOfAnotherType(t *testing.T) {
	srv, mutating := newNoWriteServer(t)

	code, out, errOut := runWithStdin(t, srv.URL, "name: x\n", "apply", "slo", "-f", "-", "--create-snapshot")

	require.Equal(t, client.ExitUsageError, code, "stdout:\n%s\nstderr:\n%s", out, errOut)
	require.Contains(t, out+errOut, "create-snapshot")
	require.Empty(t, mutating())
}

// TestApplyTyped_WriteIDOnlyWhereWrittenBack: --write-id is offered only by the
// types whose apply writes the created ID back into the file.
func TestApplyTyped_WriteIDOnlyWhereWrittenBack(t *testing.T) {
	var with []string
	for _, c := range applyTypedCmds {
		if c.Flags().Lookup("write-id") != nil {
			with = append(with, c.Name())
		}
	}
	require.ElementsMatch(t, []string{"dashboard", "document", "notebook", "workflow"}, with)
}

// TestApplyTyped_EmptyArrayIsAnError: an empty array used to reach the printer
// with no result and panic on results[0].
func TestApplyTyped_EmptyArrayIsAnError(t *testing.T) {
	srv, mutating := newNoWriteServer(t)

	code, out, errOut := runWithStdin(t, srv.URL, "[]\n", "apply", "slo", "-f", "-")

	require.NotZero(t, code, "stdout:\n%s\nstderr:\n%s", out, errOut)
	require.Contains(t, out+errOut, "empty array")
	require.Empty(t, mutating())
}
