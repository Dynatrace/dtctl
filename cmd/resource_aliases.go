package cmd

import (
	"fmt"
	"slices"

	"github.com/spf13/cobra"
)

// resourceAliasSet is every spelling, other than its own name, that a command
// for one resource type answers to.
type resourceAliasSet struct {
	// forms are the resource's names in both numbers, the singular first:
	// `describe dashboard` and `get dashboards`. A command accepts every form
	// that is not its own name. A resource whose name is the same in both
	// numbers (settings) lists its other spelling instead.
	forms []string
	// short are the abbreviations, identical under every verb.
	short []string
	// long is the spelled-out singular of an abbreviated name. A command
	// accepts it in its own number: `describe slo service-level-objective`,
	// `get slos` as `service-level-objectives`.
	long string
}

// resourceAliasTable is the one place a resource type's aliases are spelled.
// The commands for a type under every verb (create, describe, delete, edit,
// get, history, restore, ...) read their aliases from it through
// withResourceAliases, so `create dashboard` and `describe dashboard` cannot
// drift apart again.
//
// The catalog's commands.ResourceAliases must name every abbreviation and long
// spelling here, so `dtctl commands <alias>` finds what the alias runs.
//
// These are stable commands: an alias may be added here, never removed or
// renamed. Each one must still pass the 1.0 alias rule
// (test/stability/alias_names_test.go): a shortening or a singular/plural
// variant of its command's name, colliding with no other command.
//
// Guard: go test ./cmd/ -run TestResourceAliasTable
var resourceAliasTable = map[string]resourceAliasSet{
	"anomaly-detector": {forms: []string{"anomaly-detector", "anomaly-detectors"}, short: []string{"ad"}},
	"bucket":           {forms: []string{"bucket", "buckets"}, short: []string{"bkt"}},
	"dashboard":        {forms: []string{"dashboard", "dashboards"}, short: []string{"dash", "db"}},
	"document":         {forms: []string{"document", "documents"}, short: []string{"doc"}},
	"notebook":         {forms: []string{"notebook", "notebooks"}, short: []string{"nb"}},
	"segment":          {forms: []string{"segment", "segments"}, short: []string{"seg"}},
	"settings":         {forms: []string{"settings", "setting"}},
	"slo":              {forms: []string{"slo", "slos"}, long: "service-level-objective"},
	"workflow":         {forms: []string{"workflow", "workflows"}, short: []string{"wf"}},
}

// resourceAliases returns the aliases of the command called name for
// resource: the abbreviations, its other forms, and the long spelling in the
// command's own number.
func resourceAliases(resource, name string) []string {
	set, ok := resourceAliasTable[resource]
	if !ok {
		panic(fmt.Sprintf("resourceAliases: %q is not in resourceAliasTable", resource))
	}
	own := -1
	for i, f := range set.forms {
		if f == name {
			own = i
		}
	}
	if own < 0 {
		panic(fmt.Sprintf("resourceAliases: command %q is not a form of %q", name, resource))
	}
	// The abbreviations come first: requireSubcommand's "Available resources"
	// hint shows a command's first alias, and the shortcut is the one worth
	// showing there (`dashboard (dash)`, not `dashboard (dashboards)`).
	aliases := slices.Clone(set.short)
	for _, f := range set.forms {
		if f != name {
			aliases = append(aliases, f)
		}
	}
	if set.long != "" {
		if own == 0 {
			aliases = append(aliases, set.long)
		} else {
			aliases = append(aliases, set.long+"s")
		}
	}
	return aliases
}

// withResourceAliases sets c's aliases from resourceAliasTable and returns c.
// Call it in the command's constructor, in place of an Aliases field.
func withResourceAliases(c *cobra.Command, resource string) *cobra.Command {
	c.Aliases = resourceAliases(resource, c.Name())
	return c
}
