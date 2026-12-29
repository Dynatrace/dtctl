package cmd

import (
	"sort"
	"testing"

	"github.com/spf13/cobra"
)

// getListsFetchingTheirPage are the get lists that, with --limit (or agent
// mode's default page), fetch only the page they print and continue with the
// API's own page key. Where a flag is named, the list fetches every item when
// it is given.
var getListsFetchingTheirPage = map[string]string{
	"get aws connections":          "",
	"get aws monitoring-configs":   "",
	"get azure connections":        "",
	"get azure monitoring-configs": "",
	"get dashboards":               "",
	"get documents":                "",
	"get extension-configs":        "--version filters in memory",
	"get extensions":               "--name filters in memory",
	"get gcp connections":          "",
	"get gcp monitoring-configs":   "",
	"get groups":                   "",
	"get hub-extension-releases":   "",
	"get hub-extensions":           "--search filters in memory",
	"get notebooks":                "",
	"get settings":                 "",
	"get slos":                     "",
	"get trash":                    "--watch polls the whole list",
	"get users":                    "",
}

// getListsPagedInMemory are the get subcommands that take the get-wide
// --limit but fetch everything they print, with the reason. --limit and
// --page-key page what they fetched. A list that moves to fetching its page
// moves to the map above.
var getListsPagedInMemory = map[string]string{
	"get actions":                        "the API returns a flat list, one response",
	"get analyzers":                      "dtctl reads only the API's first page",
	"get anomaly-detectors":              "sorted by title and filtered by --enabled in memory",
	"get apis":                           "the environment's API index, one response",
	"get apps":                           "the API returns every app in one response",
	"get aws":                            "a group of subcommands",
	"get aws monitoring-feature-sets":    "one response",
	"get aws monitoring-regions":         "one response",
	"get azure":                          "a group of subcommands",
	"get azure monitoring-feature-sets":  "one response",
	"get azure monitoring-locations":     "one response",
	"get breakpoints":                    "one response",
	"get buckets":                        "the API returns every bucket in one response",
	"get copilot-skills":                 "one response",
	"get edgeconnects":                   "one response",
	"get environment":                    "prints one object",
	"get functions":                      "built from the app list, one response",
	"get gcp":                            "a group of subcommands",
	"get gcp connections principal":      "prints one object",
	"get gcp monitoring-feature-sets":    "one response",
	"get gcp monitoring-locations":       "one response",
	"get intents":                        "built from the app list, one response",
	"get license":                        "prints one object",
	"get license-settings":               "one response",
	"get lookups":                        "a DQL query, one response",
	"get notifications":                  "one response",
	"get runtime-type-definitions":       "prints one object",
	"get sdk-versions":                   "prints one object",
	"get segments":                       "one response",
	"get settings-schemas":               "one response",
	"get slo-templates":                  "dtctl reads only the API's first page",
	"get workflow-execution-task-result": "prints one object",
}

// TestGetListsAreClassifiedByHowTheyPage: every get subcommand that takes the
// get-wide --limit is in exactly one of the two maps, so a new list has to
// say how it pages, and the maps name no command that does not exist. Which
// lists fetch only their page is the engine tests' to show
// (pkg/engine/list_paging_test.go); this pins the inventory.
func TestGetListsAreClassifiedByHowTheyPage(t *testing.T) {
	seen := map[string]bool{}
	walkCommands(rootCmd, func(c *cobra.Command) {
		if (c.RunE == nil && c.Run == nil) || getVerbOf(c) == nil || c == getVerbOf(c) {
			return
		}
		lp := &listPaging{cmd: c}
		if !lp.usesGetLimit() {
			return
		}
		name := lp.commandPath()
		seen[name] = true
		_, fetches := getListsFetchingTheirPage[name]
		_, inMemory := getListsPagedInMemory[name]
		switch {
		case fetches && inMemory:
			t.Errorf("%s is in both maps", name)
		case !fetches && !inMemory:
			t.Errorf("%s takes the get-wide --limit but is in neither map: add it to getListsFetchingTheirPage if it fetches only the page it prints (fetchList), or to getListsPagedInMemory with the reason it cannot", name)
		}
	})
	var stale []string
	for _, m := range []map[string]string{getListsFetchingTheirPage, getListsPagedInMemory} {
		for name := range m {
			if !seen[name] {
				stale = append(stale, name)
			}
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		t.Errorf("%s is listed but is not a get subcommand with the get-wide --limit", name)
	}
}
