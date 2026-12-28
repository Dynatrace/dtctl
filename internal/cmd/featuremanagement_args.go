package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// fmArgs wraps a positional-argument check so a refusal names what is
// missing and shows the command line, instead of cobra's bare "accepts 1
// arg(s), received 0". The names come from the command's Use: each <name>
// before the first flag is a required argument, in order.
func fmArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(c *cobra.Command, args []string) error {
		err := check(c, args)
		if err == nil {
			return nil
		}
		required, usage := fmUseArgs(c)
		if len(args) < len(required) {
			return fmt.Errorf("missing %s\n  usage: %s", strings.Join(required[len(args):], " and "), usage)
		}
		return fmt.Errorf("%w\n  usage: %s", err, usage)
	}
}

// fmUseArgs reads a command's Use: the <name> arguments it requires, and
// the command line to show, spelled with the short fm group name.
func fmUseArgs(c *cobra.Command) (required []string, usage string) {
	fields := strings.Fields(c.Use)
	for _, f := range fields[1:] {
		if strings.HasPrefix(f, "-") {
			break
		}
		if strings.HasPrefix(f, "<") && strings.HasSuffix(f, ">") {
			required = append(required, f)
		}
	}
	path := ""
	if c.HasParent() {
		path = c.Parent().CommandPath() + " "
	}
	path = strings.Replace(path, " "+fmGroupName+" ", " fm ", 1)
	return required, path + c.Use
}
