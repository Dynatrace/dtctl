package cmd

import (
	"context"
	"slices"
	"testing"

	"github.com/spf13/cobra"
)

// TestResourceAliasTable holds every command named for a resource in
// resourceAliasTable, under every verb, to the table's aliases: a new verb's
// `dashboard` command that spells its own Aliases instead of calling
// withResourceAliases fails here, so the verbs cannot drift apart again.
func TestResourceAliasTable(t *testing.T) {
	form := map[string]string{} // command name -> resource
	for resource, set := range resourceAliasTable {
		for _, f := range set.forms {
			if other, dup := form[f]; dup {
				t.Fatalf("form %q belongs to both %q and %q", f, other, resource)
			}
			form[f] = resource
		}
	}

	seen := map[string]bool{}
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		for _, sub := range c.Commands() {
			if resource, ok := form[sub.Name()]; ok {
				seen[resource] = true
				want := resourceAliases(resource, sub.Name())
				if !slices.Equal(sub.Aliases, want) {
					t.Errorf("%s: aliases %q, want %q from resourceAliasTable[%q] (use withResourceAliases)",
						sub.CommandPath(), sub.Aliases, want, resource)
				}
			}
			walk(sub)
		}
	}
	walk(rootCmd)
	walk(newCommandTree(withInvocation(context.Background(), &invocation{concurrent: true})).root)

	for resource := range resourceAliasTable {
		if !seen[resource] {
			t.Errorf("resourceAliasTable[%q] names no command in the tree; delete it", resource)
		}
	}
}

func TestResourceAliasesSpellTheLongFormInTheCommandsNumber(t *testing.T) {
	if got, want := resourceAliases("slo", "slo"), []string{"slos", "service-level-objective"}; !slices.Equal(got, want) {
		t.Errorf("slo: %q, want %q", got, want)
	}
	if got, want := resourceAliases("slo", "slos"), []string{"slo", "service-level-objectives"}; !slices.Equal(got, want) {
		t.Errorf("slos: %q, want %q", got, want)
	}
	if got, want := resourceAliases("settings", "settings"), []string{"setting"}; !slices.Equal(got, want) {
		t.Errorf("settings: %q, want %q", got, want)
	}
}
