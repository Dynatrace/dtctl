package cmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/output"
	"github.com/Dynatrace/dtctl/pkg/prompt"
	"github.com/Dynatrace/dtctl/pkg/resources/appengine"
	"github.com/Dynatrace/dtctl/pkg/safety"
	"github.com/Dynatrace/dtctl/pkg/stability"
)

// getAppsCmd retrieves App Engine apps
var getAppsCmd = newGetAppsCmd()

func newGetAppsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "apps [id]",
		Aliases: []string{"app"},
		Short:   "Get App Engine apps",
		Long: `Get installed App Engine apps.

Examples:
  # List all apps
  dtctl get apps

  # Get a specific app
  dtctl get app my.custom-app

  # Output as JSON
  dtctl get apps -o json
`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "limit"); err != nil {
				return err
			}
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := appengine.NewHandler(c)

			// Get specific app if ID provided
			if len(args) > 0 {
				app, err := handler.GetApp(args[0])
				if err != nil {
					return err
				}
				return printer.Print(app)
			}

			// List all apps
			list, err := handler.ListApps()
			if err != nil {
				return err
			}

			return printer.PrintList(list.Apps)
		},
	}
	stability.MarkStable(c)
	return c
}

// getSDKVersionsCmd retrieves SDK versions for the function executor
var getSDKVersionsCmd = newGetSDKVersionsCmd()

func newGetSDKVersionsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "sdk-versions",
		Aliases: []string{"sdk-version"},
		Short:   "Get available SDK versions for function execution",
		Long: `Get available SDK versions for the function executor.

Examples:
  # List all SDK versions
  dtctl get sdk-versions

  # Output as JSON
  dtctl get sdk-versions -o json
`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := appengine.NewFunctionHandler(c)

			versions, err := handler.GetSDKVersions()
			if err != nil {
				return err
			}

			return printer.Print(versions)
		},
	}
	stability.MarkStable(c)
	return c
}

// getRuntimeTypeDefinitionsCmd retrieves the TypeScript type definitions of an SDK package
var getRuntimeTypeDefinitionsCmd = newGetRuntimeTypeDefinitionsCmd()

// runtimeTypeDefinitionsSince is the release get runtime-type-definitions
// first ships in.
const runtimeTypeDefinitionsSince = "0.49.0"

func newGetRuntimeTypeDefinitionsCmd() *cobra.Command {
	var packageName string
	var majorVersion int
	c := &cobra.Command{
		Use:     "runtime-type-definitions",
		Aliases: []string{"runtime-type-definition"},
		Short:   "Get the TypeScript type definitions of an SDK package",
		Long: `Get the TypeScript type definitions (.d.ts) of a package available in the
function executor runtime, for a given major version. 'dtctl get sdk-versions'
lists the packages and versions.

The default output (also -o wide and --plain) is the declaration text itself,
ready to redirect to a .d.ts file. -o json|yaml|csv|toon, --fields, --jq and
agent mode return the full response: package name, resolved version, file
name, and the declaration in typeDefinitions.

Requires the app-engine:functions:run scope, which a readonly login does not
request: use a readwrite-mine (or higher) context, or a token with that scope.

Examples:
  # Print the .d.ts content
  dtctl get runtime-type-definitions --package-name @dynatrace-sdk/client-automation --major-version 8

  # Save it to a file
  dtctl get runtime-type-definitions --package-name @dynatrace-sdk/client-automation --major-version 8 > client-automation.d.ts
`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmdContext(cmd)
			name := strings.TrimSpace(packageName)
			if name == "" {
				return &invalidInputError{err: fmt.Errorf("--package-name must not be blank")}
			}
			if majorVersion < 0 {
				return &invalidInputError{err: fmt.Errorf("--major-version must be a non-negative integer, got %d", majorVersion)}
			}

			if useRuntimeTypeDefinitionsTextView(ctx) {
				_, c, err := setupClient(ctx)
				if err != nil {
					return err
				}
				defs, err := appengine.NewFunctionHandler(c).GetRuntimeTypeDefinitions(name, majorVersion)
				if err != nil {
					return err
				}
				text := defs.TypeDefinitions
				if !strings.HasSuffix(text, "\n") {
					text += "\n"
				}
				_, err = io.WriteString(currentStdoutOr(ctx, cmd.OutOrStdout()), text)
				return err
			}

			_, c, printer, err := setup(ctx)
			if err != nil {
				return err
			}
			defs, err := appengine.NewFunctionHandler(c).GetRuntimeTypeDefinitions(name, majorVersion)
			if err != nil {
				return err
			}
			enrichAgent(printer, "get", "runtime-type-definition")
			// One row through PrintList: the CSV printer renders a single
			// struct as an opaque value, not as columns.
			if outputFormat(ctx) == "csv" {
				return printer.PrintList([]appengine.RuntimeTypeDefinitions{*defs})
			}
			return printer.Print(defs)
		},
	}
	c.Flags().StringVar(&packageName, "package-name", "", "SDK package name, e.g. @dynatrace-sdk/client-automation (required)")
	c.Flags().IntVar(&majorVersion, "major-version", 0, "major version of the package, e.g. 8 (required)")
	markFlagRequiredNonEmpty(c, "package-name")
	_ = c.MarkFlagRequired("major-version")
	stability.Mark(c, stability.Experimental, runtimeTypeDefinitionsSince)
	return c
}

// useRuntimeTypeDefinitionsTextView reports whether get runtime-type-definitions
// prints the declaration text rather than the response object: the table and
// wide views, unless --fields asks for fields. Agent mode keeps the envelope.
// (--jq has already promoted the format to json.)
func useRuntimeTypeDefinitionsTextView(ctx context.Context) bool {
	if agentMode(ctx) || listShapeFields(ctx) != "" {
		return false
	}
	f := outputFormat(ctx)
	return f == "" || f == "table" || f == "wide"
}

// deleteAppCmd deletes an app
var deleteAppCmd = newDeleteAppCmd()

func newDeleteAppCmd() *cobra.Command {
	var forceDelete bool
	c := &cobra.Command{
		Use:     "app <app-id>",
		Aliases: []string{"apps"},
		Short:   "Uninstall an App Engine app",
		Long: `Uninstall an App Engine app by ID.

Examples:
  # Uninstall an app
  dtctl delete app my.custom-app

  # Uninstall without confirmation
  dtctl delete app my.custom-app -y
`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			appID := args[0]

			_, c, err := setupWithSafety(cmdContext(cmd), safety.OperationDelete)
			if err != nil {
				return err
			}

			handler := appengine.NewHandler(c)

			// Get app for confirmation
			app, err := handler.GetApp(appID)
			if err != nil {
				return err
			}

			if dryRun(cmdContext(cmd)) {
				return deleteDryRun(cmd, "app", app.Name, appID)
			}

			// Confirm deletion unless --force or --plain
			if !forceDelete && !plainMode(cmdContext(cmd)) {
				if !prompt.ConfirmDeletionWith(currentStdin(cmdContext(cmd)), currentStdout(cmdContext(cmd)), "app", app.Name, appID) {
					fmt.Fprintln(currentStdout(cmdContext(cmd)), "Deletion cancelled")
					return nil
				}
			}

			if err := handler.DeleteApp(appID); err != nil {
				return err
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "App %q uninstall initiated", appID)
			return nil
		},
	}
	c.Flags().BoolVarP(&forceDelete, "yes", "y", false, "Skip confirmation prompt")
	markPrompts(c, "yes", "dry-run")
	stability.MarkStable(c)
	return c
}

func init() {
	// Delete confirmation flags
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
