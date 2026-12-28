package cmd

import (
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/featuremanagement"
)

func newGetFMFeaturesCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "features [feature-key]",
		Aliases: []string{"feature"},
		Short:   "Get features of a Feature Management project",
		Long: `Get the features of a Feature Management project.

A feature is a releasable unit of work: its variants, its flags, and its
lifecycle status. A flag is a typed value with one value per variant; it is
what SDKs evaluate. A feature is identified by its key; a name is accepted too
when no feature has it as a key.

The project comes from --project, or from the context's default project
(dtctl config set-context <context> --fm-project <project>).

Examples:
  # List the features of a project
  dtctl get fm features --project checkout

  # Get one feature
  dtctl get fm feature new-checkout

  # Wide output (adds description, owner, last modified, version)
  dtctl get fm features -o wide

  # Variants and flags in full
  dtctl get fm feature new-checkout -o yaml
`,
		Args: fmArgs(cobra.MaximumNArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			project, err := resolveFMProject(cmd, cfg)
			if err != nil {
				return err
			}
			h := featuremanagement.NewHandler(c)

			if len(args) > 0 {
				f, err := h.GetFeature(project, args[0])
				if err != nil {
					return err
				}
				return printer.Print(f)
			}

			features, err := h.ListFeatures(project)
			if err != nil {
				return err
			}
			return printer.PrintList(features)
		},
	}
}

func newDescribeFMFeatureCmd() *cobra.Command {
	return &cobra.Command{
		Use:     "feature <feature-key>",
		Aliases: []string{"features"},
		Short:   "Show details of a Feature Management feature",
		Long: `Show detailed information about a feature of a Feature Management project:
its variants, each flag's value per variant, and whether targeting is on in
each release stage. For a stage's rules, use
'dtctl describe fm feature-targeting <feature> --stage <stage>'.

The argument is the feature's key; a name is accepted too when no feature has
it as a key. The project comes from --project, or from the context's default
project.

Examples:
  # Describe a feature
  dtctl describe fm feature new-checkout --project checkout

  # Output as JSON or YAML
  dtctl describe fm feature new-checkout -o json
  dtctl describe fm feature new-checkout -o yaml
`,
		Args: fmArgs(cobra.ExactArgs(1)),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			project, err := resolveFMProject(cmd, cfg)
			if err != nil {
				return err
			}

			h := featuremanagement.NewHandler(c)
			f, err := h.GetFeature(project, args[0])
			if err != nil {
				return err
			}

			if ctx := cmdContext(cmd); useActionDescribeTextView(ctx) {
				out := currentStdout(ctx)
				users := newFMUserNames(c)
				users.modificationInfo(&f.ModificationInfo)
				f.Owner, f.Maintainers = users.name(f.Owner), users.names(f.Maintainers)
				printFMFeatureDescribe(out, f)
				// The per-stage summary needs the targeting read scope, which
				// the feature itself does not; without it the feature still
				// describes, and stderr says what is missing.
				if stages, err := h.ListFeatureTargeting(project, f.Key); err != nil {
					output.FprintWarning(currentStderr(ctx), "release stage targeting not shown: %v", err)
				} else {
					printFMFeatureStages(out, f.Key, stages, newFMVariantColors(f.Variants))
				}
				return nil
			}

			enrichAgent(printer, "describe", featuremanagement.KindFeature)
			return printer.Print(f)
		},
	}
}

// printFMFeatureDescribe renders the vertical describe view of a feature:
// its fields, then its variants, then each flag's value per variant.
func printFMFeatureDescribe(w io.Writer, f *featuremanagement.Feature) {
	const kw = 15
	output.FprintDescribeKV(w, "Key:", kw, "%s", f.Key)
	output.FprintDescribeKV(w, "Name:", kw, "%s", f.Name)
	output.FprintDescribeKV(w, "Project:", kw, "%s", f.ProjectKey)
	if f.Description != "" {
		output.FprintDescribeKV(w, "Description:", kw, "%s", f.Description)
	}
	output.FprintDescribeKV(w, "Type:", kw, "%s", f.Type)
	output.FprintDescribeKV(w, "Status:", kw, "%s", f.Status)
	if f.Owner != "" {
		output.FprintDescribeKV(w, "Owner:", kw, "%s", f.Owner)
	}
	if len(f.Maintainers) > 0 {
		output.FprintDescribeKV(w, "Maintainers:", kw, "%s", strings.Join(f.Maintainers, ", "))
	}
	output.FprintDescribeKV(w, "Version:", kw, "%d", f.Version)
	printFMModificationInfo(w, kw, f.ModificationInfo)
	if f.ResourceContext != nil && len(f.ResourceContext.Operations) > 0 {
		output.FprintDescribeKV(w, "Operations:", kw, "%s", strings.Join(f.ResourceContext.Operations, ", "))
	}

	variantWidth := 0
	for _, v := range f.Variants {
		variantWidth = max(variantWidth, len(v.Key))
	}
	colors := newFMVariantColors(f.Variants)

	fmt.Fprintln(w)
	output.FprintDescribeSection(w, "Variants:")
	if len(f.Variants) == 0 {
		fmt.Fprintln(w, "  (none)")
	}
	for _, v := range f.Variants {
		// A variant created from flags is named after its key; print the name
		// only when it adds something, as for flags below.
		if v.Name == "" || v.Name == v.Key {
			fmt.Fprintf(w, "  %s%s\n", colors.swatch(v.Key), colors.paint(v.Key, 0))
			continue
		}
		fmt.Fprintf(w, "  %s%s  %s\n", colors.swatch(v.Key), colors.paint(v.Key, variantWidth), output.SanitizeTerminal(v.Name))
	}

	fmt.Fprintln(w)
	output.FprintDescribeSection(w, "Flags:")
	if len(f.Flags) == 0 {
		fmt.Fprintln(w, "  (none)")
	}
	for i, fl := range f.Flags {
		if i > 0 {
			fmt.Fprintln(w)
		}
		// One header line: key, the name when it adds something, type, and
		// the description, so nothing under it reads like a variant value.
		header := fl.Key
		if fl.Name != "" && fl.Name != fl.Key {
			header += fmt.Sprintf(" %q", fl.Name)
		}
		header += fmt.Sprintf(" (%s)", fl.Type)
		if fl.Description != "" {
			header += ": " + fl.Description
		}
		fmt.Fprintf(w, "  %s\n", output.SanitizeTerminal(header))
		if t, ok := fl.Schema["type"].(string); ok {
			fmt.Fprintf(w, "    Schema: %s\n", output.SanitizeTerminal(t))
		}
		for _, key := range flagVariantOrder(f.Variants, fl) {
			fmt.Fprintf(w, "    %s%s%s  %s\n", colors.swatch(key), colors.paint(key, 0), ":"+strings.Repeat(" ", max(0, variantWidth-len(key))), output.SanitizeTerminal(flagValue(fl.Variants[key])))
		}
	}
}

// fmVariantColor is one entry of the variant palette: a Dynatrace chart color
// for terminals that render 24-bit color, and the nearest of the 16 ANSI
// colors for the rest.
type fmVariantColor struct {
	r, g, b  uint8
	fallback string
}

func (c fmVariantColor) code() string {
	if output.TrueColorEnabled() {
		return output.RGB(c.r, c.g, c.b)
	}
	return c.fallback
}

// fmVariantPalette colors variants by display order exactly as the Feature
// Management app does: the Strato categorical chart colors
// (Colors.Charts.Categorical.Color01-12) in order, the first variant Color01,
// starting again at Color01 after the twelfth. Terminals are mostly dark, so
// these are the dark-theme values.
var fmVariantPalette = []fmVariantColor{
	{0x00, 0x72, 0xf5, output.BrightBlue},    // Color01 blue
	{0xe0, 0xe2, 0xe3, output.BrightWhite},   // Color02 near-white
	{0x00, 0xa4, 0x6b, output.Green},         // Color03 green
	{0xff, 0x41, 0xaf, output.BrightMagenta}, // Color04 magenta
	{0x86, 0x8b, 0x8f, output.BrightBlack},   // Color05 grey
	{0xc4, 0xad, 0x00, output.Yellow},        // Color06 ochre
	{0x00, 0xaf, 0xbe, output.Cyan},          // Color07 teal
	{0x9f, 0x81, 0xff, output.Magenta},       // Color08 violet
	{0x4b, 0xb7, 0x00, output.BrightGreen},   // Color09 lime green
	{0xaa, 0x67, 0x3f, output.Red},           // Color10 brown
	{0x95, 0xc0, 0xff, output.BrightCyan},    // Color11 light blue
	{0xff, 0x02, 0x44, output.BrightRed},     // Color12 red
}

// fmVariantColors gives each of a feature's variants its own color, so one
// variant reads the same in the variant list, a flag's values and what a
// stage serves.
type fmVariantColors map[string]fmVariantColor

func newFMVariantColors(variants []featuremanagement.Variant) fmVariantColors {
	ordered := slices.Clone(variants)
	slices.SortStableFunc(ordered, func(a, b featuremanagement.Variant) int {
		return cmp.Compare(fmDisplayOrder(a), fmDisplayOrder(b))
	})
	colors := make(fmVariantColors, len(ordered))
	for i, v := range ordered {
		colors[v.Key] = fmVariantPalette[i%len(fmVariantPalette)]
	}
	return colors
}

func fmDisplayOrder(v featuremanagement.Variant) int {
	if v.DisplayOrder == nil {
		return 0
	}
	return *v.DisplayOrder
}

// paint pads key to width and colors it. Padding comes first so the escape
// codes don't count toward the column; a key with no color stays plain.
func (c fmVariantColors) paint(key string, width int) string {
	s := fmt.Sprintf("%-*s", width, output.SanitizeTerminal(key))
	if color, ok := c[key]; ok {
		return output.Colorize(color.code(), s)
	}
	return s
}

// swatch is a dot in the variant's color and a space, like the app's color
// chip, so every variant shows its color even where the color itself reads
// as plain text (Color02 near-white, Color05 grey). Without colors (color
// off, or a variant the feature does not declare) it is "", so plain output
// is unchanged.
func (c fmVariantColors) swatch(key string) string {
	color, ok := c[key]
	if !ok || !output.ColorEnabled() {
		return ""
	}
	return output.Colorize(color.code(), "●") + " "
}

// flagVariantOrder lists a flag's variant keys in the feature's variant
// order, then any the feature does not declare, sorted.
func flagVariantOrder(variants []featuremanagement.Variant, fl featuremanagement.FeatureFlag) []string {
	seen := make(map[string]bool, len(variants))
	var keys []string
	for _, v := range variants {
		if _, ok := fl.Variants[v.Key]; ok {
			keys = append(keys, v.Key)
			seen[v.Key] = true
		}
	}
	var rest []string
	for k := range fl.Variants {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sort.Strings(rest)
	return append(keys, rest...)
}

// flagValue renders a flag value as JSON, so a string reads quoted and a
// number or boolean does not, which keeps "true" and true apart.
func flagValue(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}
