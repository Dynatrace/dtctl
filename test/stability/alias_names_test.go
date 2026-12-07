package stability_test

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/Dynatrace/dtctl/cmd"
)

// noun reduces a command name to the thing it names, so the singular and
// plural spellings of one resource (`get segments`, `describe segment`) count
// as the same noun.
func noun(name string) string {
	n := strings.TrimSuffix(name, "s")
	if same, ok := sameNoun[n]; ok {
		return same
	}
	return n
}

// sameNoun maps a name onto the one its family uses under other verbs:
// `get <cloud> monitoring-configs` (#850) lists what create, describe, edit
// and the rest call `<cloud> monitoring`.
var sameNoun = map[string]string{"monitoring-config": "monitoring"}

// TestAliasesNameOnlyTheirOwnCommand holds every alias in the complete command
// tree to the 1.0 rule (#851): an alias is a shortening of its command's name
// or a singular/plural variant, so it never equals a command name, or another
// command's alias, anywhere in the tree for a different noun. That covers a
// verb or subcommand that resolves elsewhere (`describe set` next to
// `config set`). The same alias on one noun under several verbs (`seg` for
// `get segments` and `delete segment`) is the point of an alias and passes.
func TestAliasesNameOnlyTheirOwnCommand(t *testing.T) {
	commands := cmd.CommandNames()

	// word -> the nouns it resolves to, and where.
	type use struct{ noun, where string }
	uses := map[string][]use{}
	for path, aliases := range commands {
		name := path[strings.LastIndex(path, " ")+1:]
		uses[name] = append(uses[name], use{noun(name), "command " + path})
		for _, a := range aliases {
			uses[a] = append(uses[a], use{noun(name), fmt.Sprintf("alias %q of %s", a, path)})
		}
	}

	var bad []string
	for path, aliases := range commands {
		name := path[strings.LastIndex(path, " ")+1:]
		for _, a := range aliases {
			for _, u := range uses[a] {
				if u.noun != noun(name) {
					bad = append(bad, fmt.Sprintf("alias %q of %s is also %s", a, path, u.where))
				}
			}
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("an alias must name only its own command:\n  %s", strings.Join(bad, "\n  "))
	}
}

// aliasShapeExceptions are aliases the shape rule below rejects that name
// their command unambiguously all the same, keyed "<command name> <alias>" so
// one entry covers the command under every verb. Each carries its reason. The
// list is meant to stay short: an alias is not added here to make the test
// pass, only when it is the word a user reaches for.
var aliasShapeExceptions = map[string]string{
	"copilot chat":                           "chatting is what the command does",
	"trash deleted":                          "trash lists deleted documents",
	"allocations memory":                     "allocation profiling is memory profiling",
	"token revoke":                           "deleting a token is revoking it",
	"delete-context rm-ctx":                  "the Unix spelling of delete",
	"delete-credentials rm-credentials":      "the Unix spelling of delete",
	"release-stage stage":                    "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stage stages":                   "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stages stage":                   "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stages stages":                  "Feature Management calls a release stage a stage, as its --stage flag does",
	"override self-targeting":                "the Feature Management app calls overrides self-targeting",
	"overrides self-targeting":               "the Feature Management app calls overrides self-targeting",
	"copilot chat":                           "chatting is what the command does",
	"trash deleted":                          "trash lists deleted documents",
	"allocations memory":                     "allocation profiling is memory profiling",
	"token revoke":                           "deleting a token is revoking it",
	"delete-context rm-ctx":                  "the Unix spelling of delete",
	"delete-credentials rm-credentials":      "the Unix spelling of delete",
	"release-stage stage":                    "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stage stages":                   "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stages stage":                   "Feature Management calls a release stage a stage, as its --stage flag does",
	"release-stages stages":                  "Feature Management calls a release stage a stage, as its --stage flag does",
	"feature-targeting-rule targeting-rule":  "the rule noun without its feature- prefix",
	"feature-targeting-rule targeting-rules": "the rule noun without its feature- prefix",
}

// readsAsVerb are shortenings every command-line user already reads as a
// different, generic command; an alias may not be one of them.
var readsAsVerb = map[string]string{
	"cp":  "copy",
	"mv":  "move",
	"ls":  "list",
	"rm":  "delete",
	"set": "set", // `describe set` read as `config set`
}

// TestAliasesAreShorteningsOfTheirCommand enforces the shape half of the 1.0
// alias rule (#851): an alias is a singular/plural variant of its command's
// name, or a shortening of it -- its letters appear in the name, in order,
// starting with the name's first letter (`wf` for workflows, `bkt` for
// buckets, `azconn` for azure connection) -- or the long form the name
// shortens (`service-level-objective` for slo). A shortening that is also the
// start of a different resource's name reads as that resource and fails: `az`
// is spelled from analyzers, but every reader takes it for azure, which is why
// it went. That holds across the whole tree, so re-adding `az` under any verb
// fails here, and so does a generic verb (`cp`, read as copy).
func TestAliasesAreShorteningsOfTheirCommand(t *testing.T) {
	commands := cmd.CommandNames()

	// Every resource name in the tree: a command below a verb. Top-level verbs
	// are not resources, so `doc` (documents) is not read as doctor.
	var resources []string
	for path := range commands {
		if strings.Contains(path, " ") {
			resources = append(resources, path[strings.LastIndex(path, " ")+1:])
		}
	}

	var bad []string
	for path, aliases := range commands {
		parts := strings.Fields(path)
		name := parts[len(parts)-1]
		qualified := name
		if len(parts) >= 3 { // `get aws connection`: the parent qualifies the name
			qualified = parts[len(parts)-2] + name
		}
		for _, a := range aliases {
			if _, ok := aliasShapeExceptions[name+" "+a]; ok {
				continue
			}
			if problem := aliasShapeProblem(a, name, qualified, resources); problem != "" {
				bad = append(bad, fmt.Sprintf("alias %q of %s: %s", a, path, problem))
			}
		}
	}
	sort.Strings(bad)
	if len(bad) > 0 {
		t.Errorf("an alias must be a shortening or a singular/plural variant of its command's name\n"+
			"(or, with a reason, an entry in aliasShapeExceptions):\n  %s", strings.Join(bad, "\n  "))
	}

	// Every exception still names a live alias, so the list cannot rot.
	live := map[string]bool{}
	for path, aliases := range commands {
		name := path[strings.LastIndex(path, " ")+1:]
		for _, a := range aliases {
			live[name+" "+a] = true
		}
	}
	for key := range aliasShapeExceptions {
		if !live[key] {
			t.Errorf("aliasShapeExceptions entry %q names no alias in the tree; delete it", key)
		}
	}
}

// aliasShapeProblem reports why alias is not an acceptable alias of the
// command called name (qualified: name prefixed with its parent's, for a
// nested resource), or "" when it is. resources are the resource names in the
// tree.
func aliasShapeProblem(alias, name, qualified string, resources []string) string {
	if noun(alias) == noun(name) {
		return "" // singular/plural variant
	}
	if verb, ok := readsAsVerb[alias]; ok {
		if verb == name {
			return "" // the generic spelling of this very command (`rm` for delete)
		}
		return fmt.Sprintf("reads as %q", verb)
	}
	if isShortening(name, alias) {
		return "" // the long form of an abbreviated name
	}
	if !isShortening(alias, name) && !isShortening(alias, qualified) {
		return fmt.Sprintf("not a shortening of %q", name)
	}
	for _, other := range resources {
		if noun(other) == noun(name) || other == alias || !strings.HasPrefix(other, alias) {
			continue
		}
		// A resource of the same family (`extension-config` for `ext`) or
		// one built from the alias itself (`<alias>-...`) is not misread.
		if strings.HasPrefix(other, noun(name)) || other[len(alias)] == '-' {
			continue
		}
		return fmt.Sprintf("reads as %q, another resource", other)
	}
	return ""
}

// isShortening reports whether short's letters appear in long in order,
// starting with long's first letter.
func isShortening(short, long string) bool {
	if short == "" || long == "" || short[0] != long[0] {
		return false
	}
	i := 0
	for j := 0; j < len(long) && i < len(short); j++ {
		if long[j] == short[i] {
			i++
		}
	}
	return i == len(short)
}

// TestAliasShapeRuleRejectsTheRemovedAliases pins the rule to the aliases #851
// removed: putting any of them back, on any command, must fail -- and the
// aliases that stayed must keep passing.
func TestAliasShapeRuleRejectsTheRemovedAliases(t *testing.T) {
	resources := []string{"analyzers", "analyzer", "azure", "copilot", "settings", "segments",
		"segment", "environment-share", "workflows", "buckets"}
	for _, tc := range []struct{ alias, name string }{
		{"az", "analyzer"},
		{"az", "analyzers"},
		{"cp", "copilot"},
		{"set", "settings"},
		{"filter-segment", "segment"},
		{"filter-segments", "segments"},
		{"share", "environment-share"},
	} {
		if aliasShapeProblem(tc.alias, tc.name, tc.name, resources) == "" {
			t.Errorf("alias %q of %q passes the rule; it was removed for naming something else", tc.alias, tc.name)
		}
	}
	for _, tc := range []struct{ alias, name string }{
		{"wf", "workflows"}, {"bkt", "buckets"}, {"segment", "segments"}, {"seg", "segment"},
	} {
		if p := aliasShapeProblem(tc.alias, tc.name, tc.name, resources); p != "" {
			t.Errorf("alias %q of %q fails the rule: %s", tc.alias, tc.name, p)
		}
	}
}
