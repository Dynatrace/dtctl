package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/output"
	"github.com/Dynatrace/dtctl/internal/resources/gcpconnection"
	"github.com/Dynatrace/dtctl/internal/resources/gcpmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/safety"
	"github.com/Dynatrace/dtctl/internal/stability"
)

var deleteGCPConnectionCmd = newDeleteGCPConnectionCmd()

func newDeleteGCPConnectionCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "connection [ID|NAME]",
		Short:   "Delete a GCP connection",
		Aliases: []string{"connections"},
		Args:    exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			identifier := args[0]

			_, client, err := setupWithSafety(cmdContext(cmd), safety.OperationDelete)
			if err != nil {
				return err
			}

			handler := gcpconnection.NewHandler(client)

			objectID := identifier
			item, err := handler.FindByName(identifier)
			if err == nil {
				objectID = item.ObjectID
				output.FprintInfo(currentStderr(cmdContext(cmd)), "Resolved name %q to ID %s", identifier, objectID)
			}

			if dryRun(cmdContext(cmd)) {
				return deleteDryRun(cmd, "GCP connection", identifier, objectID)
			}

			if err := handler.Delete(objectID); err != nil {
				return fmt.Errorf("failed to delete GCP connection %q: %w", objectID, err)
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "GCP connection %s deleted", objectID)
			return nil
		},
	}
	stability.MarkStable(c)
	return c
}

var deleteGCPMonitoringConfigCmd = newDeleteGCPMonitoringConfigCmd()

func newDeleteGCPMonitoringConfigCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "monitoring [ID|NAME]",
		Short:   "Delete a GCP monitoring config",
		Aliases: []string{"monitoring-config", "monitoring-configs"},
		Args:    exactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			identifier := args[0]

			_, client, err := setupWithSafety(cmdContext(cmd), safety.OperationDelete)
			if err != nil {
				return err
			}

			handler := gcpmonitoringconfig.NewHandler(client)

			objectID, authErr, err := resolveGCPMonitoringConfigForDelete(identifier, dryRun(cmdContext(cmd)), handler)
			if err != nil {
				return err
			}
			if authErr != nil {
				// Write-only token: the config cannot be read before deleting.
				// Try the supplied identifier as an object ID directly; a name
				// lookup needs the same missing read permission. If DELETE fails,
				// return the original authorization error: the ID was not confirmed.
				if delErr := handler.Delete(objectID); delErr != nil {
					return authErr
				}
				output.FprintSuccess(currentStderr(cmdContext(cmd)), "GCP monitoring config %s deleted", objectID)
				return nil
			}
			if objectID != identifier {
				output.FprintInfo(currentStderr(cmdContext(cmd)), "Resolved name %q to ID %s", identifier, objectID)
			}

			if dryRun(cmdContext(cmd)) {
				return deleteDryRun(cmd, "GCP monitoring config", identifier, objectID)
			}

			if err := handler.Delete(objectID); err != nil {
				return fmt.Errorf("failed to delete GCP monitoring config %q: %w", objectID, err)
			}

			output.FprintSuccess(currentStderr(cmdContext(cmd)), "GCP monitoring config %s deleted", objectID)
			return nil
		},
	}
	stability.MarkStable(c)
	return c
}

func init() {
	deleteGCPProviderCmd.AddCommand(deleteGCPConnectionCmd)
	deleteGCPProviderCmd.AddCommand(deleteGCPMonitoringConfigCmd)
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
