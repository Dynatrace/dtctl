package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Dynatrace/dtctl/internal/config"
	"github.com/Dynatrace/dtctl/internal/suggest"
)

// ProfileError is returned when a command that is masked by the active profile
// is invoked. Because the command is hidden but still parseable by Cobra, the
// guard produces a specific, signposted error rather than a generic "unknown
// command". It is a surface (topic) error, distinct from a safety (permission)
// error — see docs/dev/COMMAND_PROFILES_DESIGN.md.
type ProfileError struct {
	// Command is the space-joined command path relative to root (e.g. "auth login").
	Command string
	// Profile is the name of the active profile that masks the command.
	Profile string
	// Pinned is set for a profile the session defines, which the caller
	// cannot change, so the error does not suggest unsetting DTCTL_PROFILE.
	Pinned bool
}

// Headline is the one-line statement of the block, shared by the human-readable
// Error() string and the structured agent-mode ErrorDetail (errorToDetail) so
// the two never drift.
func (e *ProfileError) Headline() string {
	return fmt.Sprintf("command %q is not available in profile %q", e.Command, e.Profile)
}

// Suggestions are the remediation hints, shared with the agent-mode ErrorDetail.
func (e *ProfileError) Suggestions() []string {
	if e.Pinned {
		return []string{"run 'dtctl commands' to see the available command set"}
	}
	return []string{
		"run 'dtctl commands' to see the available command set",
		"unset " + config.ProfileEnvVar + " to use the full CLI",
	}
}

func (e *ProfileError) Error() string {
	if e.Pinned {
		return e.Headline() + "\n\n" +
			"  This profile exposes a reduced command set. Run 'dtctl commands' to see\n" +
			"  what is available."
	}
	return e.Headline() + "\n\n" +
		"  This profile exposes a reduced command set. Run 'dtctl commands' to see\n" +
		"  what is available, or unset " + config.ProfileEnvVar + " to use the full CLI."
}

// applyProfile masks every command outside the profile's allowlist. Masking
// means (1) setting Hidden — which removes the command from --help, the
// `dtctl commands` catalog, and shell completion in one shot, since all three
// already honor Hidden — and (2) wrapping any runnable command with a guard that
// returns a ProfileError, satisfying hard enforcement (a hidden command is still
// runnable by name in Cobra).
//
// A parent that is visible only to reach a listed command cannot run on its
// own (see guardAncestorBody): listing "apply extension-config" must not
// allow "apply -f <file>".
//
// A nil profile is the full command tree (no-op), preserving today's behavior.
// pinned marks a profile the caller cannot change (see ProfileError.Pinned).
// The filter runs once, after the whole command tree is registered and before
// Cobra dispatches — see executeArgs() in root.go.
func applyProfile(root *cobra.Command, p *config.Profile, pinned bool) {
	if p == nil {
		return
	}
	walkCommands(root, func(cmd *cobra.Command) {
		if cmd == root {
			return // never mask the root command itself
		}
		path := commandPathRelative(cmd, root)
		if p.AllowsOnlyAsAncestor(path) {
			guardAncestorBody(cmd, path, p.Name, pinned)
			return
		}
		if p.Allows(path) {
			return
		}
		hideMaskedCommand(cmd)
		if cmd.RunE != nil || cmd.Run != nil {
			// Cobra validates Args and parses flags *before* invoking RunE, so a
			// masked command with an arg validator (e.g. ExactArgs) or an unknown
			// flag would otherwise surface a generic "accepts 1 arg(s)" / "unknown
			// flag" error instead of the signposted profile block — leaking the
			// command's existence and arg/flag shape. Neutralize both checks so the
			// guard always wins and the block is the only observable outcome.
			cmd.Args = cobra.ArbitraryArgs
			cmd.DisableFlagParsing = true
			cmd.RunE = blockedRunE(path, p.Name, pinned)
			cmd.Run = nil
		}
	})
}

// guardAncestorBody blocks a parent's own command but keeps the parent
// visible, so its subcommands stay reachable. A group that only refuses a
// missing subcommand has nothing to block and is left alone.
//
// Like a masked command, the parent skips arg and flag checks, so the block
// always wins: a bare `apply` is blocked, not asked for -f. Cobra then no
// longer handles --help, so the guard does. The parent's own flags, argument
// completion and usage are hidden, because nothing can use them.
//
// The guard also answers a misspelled subcommand the profile allows:
// `apply extension-confg` gets "did you mean extension-config", not the block.
func guardAncestorBody(cmd *cobra.Command, path, profileName string, pinned bool) {
	if (cmd.RunE == nil && cmd.Run == nil) || isRefusal(cmd) {
		return
	}
	hideCommandBody(cmd)
	cmd.Use = cmd.Name() // drop arguments like "-f <file>" from help and the catalog
	cmd.Args = cobra.ArbitraryArgs
	cmd.DisableFlagParsing = true
	blocked := blockedRunE(path, profileName, pinned)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		if helpRequested(args) {
			return pflag.ErrHelp // cobra prints the help
		}
		if err := misspelledSubcommand(c, args); err != nil {
			return err
		}
		return blocked(c, args)
	}
	cmd.Run = nil
}

// misspelledSubcommand returns an unknown-subcommand error when the first word
// in args is a typo of a subcommand of c that the profile allows, or nil.
//
// The match is stricter than suggest.FindClosest, because the word may be the
// parent's own argument: a context name for `ctx`, a message for
// `exec copilot`. A loose match would answer `ctx prod` with `ctx rm prod`.
// So a word matches only if its edit distance is at most a third of the
// subcommand's length. Masked subcommands are never suggested.
//
// The message says "unknown subcommand", not "unknown command", on purpose.
// classifyCommandLineError rewrites any "unknown command" error against the
// root's verbs, and that rewrite would drop this suggestion.
func misspelledSubcommand(c *cobra.Command, args []string) error {
	i := firstWord(c, args)
	if i < 0 {
		return nil
	}
	var names []string
	for _, sub := range c.Commands() {
		if sub.IsAvailableCommand() {
			names = append(names, sub.Name())
			names = append(names, sub.Aliases...)
		}
	}
	for _, s := range suggest.FindClosestN(args[i], names, len(names)) {
		if 3*s.Distance > len(s.Value) {
			continue
		}
		corrected := append([]string{c.CommandPath()}, quoteCommandArgs(args[:i])...)
		corrected = append(corrected, s.Value)
		corrected = append(corrected, quoteCommandArgs(args[i+1:])...)
		return &suggest.CommandError{
			Command:    args[i],
			Message:    fmt.Sprintf("unknown subcommand %q for %q", args[i], c.CommandPath()),
			Suggestion: &s,
			Runnable:   []string{strings.Join(corrected, " ")},
		}
	}
	return nil
}

// firstWord returns the index of the first argument that is neither a flag
// nor a flag's value, or -1. That is the word cobra looks up as a subcommand.
// With flag parsing disabled, args still holds every flag, including root
// flags given before the command (`--context dev apply ...`).
//
// It follows cobra's own lookup (stripFlags): a flag without "=" that is
// unknown or needs a value takes the next argument, and "--" ends the search.
func firstWord(c *cobra.Command, args []string) int {
	inherited := c.InheritedFlags()
	takesValue := func(f *pflag.Flag) bool { return f == nil || f.NoOptDefVal == "" }
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--":
			return -1
		case strings.HasPrefix(arg, "--"):
			name := arg[2:]
			if strings.Contains(name, "=") {
				continue
			}
			f := c.Flags().Lookup(name)
			if f == nil {
				f = inherited.Lookup(name)
			}
			if takesValue(f) {
				i++
			}
		case len(arg) == 2 && arg[0] == '-':
			f := c.Flags().ShorthandLookup(arg[1:])
			if f == nil {
				f = inherited.ShorthandLookup(arg[1:])
			}
			if takesValue(f) {
				i++
			}
		case strings.HasPrefix(arg, "-"):
			// -fvalue, -abc or a lone "-": no separate value.
		default:
			return i
		}
	}
	return -1
}

// helpRequested reports whether args ask for help (-h or --help) before "--".
func helpRequested(args []string) bool {
	for _, arg := range args {
		switch arg {
		case "--":
			return false
		case "-h", "--help":
			return true
		}
	}
	return false
}

// blockedRunE returns a RunE that reports the command as unavailable under the
// active profile. Masking wraps RunE (rather than removing the command) so we
// can return a specific "not available in profile X" message instead of a
// generic "unknown command". applyProfile disables arg validation and flag
// parsing on the masked command so this guard is the only observable outcome.
func blockedRunE(path, profileName string, pinned bool) func(*cobra.Command, []string) error {
	return func(*cobra.Command, []string) error {
		return &ProfileError{Command: path, Profile: profileName, Pinned: pinned}
	}
}

// completeProfileNames provides shell completion for a --profile flag value:
// the built-in presets plus any user-defined profiles, always including "full".
func completeProfileNames(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	names := append([]string{config.ProfileFull}, config.BuiltinProfileNames()...)
	if cfg, err := config.Load(); err == nil {
		for name := range cfg.Profiles {
			names = append(names, name)
		}
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}

// walkCommands invokes fn for cmd and every command in its subtree.
func walkCommands(cmd *cobra.Command, fn func(*cobra.Command)) {
	fn(cmd)
	for _, sub := range cmd.Commands() {
		walkCommands(sub, fn)
	}
}

// commandPathRelative returns a command's path relative to root, space-joined
// (e.g. "get workflows"). This matches the vocabulary the profile allowlist and
// the commands catalog use.
func commandPathRelative(cmd, root *cobra.Command) string {
	return strings.TrimSpace(strings.TrimPrefix(cmd.CommandPath(), root.Name()))
}

// extractFlagValue scans raw args for a value-taking flag written as either
// "--name value" or "--name=value" and returns its value. Cobra has not parsed
// flags yet when the profile is resolved (the filter must shape the tree before
// dispatch), so the --config and --context overrides that influence profile
// selection are read directly from the args here. Returns "" when absent.
//
// Scanning stops at a bare "--" (end-of-flags terminator): a value appearing
// after it is a positional, not a flag. This is a deliberately small parser —
// it does not understand which flags take values, so a "--context" that is
// itself the value of some other flag before "--" could in theory be misread.
// That is acceptable for the two global string flags (--config, --context) it
// serves; Cobra's real parse (which runs later) remains authoritative.
func extractFlagValue(args []string, name string) string {
	long := "--" + name
	eq := long + "="
	for i := range args {
		arg := args[i]
		if arg == "--" {
			return "" // end of flags; anything after is positional
		}
		if v, ok := strings.CutPrefix(arg, eq); ok {
			return v
		}
		if arg == long && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

// extractContextOverride returns the value of a --context flag in raw args.
func extractContextOverride(args []string) string {
	return extractFlagValue(args, "context")
}

// resolveActiveProfile loads config and resolves the active profile for the
// given (pre-parse) args, honoring --config (which config file to read) and
// --context (which context's binding to use) overrides. It returns (nil, nil)
// for the full command tree, and a non-nil error only when a referenced profile
// name does not exist.
func resolveActiveProfile(ctx context.Context, args []string) (*config.Profile, error) {
	// No usable config → full command tree. The real command will surface any
	// config error later with proper context. Session-backed invocations
	// resolve against the synthetic config, where DTCTL_PROFILE
	// (RunOptions.Env) selects a preset or Session.Profile is pinned. See
	// configForArgs in stability.go, which the stability floor shares.
	cfg := configForArgs(ctx, args)
	if cfg == nil {
		return nil, nil
	}
	return cfg.ResolveProfile()
}
