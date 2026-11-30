package cmd

import (
	"fmt"
	"strings"
)

// resolveCloudObjectByIDOrName resolves the positional <id-or-name> of a cloud
// connection command. It tries the identifier as an object ID first, so an ID
// behaves exactly as it did when these commands took an ID only, and falls back
// to a name lookup. kind names the resource in the not-found error ("GCP
// connection"). An error from the name lookup that is not a plain miss (an
// authorization failure, say) is returned as is.
func resolveCloudObjectByIDOrName[T any](kind, identifier string, byID, byName func(string) (*T, error)) (*T, error) {
	if item, err := byID(identifier); err == nil {
		return item, nil
	}
	item, err := byName(identifier)
	if err == nil {
		return item, nil
	}
	if strings.Contains(strings.ToLower(err.Error()), "not found") {
		return nil, fmt.Errorf("%s with name or ID %q not found", kind, identifier)
	}
	return nil, err
}

// monitoringNameSelectorDeprecation is the deprecation note of --name on the
// stable monitoring commands that still accept it as a selector (update aws
// monitoring; enable, disable and edit <cloud> monitoring). The positional
// argument already takes an ID or a name, so --name only duplicates it; on the
// experimental commands it is removed outright (#848). pflag prints the note
// after "Flag --name has been deprecated, ".
const monitoringNameSelectorDeprecation = "in 0.48.0, removal planned in 0.50.0: " +
	"pass the monitoring config ID or name as the positional argument instead"
