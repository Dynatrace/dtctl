package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/commands"
	"github.com/Dynatrace/dtctl/internal/stability"
)

// commandsCmd outputs a machine-readable listing of all dtctl commands.
var commandsCmd = newCommandsCmd()

func newCommandsCmd() *cobra.Command {
	var (
		briefMode          bool
		fullMode           bool
		requiredScopesMode bool
	)
	c := &cobra.Command{
		Use:   "commands [resource-or-verb]",
		Short: "List commands as a structured, machine-readable catalog for AI agents",
		Long: `Output a machine-readable catalog of dtctl's command tree.

By default this prints a minimal overview — just verbs, their resources, and
nested subcommands — in TOON, the most compact format. Most verb-noun commands
are self-explanatory, so this is usually all an AI agent needs to orient. Use
--brief for mutating status, access levels, flag types, and required scopes, or
--full for the complete catalog (descriptions, flag defaults, global flags,
time formats, and materialized per-resource scopes).

Examples:
  # Minimal overview (default: verbs, resources, subcommands as TOON)
  dtctl commands

  # Brief listing (adds mutating status, access, flag types, scopes)
  dtctl commands --brief

  # Full catalog (everything)
  dtctl commands --full

  # Commands for a specific resource
  dtctl commands workflows
  dtctl commands wf           # alias

  # Commands for a specific verb
  dtctl commands get

  # Minimal token scope set for a filtered command set
  dtctl commands wf --required-scopes
  dtctl commands --required-scopes        # union across all commands

  # JSON or YAML output (default format is TOON)
  dtctl commands -o json
  dtctl commands --full -o yaml

  # LLM-optimized markdown guide
  dtctl commands howto`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runCommandsListing(cmd, args, briefMode, fullMode, requiredScopesMode)
		},
	}
	c.Flags().BoolVar(&briefMode, "brief", false, "add mutating status, access levels, flag types, and required scopes to the overview")
	c.Flags().BoolVar(&fullMode, "full", false, "emit the complete catalog (descriptions, flag defaults, global flags, time formats, per-resource scopes)")
	c.Flags().BoolVar(&requiredScopesMode, "required-scopes", false, "print the minimal token scope union for the (optionally filtered) command set")
	c.MarkFlagsMutuallyExclusive("brief", "full")
	stability.MarkStable(c)
	markLocal(c)
	return c
}

// howtoCmd outputs an LLM-optimized markdown reference guide.
var howtoCmd = newHowtoCmd()

func newHowtoCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "howto",
		Short: "Output an LLM-optimized usage guide in markdown",
		Long: `Output a markdown document optimized for LLM context windows.

The guide includes common workflows, safety levels, time formats, output
formats, patterns, and antipatterns. It is designed to be injected into
an AI agent's system prompt or context.

Examples:
  dtctl commands howto
  dtctl commands howto | pbcopy    # Copy to clipboard on macOS`,
		Args: noArgs,
		RunE: runHowto,
	}
	stability.MarkStable(c)
	return c
}

func runCommandsListing(cmd *cobra.Command, args []string, briefMode, fullMode, requiredScopesMode bool) error {
	// The tree this invocation runs, with its profile, blocked-command and
	// stability masks applied — not the singleton, which a concurrent
	// invocation never masks and would list in full.
	listing := commands.Build(cmd.Root())

	format := commandsFormat(cmd)

	// --required-scopes: emit the minimal scope union for the requested set.
	if requiredScopesMode {
		if len(args) > 0 {
			// A verb filter unions that verb's scopes across its resources; a
			// resource filter narrows to just that resource's scopes.
			if _, isVerb := listing.Verbs[args[0]]; isVerb {
				filtered, ok := commands.FilterByResource(listing, args[0])
				if !ok {
					return fmt.Errorf("no commands found for %q", args[0])
				}
				return writeRequiredScopes(cmdContext(cmd), commands.RequiredScopesUnion(filtered), format)
			}
			if _, ok := commands.FilterByResource(listing, args[0]); !ok {
				return fmt.Errorf("no commands found for %q", args[0])
			}
			return writeRequiredScopes(cmdContext(cmd), commands.RequiredScopesForResource(listing, args[0]), format)
		}
		return writeRequiredScopes(cmdContext(cmd), commands.RequiredScopesUnion(listing), format)
	}

	// Apply resource/verb filter if a positional arg is provided
	if len(args) > 0 {
		filtered, ok := commands.FilterByResource(listing, args[0])
		if !ok {
			return fmt.Errorf("no commands found for %q", args[0])
		}
		listing = filtered
	}

	// Advertise the two active constraints (profile + safety level) on the base
	// listing before the tier transform, so an agent sees the reduced surface and
	// its permission envelope regardless of detail level.
	annotateListingContext(cmdContext(cmd), listing)

	// Select detail level (all transforms leave the original listing intact):
	//   default → minimal overview, --brief → brief, --full → full.
	switch {
	case fullMode:
		return writeCatalog(cmd, listing, format)
	case briefMode:
		return writeCatalog(cmd, commands.NewBrief(listing), format)
	default:
		return writeCatalog(cmd, commands.NewMinimal(listing), format)
	}
}

// writeCatalog prints a catalog variant in format, or in agent mode wraps it
// in the envelope. The catalog keeps its TOON default there: with no -o the
// result is a TOON string, as `-o toon` gives every other command.
func writeCatalog(cmd *cobra.Command, v any, format string) error {
	ctx := cmdContext(cmd)
	if agentMode(ctx) {
		printer := newPrinterCtx(ctx)
		ap := enrichAgent(printer, "commands", "")
		if !cmd.Flags().Changed("output") {
			ap.SetResultFormat("toon")
		}
		return printer.Print(v)
	}
	return commands.WriteValue(currentStdout(ctx), v, format)
}

// commandsFormat returns the output format for the commands catalog. It defaults
// to TOON — the most compact serialization — unless the user explicitly set -o.
func commandsFormat(cmd *cobra.Command) string {
	if cmd.Flags().Changed("output") {
		return outputFormat(cmdContext(cmd))
	}
	return "toon"
}

// annotateListingContext fills in the three active constraints: the command
// profile (which commands exist here), the effective safety level (what they
// may do), and the stability floor with its exceptions (what is promised about
// their shape). Best-effort: any config error leaves the fields empty, which
// renders as the full surface at default safety and the default floor.
//
// All three are surfaced together because a catalog that showed only one would
// let an agent misread the other two. A command missing from the tree means
// something different under a profile than under a floor, and the fix differs.
func annotateListingContext(ctx context.Context, l *commands.Listing) {
	cfg, err := loadConfig(ctx)
	if err != nil {
		return
	}
	if p, err := cfg.ResolveProfile(); err == nil && p != nil {
		l.Profile = p.Name
	}
	if _, err := cfg.CurrentContextObj(); err == nil {
		// Config-level, not Context-level: a local .dtctl.yaml has its declared
		// level clamped, and the catalog must advertise what is enforced.
		l.SafetyLevel = cfg.GetEffectiveSafetyLevel().String()
	}
	if floor, err := cfg.ResolveMinStability(); err == nil {
		l.MinStability = floor.String()
	}
	// Rendered from the parsed form rather than echoed from config, so the
	// catalog cannot advertise an exception that the floor stage rejected.
	if parsed, err := stability.ParseExceptions(cfg.StabilityExceptions()); err == nil {
		l.StabilityExceptions = stability.Policy{Exceptions: parsed}.ExceptionStrings()
	}
}

// writeRequiredScopes prints a scope union in the requested output format.
func writeRequiredScopes(ctx context.Context, scopes []string, format string) error {
	if scopes == nil {
		scopes = []string{}
	}
	if ok, err := printAgentResult(ctx, "commands", "", map[string][]string{"required_scopes": scopes}); ok {
		return err
	}
	switch format {
	case "json":
		enc := json.NewEncoder(currentStdout(ctx))
		enc.SetIndent("", "  ")
		return enc.Encode(map[string][]string{"required_scopes": scopes})
	case "yaml", "yml":
		enc := yaml.NewEncoder(currentStdout(ctx))
		enc.SetIndent(2)
		if err := enc.Encode(map[string][]string{"required_scopes": scopes}); err != nil {
			return err
		}
		return enc.Close()
	default:
		if len(scopes) > 0 {
			fmt.Fprintln(currentStdout(ctx), strings.Join(scopes, "\n"))
		}
		return nil
	}
}

func runHowto(cmd *cobra.Command, args []string) error {
	listing := commands.Build(cmd.Root())
	if agentMode(cmdContext(cmd)) {
		var b strings.Builder
		if err := commands.GenerateHowto(&b, listing); err != nil {
			return err
		}
		_, err := printAgentResult(cmdContext(cmd), "commands", "howto", map[string]string{"markdown": b.String()})
		return err
	}
	return commands.GenerateHowto(currentStdout(cmdContext(cmd)), listing)
}

func init() {
	commandsCmd.AddCommand(howtoCmd)
	rootCmd.AddCommand(commandsCmd)
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
