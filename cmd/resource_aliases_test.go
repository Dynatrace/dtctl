package cmd

import (
	"context"
	"slices"
	"testing"

	"github.com/spf13/cobra"

	cmdtestutil "github.com/Dynatrace/dtctl/cmd/testutil"
	"github.com/Dynatrace/dtctl/pkg/commands"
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
	if got, want := resourceAliases("dashboard", "dashboard"), []string{"dash", "db", "dashboards"}; !slices.Equal(got, want) {
		t.Errorf("dashboard: %q, want %q", got, want)
	}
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

// TestCatalogResolvesTheResourceAliases holds the catalog's alias map to the
// table: `dtctl commands <alias>` and its --required-scopes variant resolve an
// alias through commands.ResourceAliases, not through cobra, so an
// abbreviation or long spelling the commands accept but the map lacks finds
// nothing there.
func TestCatalogResolvesTheResourceAliases(t *testing.T) {
	listing := commands.Build(rootCmd)
	for resource, set := range resourceAliasTable {
		spellings := slices.Clone(set.short)
		if set.long != "" {
			spellings = append(spellings, set.long, set.long+"s")
		}
		for _, a := range spellings {
			target, ok := commands.ResourceAliases[a]
			if !ok || !slices.Contains(set.forms, target) {
				t.Errorf("commands.ResourceAliases[%q] = %q, want a form of %q (%q)", a, target, resource, set.forms)
				continue
			}
			if _, found := commands.FilterByResource(listing, a); !found {
				t.Errorf("dtctl commands %s finds no command", a)
			}
		}
	}
}

// TestAvailableResourcesHint pins the hint a verb prints without a resource,
// which shows each resource with its first alias: the abbreviation where the
// resource has one (`dashboard (dash)`), since that is the one worth knowing.
func TestAvailableResourcesHint(t *testing.T) {
	for _, verb := range []string{"create", "delete", "describe", "edit", "get"} {
		t.Run(verb, func(t *testing.T) {
			c, _, err := rootCmd.Find([]string{verb})
			if err != nil || c.Name() != verb {
				t.Fatalf("find %s: %v", verb, err)
			}
			err = requireSubcommand(c, nil)
			if err == nil {
				t.Fatalf("%s without a resource: no error", verb)
			}
			cmdtestutil.AssertGolden(t, "available-resources/"+verb, err.Error())
		})
	}
}
