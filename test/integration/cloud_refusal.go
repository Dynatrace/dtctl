package integration

import (
	"errors"
	"strings"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// environmentRefusesCloudWrite reports whether err is the extension/tenant
// mismatch that makes hyperscaler monitoring-config writes impossible on an
// environment, rather than a dtctl defect.
//
// The da-* extension schemas advertise the central-enrichment properties (and
// their ownership validator) before every environment has the validator
// installed, so the tenant rejects any create or update against such a
// version — including a byte-identical no-op PUT. Creates also need a
// credential the cloud provider itself accepts: an AWS role ARN is validated
// by a real sts:AssumeRole, so a synthetic connection cannot back a
// configuration.
func environmentRefusesCloudWrite(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	// The validator names live in the response body, which APIError keeps out of
	// Error(), so match on both.
	msg := err.Error()
	var apiErr *httpclient.APIError
	if errors.As(err, &apiErr) {
		msg += " " + apiErr.Details
	}
	for _, marker := range []string{
		"CENTRAL-ENRICHMENT-ACTIVATION-OWNERSHIP-VALIDATOR",
		"Invalid account ID provided",
		"Account ID must be unique",
		"Unsupported connection",
		"can not be assumed with externalId",
	} {
		if strings.Contains(msg, marker) {
			return marker, true
		}
	}
	return "", false
}
