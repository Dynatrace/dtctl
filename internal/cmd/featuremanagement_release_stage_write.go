package cmd

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/internal/safety"
)

var fmReleaseStageTypes = []string{"DEVELOPMENT", "STAGING", "PRODUCTION"}

const fmDisplayOrderHelp = "position among the stages of its type, counting from 1"

// checkFMStagePosition checks --display-order, a position among the stages of one
// type counting from 1 as rule positions do. It is not the API's
// displayOrder: the handler reads the project's stages and picks the
// displayOrder that puts the stage there.
func checkFMStagePosition(n int) error {
	if n < 1 {
		return fmt.Errorf("invalid --display-order %d: positions count from 1", n)
	}
	return nil
}

// fmMovedNote names the other stages a placement moved, for the result line.
func fmMovedNote(moved []string) string {
	if len(moved) == 0 {
		return ""
	}
	return fmt.Sprintf(" (moved %s to make room)", strings.Join(moved, ", "))
}

func newCreateFMReleaseStageCmd() *cobra.Command {
	var (
		file, name, description, stageType string
		guarded                            bool
		displayOrder                       int
	)
	c := &cobra.Command{
		Use:     "release-stage <stage-key> | -f <file>",
		Aliases: []string{"release-stages", "stage", "stages"},
		Short:   "Create a release stage",
		Long: `Create a release stage: an environment features are released through, such
as development, staging or production. Every feature starts off in it, with
no targeting.

A guarded stage needs an approved change request for every targeting change
when the project has change requests on. --display-order places the stage
among the stages of its type, counting from 1; without it the stage goes
first.

-f reads the API's ReleaseStageCreate fields from YAML or JSON, so a stage
exported with 'dtctl get fm release-stage <key> -o yaml' creates a copy. The
file's projectKey, if present, must be the target project.

Examples:
  dtctl create fm release-stage qa --name QA --type STAGING
  dtctl create fm release-stage production-eu --name "Production EU" --type PRODUCTION --guarded
  dtctl create fm release-stage canary --name Canary --type PRODUCTION --display-order 2
  dtctl create fm release-stage -f stage.yaml
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			if file != "" && changedAny(cmd, "name", "description", "type", "guarded", "display-order") {
				return fmt.Errorf("-f cannot be combined with the field flags; put the fields in the file")
			}
			var data []byte
			if file != "" {
				var err error
				if data, err = readFileFlag(ctx, "file", file); err != nil {
					return err
				}
			} else {
				if len(args) == 0 {
					return fmt.Errorf("pass a release stage key, or -f <file>")
				}
				if name == "" || stageType == "" {
					return fmt.Errorf("--name and --type are required (or use -f <file>)")
				}
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			var (
				body     featuremanagement.ReleaseStageCreate
				position int
			)
			if file != "" {
				if err := featuremanagement.ReleaseStageFile(project).Decode(data, &body); err != nil {
					return fmt.Errorf("%s: %w", sourceName(file), err)
				}
				if len(args) > 0 {
					if body.Key != "" && body.Key != args[0] {
						return fmt.Errorf("the file creates release stage %q, not %q", body.Key, args[0])
					}
					body.Key = args[0]
				}
				if body.Key == "" {
					return fmt.Errorf("the file has no key; add one or pass it as an argument")
				}
			} else {
				t, err := fmEnum("type", stageType, fmReleaseStageTypes)
				if err != nil {
					return err
				}
				body = featuremanagement.ReleaseStageCreate{Key: args[0], Name: name, Description: description, Type: featuremanagement.ReleaseStageType(t)}
				if cmd.Flags().Changed("guarded") {
					body.Guarded = &guarded
				}
				if cmd.Flags().Changed("display-order") {
					if err := checkFMStagePosition(displayOrder); err != nil {
						return err
					}
					position = displayOrder
				}
			}
			res, err := h.CreateReleaseStage(project, body, position)
			if err != nil {
				return err
			}
			return printFMWrite(ctx, printer, "create", featuremanagement.KindReleaseStage,
				fmt.Sprintf("Created release stage %s in project %s%s", res.Stage.Key, project, fmMovedNote(res.Moved)), true, nil, res.Stage)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&file, "file", "f", "", "file containing the release stage (YAML or JSON)")
	c.Flags().StringVar(&name, "name", "", "display name (required unless -f is given)")
	c.Flags().StringVar(&stageType, "type", "", "DEVELOPMENT|STAGING|PRODUCTION (required unless -f is given)")
	c.Flags().StringVar(&description, "description", "", "release stage description")
	c.Flags().BoolVar(&guarded, "guarded", false, "require approved change requests for targeting changes")
	c.Flags().IntVar(&displayOrder, "display-order", 0, fmDisplayOrderHelp+" (default first)")
	markFileFlag(c, "file", fileValuePath)
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmReleaseStageTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func newUpdateFMReleaseStageCmd() *cobra.Command {
	var (
		name, description, stageType, version string
		guarded                               bool
		displayOrder                          int
	)
	c := &cobra.Command{
		Use:     "release-stage <stage-key-or-name>",
		Aliases: []string{"release-stages", "stage", "stages"},
		Short:   "Change a release stage",
		Long: `Change a release stage's fields. This is a read-modify-write that sends back
everything it read, with the version it read; a change that leaves the stage
as it was sends nothing.

--display-order moves the stage to that position among the stages of its
type, counting from 1 to the number of them, as get and describe number
them. Usually only this stage is written; when its new neighbours tie,
the other stages of the type are renumbered too, and the result names
them. To reorder several stages, run one update per stage; rerunning the
commands finishes a reorder that stopped partway.

Examples:
  dtctl update fm release-stage production --guarded
  dtctl update fm release-stage qa --name "Quality assurance"
  dtctl update fm release-stage canary --display-order 2
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			if !changedAny(cmd, "name", "description", "type", "guarded", "display-order") {
				return fmt.Errorf("nothing to update: pass --name, --description, --type, --guarded or --display-order")
			}
			var change featuremanagement.ReleaseStageChange
			if cmd.Flags().Changed("name") {
				change.Name = &name
			}
			if cmd.Flags().Changed("description") {
				change.Description = &description
			}
			if cmd.Flags().Changed("type") {
				t, err := fmEnum("type", stageType, fmReleaseStageTypes)
				if err != nil {
					return err
				}
				rt := featuremanagement.ReleaseStageType(t)
				change.Type = &rt
			}
			if cmd.Flags().Changed("guarded") {
				change.Guarded = &guarded
			}
			if cmd.Flags().Changed("display-order") {
				if err := checkFMStagePosition(displayOrder); err != nil {
					return err
				}
				change.Position = &displayOrder
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			res, err := h.UpdateReleaseStage(project, args[0], change, featuremanagement.WriteOptions{ExpectedVersion: version})
			if err != nil {
				return err
			}
			msg := fmt.Sprintf("Updated release stage %s%s", res.Stage.Key, fmMovedNote(res.Moved))
			if !res.Changed {
				msg = fmNothingToChange("release stage %s already is as requested", res.Stage.Key)
			}
			return printFMWrite(ctx, printer, "update", featuremanagement.KindReleaseStage, msg, res.Changed, nil, res.Stage)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVar(&name, "name", "", "new display name")
	c.Flags().StringVar(&description, "description", "", "new description")
	c.Flags().StringVar(&stageType, "type", "", "DEVELOPMENT|STAGING|PRODUCTION")
	c.Flags().BoolVar(&guarded, "guarded", false, "require approved change requests for targeting changes")
	c.Flags().IntVar(&displayOrder, "display-order", 0, fmDisplayOrderHelp)
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	_ = c.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(fmReleaseStageTypes, cobra.ShellCompDirectiveNoFileComp))
	return c
}

func newDeleteFMReleaseStageCmd() *cobra.Command {
	var yes bool
	c := &cobra.Command{
		Use:     "release-stage <stage-key-or-name>",
		Aliases: []string{"release-stages", "stage", "stages"},
		Short:   "Delete a release stage",
		Long: `Delete a release stage with its SDK keys and every feature's targeting in
it. Applications using its SDK keys stop receiving flags.

Because it takes the stage's SDK keys and targeting along, it needs a context
at the dangerously-unrestricted safety level. Unless -y is given it asks you
to type the stage's key to confirm; without a terminal to ask on, it needs -y.

Examples:
  dtctl delete fm release-stage qa
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationDeleteBucket)
			if err != nil {
				return err
			}
			r, err := h.GetReleaseStage(project, args[0])
			if err != nil {
				return err
			}
			ok, err := confirmFMDataDeletion(ctx, yes, "release stage", r.Key,
				fmt.Sprintf("release stage %s of project %s with its SDK keys and every feature's targeting in it", fmDeleteLabel(r.Key, r.Name), project))
			if err != nil || !ok {
				return err
			}
			key, err := h.DeleteReleaseStage(project, r.Key)
			if err != nil {
				return err
			}
			return printFMDeleted(ctx, printer, featuremanagement.KindReleaseStage, fmt.Sprintf("Deleted release stage %s from project %s", key, project),
				map[string]string{"projectKey": project, "key": key})
		},
	}
	addFMYesFlag(c, &yes)
	return c
}
