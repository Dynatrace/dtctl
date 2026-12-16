package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/config"

	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
)

// A missing argument is named, with the command line that takes it.
func TestFMArgsNamesTheMissingArgument(t *testing.T) {
	root := &cobra.Command{Use: "dtctl"}
	verb := &cobra.Command{Use: "describe"}
	group := &cobra.Command{Use: fmGroupName}
	c := &cobra.Command{Use: "feature-targeting <feature-key> --stage <stage>", Args: fmArgs(cobra.ExactArgs(1))}
	root.AddCommand(verb)
	verb.AddCommand(group)
	group.AddCommand(c)

	err := c.Args(c, nil)
	want := "missing <feature-key>\n  usage: dtctl describe fm feature-targeting <feature-key> --stage <stage>"
	if err == nil || err.Error() != want {
		t.Errorf("no args: err = %v, want %q", err, want)
	}
	if err := c.Args(c, []string{"a", "b"}); err == nil || !strings.Contains(err.Error(), "received 2") || !strings.Contains(err.Error(), "usage: dtctl describe fm") {
		t.Errorf("too many: err = %v", err)
	}
	if err := c.Args(c, []string{"a"}); err != nil {
		t.Errorf("one arg: err = %v", err)
	}
}

// A long stage key is cut at the column limit, so the other rows keep a
// narrow column and do not wrap.
func TestFMFeatureStagesClipLongKeys(t *testing.T) {
	long := strings.Repeat("stage-", 20)
	var buf bytes.Buffer
	printFMFeatureStages(&buf, "new-checkout", []featuremanagement.FeatureTargeting{{ReleaseStageKey: "dev"}, {ReleaseStageKey: long}}, nil)
	for _, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		if n := len([]rune(line)); n > fmStageColumnMax+50 {
			t.Errorf("line is %d characters: %q", n, line)
		}
	}
	if !strings.Contains(buf.String(), "…") {
		t.Errorf("long key not clipped:\n%s", buf.String())
	}
}

// In an fm command's --help, the flags about one thing sit together:
// --add-variant, --variant-name and --variant-value, then the --flag ones,
// rather than interleaved by which operation takes them.
func TestFMRelatedFlagsAreAdjacent(t *testing.T) {
	applyDevelopmentRegistration(map[string]bool{config.DevelopmentAll: true})
	t.Cleanup(func() { applyDevelopmentRegistration(nil) })

	topic := func(name string) string {
		for _, p := range []string{"add-", "remove-", "clear-"} {
			name = strings.TrimPrefix(name, p)
		}
		return strings.TrimSuffix(strings.Split(name, "-")[0], "s")
	}
	for _, verb := range rootCmd.Commands() {
		for _, group := range verb.Commands() {
			if group.Name() != fmGroupName {
				continue
			}
			for _, c := range group.Commands() {
				var order []string
				c.Flags().VisitAll(func(f *pflag.Flag) { order = append(order, topic(f.Name)) })
				last := map[string]int{}
				for i, tp := range order {
					if j, seen := last[tp]; seen && j != i-1 {
						t.Errorf("%s: --%s* flags are split (positions %d and %d): %v", c.CommandPath(), tp, j, i, order)
					}
					last[tp] = i
				}
			}
		}
	}
}
