package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/apply"
	"github.com/Dynatrace/dtctl/pkg/client"
	"github.com/Dynatrace/dtctl/pkg/config"
	"github.com/Dynatrace/dtctl/pkg/output"
	"github.com/Dynatrace/dtctl/pkg/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/pkg/safety"
	"github.com/Dynatrace/dtctl/pkg/util/format"
)

// fmApplyResult is what a typed FM apply prints outside the table view.
type fmApplyResult struct {
	Action    string                              `json:"action" yaml:"action"`
	DryRun    bool                                `json:"dryRun,omitempty" yaml:"dryRun,omitempty"`
	Key       string                              `json:"key" yaml:"key"`
	Diff      string                              `json:"diff,omitempty" yaml:"diff,omitempty"`
	Warnings  []string                            `json:"warnings,omitempty" yaml:"warnings,omitempty"`
	Feature   *featuremanagement.Feature          `json:"feature,omitempty" yaml:"feature,omitempty"`
	Targeting *featuremanagement.FeatureTargeting `json:"targeting,omitempty" yaml:"targeting,omitempty"`
}

var applyFMCmd = newApplyFMCmd()

func newApplyFMCmd() *cobra.Command {
	c := newFMGroupCmd("Apply Feature Management files")
	c.AddCommand(newApplyFMFeatureCmd())
	c.AddCommand(newApplyFMFeatureTargetingCmd())
	return explainFMNotFound(c)
}

func init() {
	addDevelopmentCommand(applyCmd, applyFMCmd, featureManagementDevelopmentFeature)
}

// runFMApply reads the file, sets up the handler and runs apply. A dry run
// is set up like a read: it sends no write, so it needs no safety level.
// The configured apply hooks run as for untyped apply, with the kind
// (featuremanagement.KindFeature, ...) as their resource argument: the
// pre-apply hook on the file as JSON, before the dry run or the write, and
// the post-apply hook on the result after a real apply.
func runFMApply(cmd *cobra.Command, file string, dryRun, showDiff, noHooks bool, verb, kind string,
	run func(project string, h *featuremanagement.Handler, data []byte) (*featuremanagement.ApplyResult, error)) error {
	ctx := cmdContext(cmd)
	data, err := readFileFlag(ctx, "file", file)
	if err != nil {
		return err
	}
	var (
		cfg     *config.Config
		project string
		h       *featuremanagement.Handler
		printer output.Printer
	)
	if dryRun {
		var c *client.Client
		if cfg, c, printer, err = setup(ctx); err != nil {
			return err
		}
		if project, err = resolveFMProject(cmd, cfg); err != nil {
			return err
		}
		h = featuremanagement.NewHandler(c)
	} else {
		if cfg, project, h, printer, err = setupFMWrite(cmd, safety.OperationUpdate); err != nil {
			return err
		}
	}
	hooks, err := applyHooksFor(cmd, cfg, noHooks)
	if err != nil {
		return err
	}
	if hooks.pre != "" {
		jsonData, err := format.YAMLToJSON(data)
		if err != nil {
			return fmt.Errorf("%s: %w", sourceName(file), err)
		}
		if err := apply.RunPreApplyHook(hooks.pre, kind, sourceName(file), jsonData, hooks.out, hooks.out); err != nil {
			return err
		}
	}
	res, err := run(project, h, data)
	if err != nil {
		return fmt.Errorf("%s: %w", sourceName(file), err)
	}
	if hooks.post != "" && !dryRun {
		if resultJSON, err := json.Marshal([]fmApplyResult{{Action: res.Action, Key: res.Key, Warnings: res.Warnings,
			Feature: res.Feature, Targeting: res.Targeting}}); err == nil {
			apply.RunPostApplyHook(hooks.post, kind, sourceName(file), resultJSON, hooks.out, hooks.out)
		}
	}

	stderr := currentStderr(ctx)
	if res.Diff != "" && (showDiff || dryRun) && useFMTableView(ctx) {
		_, _ = fmt.Fprintln(stderr, strings.TrimRight(res.Diff, "\n"))
	}
	action := res.Action
	if dryRun && action != featuremanagement.ApplyUnchanged {
		action = "would be " + action
	}
	msg := fmt.Sprintf("%s %s (%s)", strings.TrimPrefix(kind, featuremanagement.Group+"/"), res.Key, action)
	if !useFMTableView(ctx) {
		out := fmApplyResult{Action: res.Action, DryRun: dryRun, Key: res.Key, Warnings: res.Warnings,
			Feature: res.Feature, Targeting: res.Targeting}
		if showDiff || dryRun {
			out.Diff = res.Diff
		}
		return printFMWrite(ctx, printer, verb, kind, msg, res.Action != featuremanagement.ApplyUnchanged, nil, out)
	}
	if res.Targeting != nil {
		if res.Action != featuremanagement.ApplyUnchanged {
			output.FprintSuccess(stderr, "%s", msg)
		} else {
			output.FprintInfo(stderr, "%s", msg)
		}
		for _, w := range res.Warnings {
			output.FprintWarning(stderr, "%s", w)
		}
		return printFMTargetingTable(currentStdout(ctx), outputFormat(ctx), printer, []featuremanagement.FeatureTargeting{*res.Targeting}, true)
	}
	return printFMWrite(ctx, printer, verb, kind, msg, res.Action != featuremanagement.ApplyUnchanged, res.Warnings, res.Feature)
}

func newApplyFMFeatureCmd() *cobra.Command {
	var (
		file                      string
		dryRun, showDiff, noHooks bool
	)
	c := &cobra.Command{
		Use:     "feature -f <file>",
		Aliases: []string{"features"},
		Short:   "Create or replace a feature from a file",
		Long: `Create or replace a feature from a file, as one write: the way to make several
changes together, or ones the update flags can't express.

The file is the API's read model, as 'dtctl get fm feature <key> -o yaml'
exports it, and holds one feature. Its kind, if present, must be
feature-management/feature, and its projectKey the target project. A
feature with the file's key is replaced with everything in the file, sent
with the version the file carries, so if the feature changed since the
export the write fails with a conflict and nothing is applied. Without a
version the live one is used. A feature that doesn't exist is created.

Before sending, every flag needs a value for every variant, and variant and
flag keys must be unique. --show-diff prints the change on stderr; --dry-run
prints it and sends nothing.

The configured pre-apply and post-apply hooks run as for 'dtctl apply', with
feature-management/feature as the resource type; --no-hooks skips them.

Examples:
  dtctl get fm feature new-checkout -o yaml > feature.yaml
  # edit feature.yaml, then
  dtctl apply fm feature -f feature.yaml --show-diff
  dtctl apply fm feature -f feature.yaml --dry-run
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFMApply(cmd, file, dryRun, showDiff, noHooks, "apply", featuremanagement.KindFeature,
				func(project string, h *featuremanagement.Handler, data []byte) (*featuremanagement.ApplyResult, error) {
					return h.ApplyFeature(project, data, featuremanagement.ApplyOptions{DryRun: dryRun})
				})
		},
	}
	c.Flags().StringVarP(&file, "file", "f", "", "file containing the feature (YAML or JSON)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "check the file and print the change without applying it")
	c.Flags().BoolVar(&showDiff, "show-diff", false, "print the change on stderr")
	c.Flags().BoolVar(&noHooks, "no-hooks", false, "skip pre-apply and post-apply hooks")
	_ = c.MarkFlagRequired("file")
	markFileFlag(c, "file", fileValuePath)
	return c
}

func newApplyFMFeatureTargetingCmd() *cobra.Command {
	var (
		file, stage                      string
		dryRun, showDiff, force, noHooks bool
	)
	c := &cobra.Command{
		Use:     "feature-targeting <feature-key-or-name> --stage <stage> -f <file>",
		Aliases: []string{"feature-targetings", "targeting"},
		Short:   "Replace a feature's targeting in one release stage from a file",
		Long: `Replace a feature's targeting in one release stage from a file, as one write:
the way to change several rules together, or anything the rule flags don't
cover, such as reordering.

The file is the API's read model, as
'dtctl get fm feature-targeting <feature> -s <stage> -o yaml' exports it, and
holds exactly one stage: an export of every stage (without -s) is refused.
Its kind, if present, must be feature-management/feature-targeting, and its
projectKey, featureKey and releaseStageKey must match the command, or
nothing is changed. It is sent with the version the file carries, so if the
stage changed since the export the write fails with a conflict and nothing
is applied. Without a version the live one is used.

Before sending, dtctl runs the targeting commands' checks on every rule:
served variants exist and total 100%, conditions name context attributes
with their value type, and rollout steps are in time order. New rules have
no id. A file that drops an existing rule's id, by removing the rule or
keeping it without its id, re-buckets that rule's users, so it is refused
unless --force is given. --show-diff prints the change on stderr; --dry-run
prints it and sends nothing.

The configured pre-apply and post-apply hooks run as for 'dtctl apply', with
feature-management/feature-targeting as the resource type; --no-hooks skips
them.

Examples:
  dtctl get fm feature-targeting new-checkout -s staging -o yaml > staging.yaml
  # edit staging.yaml, then
  dtctl apply fm feature-targeting new-checkout -s staging -f staging.yaml --show-diff
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			return runFMApply(cmd, file, dryRun, showDiff, noHooks, "apply", featuremanagement.KindFeatureTargeting,
				func(project string, h *featuremanagement.Handler, data []byte) (*featuremanagement.ApplyResult, error) {
					res, err := h.ApplyFeatureTargeting(project, args[0], s, data, featuremanagement.ApplyOptions{DryRun: dryRun, Force: force})
					if errors.Is(err, featuremanagement.ErrVariantSplit) {
						// The same code create gives a split.
						return nil, &invalidInputError{err: err}
					}
					return res, err
				})
		},
	}
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmTargetingStageHelp)
	c.Flags().StringVarP(&file, "file", "f", "", "file containing the stage's targeting (YAML or JSON)")
	c.Flags().BoolVar(&dryRun, "dry-run", false, "check the file and print the change without applying it")
	c.Flags().BoolVar(&showDiff, "show-diff", false, "print the change on stderr")
	c.Flags().BoolVar(&noHooks, "no-hooks", false, "skip pre-apply and post-apply hooks")
	c.Flags().BoolVar(&force, "force", false, "apply a file that drops an existing rule's id, re-bucketing its users")
	_ = c.MarkFlagRequired("file")
	markFileFlag(c, "file", fileValuePath)
	return c
}
