package cmd

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/stability"
	"github.com/Dynatrace/dtctl/internal/suggest"
	"github.com/Dynatrace/dtctl/sdk/session"
)

// This file is the enforcement half of the stability axis; internal/stability holds
// the declaration and resolution half. Together with the command profile
// (surface) and the safety level (permission) it forms a four-stage pipeline
// that can only ever *narrow* what an invocation can reach:
//
//  1. registration      development opt-in     applyDevelopmentRegistration
//  2. profile mask       topical allowlist      applyProfile
//  3. stability floor    contract filter        applyStabilityFloor
//  4. safety level       permission check       internal/safety, at runtime
//
// No later stage can re-add what an earlier one removed. In particular a
// stability exception cannot resurrect a development command that was never
// registered, and lowering the floor cannot widen a profile.
//
// See dtctl-contrib dev/STABILITY_TIERS_DESIGN.md.

// StabilityError is returned when a command or flag whose contract is weaker
// than the active stability floor is invoked. It is a *contract* error, and so
// distinct from both ProfileError (the topical surface axis) and
// safety.SafetyError (the permission axis) — the three answer different
// questions and a caller resolves them differently.
type StabilityError struct {
	// Command is the space-joined command path relative to root ("get workflows").
	Command string
	// Flag is the flag name (without dashes) when a flag rather than the whole
	// command is below the floor, and "" otherwise.
	Flag string
	// Level is the target's effective stability tier.
	Level stability.Level
	// Floor is the tier the active context requires.
	Floor stability.Level
}

// target names what was blocked, in the vocabulary a user would use.
func (e *StabilityError) target() string {
	if e.Flag == "" {
		return fmt.Sprintf("command %q", e.Command)
	}
	return fmt.Sprintf("flag --%s of command %q", e.Flag, e.Command)
}

// exceptionEntry is the exact string a caller would add to stability-exceptions
// to admit this one target.
func (e *StabilityError) exceptionEntry() string {
	if e.Flag == "" {
		return e.Command
	}
	return e.Command + " --" + e.Flag
}

// Headline is the one-line statement of the block, shared by the human-readable
// Error() string and the structured agent-mode ErrorDetail (errorToDetail) so
// the two never drift.
func (e *StabilityError) Headline() string {
	return fmt.Sprintf("%s is %s; this context requires %s or stronger",
		e.target(), e.Level, e.Floor)
}

// Suggestions are the remediation hints, shared with the agent-mode ErrorDetail.
// The narrow opt-in is listed first deliberately: lowering the floor grants the
// entire below-floor surface, including flags added to already-allowed commands
// in a later release, which is almost never what the caller wanted.
func (e *StabilityError) Suggestions() []string {
	return []string{
		fmt.Sprintf("allow just this one: add %q to stability-exceptions on the active context",
			e.exceptionEntry()),
		fmt.Sprintf("allow the whole %s surface: set min-stability on the context, or %s=%s",
			e.Level, config.MinStabilityEnvVar, e.Level),
		"run 'dtctl commands' to see the surface available at this floor",
	}
}

func (e *StabilityError) Error() string {
	return e.Headline() + "\n\n  " +
		strings.ReplaceAll(stability.Guarantee(e.Level), ". ", ".\n  ")
}

// DevelopmentError reports that an invoked command exists in this binary but is
// a development-tier feature that was not opted into.
//
// It is produced only when the caller has already demonstrated knowledge of the
// mechanism (see developmentSignposting). Otherwise a disabled development
// command is indistinguishable from one that does not exist, which is the whole
// point of gating by *registration* rather than by hiding.
type DevelopmentError struct {
	// Command is the command path the caller typed.
	Command string
	// Feature is the opt-in key that would enable it.
	Feature string
}

// Headline is the one-line statement of the block.
func (e *DevelopmentError) Headline() string {
	return fmt.Sprintf("command %q is a development feature and is not enabled", e.Command)
}

// Suggestions are the remediation hints, shared with the agent-mode ErrorDetail.
func (e *DevelopmentError) Suggestions() []string {
	return []string{
		fmt.Sprintf("enable it persistently: dtctl config set development.%s on", e.Feature),
		fmt.Sprintf("enable it for one process: %s=%s", config.DevelopmentEnvVar, e.Feature),
		"run 'dtctl config list-development' to see every development feature",
		"development features carry no guarantees and may change or disappear without notice",
	}
}

func (e *DevelopmentError) Error() string {
	return e.Headline() + "\n\n" +
		"  Development features are unfinished and unsupported. Enable it with\n" +
		"  'dtctl config set development." + e.Feature + " on' (or " + config.DevelopmentEnvVar + "=" + e.Feature + "\n" +
		"  for one process) if you accept that.\n"
}

// --- Stage 1: registration ---------------------------------------------------

// developmentCommand is one gated command and the feature key that enables it.
type developmentCommand struct {
	parent  *cobra.Command
	cmd     *cobra.Command
	feature string
}

// developmentCommands is the table of development-tier commands, populated from
// init() wiring. Registration is decided per invocation rather than at init so
// that --config and --context are honored and so an embedded caller's request
// cannot inherit the previous request's surface.
var developmentCommands []developmentCommand

// AddDevelopmentCommand registers a top-level development-tier command. It is
// the gated counterpart of AddCommand and exists for the same reason: commands
// that live outside this package because they import packages that import cmd.
// `dtctl serve` (internal/serve, wired in main) is the canonical case.
//
// The command is *declared* immediately — so a block message can name it — but
// only attached to the tree when its feature is enabled.
func AddDevelopmentCommand(c *cobra.Command, feature string) {
	addDevelopmentCommand(rootCmd, c, feature)
}

// addDevelopmentCommand declares a gated command under an arbitrary parent.
func addDevelopmentCommand(parent, c *cobra.Command, feature string) {
	stability.MarkDevelopment(c, feature)
	path := strings.TrimSpace(commandPathRelative(parent, rootCmd) + " " + c.Name())
	stability.DefaultRegistry().Declare(feature, path)
	developmentCommands = append(developmentCommands, developmentCommand{
		parent: parent, cmd: c, feature: feature,
	})
}

// applyDevelopmentRegistration attaches every enabled development command to its
// parent and detaches every disabled one. It is idempotent, and it is the only
// stage that changes the *shape* of the tree rather than masking within it:
// skipping registration is what makes a development feature unreachable by
// accident, since an invocation then yields the ordinary unknown-command error
// and the command is absent from help, completion and the catalog.
func applyDevelopmentRegistration(enabled map[string]bool) {
	for _, dc := range developmentCommands {
		if stability.Enabled(dc.feature, enabled) {
			if !hasSubcommand(dc.parent, dc.cmd) {
				dc.parent.AddCommand(dc.cmd)
			}
			continue
		}
		dc.parent.RemoveCommand(dc.cmd)
	}
}

// hasSubcommand reports whether child is already attached to parent, so
// re-registration across invocations cannot duplicate it.
func hasSubcommand(parent, child *cobra.Command) bool {
	for _, sub := range parent.Commands() {
		if sub == child {
			return true
		}
	}
	return false
}

// --- Resolution --------------------------------------------------------------

// configForArgs loads the config that shapes this invocation's surface,
// honoring the pre-parse --config (which file to read) and --context /
// DTCTL_CONTEXT (whose binding to use) overrides. Cobra has not parsed flags
// yet at this point — the surface filters must shape the tree before dispatch —
// so the flag overrides are read straight from the raw args, falling back to
// DTCTL_CONTEXT with the same precedence as loadLocalConfig.
//
// Returns nil when there is no usable config, which every caller treats as "no
// constraint": the real command surfaces the config error later, with context.
func configForArgs(ctx context.Context, args []string) *config.Config {
	// Session-backed invocations resolve against the synthetic config: one
	// context, bound to Session.Profile if set, with RunOptions.Env on top.
	if currentSession(ctx) != nil {
		return withInvocationEnv(ctx, currentSession(ctx).syntheticConfig())
	}
	var (
		cfg *config.Config
		err error
	)
	if cfgPath := extractFlagValue(args, "config"); cfgPath != "" {
		cfg, err = config.LoadFrom(cfgPath)
	} else {
		cfg, err = config.Load()
	}
	if err != nil {
		return nil
	}
	if ctxOverride := contextOverride(ctx, extractContextOverride(args)); ctxOverride != "" {
		cfg.CurrentContext = ctxOverride
	}
	return withInvocationEnv(ctx, cfg)
}

// surfaceConfig is configForArgs with an empty config substituted for "no
// usable config", for the two resolvers whose inputs also come from the
// environment. Without the substitution a machine with no config file at all —
// a fresh install, a container, CI — would silently ignore DTCTL_DEVELOPMENT
// and DTCTL_MIN_STABILITY, since both are read through a Config.
func surfaceConfig(ctx context.Context, args []string) *config.Config {
	if cfg := configForArgs(ctx, args); cfg != nil {
		return cfg
	}
	return withInvocationEnv(ctx, config.NewConfig())
}

// resolveDevelopmentFeatures returns the development features this invocation
// has opted into, plus whether a disabled development command may explain
// itself.
//
// root is the invocation's own command tree, used to read --agent from the raw
// args; nil skips that read (no argv to read it from).
func resolveDevelopmentFeatures(ctx context.Context, root *cobra.Command, args []string) (map[string]bool, bool) {
	cfg := surfaceConfig(ctx, args)
	return cfg.EnabledDevelopmentFeatures(), developmentSignposting(ctx, cfg, root, args)
}

// DevelopmentFeatureEnabled reports whether one development feature is opted
// into, resolving from the ambient config and environment.
//
// It exists for the one caller that cannot wait for the registration stage:
// main must decide whether to dispatch `dtctl serve` before the command
// pipeline runs at all, because a server has to start outside the
// per-invocation lock. Everything inside the pipeline uses the resolved set.
//
// It resolves the process-level state. Code that runs inside an invocation uses
// developmentFeatureEnabled, which reads the state carried on its context.
func DevelopmentFeatureEnabled(feature string) bool {
	return developmentFeatureEnabled(context.Background(), feature)
}

// DevelopmentFeatureEnabled reports whether one development feature is opted
// into, resolving from the ambient config and environment.
//
// It exists for the one caller that cannot wait for the registration stage:
// main must decide whether to dispatch `dtctl serve` before the command
// pipeline runs at all, because a server has to start outside the
// per-invocation lock. Everything inside the pipeline uses the resolved set.
func developmentFeatureEnabled(ctx context.Context, feature string) bool {
	// No args: main's dispatch requires `serve` to be argv[1], so no --config
	// can precede it, and this is also reachable from a library caller inside a
	// test binary, whose os.Args holds -test.* flags rather than CLI argv.
	enabled, _ := resolveDevelopmentFeatures(ctx, nil, nil)
	return stability.Enabled(feature, enabled)
}

// retiredDevelopmentEnvVars are the per-feature variables that gated these
// features before the stability tiers existed (DTCTL_EXPERIMENTAL_ACCOUNT,
// DTCTL_EXPERIMENTAL_SERVE). They no longer enable anything; setting one only
// counts as knowing the mechanism (see developmentSignposting), so the caller
// gets an error naming DTCTL_DEVELOPMENT instead of a bare "unknown command".
var retiredDevelopmentEnvVars = []string{
	"DTCTL_EXPERIMENTAL_ACCOUNT",
	"DTCTL_EXPERIMENTAL_SERVE",
}

// retiredDevelopmentEnvSet reports whether any retired opt-in variable is set
// to a non-empty value.
func retiredDevelopmentEnvSet(ctx context.Context) bool {
	for _, envVar := range retiredDevelopmentEnvVars {
		if strings.TrimSpace(getenv(ctx, envVar)) != "" {
			return true
		}
	}
	return false
}

// developmentSignposting decides whether a disabled development command names
// itself or stays silent.
//
// The signal is whether this caller has *already demonstrated knowledge of the
// mechanism*: they set DTCTL_DEVELOPMENT (even to an empty or off value), they
// set one of the retired DTCTL_EXPERIMENTAL_* variables, or their config
// carries a development key. For them, silence is the unhelpful
// answer — they are mid-setup and a plain "unknown command" sends them reading
// source. For everyone else the feature genuinely should not exist yet, and
// advertising it would undo the point of gating by registration.
//
// Agent mode is an absolute override. An agent cannot weigh "unfinished, may
// disappear" against its task; naming an opt-in in a machine-readable envelope
// invites it to take the opt-in, and the resulting automation would be built on
// surface with no contract at all.
//
// Agent mode is read from the raw args too: signposting is decided before
// cobra parses --agent, and an unknown command never gets that far at all.
func developmentSignposting(ctx context.Context, cfg *config.Config, root *cobra.Command, args []string) bool {
	if agentMode(ctx) || rawAgentRequested(ctx, root, args) {
		return false
	}
	if cfg.DevelopmentEnvSet() || retiredDevelopmentEnvSet(ctx) {
		return true
	}
	return len(cfg.Development) > 0
}

// rawAgentRequested reports whether the unparsed args ask for agent mode
// (--agent, -A) or the environment auto-detects it for them, read the way the
// raw-argument error fallback in Execute reads them. root must be the
// invocation's own tree (a concurrent invocation has a fresh one): reading
// flags merges flag sets, which must not happen on a tree another invocation
// is using.
func rawAgentRequested(ctx context.Context, root *cobra.Command, args []string) bool {
	if root != nil {
		// Merges the root's persistent flags into its flag set, so the lookup
		// inside rawModeFlagOn finds --agent on a tree that has not run yet.
		_ = root.InheritedFlags()
		if rawModeFlagOn(root, args, "agent") {
			return true
		}
	}
	return agentModeAutoDetectedFromArgs(ctx, args)
}

// resolveStabilityPolicy resolves the active stability floor and its per-target
// exceptions. Both live on the context, and the floor additionally honors the
// DTCTL_MIN_STABILITY environment variable.
//
// The floor is deliberately *not* exposed as a command-line flag. In an
// embedding — the platform service running dtctl for a workflow action — the
// caller controls argv, so a flag would hand the opt-in to exactly the party
// the floor exists to constrain.
func resolveStabilityPolicy(ctx context.Context, args []string, devEnabled map[string]bool) (stability.Policy, error) {
	granted := stability.DefaultRegistry().EnabledPaths(devEnabled)
	cfg := surfaceConfig(ctx, args)
	floor, err := cfg.ResolveMinStability()
	if err != nil {
		return stability.Policy{}, err
	}
	exceptions, err := stability.ParseExceptions(cfg.StabilityExceptions())
	if err != nil {
		return stability.Policy{}, err
	}
	return stability.Policy{
		Floor:       floor,
		Exceptions:  exceptions,
		Development: granted,
	}, nil
}

// --- Stage 3: the stability floor -------------------------------------------

// applyStabilityFloor masks every command and flag whose contract is weaker
// than the policy's floor, unless an exception names it.
//
// Command masking mirrors applyProfile exactly — Hidden, plus a guard RunE with
// arg validation and flag parsing neutralized — so a below-floor command cannot
// leak its arg or flag shape through a generic "accepts 1 arg(s)" error. Flag
// masking hides the flag and rejects its *use* after parsing, which is the only
// point at which "was this flag actually passed" is known.
//
// A policy that cannot block anything is a no-op, preserving today's behavior
// for every caller that has not set a floor.
func applyStabilityFloor(root *cobra.Command, p stability.Policy) {
	if !p.Restricts() {
		return
	}
	floor := p.EffectiveFloor()
	walkCommands(root, func(cmd *cobra.Command) {
		if cmd == root {
			return // never mask the root command itself
		}
		path := commandPathRelative(cmd, root)
		if lvl := stability.Effective(cmd); !p.AllowsCommand(path, lvl) {
			maskBelowFloor(cmd, &StabilityError{Command: path, Level: lvl, Floor: floor})
			return
		}
		blockBelowFloorFlags(cmd, root, path, p, floor)
	})
}

// DeprecatedError reports that a deprecated command or flag was invoked by a
// caller who asked to be shown the world without it (DTCTL_NO_DEPRECATED).
//
// It is not a StabilityError. A deprecated command is still stable in shape,
// and conflating the two would tell a caller their contract had been weakened
// when in fact it is scheduled for removal on a published date -- a different
// problem with a different fix.
type DeprecatedError struct {
	// Command is the space-joined command path relative to root.
	Command string
	// Flag is the flag name without dashes, or "" when the whole command is
	// deprecated.
	Flag string
	// Note is the deprecation clause, rendered by stability.Deprecation.Note
	// from the command's or flag's record, so the wording here is the same
	// wording help and the manifest use.
	Note string
}

func (e *DeprecatedError) target() string {
	if e.Flag == "" {
		return fmt.Sprintf("command %q", e.Command)
	}
	return fmt.Sprintf("flag --%s of command %q", e.Flag, e.Command)
}

// Headline states the block, shared with the agent-mode ErrorDetail.
//
// Reason first, then the target and its note. The note is rendered by whoever
// owns the deprecation -- stability.Deprecation.Note, for a command or a flag --
// so the wording matches help and the manifest, and the
// clause order avoids the "is deprecated ... deprecated since" stutter that
// putting the reason last produces.
func (e *DeprecatedError) Headline() string {
	const lead = "this context accepts no deprecated surface"
	if e.Note == "" {
		return fmt.Sprintf("%s: %s", lead, e.target())
	}
	return fmt.Sprintf("%s: %s, %s", lead, e.target(), e.Note)
}

// Suggestions tell the caller what to do about it. Unsetting the variable is
// listed last on purpose: the caller set it precisely to be told this, so the
// useful answer is the replacement, not a way to silence the finding.
func (e *DeprecatedError) Suggestions() []string {
	return []string{
		"migrate off it before the removal release; the deprecation note names the replacement where there is one",
		fmt.Sprintf("to see the deprecated surface again, unset %s", config.NoDeprecatedEnvVar),
	}
}

func (e *DeprecatedError) Error() string { return e.Headline() }

// applyNoDeprecated masks every deprecated command and flag, so the tree looks
// the way it will after the removal release.
//
// A fifth narrowing stage rather than a variation on the floor: it answers "is
// this scheduled to go?", not "is this contract strong enough?". Like every
// other stage it can only remove, so it composes with the rest without any
// precedence rule.
func applyNoDeprecated(root *cobra.Command) {
	walkCommands(root, func(cmd *cobra.Command) {
		if cmd == root {
			return
		}
		path := commandPathRelative(cmd, root)
		if d, ok := stability.DeprecationOf(cmd); ok {
			maskDeprecated(cmd, &DeprecatedError{Command: path, Note: d.Note()})
			return
		}
		// stability.DeprecateFlag records the deprecation and sets pflag's
		// mark, and cobra hides such flags from help on its own; what neither
		// does is refuse them, which is the whole point here. The note comes
		// from the record, so it reads the same as the manifest's and a
		// command's; a bare pflag mark (which Lint rejects in the real tree)
		// still falls back to pflag's message.
		deprecated := map[string]string{}
		consider := func(f *pflag.Flag) {
			if d, ok := stability.FlagDeprecationOf(f); ok {
				deprecated[f.Name] = d.Note()
			} else if f.Deprecated != "" {
				deprecated[f.Name] = "deprecated: " + f.Deprecated
			} else {
				return
			}
			f.Hidden = true
		}
		visitOwnFlags(cmd, consider)
		// A deprecated persistent flag of the root or a parent is refused on the
		// command the caller typed, for the reason blockBelowFloorFlags checks
		// global flags there: the declaring command's RunE never runs for a
		// subcommand. A flag this command shadows is its own and was seen above.
		visitInheritedFlags(cmd, consider)
		guardDeprecatedFlags(cmd, path, deprecated)
	})
}

// guardDeprecatedFlags refuses a deprecated flag that was actually passed,
// wrapping the command's body the same way blockBelowFloorFlags does. Only a
// flag the caller *used* fails: hiding it from help is enough for one nobody
// asked for, and failing on its mere existence would refuse most of the CLI.
func guardDeprecatedFlags(cmd *cobra.Command, path string, deprecated map[string]string) {
	if len(deprecated) == 0 || cmd.DisableFlagParsing {
		return
	}
	orig := cmd.RunE
	if orig == nil {
		if cmd.Run == nil {
			return
		}
		run := cmd.Run
		orig = func(c *cobra.Command, args []string) error { run(c, args); return nil }
		cmd.Run = nil
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		// Sorted so a command with several deprecated flags always reports the
		// same one, making the error reproducible.
		for _, name := range sortedStringKeys(deprecated) {
			if f := c.Flags().Lookup(name); f != nil && f.Changed {
				return &DeprecatedError{
					Command: path, Flag: name, Note: deprecated[name],
				}
			}
		}
		return orig(c, args)
	}
}

// sortedStringKeys returns a string map's keys in lexical order.
func sortedStringKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// maskDeprecated hides a deprecated command and replaces its body with a guard
// returning blocked.
//
// Unlike maskBelowFloor this installs the guard even on a non-runnable group
// command. A command below the floor has its runnable children masked in their
// own right, so printing the group's help is honest; a deprecated *group* is
// scheduled to go as a whole, and answering `dtctl <group>` with help listing
// subcommands this mode has already removed would be a dead end.
func maskDeprecated(cmd *cobra.Command, blocked *DeprecatedError) {
	hideMaskedCommand(cmd)
	cmd.Args = cobra.ArbitraryArgs
	cmd.DisableFlagParsing = true
	cmd.Run = nil
	cmd.RunE = func(*cobra.Command, []string) error { return blocked }
}

// maskBelowFloor hides a command and replaces its body with a guard returning
// blocked. Non-runnable commands (pure groups) need only the hide: Cobra will
// print their help, and their runnable children are masked in their own right.
func maskBelowFloor(cmd *cobra.Command, blocked *StabilityError) {
	hideMaskedCommand(cmd)
	if cmd.RunE == nil && cmd.Run == nil {
		return
	}
	cmd.Args = cobra.ArbitraryArgs
	cmd.DisableFlagParsing = true
	cmd.Run = nil
	cmd.RunE = func(*cobra.Command, []string) error { return blocked }
}

// blockBelowFloorFlags hides each of a command's below-floor local flags and
// wraps the command body with a check that rejects their use.
//
// The flag stays *parseable* on purpose. Removing it would make `--spill` an
// "unknown flag" — indistinguishable from a typo, and a worse answer than
// naming the contract that excludes it. Hiding keeps it out of help and
// completion while the guard keeps it unusable.
func blockBelowFloorFlags(cmd, root *cobra.Command, path string, p stability.Policy, floor stability.Level) {
	if cmd.DisableFlagParsing {
		return // flags are the command's own business; nothing to check
	}
	blocked := make(map[string]stability.Level)
	// The command's level is the same for every flag, and Effective walks the
	// ancestors: resolve it once, not once per flag.
	cmdLevel := stability.Effective(cmd)
	consider := func(f *pflag.Flag, own stability.Level) {
		lvl := session.Weakest(cmdLevel, own)
		if p.AllowsFlag(path, f.Name, lvl, own) {
			return
		}
		blocked[f.Name] = lvl
		f.Hidden = true
	}
	visitOwnFlags(cmd, func(f *pflag.Flag) {
		consider(f, stability.OfFlag(cmd, f.Name))
	})
	// Global flags are declared once on the root and usable on every command,
	// so the command being invoked is the only place a floor can refuse one.
	// Checking them on the declaring command instead would police nothing: the
	// guard below hangs off this command's RunE, and rootCmd's RunE never runs
	// for a subcommand.
	visitInheritedFlags(cmd, func(f *pflag.Flag) {
		consider(f, stability.OfFlagValue(f))
	})
	if len(blocked) == 0 {
		return
	}

	orig := cmd.RunE
	if orig == nil {
		if cmd.Run == nil {
			return
		}
		run := cmd.Run
		orig = func(c *cobra.Command, args []string) error { run(c, args); return nil }
		cmd.Run = nil
	}
	cmd.RunE = func(c *cobra.Command, args []string) error {
		// Sorted so a command with several below-floor flags always reports the
		// same one, making the error reproducible.
		for _, name := range sortedKeys(blocked) {
			if f := c.Flags().Lookup(name); f != nil && f.Changed {
				return &StabilityError{
					Command: path, Flag: name, Level: blocked[name], Floor: floor,
				}
			}
		}
		return orig(c, args)
	}
}

// visitInheritedFlags invokes fn for each persistent flag an ancestor declares
// and this command does not shadow — the global flags, from the perspective of
// the command a caller actually typed.
//
// Like visitOwnFlags it walks the ancestors by hand rather than calling cobra's
// InheritedFlags(), which would merge every parent's persistent flags
// permanently into this command's own flag set. These stages run on every
// invocation, so that merge would be a global side effect of rendering help.
func visitInheritedFlags(cmd *cobra.Command, fn func(*pflag.Flag)) {
	// Names a nearer ancestor already declared persistently. The command's own
	// flags are checked with Lookup rather than copied in here: this runs for
	// every command on every invocation, and the copy was most of its cost.
	var seen map[string]bool
	for parent := cmd.Parent(); parent != nil; parent = parent.Parent() {
		parent.PersistentFlags().VisitAll(func(f *pflag.Flag) {
			if seen[f.Name] || cmd.Flags().Lookup(f.Name) != nil {
				return // shadowed by this command, or by a nearer ancestor
			}
			if seen == nil {
				seen = map[string]bool{}
			}
			seen[f.Name] = true
			fn(f)
		})
	}
}

// sortedKeys returns a level map's keys in lexical order.
func sortedKeys(m map[string]stability.Level) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// --- Help badges -------------------------------------------------------------

// applyStabilityBadges prefixes a below-stable command's Short with its tier and
// appends the guarantee to its Long, so the absence of a promise is stated
// rather than left to be inferred from the tier's name. AIP-181 defines
// "experimental" as the *weakest* level of all, so a reader may otherwise take
// the middle tier to mean less than we intend.
//
// Badges never stack: precedence is deprecated > development > experimental.
func applyStabilityBadges(root *cobra.Command) {
	walkCommands(root, func(cmd *cobra.Command) {
		if cmd == root || cmd.Hidden {
			return
		}
		// Flags are badged even on a stable command: a flag may make a weaker
		// promise than the command that carries it, which is how a new idea
		// ships without inventing a new command.
		badgeFlags(cmd)

		badge, note := badgeFor(cmd)
		if badge == "" {
			return
		}
		cmd.Short = badge + " " + cmd.Short
		if note == "" {
			return
		}
		// A command with no Long has the badged Short as its only prose, so
		// the guarantee has to follow that rather than a blank line: Cobra
		// prints Long verbatim, and a leading "\n\n" would open the help text
		// with two empty lines.
		if base := strings.TrimRight(cmd.Long, "\n"); base == "" {
			cmd.Long = cmd.Short + "\n\n" + badge + " " + note
		} else {
			cmd.Long = base + "\n\n" + badge + " " + note
		}
	})
}

// badgeFor returns the winning badge and its one-line guarantee for a command.
func badgeFor(cmd *cobra.Command) (badge, note string) {
	if d, ok := stability.DeprecationOf(cmd); ok {
		return "[Deprecated]", d.Note() + "."
	}
	lvl := stability.Effective(cmd)
	return stability.Badge(lvl), stability.Guarantee(lvl)
}

// badgeFlags prefixes each below-stable flag's usage string with its tier. A
// flag may be weaker than its command, so the command's badge does not cover
// it: an experimental flag on a stable command is how a new idea ships without
// inventing a new command, and it must say so where it is read.
func badgeFlags(cmd *cobra.Command) {
	visitOwnFlags(cmd, func(f *pflag.Flag) {
		if f.Hidden {
			return
		}
		if badge := stability.Badge(stability.OfFlag(cmd, f.Name)); badge != "" {
			f.Usage = badge + " " + f.Usage
		}
	})
}

// visitOwnFlags invokes fn for each flag a command declares itself, skipping
// persistent flags inherited from an ancestor (which are badged and checked on
// the ancestor that declared them).
//
// It deliberately avoids cobra's LocalFlags()/InheritedFlags(), which call
// mergePersistentFlags and thereby fold every parent's persistent flags
// permanently into this command's own flag set. These stages walk the entire
// tree on every invocation, so that merge would be a global, irreversible side
// effect of merely rendering help — and the pristine-tree restore resets flags
// per command, so a merged-in --config would start being reset by the wrong
// command.
// The comparison is by identity, not by name: a command may redefine a name an
// ancestor already uses persistently, and cobra then binds the command's own
// flag (a local flag that reuses a global name binds to the command's own value,
// not the global one). Skipping such a flag by name would leave it unbadged here and
// unchecked in blockBelowFloorFlags, while visitInheritedFlags skips it too as
// shadowed — so an experimental flag would pass a stable floor untouched. Only
// the nearest ancestor that declares the name matters: that is the one cobra
// would have merged in.
func visitOwnFlags(cmd *cobra.Command, fn func(*pflag.Flag)) {
	inherited := func(f *pflag.Flag) bool {
		for parent := cmd.Parent(); parent != nil; parent = parent.Parent() {
			if pf := parent.PersistentFlags().Lookup(f.Name); pf != nil {
				return pf == f
			}
		}
		return false
	}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if inherited(f) {
			return
		}
		fn(f)
	})
}

// --- Signposting on the unknown-command path ---------------------------------

// developmentHint turns an unknown-command error into a DevelopmentError when
// the typed command is a disabled development feature *and* this caller has
// earned the explanation. It returns nil otherwise, leaving the ordinary
// suggestion enhancer to answer.
func developmentHint(errStr string, signpost bool) error {
	if !signpost {
		return nil
	}
	name := suggest.UnknownCommandName(errStr)
	if name == "" {
		return nil
	}
	feature, ok := stability.DefaultRegistry().FeatureForCommand(name)
	if ok {
		return &DevelopmentError{Command: name, Feature: feature}
	}
	// A development group nested under a verb, typed as a command of its own
	// (`dtctl feature-management`, `dtctl fm`): name it under its first verb.
	for _, dc := range developmentCommands {
		if dc.cmd.Name() == name || slices.Contains(dc.cmd.Aliases, name) {
			return &DevelopmentError{Command: strings.TrimSpace(commandPathRelative(dc.parent, rootCmd) + " " + dc.cmd.Name()), Feature: dc.feature}
		}
	}
	return nil
}

// developmentResourceError is a group's unknown-resource error for a name a
// disabled development command has (`dtctl get fm` without the opt-in). Like
// developmentHint, it explains itself only to a caller who earned it:
// classifyCommandLineError returns dev or err by the same signposting rule.
type developmentResourceError struct {
	err error
	dev *DevelopmentError
}

func (e *developmentResourceError) Error() string { return e.err.Error() }

func (e *developmentResourceError) Unwrap() error { return e.err }

// disabledDevelopmentChild returns the DevelopmentError for name when it
// names a development command declared under parent that this invocation did
// not attach, or nil. Parents compare by path, so a tree of its own matches
// the singleton's declarations.
func disabledDevelopmentChild(parent *cobra.Command, name string) *DevelopmentError {
	for _, dc := range developmentCommands {
		if dc.parent.CommandPath() != parent.CommandPath() || (dc.cmd.Name() != name && !slices.Contains(dc.cmd.Aliases, name)) {
			continue
		}
		if hasSubcommand(parent, dc.cmd) {
			return nil
		}
		return &DevelopmentError{Command: strings.TrimSpace(commandPathRelative(parent, parent.Root()) + " " + dc.cmd.Name()), Feature: dc.feature}
	}
	return nil
}
