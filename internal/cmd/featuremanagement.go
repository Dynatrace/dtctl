package cmd

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/internal/suggest"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// featureManagementDevelopmentFeature is the opt-in key for the Feature
// Management command surface (docs/dev/FEATURE_MANAGEMENT_DESIGN.md). Enable
// it with `dtctl config set development.feature-management on` or
// DTCTL_DEVELOPMENT=feature-management. One key gates the `fm` group on every
// verb, so a single opt-in grants the whole surface.
const featureManagementDevelopmentFeature = "feature-management"

// The fm group's canonical name and its alias, shared by every verb's group.
// The canonical name is what cobra reports as the group's Name(), so it is
// what the scope table and the stability registry key the group's leaves by,
// whichever spelling the caller typed.
const (
	fmGroupName  = featuremanagement.Group
	fmGroupAlias = "fm"
)

// newFMGroupCmd builds one verb's `fm` group. The group only routes to its
// resources; its stability tier comes from addDevelopmentCommand, which
// covers every resource under it.
func newFMGroupCmd(short string) *cobra.Command {
	c := &cobra.Command{
		Use:     fmGroupName,
		Aliases: []string{fmGroupAlias},
		Short:   short,
		RunE:    requireSubcommand,
	}
	addFMProjectFlag(c)
	return c
}

// explainFMNotFound makes every resource under an fm group explain the API's
// 404 for a project or release stage that does not exist: the API names the
// entity the path addresses ("Entity 'ReleaseStageTargeting' with identifier
// ..."), not the --project or --stage that is wrong. Call it last in a group's
// constructor, once every resource is added.
func explainFMNotFound(group *cobra.Command) *cobra.Command {
	for _, leaf := range group.Commands() {
		if leaf.HasSubCommands() {
			explainFMNotFound(leaf)
			continue
		}
		run := leaf.RunE
		if run == nil {
			continue
		}
		leaf.RunE = func(cmd *cobra.Command, args []string) error {
			err := run(cmd, args)
			var apiErr *httpclient.APIError
			if err == nil || !errors.As(err, &apiErr) ||
				(apiErr.StatusCode != http.StatusNotFound && apiErr.StatusCode != http.StatusBadRequest) {
				return err
			}
			ctx := cmdContext(cmd)
			cfg, c, cerr := setupClient(ctx)
			if cerr != nil {
				return err
			}
			project, perr := resolveFMProject(cmd, cfg)
			if perr != nil {
				return err
			}
			var stage string
			if f := cmd.Flags().Lookup(fmStageFlag); f != nil && f.Changed && f.Value.Type() == "string" {
				stage = f.Value.String()
			}
			return featuremanagement.NewHandler(c).ExplainNotFound(err, project, stage)
		}
	}
	return group
}

var getFMCmd = newGetFMCmd()

func newGetFMCmd() *cobra.Command {
	c := newFMGroupCmd("Get Feature Management resources")
	c.AddCommand(newGetFMProjectsCmd())
	c.AddCommand(newGetFMReleaseStagesCmd())
	c.AddCommand(newGetFMFeaturesCmd())
	c.AddCommand(newGetFMFeatureTargetingCmd())
	c.AddCommand(newGetFMContextAttributesCmd())
	c.AddCommand(newGetFMSDKKeysCmd())
	c.AddCommand(newGetFMOverridesCmd())
	return explainFMNotFound(c)
}

var describeFMCmd = newDescribeFMCmd()

func newDescribeFMCmd() *cobra.Command {
	c := newFMGroupCmd("Show details of Feature Management resources")
	c.AddCommand(newDescribeFMProjectCmd())
	c.AddCommand(newDescribeFMReleaseStageCmd())
	c.AddCommand(newDescribeFMFeatureCmd())
	c.AddCommand(newDescribeFMFeatureTargetingCmd())
	c.AddCommand(newDescribeFMContextAttributeCmd())
	c.AddCommand(newDescribeFMOverridesCmd())
	return explainFMNotFound(c)
}

var createFMCmd = newCreateFMCmd()

func newCreateFMCmd() *cobra.Command {
	c := newFMGroupCmd("Create Feature Management resources")
	c.AddCommand(newCreateFMProjectCmd())
	c.AddCommand(newCreateFMReleaseStageCmd())
	c.AddCommand(newCreateFMContextAttributeCmd())
	c.AddCommand(newCreateFMSDKKeyCmd())
	c.AddCommand(newCreateFMFeatureCmd())
	c.AddCommand(newCreateFMTargetingRuleCmd())
	return explainFMNotFound(c)
}

var updateFMCmd = newUpdateFMCmd()

func newUpdateFMCmd() *cobra.Command {
	c := newFMGroupCmd("Update Feature Management resources")
	c.AddCommand(newUpdateFMProjectCmd())
	c.AddCommand(newUpdateFMReleaseStageCmd())
	c.AddCommand(newUpdateFMContextAttributeCmd())
	c.AddCommand(newUpdateFMOverridesCmd())
	c.AddCommand(newUpdateFMFeatureCmd())
	c.AddCommand(newUpdateFMTargetingRuleCmd())
	return explainFMNotFound(c)
}

var deleteFMCmd = newDeleteFMCmd()

func newDeleteFMCmd() *cobra.Command {
	c := newFMGroupCmd("Delete Feature Management resources")
	c.AddCommand(newDeleteFMProjectCmd())
	c.AddCommand(newDeleteFMReleaseStageCmd())
	c.AddCommand(newDeleteFMContextAttributeCmd())
	c.AddCommand(newDeleteFMSDKKeyCmd())
	c.AddCommand(newDeleteFMOverridesCmd())
	c.AddCommand(newDeleteFMFeatureCmd())
	c.AddCommand(newDeleteFMTargetingRuleCmd())
	return explainFMNotFound(c)
}

var enableFMCmd = newEnableFMCmd()

func newEnableFMCmd() *cobra.Command {
	c := newFMGroupCmd("Turn Feature Management targeting on")
	c.AddCommand(newFMTargetingToggleCmd(true))
	return explainFMNotFound(c)
}

var disableFMCmd = newDisableFMCmd()

func newDisableFMCmd() *cobra.Command {
	c := newFMGroupCmd("Turn Feature Management targeting off")
	c.AddCommand(newFMTargetingToggleCmd(false))
	return explainFMNotFound(c)
}

func init() {
	// Feature Management is unfinished, so the whole `fm` group of each verb is
	// a development-tier feature: declared here, attached only when the opt-in
	// is on. The groups are not in newCommandTree, which omits every
	// development command (see its doc comment).
	addDevelopmentCommand(getCmd, getFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(describeCmd, describeFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(createCmd, createFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(updateCmd, updateFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(deleteCmd, deleteFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(enableCmd, enableFMCmd, featureManagementDevelopmentFeature)
	addDevelopmentCommand(disableCmd, disableFMCmd, featureManagementDevelopmentFeature)
}

func newGetFMProjectsCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "projects [project-key]",
		Aliases: []string{"project"},
		Short:   "Get Feature Management projects",
		Long: `Get Feature Management projects.

A project is the container for features, release stages, context attributes
and SDK keys. Projects are identified by their key; a name is accepted too
when no project has it as a key.

Examples:
  # List all projects
  dtctl get fm projects

  # Get one project
  dtctl get fm project checkout

  # Wide output (adds description, maintainers, last modified, version)
  dtctl get fm projects -o wide

  # Output as JSON or YAML
  dtctl get fm projects -o json
  dtctl get fm projects -o yaml
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			h := featuremanagement.NewHandler(c)

			if len(args) > 0 {
				p, err := h.GetProject(args[0])
				if err != nil {
					return err
				}
				return printer.Print(p)
			}

			projects, err := h.ListProjects()
			if err != nil {
				return err
			}
			return printer.PrintList(projects)
		},
	}
}

func newDescribeFMProjectCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "project <project-key>",
		Aliases: []string{"projects"},
		Short:   "Show details of a Feature Management project",
		Long: `Show detailed information about a Feature Management project.

The argument is the project's key; a name is accepted too when no project
has it as a key.

Examples:
  # Describe a project
  dtctl describe fm project checkout

  # Output as JSON or YAML
  dtctl describe fm project checkout -o json
  dtctl describe fm project checkout -o yaml
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			p, err := featuremanagement.NewHandler(c).GetProject(args[0])
			if err != nil {
				return err
			}

			if useActionDescribeTextView(cmdContext(cmd)) {
				users := newFMUserNames(c)
				users.modificationInfo(&p.ModificationInfo)
				p.Owner, p.Maintainers = users.name(p.Owner), users.names(p.Maintainers)
				printFMProjectDescribe(currentStdout(cmdContext(cmd)), p)
				return nil
			}

			enrichAgent(printer, "describe", featuremanagement.KindProject)
			return printer.Print(p)
		},
	}
}

// printFMProjectDescribe renders the vertical describe view of a project.
func printFMProjectDescribe(w io.Writer, p *featuremanagement.Project) {
	const kw = 17
	output.FprintDescribeKV(w, "Key:", kw, "%s", p.Key)
	output.FprintDescribeKV(w, "Name:", kw, "%s", p.Name)
	if p.Description != "" {
		output.FprintDescribeKV(w, "Description:", kw, "%s", p.Description)
	}
	if p.Owner != "" {
		output.FprintDescribeKV(w, "Owner:", kw, "%s", p.Owner)
	}
	if len(p.Maintainers) > 0 {
		output.FprintDescribeKV(w, "Maintainers:", kw, "%s", strings.Join(p.Maintainers, ", "))
	}
	output.FprintDescribeKV(w, "Change Requests:", kw, "%s", p.ChangeRequestsDisplay)
	output.FprintDescribeKV(w, "Version:", kw, "%d", p.Version)

	printFMModificationInfo(w, kw, p.ModificationInfo)
	if p.ResourceContext != nil && len(p.ResourceContext.Operations) > 0 {
		output.FprintDescribeKV(w, "Operations:", kw, "%s", strings.Join(p.ResourceContext.Operations, ", "))
	}
}

// fmResourceTip is a resource name callers try under one verb's fm group
// that the group does not have, and the command that does the job.
type fmResourceTip struct {
	// line is the command to run; %[1]s is the caller's first argument after
	// the resource, or a placeholder naming it.
	line string
	// why says where the job lives.
	why string
	// arg names the argument line takes, shown when the caller gave none.
	arg string
}

// fmResourceHints maps "<verb> <resource>" to its hint. Each verb's group
// carries only its own resources, so a resource from another verb's group
// (or an old name) would otherwise get an edit-distance guess.
var fmResourceHints = map[string]fmResourceTip{
	"describe sdk-key":  {line: "dtctl get fm sdk-keys", why: "SDK keys are listed, not described"},
	"describe sdk-keys": {line: "dtctl get fm sdk-keys", why: "SDK keys are listed, not described"},
	"enable feature":    {line: "dtctl enable fm feature-targeting %[1]s --stage <stage>", why: "targeting is turned on per feature and release stage", arg: "<feature>"},
	"enable features":   {line: "dtctl enable fm feature-targeting %[1]s --stage <stage>", why: "targeting is turned on per feature and release stage", arg: "<feature>"},
	"disable feature":   {line: "dtctl disable fm feature-targeting %[1]s --stage <stage>", why: "targeting is turned off per feature and release stage", arg: "<feature>"},
	"disable features":  {line: "dtctl disable fm feature-targeting %[1]s --stage <stage>", why: "targeting is turned off per feature and release stage", arg: "<feature>"},
}

// A rule is read with its feature's targeting, so every spelling of the rule
// noun points get and describe at feature-targeting.
func init() {
	for _, noun := range []string{"targeting-rule", "targeting-rules", "feature-targeting-rule", "feature-targeting-rules"} {
		fmResourceHints["get "+noun] = fmResourceTip{line: "dtctl get fm feature-targeting %[1]s", why: "a feature's targeting rules are listed with its targeting", arg: "<feature>"}
		fmResourceHints["describe "+noun] = fmResourceTip{line: "dtctl describe fm feature-targeting %[1]s --stage <stage>", why: "a feature's targeting rules are described with its targeting", arg: "<feature>"}
	}
	// Targeting is written one rule at a time, so every spelling of the
	// targeting noun points create, update and delete at the rule noun.
	for _, noun := range []string{"feature-targeting", "feature-targetings"} {
		fmResourceHints["create "+noun] = fmResourceTip{line: "dtctl create fm feature-targeting-rule %[1]s --stage <stage> --variant <variant>", why: "a feature's targeting is changed one rule at a time", arg: "<feature>"}
		fmResourceHints["update "+noun] = fmResourceTip{line: "dtctl update fm feature-targeting-rule %[1]s <rule> --stage <stage>", why: "a feature's targeting is changed one rule at a time", arg: "<feature>"}
		fmResourceHints["delete "+noun] = fmResourceTip{line: "dtctl delete fm feature-targeting-rule %[1]s <rule> --stage <stage>", why: "a feature's targeting is changed one rule at a time", arg: "<feature>"}
	}
}

// fmResourceHint answers an unknown resource under an fm group with the
// command that does the job, or returns nil.
func fmResourceHint(group *cobra.Command, args []string) error {
	if group.Name() != fmGroupName || !group.HasParent() || len(args) == 0 {
		return nil
	}
	h, ok := fmResourceHints[group.Parent().Name()+" "+args[0]]
	if !ok {
		return nil
	}
	arg := h.arg
	if len(args) > 1 {
		arg = quoteCommandArg(args[1])
	}
	line := h.line
	if strings.Contains(line, "%[1]s") {
		line = fmt.Sprintf(line, arg)
	}
	return &suggest.CommandError{
		Command:   args[0],
		Message:   fmt.Sprintf("unknown resource type %q: %s", args[0], h.why),
		UsageHint: "  " + line,
		Runnable:  []string{line},
	}
}

// fmFlagHints maps a flag callers guess on a Feature Management command to
// the one it has, where the closest spelling would mislead.
var fmFlagHints = map[string]string{
	"version":       "expected-version", // --version means an extension's version elsewhere
	"move-position": "move-to",
	"order":         "display-order",
}

// fmAdviseFlag is adviseFlag for the commands under an fm group: it names
// the flag a guessed one stands for, when the command has it.
func fmAdviseFlag(cmd *cobra.Command, flag string) *suggest.FlagError {
	inFM := false
	for p := cmd.Parent(); p != nil; p = p.Parent() {
		inFM = inFM || p.Name() == fmGroupName
	}
	want, ok := fmFlagHints[flag]
	if !inFM || !ok || cmd.Flags().Lookup(want) == nil {
		return nil
	}
	return &suggest.FlagError{Flag: flag, Message: "unknown flag --" + flag, Suggestion: &suggest.Suggestion{Value: want}}
}
