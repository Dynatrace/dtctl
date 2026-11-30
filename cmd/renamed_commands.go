package cmd

import (
	"github.com/spf13/cobra"

	"github.com/Dynatrace/dtctl/pkg/stability"
)

// Commands renamed to follow the tree's own naming rules (#850): no
// abbreviations, plural under get, singular under describe, and the settings
// noun every other verb uses. Each old name stays as a hidden, deprecated copy
// of the renamed command (stability.DeprecatedAlias) until the removal release,
// so it keeps working, the manifest records its removal date, and
// DTCTL_NO_DEPRECATED=1 refuses it.

// renamedCommandDeprecation is the record every rename in this file shares,
// scheduled from 0.48.0 to removal two minors later, the earliest release
// stability.Lint allows.
func renamedCommandDeprecation(replacement string) stability.Deprecation {
	return stability.Deprecation{Since: "0.48.0", RemoveIn: "0.50.0", Replacement: replacement}
}

// newGetWfeTaskResultDeprecatedCmd is `get wfe-task-result`, the only
// abbreviated command name in the tree.
func newGetWfeTaskResultDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newGetWfeTaskResultCmd, "wfe-task-result",
		renamedCommandDeprecation("get workflow-execution-task-result"))
}

// newEditSettingDeprecatedCmd is `edit setting`; get, create, delete and
// describe all say settings.
func newEditSettingDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newEditSettingCmd, "setting",
		renamedCommandDeprecation("edit settings"))
}

// newDescribeHubExtensionsDeprecatedCmd is `describe hub-extensions`, a plural
// under a verb that is singular everywhere else.
func newDescribeHubExtensionsDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newDescribeHubExtensionCmd, "hub-extensions",
		renamedCommandDeprecation("describe hub-extension"))
}

// newGet<Cloud>MonitoringDeprecatedCmd are `get aws|azure|gcp monitoring`, a
// singular next to `get <cloud> connections`.
func newGetAWSMonitoringDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newGetAWSMonitoringConfigCmd, "monitoring",
		renamedCommandDeprecation("get aws monitoring-configs"))
}

func newGetAzureMonitoringDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newGetAzureMonitoringConfigCmd, "monitoring",
		renamedCommandDeprecation("get azure monitoring-configs"))
}

func newGetGCPMonitoringDeprecatedCmd() *cobra.Command {
	return stability.DeprecatedAlias(newGetGCPMonitoringConfigCmd, "monitoring",
		renamedCommandDeprecation("get gcp monitoring-configs"))
}
