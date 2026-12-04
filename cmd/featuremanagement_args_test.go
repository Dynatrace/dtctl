package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/resources/featuremanagement"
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
