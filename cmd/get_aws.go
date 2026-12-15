package cmd

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/internal/resources/awsconnection"
	"github.com/Dynatrace/dtctl/internal/resources/awsmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/stability"
)

type awsConnectionTableRow struct {
	Name     string `table:"NAME"`
	Type     string `table:"TYPE"`
	RoleArn  string `table:"ROLE_ARN"`
	ObjectID string `table:"ID"`
}

func useAWSConnectionTableView(ctx context.Context) bool {
	return outputFormat(ctx) == "" || outputFormat(ctx) == "table" || outputFormat(ctx) == "wide"
}

func toAWSConnectionTableRow(item *awsconnection.AWSConnection) awsConnectionTableRow {
	return awsConnectionTableRow{
		Name:     item.Name,
		Type:     item.Type,
		RoleArn:  item.RoleArn,
		ObjectID: item.ObjectID,
	}
}

func toAWSConnectionTableRows(items []awsconnection.AWSConnection) []awsConnectionTableRow {
	rows := make([]awsConnectionTableRow, 0, len(items))
	for i := range items {
		rows = append(rows, toAWSConnectionTableRow(&items[i]))
	}
	return rows
}

var getAWSConnectionCmd = newGetAWSConnectionCmd()

func newGetAWSConnectionCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "connections [id]",
		Aliases: []string{"connection"},
		Short:   "Get AWS connections",
		Long:    `Get one or more AWS connections (authentication credentials).`,
		Args:    maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "limit"); err != nil {
				return err
			}
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}

			handler := awsconnection.NewHandler(c)

			if len(args) > 0 {
				identifier := args[0]
				item, err := handler.FindByName(identifier)
				if err == nil {
					if useAWSConnectionTableView(cmdContext(cmd)) {
						return printer.Print(toAWSConnectionTableRow(item))
					}
					return printer.Print(item)
				}
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					item, err = handler.Get(identifier)
					if err != nil {
						return fmt.Errorf("connection with name or ID %q not found", identifier)
					}
					if useAWSConnectionTableView(cmdContext(cmd)) {
						return printer.Print(toAWSConnectionTableRow(item))
					}
					return printer.Print(item)
				}
				return err
			}

			items, err := fetchList(cmdContext(cmd), handler.ListPage, handler.List)
			if err != nil {
				return err
			}
			if useAWSConnectionTableView(cmdContext(cmd)) {
				return printer.PrintList(toAWSConnectionTableRows(items))
			}
			return printer.PrintList(items)
		},
	}
	stability.MarkStable(c)
	return c
}

var getAWSMonitoringConfigCmd = newGetAWSMonitoringConfigCmd()

func newGetAWSMonitoringConfigCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "monitoring-configs [id]",
		Aliases: []string{"monitoring-config"},
		Short:   "Get AWS monitoring configurations",
		Long:    `Get one or more AWS monitoring configurations.`,
		Args:    maximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := rejectFiltersWithID(cmd, args, "limit"); err != nil {
				return err
			}
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			handler := awsmonitoringconfig.NewHandler(c)

			if len(args) > 0 {
				identifier := args[0]
				item, err := handler.FindByName(identifier)
				if err == nil {
					return printer.Print(item)
				}
				if strings.Contains(strings.ToLower(err.Error()), "not found") {
					item, err = handler.Get(identifier)
					if err != nil {
						return fmt.Errorf("monitoring config with name/description or ID %q not found", identifier)
					}
					return printer.Print(item)
				}
				return err
			}

			items, err := fetchList(cmdContext(cmd), handler.ListPage, handler.List)
			if err != nil {
				return err
			}
			return printer.PrintList(items)
		},
	}
	stability.MarkStable(c)
	return c
}

var getAWSMonitoringConfigRegionsCmd = newGetAWSMonitoringConfigRegionsCmd()

func newGetAWSMonitoringConfigRegionsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "monitoring-regions",
		Aliases: []string{"monitoring-region"},
		Short:   "Get available AWS monitoring config regions",
		Long:    `Get available AWS regions from the latest da-aws extension schema.`,
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			regions, err := awsmonitoringconfig.NewHandler(c).ListAvailableRegions()
			if err != nil {
				return err
			}
			return printer.PrintList(regions)
		},
	}
	stability.MarkStable(c)
	return c
}

var getAWSMonitoringConfigFeatureSetsCmd = newGetAWSMonitoringConfigFeatureSetsCmd()

func newGetAWSMonitoringConfigFeatureSetsCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "monitoring-feature-sets",
		Aliases: []string{"monitoring-feature-set"},
		Short:   "Get available AWS monitoring config feature sets",
		Long:    `Get available FeatureSetsType values from the latest da-aws extension schema.`,
		Args:    noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			_, c, printer, err := setup(cmdContext(cmd))
			if err != nil {
				return err
			}
			fs, err := awsmonitoringconfig.NewHandler(c).ListAvailableFeatureSets()
			if err != nil {
				return err
			}
			return printer.PrintList(fs)
		},
	}
	stability.MarkStable(c)
	return c
}

func init() {
	getAWSProviderCmd.AddCommand(getAWSConnectionCmd)
	getAWSProviderCmd.AddCommand(getAWSMonitoringConfigCmd)
	getAWSProviderCmd.AddCommand(getAWSMonitoringConfigRegionsCmd)
	getAWSProviderCmd.AddCommand(getAWSMonitoringConfigFeatureSetsCmd)
}

// Declared stable: the invocation and output contract of these commands is
// additive-only. Stable is never implied -- see AGENTS.md "Stability Tiers".
func init() {
}
