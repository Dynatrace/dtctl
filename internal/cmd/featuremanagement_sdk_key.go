package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
)

// fmSDKKeyTypes are the values --type accepts on the SDK key commands.
var fmSDKKeyTypes = []string{"server", "web", "mobile"}

// fmSDKKeyNotice is printed on stderr with revealed key values in the table
// view. It goes to stderr so it cannot end up in a piped value.
const fmSDKKeyNotice = "SDK key values are live credentials: keep them out of logs, tickets and chat."

func newGetFMSDKKeysCmd() *cobra.Command {
	var (
		stage    string
		keyTypes []string
		reveal   bool
	)
	c := &cobra.Command{
		Use:     "sdk-keys",
		Aliases: []string{"sdk-key"},
		Short:   "Get the SDK keys of a project's release stages",
		Long: `Get the SDK keys of a Feature Management project, in every release stage or
in one with --stage.

An SDK key is the credential an SDK uses to fetch one release stage's flag
configuration. Key values are masked in every output format, the --agent
envelope included: a masked key keeps its public, log-safe part and hides the
secret, as in dt01.server_us_AbCd123456.********.

--reveal prints the full values, so an existing key can be reused instead of
creating a new one each time. Treat revealed values as live credentials.

The release stage is a key; a name is accepted too when no stage has it as a
key. The project comes from --project, or from the context's default project.

Examples:
  # Every stage's SDK keys, values masked
  dtctl get fm sdk-keys --project checkout

  # The full value of the production stage's server keys, to reuse one
  dtctl get fm sdk-keys --stage production --type server --reveal

  # Server and web keys only
  dtctl get fm sdk-keys -s production --type server,web

  # Wide output (adds who created each key)
  dtctl get fm sdk-keys -o wide
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			types := make([]featuremanagement.SDKKeyType, 0, len(keyTypes))
			for _, t := range keyTypes {
				if !fmValidSDKKeyType(t) {
					return fmt.Errorf("invalid --type %q: must be one of server, web, mobile", t)
				}
				types = append(types, featuremanagement.SDKKeyType(t))
			}
			if cmd.Flags().Changed(fmStageFlag) && stage == "" {
				return fmt.Errorf("--%s must not be empty", fmStageFlag)
			}
			cfg, c, printer, err := setup(ctx)
			if err != nil {
				return err
			}
			project, err := resolveFMProject(cmd, cfg)
			if err != nil {
				return err
			}
			keys, err := featuremanagement.NewHandler(c).ListSDKKeys(project, stage, featuremanagement.SDKKeyListOptions{
				Types:  types,
				Reveal: reveal,
			})
			if err != nil {
				return err
			}
			if reveal && len(keys) > 0 && useFMTableView(ctx) {
				output.FprintWarning(currentStderr(ctx), "%s", fmSDKKeyNotice)
			}
			return printer.PrintList(keys)
		},
	}
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", "release stage key (default: every stage)")
	c.Flags().StringSliceVar(&keyTypes, "type", nil, "only keys of these types: server|web|mobile (repeatable or comma-separated)")
	c.Flags().BoolVar(&reveal, "reveal", false, "print full key values instead of masking the secret")
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmSDKKeyTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func fmValidSDKKeyType(t string) bool {
	for _, v := range fmSDKKeyTypes {
		if t == v {
			return true
		}
	}
	return false
}
