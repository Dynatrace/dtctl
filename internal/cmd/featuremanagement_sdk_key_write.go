package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/internal/safety"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

func newCreateFMSDKKeyCmd() *cobra.Command {
	var keyType, stage string
	c := &cobra.Command{
		Use:     "sdk-key --stage <stage> --type <type>",
		Aliases: []string{"sdk-keys"},
		Short:   "Create an SDK key for a release stage",
		Long: `Create an SDK key: the credential an SDK of the given type uses to fetch one
release stage's flag configuration. The new key is printed in full, in every
output format, since it is created to be used; treat it as a live
credential.

A stage can hold several keys of a type, so an application can move to a new
key before the old one is revoked. To reuse an existing key instead, see
'dtctl get fm sdk-keys --stage <stage> --type <type> --reveal'.

Examples:
  dtctl create fm sdk-key --stage production --type server
  dtctl create fm sdk-key --stage staging --type web -o json
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			if keyType == "" {
				return fmt.Errorf("--type is required: server, web or mobile")
			}
			if !fmValidSDKKeyType(keyType) {
				return fmt.Errorf("invalid --type %q: must be one of server, web, mobile", keyType)
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			res, err := h.CreateSDKKey(project, s, featuremanagement.SDKKeyType(keyType))
			if err != nil {
				return err
			}
			var warnings []string
			if res.Existing > 0 {
				warnings = append(warnings, fmt.Sprintf("release stage %s already had %d %s key(s); 'dtctl get fm sdk-keys --stage %s --type %s --reveal' shows them for reuse",
					res.Key.ReleaseStageKey, res.Existing, keyType, res.Key.ReleaseStageKey, keyType))
			}
			if useFMTableView(ctx) {
				output.FprintWarning(currentStderr(ctx), "%s", fmSDKKeyNotice)
			}
			return printFMWrite(ctx, printer, "create", featuremanagement.KindSDKKey,
				fmt.Sprintf("Created %s SDK key in release stage %s of project %s", keyType, res.Key.ReleaseStageKey, project), true, warnings, res.Key)
		},
	}
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmSDKKeyStageHelp)
	c.Flags().StringVar(&keyType, "type", "", "the SDK the key is for: server|web|mobile (required)")
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmSDKKeyTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func newDeleteFMSDKKeyCmd() *cobra.Command {
	var (
		yes   bool
		stage string
	)
	c := &cobra.Command{
		Use:     "sdk-key <sdk-key> --stage <stage>",
		Aliases: []string{"sdk-keys"},
		Short:   "Revoke an SDK key",
		Long: `Revoke an SDK key of a release stage. Applications using it stop receiving
flags: their requests fail with 404 from then on.

The key can be given masked, as 'dtctl get fm sdk-keys' prints it
(dt01.server_us_AbCd123456.********), as its public part alone, or in full.

Because applications using the key break, it needs a context at the
dangerously-unrestricted safety level. Unless -y is given it asks you to type
the key's public part (dt01.server_us_AbCd123456) to confirm; without a
terminal to ask on, it needs -y.

Examples:
  dtctl delete fm sdk-key dt01.server_us_AbCd123456.******** --stage production
  dtctl delete fm sdk-key dt01.server_us_AbCd123456 --stage production -y
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationDeleteBucket)
			if err != nil {
				return err
			}
			stageKey, full, err := h.FindSDKKey(project, s, args[0])
			if err != nil {
				return err
			}
			what := fmt.Sprintf("SDK key %s of release stage %s in project %s; applications using it stop receiving flags", sdkfm.MaskSDKKey(full), stageKey, project)
			// The user types the key's public identifier, never its secret.
			// A key of an unexpected shape has none to type, so it falls
			// back to a y/N prompt.
			var ok bool
			if id := sdkfm.SDKKeyPublicID(full); id != "" {
				ok, err = confirmFMDataDeletion(ctx, yes, "SDK key", id, what)
			} else {
				ok, err = confirmFMDelete(ctx, yes, what)
			}
			if err != nil || !ok {
				return err
			}
			masked, err := h.RevokeSDKKey(project, stageKey, full)
			if err != nil {
				return err
			}
			return printFMDeleted(ctx, printer, featuremanagement.KindSDKKey, fmt.Sprintf("Revoked SDK key %s of release stage %s", masked, s),
				map[string]string{"projectKey": project, "releaseStageKey": s, "sdkKey": masked})
		},
	}
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmSDKKeyStageHelp)
	addFMYesFlag(c, &yes)
	return c
}

const fmSDKKeyStageHelp = "release stage of the key (required; never taken from the context)"
