package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/client"
	"github.com/Dynatrace/dtctl/pkg/config"
	"github.com/Dynatrace/dtctl/pkg/output"
	"github.com/Dynatrace/dtctl/pkg/prompt"
	"github.com/Dynatrace/dtctl/pkg/resources/featuremanagement"
	"github.com/Dynatrace/dtctl/pkg/safety"
)

// fmTargetingStageHelp is the --stage help on every targeting write. The
// stage is never filled from a context default, so it always appears in the
// command text approval policy matches.
const fmTargetingStageHelp = "release stage key (required; never taken from the context)"

const fmExpectedVersionHelp = "fail with 409 unless the current optimistic-locking version matches"

// fmConditionHelp is the condition syntax, shared by the rule commands' help.
const fmConditionHelp = `Conditions ('<context-key> <operator> <values>'):
  Values are comma-separated. The value type comes from the project's context
  attribute with that context key; targetingKey is always STRING. '<key> = a,b'
  matches any of the values. All of a rule's conditions must match, and a rule
  with none matches all requests.

  Spaces around the symbolic operators are optional ('country!=us',
  'targetingKey=user-1,user-2'); the word operators need them. A value is
  bare (no comma or quote; surrounding spaces are trimmed) or "quoted" (any
  text, with \" and \\ as escapes): 'city = "Paris, TX",Austin'.

  STRING      =  !=  contains  !contains  starts-with  ends-with  empty  !empty
  NUMBER      =  !=  >  >=  <  <=
  SEM_VER     =  !=  >  >=  <  <=  ^ (same major)  ~ (same minor)
  BOOLEAN     =  !=
  DATE_TIME   before  after  between (two values)
  any type    exists  !exists

  A DATE_TIME value, like a --rollout time, is a timestamp with a zone
  (2026-12-01T09:00Z, 2026-12-01T10:00+01:00), Unix seconds, now, or an
  offset from now (+30m, +2h, +1d).`

// fmRuleArgHelp explains the <rule> argument of update and delete.
const fmRuleArgHelp = `The rule is a position from 1, as 'dtctl get fm feature-targeting' numbers
them, or a rule id (the full id or a unique prefix). A plain number is always
a position. Scripts and agents should pass the id, since a reorder can shift
positions between commands; a retry after a concurrent write also follows
the rule the first read found, not the position.`

// fmTargetingWrite is the result of a targeting write under -o json|yaml and
// in the --agent envelope: what changed, and the stage's targeting after it.
type fmTargetingWrite struct {
	Action          string                              `json:"action" yaml:"action"`
	Changed         bool                                `json:"changed" yaml:"changed"`
	FeatureKey      string                              `json:"featureKey" yaml:"featureKey"`
	ReleaseStageKey string                              `json:"releaseStageKey" yaml:"releaseStageKey"`
	Position        *int                                `json:"position,omitempty" yaml:"position,omitempty"` // from 1
	RuleID          string                              `json:"ruleId,omitempty" yaml:"ruleId,omitempty"`
	Removed         int                                 `json:"removed,omitempty" yaml:"removed,omitempty"`
	Targeting       *featuremanagement.FeatureTargeting `json:"targeting" yaml:"targeting"`
}

// setupFMWrite loads the config, applies the safety level to an FM write,
// and returns the project, the handler and a printer. FM configuration is
// shared, so every write but the caller's own overrides is checked with
// OwnershipShared (design decision 12): readwrite-mine refuses it.
func setupFMWrite(cmd *cobra.Command, op safety.Operation) (*config.Config, string, *featuremanagement.Handler, output.Printer, error) {
	ctx := cmdContext(cmd)
	cfg, err := loadConfig(ctx)
	if err != nil {
		return nil, "", nil, nil, err
	}
	if err := checkSafety(ctx, cfg, op, safety.OwnershipShared); err != nil {
		return nil, "", nil, nil, err
	}
	project, err := resolveFMProject(cmd, cfg)
	if err != nil {
		return nil, "", nil, nil, err
	}
	var c *client.Client
	if c, err = newClientFromConfig(ctx, cfg); err != nil {
		return nil, "", nil, nil, err
	}
	return cfg, project, featuremanagement.NewHandler(c), newPrinterCtx(ctx), nil
}

// requireFMStage returns --stage, which every targeting write requires.
func requireFMStage(cmd *cobra.Command, stage string) (string, error) {
	stage = strings.TrimSpace(stage)
	if !cmd.Flags().Changed(fmStageFlag) || stage == "" {
		return "", fmt.Errorf("--%s is required: the release stage to change (it is never taken from the context)", fmStageFlag)
	}
	return stage, nil
}

// printFMTargetingWrite reports a targeting write: a line on stderr and the
// stage's rules on stdout in table view, or the write's result otherwise.
// Warnings about shadowed rules go to stderr either way.
func printFMTargetingWrite(ctx context.Context, printer output.Printer, action, kind, message string, res *featuremanagement.TargetingWriteResult) error {
	stderr := currentStderr(ctx)
	if useFMTableView(ctx) {
		if res.Changed {
			output.FprintSuccess(stderr, "%s", message)
		} else {
			output.FprintInfo(stderr, "%s", message)
		}
	}
	for _, w := range res.Warnings {
		output.FprintWarning(stderr, "%s", w)
	}
	ft := res.Targeting
	if useFMTableView(ctx) {
		return printFMTargetingTable(currentStdout(ctx), outputFormat(ctx), printer, []featuremanagement.FeatureTargeting{*ft}, true)
	}
	out := fmTargetingWrite{
		Action: action, Changed: res.Changed, FeatureKey: ft.FeatureKey, ReleaseStageKey: ft.ReleaseStageKey,
		RuleID: res.RuleID, Removed: res.Removed, Targeting: ft,
	}
	if res.Position >= 0 {
		p := res.Position + 1
		out.Position = &p
	}
	if ap := enrichAgent(printer, action, kind); ap != nil && !res.Changed {
		ap.Context().Suggestions = append(ap.Context().Suggestions, "nothing changed: the stage already was what the command asked for")
	}
	return printer.Print(out)
}

// ruleRef names a rule in messages: its 1-based position and short id. index
// is the rule's 0-based index.
func ruleRef(index int, id string) string {
	if id == "" {
		return fmt.Sprintf("rule %d", index+1)
	}
	return fmt.Sprintf("rule %d (%s)", index+1, featuremanagement.ShortRuleID(id))
}

// fullRuleRef is ruleRef with the whole rule id, for a write's result line,
// so a script can capture an id that cannot be mistaken for a position.
func fullRuleRef(index int, id string) string {
	if id == "" {
		return fmt.Sprintf("rule %d", index+1)
	}
	return fmt.Sprintf("rule %d (%s)", index+1, id)
}

// fmProjectArg repeats --project for a command line a message suggests, when
// the caller named the project rather than taking the context's default.
func fmProjectArg(cmd *cobra.Command) string {
	if f := cmd.Flags().Lookup(fmProjectFlag); f != nil && f.Changed {
		return " --project " + strings.TrimSpace(f.Value.String())
	}
	return ""
}

// adviseShadowedNewRule adds the fix to the warning that a created rule is
// shadowed by a rule above it that matches all requests. Every new stage
// starts with such a catch-all; create places a rule above it unless
// --position puts it below. The rule is created, so the fix is to move it,
// or to place it with --position the next time.
func adviseShadowedNewRule(cmd *cobra.Command, res *featuremanagement.TargetingWriteResult) {
	rules := res.Targeting.Targeting.Rules
	if res.Position < 0 || res.Position >= len(rules) {
		return
	}
	k := 0
	for i := range res.Position {
		if featuremanagement.MatchesAll(rules[i]) {
			k = i + 1
			break
		}
	}
	if k == 0 {
		return
	}
	prefix := fmt.Sprintf("rule %d will not be evaluated:", res.Position+1)
	for i, w := range res.Warnings {
		if strings.HasPrefix(w, prefix) {
			res.Warnings[i] = fmt.Sprintf("%s; move it above with 'dtctl update fm feature-targeting-rule %s %s -s %s%s --move-to %d', or create it with --position %d next time",
				w, res.Targeting.FeatureKey, res.RuleID, res.Targeting.ReleaseStageKey, fmProjectArg(cmd), k, k)
		}
	}
}

// fmRuleFlags binds the rule-content flags create and update share.
type fmRuleFlags struct {
	conditions   []string
	variant      string
	rollout      []string
	bucketingKey string
	name         string
}

func (f *fmRuleFlags) spec(cmd *cobra.Command) featuremanagement.RuleSpec {
	s := featuremanagement.RuleSpec{Conditions: f.conditions, Rollout: f.rollout}
	if cmd.Flags().Changed("variant") {
		s.Variant = &f.variant
	}
	if cmd.Flags().Changed("bucketing-key") {
		s.BucketingKey = &f.bucketingKey
	}
	if cmd.Flags().Changed("name") {
		s.Name = &f.name
	}
	return s
}

func newCreateFMTargetingRuleCmd() *cobra.Command {
	var (
		stage, version string
		position       int
		rule           fmRuleFlags
	)
	c := &cobra.Command{
		Use:     "feature-targeting-rule <feature-key-or-name> --stage <stage> --variant <variant>",
		Aliases: fmTargetingRuleAliases,
		Short:   "Add a targeting rule to one release stage of a feature",
		Long: `Add a rule to one release stage's targeting of a feature.

This is a read-modify-write: dtctl reads the stage's targeting, adds the rule,
and sends every rule back with the version it read. Existing rules go back
unchanged, ids included, so their users stay in the same rollout buckets. If
the stage changes in between, the write is retried once on a fresh read.

Rules are evaluated top-down and the first match wins. Without --position
the rule goes in front of the first rule that matches all requests (no
conditions and no rollout, like the catch-all every stage starts with), so
it is evaluated, or last when there is none. --position N places it at N,
counting from 1: the rules from there move down, and one past the last rule
appends.
A retry after a concurrent write puts the rule in front of the rule that was
at --position on the first read, and fails if that rule is gone.

` + fmConditionHelp + `

--variant is the variant served to every request the rule matches; the
service does not support splitting requests between variants yet. --rollout
adds a percentage rollout, one --rollout per step, as <time>=<percent>, with
,linear to rise linearly from the previous step. Rollouts and --bucketing-key
need the stepped-rollouts capability on the environment; without it the
service refuses the rule.

The feature is a key; a name is accepted too. The project comes from
--project, or from the context's default project.

Examples:
  # Target a list of users, as the first rule
  dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
    --condition 'targetingKey = user-1,user-2' --position 1

  # Roll out to accounts, 10% now and 100% in a week, bucketed by account
  dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
    --condition 'account.id = acct-1,acct-2' --bucketing-key account.id \
    --rollout now=10 --rollout +7d=100,linear

  # Typed conditions, all of which must match
  dtctl create fm targeting-rule new-checkout --stage production --variant variation-a \
    --condition 'plan.tier = enterprise,pro' --condition 'app.version >= 2.3.0'
`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			if !cmd.Flags().Changed("variant") {
				return fmt.Errorf("--variant is required: the variant to serve")
			}
			if cmd.Flags().Changed("position") && position < 1 {
				return fmt.Errorf("--position %d is out of range: positions number from 1", position)
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			spec := rule.spec(cmd)
			spec.Position = position
			res, err := h.CreateTargetingRule(project, args[0], s, spec, featuremanagement.TargetingWriteOptions{ExpectedVersion: version})
			if err != nil {
				return err
			}
			ft := res.Targeting
			msg := fmt.Sprintf("Created %s in stage %s of feature %s", fullRuleRef(res.Position, res.RuleID), ft.ReleaseStageKey, ft.FeatureKey)
			adviseShadowedNewRule(cmd, res)
			return printFMTargetingWrite(cmdContext(cmd), printer, "create", featuremanagement.KindFeatureTargetingRule, msg, res)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmTargetingStageHelp)
	c.Flags().StringArrayVar(&rule.conditions, "condition", nil, "condition as '<context-key> <operator> <values>' (repeatable)")
	c.Flags().StringVar(&rule.variant, "variant", "", "variant to serve (required)")
	c.Flags().StringArrayVar(&rule.rollout, "rollout", nil, "rollout step as <time>=<percent>[,linear] (repeatable; default: no rollout); rollouts need the stepped-rollouts capability on the environment")
	c.Flags().StringVar(&rule.bucketingKey, "bucketing-key", "", "context key that splits users into rollout buckets (default: targetingKey); doesn't change which requests match; needs the stepped-rollouts capability on the environment")
	c.Flags().IntVar(&position, "position", 0, "where to insert, from 1; one past the last rule appends (default: above the first rule that matches all requests, else last)")
	c.Flags().StringVar(&rule.name, "name", "", "optional display name; never used to address the rule")
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	return c
}

// fmTargetingRuleAliases are the rule noun's other spellings.
var fmTargetingRuleAliases = []string{"feature-targeting-rules", "targeting-rule", "targeting-rules"}

// fmUpdateRuleFlags are the update flags that change something.
var fmUpdateRuleFlags = []string{"add-condition", "remove-condition", "clear-conditions", "add-condition-values", "remove-condition-values",
	"variant", "rollout", "clear-rollout", "bucketing-key", "move-to", "name"}

func newUpdateFMTargetingRuleCmd() *cobra.Command {
	var (
		stage, version                  string
		moveTo                          int
		addConditions, removeConditions []string
		addValues, removeValues         []string
		clearConditions, clearRollout   bool
		rule                            fmRuleFlags
	)
	c := &cobra.Command{
		Use:     "feature-targeting-rule <feature-key-or-name> <rule> --stage <stage>",
		Aliases: fmTargetingRuleAliases,
		Short:   "Change one targeting rule in one release stage of a feature",
		Long: `Change one rule in one release stage's targeting of a feature. The parts of
the rule you pass no flag for are kept.

` + fmRuleArgHelp + `

This is a read-modify-write that sends every rule back with the version it
read, ids unchanged. If the stage changes in between, the write is retried
once on a fresh read. A change that leaves the rule as it was sends nothing
and exits 0, so a rollback ('--rollout now=0' on a rule already at 0%) is
safe to repeat.

` + fmConditionHelp + `

A rule's conditions are rows, as in the UI's Edit Conditions dialog, and a
context key can appear in several (targetingKey = a,b and targetingKey != c):

  --add-condition            add a row
  --remove-condition         remove rows: every one on a key ('country'), with a
                             key and operator ('targetingKey !='), or exactly
                             one ('targetingKey != user-3')
  --clear-conditions         remove every row, so the rule matches all requests
  --add-condition-values     add values to the row with that key and operator
  --remove-condition-values  remove values from it; the last value removes the row

Removes run before adds, so one command replaces a condition; to replace
every condition, combine --clear-conditions with --add-condition. The value
flags work on operators that take a list (not between), skip values already
there (or not there), and refuse when the rule has no row with that key and
operator, or two.

--move-to moves the rule to a position from 1.

Examples:
  # Add a user to a list and remove another
  dtctl update fm targeting-rule new-checkout 1 --stage production \
    --add-condition-values 'targetingKey = user-3' --remove-condition-values 'targetingKey = user-1'

  # Add a condition, and drop the ones on country
  dtctl update fm targeting-rule new-checkout 1 --stage production \
    --add-condition 'app.version >= 2.3.0' --remove-condition country

  # Change the rollout: 25% now, 100% tomorrow, rising linearly
  dtctl update fm targeting-rule new-checkout a93d07e1 --stage production \
    --rollout now=25 --rollout +1d=100,linear

  # Roll back
  dtctl update fm targeting-rule new-checkout a93d07e1 --stage production --rollout now=0

  # Move a rule to the top
  dtctl update fm targeting-rule new-checkout 2 --stage production --move-to 1
`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			// Clearing leaves no row to remove or change values in, so those
			// flags would fail on the rule's rows instead of saying why.
			if clearConditions && fmFlagsChanged(cmd, []string{"remove-condition", "add-condition-values", "remove-condition-values"}) {
				return fmt.Errorf("--clear-conditions combines only with --add-condition: it removes every condition, so there is nothing left to remove or change values in")
			}
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			if clearRollout && len(rule.rollout) > 0 {
				return fmt.Errorf("--clear-rollout and --rollout cannot be combined")
			}
			if cmd.Flags().Changed("move-to") && moveTo < 1 {
				return fmt.Errorf("--move-to %d is out of range: positions number from 1", moveTo)
			}
			if !fmFlagsChanged(cmd, fmUpdateRuleFlags) {
				return fmt.Errorf("nothing to update: pass at least one of --%s", strings.Join(fmUpdateRuleFlags, ", --"))
			}
			spec := rule.spec(cmd)
			spec.Rule = args[1]
			spec.MoveTo = moveTo
			spec.AddConditions = addConditions
			spec.RemoveConditions = removeConditions
			spec.ClearConditions = clearConditions
			spec.AddConditionValues = addValues
			spec.RemoveConditionValues = removeValues
			spec.ClearRollout = clearRollout
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			res, err := h.UpdateTargetingRule(project, args[0], s, spec, featuremanagement.TargetingWriteOptions{ExpectedVersion: version})
			if err != nil {
				return err
			}
			ft := res.Targeting
			ref := fullRuleRef(res.Position, res.RuleID)
			msg := fmt.Sprintf("Updated %s in stage %s of feature %s", ref, ft.ReleaseStageKey, ft.FeatureKey)
			if !res.Changed {
				msg = fmt.Sprintf("Nothing to change: %s in stage %s of feature %s already is as requested", ref, ft.ReleaseStageKey, ft.FeatureKey)
			}
			return printFMTargetingWrite(cmdContext(cmd), printer, "update", featuremanagement.KindFeatureTargetingRule, msg, res)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmTargetingStageHelp)
	c.Flags().StringArrayVar(&addConditions, "add-condition", nil, "add a condition as '<context-key> <operator> <values>' (repeatable)")
	c.Flags().StringArrayVar(&removeConditions, "remove-condition", nil, "remove conditions: '<key>', '<key> <operator>' or '<key> <operator> <values>' (repeatable)")
	c.Flags().BoolVar(&clearConditions, "clear-conditions", false, "remove every condition, so the rule matches all requests")
	c.Flags().StringArrayVar(&addValues, "add-condition-values", nil, "add values to the condition with this key and operator, as '<key> <operator> <values>' (repeatable)")
	c.Flags().StringArrayVar(&removeValues, "remove-condition-values", nil, "remove values from the condition with this key and operator; the last value removes it (repeatable)")
	c.Flags().StringVar(&rule.variant, "variant", "", "new variant to serve")
	c.Flags().StringArrayVar(&rule.rollout, "rollout", nil, "replace the rollout steps, each <time>=<percent>[,linear] (repeatable); rollouts need the stepped-rollouts capability on the environment")
	c.Flags().BoolVar(&clearRollout, "clear-rollout", false, "remove the rollout, so the rule serves 100% of matches")
	c.Flags().StringVar(&rule.bucketingKey, "bucketing-key", "", "new context key for rollout buckets; doesn't change which requests match; needs the stepped-rollouts capability on the environment")
	c.Flags().IntVar(&moveTo, "move-to", 0, "move the rule to this position, from 1")
	c.Flags().StringVar(&rule.name, "name", "", "new display name")
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	return c
}

// fmFlagsChanged reports whether any of the named flags was given.
func fmFlagsChanged(cmd *cobra.Command, names []string) bool {
	for _, name := range names {
		if cmd.Flags().Changed(name) {
			return true
		}
	}
	return false
}

func newDeleteFMTargetingRuleCmd() *cobra.Command {
	var (
		stage, version string
		all, yes       bool
	)
	c := &cobra.Command{
		Use:     "feature-targeting-rule <feature-key-or-name> (<rule> | --all) --stage <stage>",
		Aliases: fmTargetingRuleAliases,
		Short:   "Remove targeting rules from one release stage of a feature",
		Long: `Remove one rule from one release stage's targeting of a feature, or every
rule with --all.

` + fmRuleArgHelp + `

The stage's targeting itself always exists: --all leaves it with no rules,
and doesn't change whether targeting is on. Requests in a stage with no rules
get the default defined in code. --all asks for confirmation unless -y is
given; without a terminal to ask on, it needs -y.

This is a read-modify-write that sends the remaining rules back with the
version it read, ids unchanged.

Examples:
  # Remove one rule
  dtctl delete fm targeting-rule new-checkout 2 --stage production

  # Remove every rule in a stage
  dtctl delete fm targeting-rule new-checkout --stage staging --all
`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			switch {
			case all && len(args) == 2:
				return fmt.Errorf("pass a rule or --all, not both")
			case !all && len(args) < 2:
				return fmt.Errorf("pass the rule to delete (a position from 1 or a rule id), or --all")
			}
			if all && !yes {
				if plainMode(ctx) || agentMode(ctx) {
					return fmt.Errorf("--all removes every rule in stage %s; pass -y to confirm", s)
				}
				if !prompt.ConfirmWith(currentStdin(ctx), currentStdout(ctx), fmt.Sprintf("Remove every targeting rule of feature %s in stage %s?", args[0], s)) {
					output.FprintInfo(currentStderr(ctx), "Deletion cancelled")
					return nil
				}
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationDelete)
			if err != nil {
				return err
			}
			opts := featuremanagement.TargetingWriteOptions{ExpectedVersion: version}
			if all {
				res, err := h.ClearTargetingRules(project, args[0], s, opts)
				if err != nil {
					return err
				}
				ft := res.Targeting
				msg := fmt.Sprintf("Removed %d rule(s) from stage %s of feature %s; targeting stays %s", res.Removed, ft.ReleaseStageKey, ft.FeatureKey, onOffWord(ft.Enabled))
				if !res.Changed {
					msg = fmt.Sprintf("Nothing to delete: stage %s of feature %s has no rules", ft.ReleaseStageKey, ft.FeatureKey)
				}
				return printFMTargetingWrite(ctx, printer, "delete", featuremanagement.KindFeatureTargetingRule, msg, res)
			}
			res, err := h.DeleteTargetingRule(project, args[0], s, args[1], opts)
			if err != nil {
				return err
			}
			ft := res.Targeting
			msg := fmt.Sprintf("Deleted %s from stage %s of feature %s", ruleRef(res.Position, res.RuleID), ft.ReleaseStageKey, ft.FeatureKey)
			return printFMTargetingWrite(ctx, printer, "delete", featuremanagement.KindFeatureTargetingRule, msg, res)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmTargetingStageHelp)
	c.Flags().BoolVar(&all, "all", false, "remove every rule in the stage; asks for confirmation unless -y")
	c.Flags().BoolVarP(&yes, "yes", "y", false, "skip the confirmation prompt")
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	markPrompts(c, "yes")
	return c
}

func onOffWord(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// newFMTargetingToggleCmd builds `enable fm feature-targeting` and `disable
// fm feature-targeting`, which flip one stage's targeting switch and change
// nothing else.
func newFMTargetingToggleCmd(enable bool) *cobra.Command {
	var stage, version string
	verb, state := "disable", "off"
	if enable {
		verb, state = "enable", "on"
	}
	c := &cobra.Command{
		Use:     "feature-targeting <feature-key-or-name> --stage <stage>",
		Aliases: []string{"feature-targetings"},
		Short:   fmt.Sprintf("Turn a feature's targeting %s in one release stage", state),
		Long: fmt.Sprintf(`Turn a feature's targeting %[1]s in one release stage: the stage's on/off switch.
The rules are left as they are. A stage already %[1]s is left alone, and the
command exits 0.

A stage with no rules can be turned on; it then serves the default defined in
code. This is a read-modify-write that sends the stage's rules back
unchanged, ids included, with the version it read.

Examples:
  dtctl %[2]s fm feature-targeting new-checkout --stage production
`, state, verb),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := requireFMStage(cmd, stage)
			if err != nil {
				return err
			}
			_, project, h, printer, err := setupFMWrite(cmd, safety.OperationUpdate)
			if err != nil {
				return err
			}
			res, err := h.SetTargetingEnabled(project, args[0], s, enable, featuremanagement.TargetingWriteOptions{ExpectedVersion: version})
			if err != nil {
				return err
			}
			ft := res.Targeting
			msg := fmt.Sprintf("Turned targeting %s for feature %s in stage %s", state, ft.FeatureKey, ft.ReleaseStageKey)
			if !res.Changed {
				msg = fmt.Sprintf("Nothing to change: targeting of feature %s in stage %s is already %s", ft.FeatureKey, ft.ReleaseStageKey, state)
			}
			return printFMTargetingWrite(cmdContext(cmd), printer, verb, featuremanagement.KindFeatureTargeting, msg, res)
		},
	}
	c.Flags().SortFlags = false
	c.Flags().StringVarP(&stage, fmStageFlag, "s", "", fmTargetingStageHelp)
	c.Flags().StringVar(&version, "expected-version", "", fmExpectedVersionHelp)
	return c
}
