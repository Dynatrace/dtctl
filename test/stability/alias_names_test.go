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
func noun(name string) string { return strings.TrimSuffix(name, "s") }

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
