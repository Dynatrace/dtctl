package cmd

import (
	"encoding/json"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/awsmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

var disableAWSProviderCmd = newDisableAWSProviderCmd()

func newDisableAWSProviderCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "aws",
		Short: "Disable AWS resources",
		RunE:  requireSubcommand,
	}
	stability.MarkStable(c)
	return c
}

var disableAWSMonitoringCmd = newDisableAWSMonitoringCmd()

func newDisableAWSMonitoringCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "monitoring <id-or-name>",
		Aliases: []string{"monitoring-config"},
		Short:   "Disable AWS monitoring configuration",
		Long: `Disable an AWS monitoring configuration by setting it and all its credentials
to disabled in a single step.

The monitoring configuration and linked connection are preserved — only the
enabled flag is toggled off.

Examples:
  dtctl disable aws monitoring "my-aws-monitoring"
  dtctl disable aws monitoring <id>`,
		Args: exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRun(cmdContext(cmd)) {
				name := args[0]
				return newDryRunReport(cmd).OnStderr().
					Linef("Dry run: would resolve AWS monitoring config %q", name).
					Detail("monitoring_config", "%s", name).
					Linef("Dry run: would disable monitoring config and all credentials").
					Print()
			}

			_, c, err := setupWithSafety(cmdContext(cmd), safety.OperationUpdate)
			if err != nil {
				return err
			}

			monitoringHandler := awsmonitoringconfig.NewHandler(c)

			var existing *awsmonitoringconfig.AWSMonitoringConfig
			identifier := args[0]
			existing, err = monitoringHandler.FindByName(identifier)
			if err != nil {
				existing, err = monitoringHandler.Get(identifier)
				if err != nil {
					return fmt.Errorf("AWS monitoring config %q not found by name or ID", identifier)
				}
			}

			configName := existing.Value.Description
			if configName == "" {
				configName = existing.ObjectID
			}

			output.FprintInfo(currentStderr(cmdContext(cmd)), "Disabling AWS monitoring config %q...", configName)
			value := existing.Value
			value.Enabled = false
			for i := range value.Aws.Credentials {
				value.Aws.Credentials[i].Enabled = false
			}

			payload := awsmonitoringconfig.AWSMonitoringConfig{Scope: existing.Scope, Value: value}
			body, err := json.Marshal(payload)
			if err != nil {
				return fmt.Errorf("failed to prepare request payload: %w", err)
			}

			updated, err := monitoringHandler.Update(existing.ObjectID, body)
			if err != nil {
				return err
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "AWS monitoring config %q disabled (%s)", configName, updated.ObjectID)
			return nil
		},
	}
	stability.MarkStable(c)
	return c
}

func init() {
	disableAWSProviderCmd.AddCommand(disableAWSMonitoringCmd)
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
