package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/internal/safety"
)

// fmOverrideView is what an override write prints: the stage rows in table
// view, the API's shape otherwise.
func fmOverrideView(cmd *cobra.Command, o *featuremanagement.FeatureOverrides) any {
	if useFMTableView(cmdContext(cmd)) {
		return featuremanagement.FeatureOverrideRows(o)
	}
	return o
}

func newUpdateFMOverridesCmd() *cobra.Command {
	var (
		stage, variant  string
		clearOverride   bool
		setKeys         []string
		addKeys, rmKeys []string
	)
	c := &cobra.Command{
		Use:     "override [feature-key-or-name]",
		Aliases: []string{"overrides", fmSelfTargetingAlias},
		Short:   "Change your own variant overrides or targeting keys",
		Long: `Change your own variant overrides. They apply only to evaluations carrying one
of your targeting keys, so you can test a variant without changing targeting
for anyone else. They are yours alone, so a readwrite-mine context can change
them.

With a feature, --stage and --variant serve you that variant there; --clear
removes your override in the stage instead. These are the only flags a
feature takes.

Without a feature, the targeting-key flags change your targeting keys in the
project: the values your SDK evaluations pass, case-sensitive.
--targeting-key replaces the list with the keys given (repeat it, or separate
keys with commas; an empty value clears them); --add-targeting-key and
--remove-targeting-key change one at a time. These are the only flags
without a feature. The app calls overrides self-targeting.

Examples:
  dtctl update fm override new-checkout --stage staging --variant enabled
  dtctl update fm override new-checkout --stage staging --clear
  dtctl update fm override --add-targeting-key my-user-id
  dtctl update fm override --targeting-key my-user-id --targeting-key my-device-id
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			keyFlags := changedAny(cmd, "targeting-key", "add-targeting-key", "remove-targeting-key")
			overrideFlags := changedAny(cmd, "stage", "variant", "clear")
			if len(args) == 0 {
				if overrideFlags {
					return fmt.Errorf("--stage, --variant and --clear need a feature: dtctl update fm override <feature> --stage <stage> --variant <variant>; without one, pass only the targeting-key flags")
				}
				if !keyFlags {
					return fmt.Errorf("nothing to update: pass a feature with --stage and --variant or --clear, or --targeting-key, --add-targeting-key or --remove-targeting-key")
				}
			} else {
				if keyFlags {
					return fmt.Errorf("--targeting-key, --add-targeting-key and --remove-targeting-key change your targeting keys in the project and take no feature; with a feature, pass only --stage with --variant or --clear")
				}
				if strings.TrimSpace(stage) == "" {
					return fmt.Errorf("--stage is required with a feature")
				}
				if clearOverride == (variant != "") {
					return fmt.Errorf("pass exactly one of --variant and --clear")
				}
			}
			_, project, h, printer, err := setupFMWriteAs(cmd, safety.OperationUpdate, safety.OwnershipOwn)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				change := featuremanagement.TargetingKeysChange{Add: addKeys, Remove: rmKeys}
				if cmd.Flags().Changed("targeting-key") {
					change.Set = &setKeys
				}
				keys, changed, err := h.UpdateTargetingKeys(project, change)
				if err != nil {
					return err
				}
				msg := fmt.Sprintf("Updated your targeting keys in project %s", project)
				if !changed {
					msg = fmNothingToChange("your targeting keys in project %s already are as requested", project)
				}
				var view any = map[string][]string{"targetingKeys": keys}
				if useFMTableView(ctx) {
					view = featuremanagement.TargetingKeyRows(keys)
				}
				return printFMWrite(ctx, printer, "update", featuremanagement.KindOverride, msg, changed, nil, view)
			}
			var v *string
			if !clearOverride {
				v = &variant
			}
			res, err := h.SetOverride(project, args[0], stage, v)
			if err != nil {
				return err
			}
			msg := fmt.Sprintf("Updated your override of feature %s in stage %s", res.Overrides.FeatureKey, stage)
			if !res.Changed {
				msg = fmNothingToChange("your override of feature %s in stage %s already is as requested", res.Overrides.FeatureKey, stage)
			}
			return printFMWrite(ctx, printer, "update", featuremanagement.KindOverride, msg, res.Changed, nil, fmOverrideView(cmd, res.Overrides))
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", "release stage of the override")
	c.Flags().StringVar(&variant, "variant", "", "variant to serve you in the stage")
	c.Flags().BoolVar(&clearOverride, "clear", false, "remove your override in the stage")
	c.Flags().StringSliceVar(&setKeys, "targeting-key", nil, "replace your targeting keys with these (repeatable or comma-separated; empty clears them)")
	c.Flags().StringArrayVar(&addKeys, "add-targeting-key", nil, "add a targeting key (repeatable)")
	c.Flags().StringArrayVar(&rmKeys, "remove-targeting-key", nil, "remove a targeting key (repeatable)")
	fmAcceptPluralTargetingKeys(c)
	return c
}

func newDeleteFMOverridesCmd() *cobra.Command {
	var (
		yes, all, allKeys bool
		rmKeys            []string
	)
	c := &cobra.Command{
		Use:     "override [feature-key-or-name]",
		Aliases: []string{"overrides", fmSelfTargetingAlias},
		Short:   "Delete your own variant overrides or targeting keys",
		Long: `Delete your own variant overrides: of one feature in every stage, or with
--all every override you have in the project. --targeting-key removes the
targeting keys given (repeatable or comma-separated); --all-targeting-keys
deletes every one of them, after which your overrides match no evaluation.
They are yours alone, so a readwrite-mine context can delete them. The app
calls overrides self-targeting.

To remove your override in one stage only, use
'dtctl update fm override <feature> --stage <stage> --clear'. It asks for
confirmation unless -y is given; without a terminal to ask on, it needs -y.

Examples:
  dtctl delete fm override new-checkout
  dtctl delete fm override --all
  dtctl delete fm override --targeting-key my-device-id
  dtctl delete fm override --all-targeting-keys
  dtctl delete fm override --all --all-targeting-keys -y
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			someKeys := len(rmKeys) > 0
			if allKeys && someKeys {
				return fmt.Errorf("--all-targeting-keys already deletes every targeting key; drop --targeting-key")
			}
			if len(args) > 0 && (all || allKeys || someKeys) {
				return fmt.Errorf("--all, --targeting-key and --all-targeting-keys act on the whole project; drop the feature argument")
			}
			if len(args) == 0 && !all && !allKeys && !someKeys {
				return fmt.Errorf("pass a feature, --all for every override in the project, --targeting-key <key> or --all-targeting-keys")
			}
			var what []string
			switch {
			case len(args) > 0:
				what = append(what, fmt.Sprintf("your overrides of feature %s", args[0]))
			case all:
				what = append(what, "every override you have in the project")
			}
			switch {
			case allKeys:
				what = append(what, "every targeting key you have in the project")
			case someKeys:
				what = append(what, fmt.Sprintf("your targeting keys %s in the project", strings.Join(rmKeys, ", ")))
			}
			_, project, h, printer, err := setupFMWriteAs(cmd, safety.OperationDelete, safety.OwnershipOwn)
			if err != nil {
				return err
			}
			ok, err := confirmFMDelete(ctx, yes, strings.Join(what, " and ")+" (project "+project+")")
			if err != nil || !ok {
				return err
			}
			deleted := map[string]string{"projectKey": project}
			if len(args) > 0 {
				res, err := h.ClearOverrides(project, args[0])
				if err != nil {
					return err
				}
				if !res.Changed {
					return printFMWrite(ctx, printer, "delete", featuremanagement.KindOverride, fmNothingToChange("you have no overrides of feature %s in project %s", res.Overrides.FeatureKey, project), false, nil, res.Overrides)
				}
				deleted["featureKey"] = res.Overrides.FeatureKey
				return printFMDeleted(ctx, printer, featuremanagement.KindOverride, fmt.Sprintf("Deleted your overrides of feature %s", res.Overrides.FeatureKey), deleted)
			}
			var done []string
			if all {
				if err := h.DeleteAllOverrides(project); err != nil {
					return err
				}
				deleted["overrides"] = "all"
				done = append(done, "every override you had")
			}
			switch {
			case allKeys:
				if err := h.DeleteTargetingKeys(project); err != nil {
					return err
				}
				deleted["targetingKeys"] = "all"
				done = append(done, "your targeting keys")
			case someKeys:
				left, changed, err := h.UpdateTargetingKeys(project, featuremanagement.TargetingKeysChange{Remove: rmKeys})
				if err != nil {
					return err
				}
				if !changed && !all {
					return printFMWrite(ctx, printer, "delete", featuremanagement.KindOverride, fmNothingToChange("you have none of the targeting keys %s in project %s", strings.Join(rmKeys, ", "), project), false, nil, map[string][]string{"targetingKeys": left})
				}
				deleted["targetingKeys"] = strings.Join(rmKeys, ",")
				done = append(done, "your targeting keys "+strings.Join(rmKeys, ", "))
			}
			return printFMDeleted(ctx, printer, featuremanagement.KindOverride, fmt.Sprintf("Deleted %s in project %s", strings.Join(done, " and "), project), deleted)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "delete every override you have in the project")
	c.Flags().StringSliceVar(&rmKeys, "targeting-key", nil, "remove these targeting keys (repeatable or comma-separated)")
	c.Flags().BoolVar(&allKeys, "all-targeting-keys", false, "delete every targeting key you have in the project")
	fmAcceptPluralTargetingKeys(c)
	addFMYesFlag(c, &yes)
	return c
}

// fmAcceptPluralTargetingKeys keeps --targeting-keys, the flag's earlier name,
// working as --targeting-key, so a list typed with the plural still lands.
func fmAcceptPluralTargetingKeys(c *cobra.Command) {
	c.Flags().SetNormalizeFunc(func(_ *pflag.FlagSet, name string) pflag.NormalizedName {
		if name == "targeting-keys" {
			name = "targeting-key"
		}
		return pflag.NormalizedName(name)
	})
}
