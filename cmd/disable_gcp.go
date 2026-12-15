package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/gcpmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

var disableGCPProviderCmd = newDisableGCPProviderCmd()

func newDisableGCPProviderCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "gcp",
		Short: "Disable GCP resources (Preview)",
		RunE:  requireSubcommand,
	}
	stability.MarkStable(c)
	attachPreviewNotice(c, "GCP")
	return c
}

var disableGCPMonitoringCmd = newDisableGCPMonitoringCmd()

func newDisableGCPMonitoringCmd() *cobra.Command {
	var disableGCPMonitoringName string
	c := &cobra.Command{
		Use:     "monitoring [id-or-name]",
		Aliases: []string{"monitoring-config"},
		Short:   "Disable GCP monitoring configuration",
		Long: `Disable a GCP monitoring configuration by setting it and all its credentials
to disabled in a single step.

The monitoring configuration and linked connection are preserved — only the
enabled flag is toggled off.

Examples:
  dtctl disable gcp monitoring "my-gcp-monitoring"
  dtctl disable gcp monitoring <id>`,
		Args: maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectArgWithFlags(cmd, args, "name"); err != nil {
				return err
			}
			if len(args) == 0 && disableGCPMonitoringName == "" {
				return fmt.Errorf("provide the monitoring config ID or name as an argument")
			}

			if dryRun(cmdContext(cmd)) {
				name := disableGCPMonitoringName
				if len(args) > 0 {
					name = args[0]
				}
				return newDryRunReport(cmd).OnStderr().
					Linef("Dry run: would resolve GCP monitoring config %q", name).
					Detail("monitoring_config", "%s", name).
					Linef("Dry run: would disable monitoring config and all credentials").
					Print()
			}

			_, c, err := setupWithSafety(cmdContext(cmd), safety.OperationUpdate)
			if err != nil {
				return err
			}

			monitoringHandler := gcpmonitoringconfig.NewHandler(c)

			var existing *gcpmonitoringconfig.GCPMonitoringConfig
			if len(args) > 0 {
				identifier := args[0]
				existing, err = monitoringHandler.FindByName(identifier)
				if err != nil {
					existing, err = monitoringHandler.Get(identifier)
					if err != nil {
						return fmt.Errorf("GCP monitoring config %q not found by name or ID", identifier)
					}
				}
			} else {
				existing, err = monitoringHandler.FindByName(disableGCPMonitoringName)
				if err != nil {
					return err
				}
			}

			configName := existing.Value.Description
			if configName == "" {
				configName = existing.ObjectID
			}

			output.FprintInfo(currentStderr(cmdContext(cmd)), "Disabling GCP monitoring config %q...", configName)
			value := existing.Value
			value.Enabled = false
			for i := range value.GoogleCloud.Credentials {
				value.GoogleCloud.Credentials[i].Enabled = false
			}

			payload := gcpmonitoringconfig.GCPMonitoringConfig{Scope: existing.Scope, Value: value}
			body, err := json.Marshal(payload)
			if err != nil {
				return fmt.Errorf("failed to prepare request payload: %w", err)
			}

			updated, err := monitoringHandler.Update(existing.ObjectID, body)
			if err != nil {
				return err
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "GCP monitoring config %q disabled (%s)", configName, updated.ObjectID)
			return nil
		},
	}
	c.Flags().StringVar(&disableGCPMonitoringName, "name", "", "Monitoring config name/description (deprecated: pass it as the argument)")
	stability.DeprecateFlag(c, "name", monitoringNameSelectorDeprecation)
	stability.MarkStable(c)
	return c
}

func init() {
	disableGCPProviderCmd.AddCommand(disableGCPMonitoringCmd)
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
