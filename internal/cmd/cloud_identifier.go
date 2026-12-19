package cmd

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Dynatrace/dtctl/internal/resources/awsconnection"
	"github.com/Dynatrace/dtctl/internal/resources/awsmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/resources/azureconnection"
	"github.com/Dynatrace/dtctl/internal/resources/azuremonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/resources/gcpconnection"
	"github.com/Dynatrace/dtctl/internal/resources/gcpmonitoringconfig"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// resolveCloudObjectByIDOrName resolves the positional <id-or-name> of a cloud
// command. It tries the identifier as an object ID first, so an ID
// behaves exactly as it did when these commands took an ID only.
//
// It falls back to a name lookup only when the API says there is no such ID
// (404) or that the string is not an ID at all (400). Any other failure
// (authorization, server error, transport) is returned as is: a name search
// after an unexplained failure could select a different object whose name
// happens to equal the ID. Names are not unique, so more than one match is an
// error that lists the candidates and asks for an ID, in the same shape as
// internal/resources/resolver's ambiguity error. kind names the resource in errors
// ("GCP connection").
//
// Two cases skip the ID lookup or discard its answer and go to the name:
//   - "", "." and "..": no escaping makes these a safe path segment, so the
//     request guard (httpclient.CheckRequestPath) would refuse the request
//     before it is sent. They can only be names.
//   - an object of another schema: a connection handler's Get reads the generic
//     Settings objects endpoint, which serves any schema, so an ID hit counts
//     only when schemaOf matches the expected schema. A monitoring config
//     handler reads the endpoint of its own extension, so every object it
//     returns has that extension's schema.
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

// enableMonitoringHint is the next step create <cloud> monitoring prints: the
// config is created disabled. It names the config by the ID just returned,
// which, unlike a name, no other config can share, and prints it as one shell
// word, after "--" when it starts with a dash so enable cannot read it as a flag.
func enableMonitoringHint(cloud, id string) string {
	arg := shellQuote(id)
	if strings.HasPrefix(id, "-") {
		arg = "-- " + arg
	}
	return fmt.Sprintf("To enable it, run: dtctl enable %s monitoring %s", cloud, arg)
}

// shellQuote returns s as a single POSIX shell word: bare when no shell treats
// any of its characters specially, single-quoted otherwise.
func shellQuote(s string) string {
	if s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-./:@%+=,", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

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

func resolveAWSMonitoringConfig(identifier string, h *awsmonitoringconfig.Handler) (*awsmonitoringconfig.AWSMonitoringConfig, error) {
	return resolveCloudObjectByIDOrName("AWS monitoring config", awsmonitoringconfig.ExtensionName, identifier, h.Get, h.List,
		func(c *awsmonitoringconfig.AWSMonitoringConfig) string { return c.ObjectID },
		func(c *awsmonitoringconfig.AWSMonitoringConfig) string { return c.Value.Description },
		func(*awsmonitoringconfig.AWSMonitoringConfig) string { return awsmonitoringconfig.ExtensionName })
}

func resolveAzureMonitoringConfig(identifier string, h *azuremonitoringconfig.Handler) (*azuremonitoringconfig.AzureMonitoringConfig, error) {
	return resolveCloudObjectByIDOrName("Azure monitoring config", azuremonitoringconfig.ExtensionName, identifier, h.Get, h.List,
		func(c *azuremonitoringconfig.AzureMonitoringConfig) string { return c.ObjectID },
		func(c *azuremonitoringconfig.AzureMonitoringConfig) string { return c.Value.Description },
		func(*azuremonitoringconfig.AzureMonitoringConfig) string { return azuremonitoringconfig.ExtensionName })
}

func resolveGCPMonitoringConfig(identifier string, h *gcpmonitoringconfig.Handler) (*gcpmonitoringconfig.GCPMonitoringConfig, error) {
	return resolveCloudObjectByIDOrName("GCP monitoring config", gcpmonitoringconfig.ExtensionName, identifier, h.Get, h.List,
		func(c *gcpmonitoringconfig.GCPMonitoringConfig) string { return c.ObjectID },
		func(c *gcpmonitoringconfig.GCPMonitoringConfig) string { return c.Value.Description },
		func(*gcpmonitoringconfig.GCPMonitoringConfig) string { return gcpmonitoringconfig.ExtensionName })
}
