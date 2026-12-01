package integration

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

func TestEnvironmentRefusesCloudWrite(t *testing.T) {
	apiErr := func(details string) error {
		return &httpclient.APIError{StatusCode: 400, Message: "Validation failed for 1 Validators.", Details: details}
	}
	tests := []struct {
		name       string
		err        error
		wantMarker string
		wantSkip   bool
	}{
		{"nil", nil, "", false},
		{"marker only in Details", apiErr(`{"message":"Account ID must be unique"}`), "Account ID must be unique", true},
		{"marker wrapped", fmt.Errorf("failed to create aws_monitoring_config: %w", apiErr("CENTRAL-ENRICHMENT-ACTIVATION-OWNERSHIP-VALIDATOR failed")), "CENTRAL-ENRICHMENT-ACTIVATION-OWNERSHIP-VALIDATOR", true},
		{"marker in plain error text", errors.New("Unsupported connection type"), "Unsupported connection", true},
		{"unrecognised details", apiErr(`{"message":"something else"}`), "", false},
		{"no details", apiErr(""), "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			marker, skip := environmentRefusesCloudWrite(tt.err)
			if skip != tt.wantSkip || marker != tt.wantMarker {
				t.Errorf("environmentRefusesCloudWrite() = (%q, %v), want (%q, %v)", marker, skip, tt.wantMarker, tt.wantSkip)
			}
		})
	}
}
