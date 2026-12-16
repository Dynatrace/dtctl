package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/internal/safety"
)

var (
	fmFeatureTypes  = []string{"RELEASE", "CONFIGURATION", "ENTITLEMENTS", "EXPERIMENT", "OPS"}
	fmFlagTypes     = []string{"BOOLEAN", "STRING", "NUMBER", "JSON"}
	fmFeatureStates = []string{"ACTIVE", "ARCHIVED"}
)

// fmEnum checks a value against an enum, case-insensitively, and returns it
// in the API's spelling.
func fmEnum(flag, value string, allowed []string) (string, error) {
	for _, a := range allowed {
		if strings.EqualFold(value, a) {
			return a, nil
		}
	}
	return "", fmt.Errorf("invalid --%s %q: must be one of %s", flag, value, strings.Join(allowed, ", "))
}

func newCreateFMFeatureCmd() *cobra.Command {
	var (
		file, name, description, owner, featureType, flagKey, flagType string
		flagName, flagDescription                                      string
		maintainers, variants, flagValues                              []string
	)
	c := &cobra.Command{
		Use:     "feature <feature-key> | -f <file>",
		Aliases: []string{"features"},
		Short:   "Create a feature",
		Long: `Create a feature from flags, with one flag, or from a file with several.

From flags, the feature gets the variants --variants names (default
disabled,enabled), each named after its key, and one flag: a BOOLEAN keyed
like the feature unless --flag-key and --flag-type say otherwise, named
after its key unless --flag-name names it (--flag-description describes it).
Give the flag a value for every variant with --variant-value <variant>=<value>, or none
for the service's defaults: the last variant gets true, "Enabled", 100 or
{"enabled": true}, every other variant the "off" value.

-f reads the API's FeatureCreate fields from YAML or JSON, so a feature
exported with 'dtctl get fm feature <key> -o yaml' creates a copy. A flags
list there can carry names, descriptions and schemas. The file's projectKey,
if present, must be the target project.

Examples:
  # A release toggle with the default variants and a BOOLEAN flag
  dtctl create fm feature new-checkout --name "New checkout"

  # A STRING flag with a value per variant
  dtctl create fm feature new-checkout --name "New checkout" --variants baseline,variation-a \
    --flag-key checkout-layout --flag-type STRING --flag-name "Checkout layout" \
    --variant-value baseline=classic --variant-value variation-a=one-page

  # From a file
  dtctl create fm feature -f feature.yaml
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			fieldFlags := []string{"name", "description", "owner", "maintainers", "type", "variants", "flag-key", "flag-type", "flag-name", "flag-description", "variant-value"}
			if file != "" && changedAny(cmd, fieldFlags...) {
				return fmt.Errorf("-f cannot be combined with the field flags; put the fields in the file")
			}
			if file == "" {
				if len(args) == 0 {
					return fmt.Errorf("pass a feature key, or -f <file>")
				}
				if name == "" {
					return fmt.Errorf("--name is required (or use -f <file>)")
				}
			}
			// The file is read before the safety check and the client, so a
			// bad path fails without a round trip.
			var data []byte
			if file != "" {
				var err error
				if data, err = readFileFlag(ctx, "file", file); err != nil {
					return err
				}
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			var body featuremanagement.FeatureCreate
			if file != "" {
				if err := featuremanagement.FeatureFile(project).Decode(data, &body); err != nil {
					return fmt.Errorf("%s: %w", sourceName(file), err)
				}
				if len(args) > 0 {
					if body.Key != "" && body.Key != args[0] {
						return fmt.Errorf("the file creates feature %q, not %q", body.Key, args[0])
					}
					body.Key = args[0]
				}
				if body.Key == "" {
					return fmt.Errorf("the file has no key; add one or pass it as an argument")
				}
			} else {
				spec := featuremanagement.FeatureCreateSpec{
					Key: args[0], Name: name, Description: description, Owner: owner, Maintainers: maintainers,
					Variants: variants, FlagKey: flagKey, FlagValues: flagValues,
					FlagName: flagName, FlagDescription: flagDescription,
				}
				if featureType != "" {
					t, err := fmEnum("type", featureType, fmFeatureTypes)
					if err != nil {
						return err
					}
					spec.Type = featuremanagement.FeatureType(t)
				}
				if flagType != "" {
					t, err := fmEnum("flag-type", flagType, fmFlagTypes)
					if err != nil {
						return err
					}
					spec.FlagType = featuremanagement.FlagType(t)
				}
				if body, err = spec.Body(); err != nil {
					return err
				}
			}
			res, err := h.CreateFeature(project, body)
			if err != nil {
				return err
			}
			return printFMWrite(ctx, printer, "create", featuremanagement.KindFeature,
				fmt.Sprintf("Created feature %s in project %s", res.Feature.Key, project), true, fmUserIDWarnings(body.Owner, body.Maintainers), res.Feature)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&file, "file", "f", "", "file containing the feature, including variants and flags (YAML or JSON)")
	c.Flags().StringVar(&name, "name", "", "display name (required unless -f is given)")
	c.Flags().StringVar(&description, "description", "", "feature description")
	c.Flags().StringVar(&featureType, "type", "", "RELEASE|CONFIGURATION|ENTITLEMENTS|EXPERIMENT|OPS (default RELEASE)")
	c.Flags().StringVar(&owner, "owner", "", "feature owner, as a user id (UUID)")
	c.Flags().StringSliceVar(&maintainers, "maintainers", nil, "maintainers, as comma-separated user ids (UUIDs)")
	c.Flags().StringSliceVar(&variants, "variants", nil, "comma-separated variant keys, in display order (default disabled,enabled)")
	c.Flags().StringArrayVar(&flagValues, "variant-value", nil, "the initial flag's value for one variant, as <variant>=<value> (repeatable; one per variant, or none)")
	c.Flags().StringVar(&flagKey, "flag-key", "", "key of the initial flag (default: the feature key)")
	c.Flags().StringVar(&flagType, "flag-type", "", "type of the initial flag: BOOLEAN|STRING|NUMBER|JSON (default BOOLEAN)")
	c.Flags().StringVar(&flagName, "flag-name", "", "display name of the initial flag (default: its key)")
	c.Flags().StringVar(&flagDescription, "flag-description", "", "description of the initial flag")
	markFileFlag(c, "file", fileValuePath)
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmFeatureTypes, cobra.ShellCompDirectiveNoFileComp))
	_ = c.RegisterFlagCompletionFunc("flag-type", cobra.FixedCompletions(fmFlagTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func newUpdateFMFeatureCmd() *cobra.Command {
	var (
		name, description, owner, featureType, status, version   string
		maintainers                                              []string
		addVariant, variantName, removeVariant                   string
		displayOrder                                             int
		values, flagValues                                       []string
		addFlag, flagType, flagName, flagDescription, removeFlag string
		editFlag                                                 string
	)
	c := &cobra.Command{
		Use:     "feature <feature-key-or-name>",
		Aliases: []string{"features"},
		Short:   "Change a feature's status, descriptive fields, variants or flags",
		Long: `Change a feature. Each command does one of three kinds of change, since each
uses its own endpoint and scope:

  descriptive  --name, --description, --type, --owner, --maintainers
               the metadata endpoint (features.metadata:write), which can't
               change what the feature serves
  status       --status ACTIVE|ARCHIVED (an archived feature leaves the
               flag configuration SDKs fetch)
  structure    --add-variant, --remove-variant, --add-flag, --remove-flag,
               --flag, combinable in one write: the full feature update
               (features:write)

Every change is a read-modify-write that sends back everything it read,
flag schemas and fields this dtctl doesn't know included, with the version
it read; a change that leaves the feature as it was sends nothing.

--add-variant needs every flag's value for the new variant, one
--flag-value <flag-key>=<value> per flag, parsed by the flag's type. Adding a
variant serves it to nobody until a targeting rule does.

--add-flag needs --variant-value <variant>=<value> for every variant: the
service fills in default values only when a feature is created. A flag with
a schema needs 'dtctl create fm feature -f' or apply.

--flag <flag-key> changes an existing flag's --flag-name or
--flag-description. A flag's type can't change, and its values per variant
are changed with 'dtctl apply fm feature -f <file>'.

--remove-variant is refused while an enabled stage serves the variant.
Stages whose rules still name it are listed as a warning afterwards.

Examples:
  dtctl update fm feature new-checkout --status ARCHIVED
  dtctl update fm feature new-checkout --owner <user-uuid> --maintainers <user-uuid>,<user-uuid>
  dtctl update fm feature new-checkout --add-variant variation-b \
    --flag-value new-checkout=true --flag-value checkout-layout=express
  dtctl update fm feature new-checkout --add-flag checkout-theme --flag-type STRING \
    --variant-value baseline=light --variant-value variation-a=dark
  dtctl update fm feature new-checkout --flag checkout-theme \
    --flag-name "Checkout theme" --flag-description "Color scheme of the checkout page"
  dtctl update fm feature new-checkout --remove-flag checkout-theme
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			descriptive := changedAny(cmd, "name", "description", "type", "owner", "maintainers")
			statusChange := cmd.Flags().Changed("status")
			structure := changedAny(cmd, "add-variant", "remove-variant", "add-flag", "remove-flag", "flag",
				"variant-name", "variant-display-order", "variant-value", "flag-type", "flag-name", "flag-description", "flag-value")
			kinds := 0
			for _, k := range []bool{descriptive, statusChange, structure} {
				if k {
					kinds++
				}
			}
			switch {
			case kinds == 0:
				return fmt.Errorf("nothing to update: pass descriptive flags, --status, or --add-variant/--remove-variant/--add-flag/--remove-flag/--flag")
			case kinds > 1:
				return fmt.Errorf("descriptive flags, --status and the variant and flag options each use their own endpoint; run them as separate commands")
			}
			if err := checkFMFlagEdit(cmd, editFlag, flagName); err != nil {
				return err
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			opts := featuremanagement.WriteOptions{ExpectedVersion: version}
			var res *featuremanagement.FeatureWriteResult
			switch {
			case statusChange:
				s, err := fmEnum("status", status, fmFeatureStates)
				if err != nil {
					return err
				}
				res, err = h.SetFeatureStatus(project, args[0], featuremanagement.FeatureStatus(s), opts)
				if err != nil {
					return err
				}
			case descriptive:
				var change featuremanagement.FeatureMetadataChange
				if cmd.Flags().Changed("name") {
					change.Name = &name
				}
				if cmd.Flags().Changed("description") {
					change.Description = &description
				}
				if cmd.Flags().Changed("owner") {
					change.Owner = &owner
				}
				if cmd.Flags().Changed("maintainers") {
					change.Maintainers = &maintainers
				}
				if cmd.Flags().Changed("type") {
					t, err := fmEnum("type", featureType, fmFeatureTypes)
					if err != nil {
						return err
					}
					ft := featuremanagement.FeatureType(t)
					change.Type = &ft
				}
				res, err = h.UpdateFeatureMetadata(project, args[0], change, opts)
				if err != nil {
					return err
				}
			default:
				change := featuremanagement.VariantFlagChange{
					AddVariant: addVariant, VariantName: variantName, Values: values, RemoveVariant: removeVariant,
					AddFlag: addFlag, FlagName: flagName, FlagDescription: flagDescription, FlagValues: flagValues, RemoveFlag: removeFlag,
				}
				if editFlag != "" {
					change.EditFlag = editFlag
					if cmd.Flags().Changed("flag-name") {
						change.EditFlagName = &flagName
					}
					if cmd.Flags().Changed("flag-description") {
						change.EditFlagDescription = &flagDescription
					}
				}
				if cmd.Flags().Changed("variant-display-order") {
					change.DisplayOrder = &displayOrder
				}
				if flagType != "" {
					t, err := fmEnum("flag-type", flagType, fmFlagTypes)
					if err != nil {
						return err
					}
					change.FlagType = featuremanagement.FlagType(t)
				}
				res, err = h.ChangeFeatureVariantsAndFlags(project, args[0], change, opts)
				if err != nil {
					return err
				}
			}
			msg := fmt.Sprintf("Updated feature %s", res.Feature.Key)
			if !res.Changed {
				msg = fmNothingToChange("feature %s already is as requested", res.Feature.Key)
			}
			return printFMWrite(ctx, printer, "update", featuremanagement.KindFeature, msg, res.Changed, append(res.Warnings, fmUserIDWarnings(owner, maintainers)...), res.Feature)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVar(&name, "name", "", "new display name")
	c.Flags().StringVar(&description, "description", "", "new description")
	c.Flags().StringVar(&featureType, "type", "", "RELEASE|CONFIGURATION|ENTITLEMENTS|EXPERIMENT|OPS")
	c.Flags().StringVar(&owner, "owner", "", "new owner, as a user id (UUID)")
	c.Flags().StringSliceVar(&maintainers, "maintainers", nil, "replace the maintainers (comma-separated user ids)")
	c.Flags().StringVar(&status, "status", "", "ACTIVE|ARCHIVED")
	c.Flags().StringVar(&addVariant, "add-variant", "", "add a variant with this key")
	c.Flags().StringVar(&removeVariant, "remove-variant", "", "remove a variant and its value on every flag")
	c.Flags().StringVar(&variantName, "variant-name", "", "display name for --add-variant (default: the key)")
	c.Flags().IntVar(&displayOrder, "variant-display-order", 0, "display order for --add-variant (default: last)")
	c.Flags().StringArrayVar(&flagValues, "variant-value", nil, "for --add-flag: the new flag's value for one variant, as <variant>=<value> (repeatable; one per variant)")
	c.Flags().StringVar(&addFlag, "add-flag", "", "add a flag with this key")
	c.Flags().StringVar(&removeFlag, "remove-flag", "", "remove a flag; SDKs that evaluate it get the default in their code")
	c.Flags().StringVar(&editFlag, "flag", "", "change this existing flag's --flag-name or --flag-description")
	c.Flags().StringVar(&flagType, "flag-type", "", "type for --add-flag: BOOLEAN|STRING|NUMBER|JSON (default BOOLEAN)")
	c.Flags().StringVar(&flagName, "flag-name", "", "display name for --add-flag (default: the key), or the new name for --flag")
	c.Flags().StringVar(&flagDescription, "flag-description", "", "description for --add-flag, or the new description for --flag")
	c.Flags().StringArrayVar(&values, "flag-value", nil, "for --add-variant: each flag's value for the new variant, as <flag-key>=<value> (repeatable; one per flag)")
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	_ = c.RegisterFlagCompletionFunc("status", cobra.FixedCompletions(fmFeatureStates, cobra.ShellCompDirectiveNoFileComp))
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmFeatureTypes, cobra.ShellCompDirectiveNoFileComp))
	_ = c.RegisterFlagCompletionFunc("flag-type", cobra.FixedCompletions(fmFlagTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

// checkFMFlagEdit checks how --flag, --add-flag, --flag-name and
// --flag-description combine: the name and description go with exactly one
// of --flag (an existing flag) and --add-flag (a new one).
func checkFMFlagEdit(cmd *cobra.Command, editFlag, flagName string) error {
	nameOrDescription := changedAny(cmd, "flag-name", "flag-description")
	switch {
	case cmd.Flags().Changed("flag") && cmd.Flags().Changed("add-flag"):
		return &invalidInputError{err: fmt.Errorf("--flag changes an existing flag and --add-flag adds one; run them as separate commands")}
	case cmd.Flags().Changed("flag") && editFlag == "":
		return &invalidInputError{err: fmt.Errorf("--flag needs a flag key")}
	case editFlag != "" && !nameOrDescription:
		return &invalidInputError{err: fmt.Errorf("--flag %s needs --flag-name or --flag-description", editFlag)}
	case editFlag != "" && cmd.Flags().Changed("flag-type"):
		return &invalidInputError{err: fmt.Errorf("--flag-type goes with --add-flag: a flag's type can't change")}
	case editFlag != "" && cmd.Flags().Changed("flag-name") && strings.TrimSpace(flagName) == "":
		return &invalidInputError{err: fmt.Errorf("--flag-name can't be empty")}
	case nameOrDescription && editFlag == "" && !cmd.Flags().Changed("add-flag"):
		return &invalidInputError{err: fmt.Errorf("--flag-name and --flag-description go with --flag <flag-key> (an existing flag) or --add-flag <flag-key> (a new one)")}
	}
	return nil
}

func newDeleteFMFeatureCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:     "feature <feature-key-or-name>",
		Aliases: []string{"features"},
		Short:   "Delete a feature",
		Long: `Delete a feature with its flags and its targeting in every release stage.
SDKs that still evaluate its flags get the defaults in their code. It asks for
confirmation unless -y is given; without a terminal to ask on, it needs -y.

Examples:
  dtctl delete fm feature new-checkout
  dtctl delete fm feature new-checkout -y
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationDelete)
			if err != nil {
				return err
			}
			f, err := h.GetFeature(project, args[0])
			if err != nil {
				return err
			}
			ok, err := confirmFMDelete(ctx, yes, fmt.Sprintf("feature %s in project %s with its flags and targeting", fmDeleteLabel(f.Key, f.Name), project))
			if err != nil || !ok {
				return err
			}
			key, err := h.DeleteFeature(project, f.Key)
			if err != nil {
				return err
			}
			return printFMDeleted(ctx, printer, featuremanagement.KindFeature, fmt.Sprintf("Deleted feature %s from project %s", key, project), map[string]string{"projectKey": project, "key": key})
		},
	}
	addFMYesFlag(c, &yes)
	return c
}
