package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Dynatrace/dtctl/pkg/resources/awsconnection"
	"github.com/Dynatrace/dtctl/pkg/resources/azureconnection"
	"github.com/Dynatrace/dtctl/pkg/resources/gcpconnection"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// resolveCloudObjectByIDOrName resolves the positional <id-or-name> of a cloud
// connection command. It tries the identifier as an object ID first, so an ID
// behaves exactly as it did when these commands took an ID only.
//
// It falls back to a name lookup only when the API says there is no such ID
// (404) or that the string is not an ID at all (400). Any other failure
// (authorization, server error, transport) is returned as is: a name search
// after an unexplained failure could select a different object whose name
// happens to equal the ID. Names are not unique, so more than one match is an
// error that lists the candidates and asks for an ID, in the same shape as
// pkg/resources/resolver's ambiguity error. kind names the resource in errors
// ("GCP connection").
//
// Two cases skip the ID lookup or discard its answer and go to the name:
//   - "", "." and "..": no escaping makes these a safe path segment, so the
//     request guard (httpclient.CheckRequestPath) would refuse the request
//     before it is sent. They can only be names.
//   - an object of another schema: the handlers' Get reads the generic
//     Settings objects endpoint, which serves any schema, so an ID hit counts
//     only when schemaOf matches the expected schema.
func resolveCloudObjectByIDOrName[T any](kind, schema, identifier string,
	byID func(string) (*T, error), list func() ([]T, error),
	idOf, nameOf, schemaOf func(*T) string) (*T, error) {
	if !unsafeIDSpelling(identifier) {
		item, err := byID(identifier)
		switch {
		case err == nil && schemaOf(item) == schema:
			return item, nil
		case err == nil:
			// Another schema's object; this identifier is not one of ours.
		case !errors.Is(err, httpclient.ErrNotFound) && !errors.Is(err, httpclient.ErrBadRequest):
			return nil, err
		}
	}

	items, err := list()
	if err != nil {
		return nil, err
	}
	var matches []*T
	for i := range items {
		if nameOf(&items[i]) == identifier {
			matches = append(matches, &items[i])
		}
	}
	switch len(matches) {
	case 0:
		return nil, fmt.Errorf("%s with name or ID %q not found", kind, identifier)
	case 1:
		return matches[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "ambiguous %s name %q - multiple matches found:\n", kind, identifier)
	for i, m := range matches {
		fmt.Fprintf(&b, "  %d. %s (ID: %s)\n", i+1, nameOf(m), idOf(m))
	}
	b.WriteString("\nPlease use the exact ID to specify which resource you want.")
	return nil, errors.New(b.String())
}

// monitoringNameSelectorDeprecation is the deprecation note of --name on the
// stable monitoring commands that still accept it as a selector (update aws
// monitoring; enable, disable and edit <cloud> monitoring). The positional
// argument already takes an ID or a name, so --name only duplicates it; on the
// experimental commands it is removed outright (#848). pflag prints the note
// after "Flag --name has been deprecated, ".
const monitoringNameSelectorDeprecation = "in 0.48.0, removal planned in 0.50.0: " +
	"pass the monitoring config ID or name as the positional argument instead"

// unsafeIDSpelling reports an identifier that cannot be sent as a request path
// segment at all (see httpclient.CheckRequestPath).
func unsafeIDSpelling(s string) bool {
	return s == "" || s == "." || s == ".."
}

func resolveAWSConnection(identifier string, h *awsconnection.Handler) (*awsconnection.AWSConnection, error) {
	return resolveCloudObjectByIDOrName("AWS connection", awsconnection.SchemaID, identifier, h.Get, h.List,
		func(c *awsconnection.AWSConnection) string { return c.ObjectID },
		func(c *awsconnection.AWSConnection) string { return c.Name },
		func(c *awsconnection.AWSConnection) string { return c.SchemaID })
}

func resolveAzureConnection(identifier string, h *azureconnection.Handler) (*azureconnection.AzureConnection, error) {
	return resolveCloudObjectByIDOrName("Azure connection", azureconnection.SchemaID, identifier, h.Get, h.List,
		func(c *azureconnection.AzureConnection) string { return c.ObjectID },
		func(c *azureconnection.AzureConnection) string { return c.Name },
		func(c *azureconnection.AzureConnection) string { return c.SchemaID })
}

func resolveGCPConnection(identifier string, h *gcpconnection.Handler) (*gcpconnection.GCPConnection, error) {
	return resolveCloudObjectByIDOrName("GCP connection", gcpconnection.SchemaID, identifier, h.Get, h.List,
		func(c *gcpconnection.GCPConnection) string { return c.ObjectID },
		func(c *gcpconnection.GCPConnection) string { return c.Name },
		func(c *gcpconnection.GCPConnection) string { return c.SchemaID })
}
