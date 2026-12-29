package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Dynatrace/dtctl/internal/resources/azureconnection"
	"github.com/Dynatrace/dtctl/internal/resources/azuremonitoringconfig"
)

// TestEnableAzureMonitoringKeepsMaskedClientSecret pins that `enable azure
// monitoring --directory-id/--application-id` on a clientSecret connection
// does not PUT back the masked secret the GET returned: sending the
// placeholder would replace the real secret and break monitoring. Omitting the
// field keeps the stored one, which is what `update azure connection` does.
func TestEnableAzureMonitoringKeepsMaskedClientSecret(t *testing.T) {
	const (
		configID = "azure-secret-config-id"
		connID   = "azure-secret-conn-id"
		masked   = "********"
	)
	configDoc := `{
		"objectId": "` + configID + `",
		"scope": "integration-azure",
		"value": {
			"enabled": false,
			"description": "azure-secret",
			"azure": {"credentials": [{"enabled": false, "description": "c", "connectionId": "` + connID + `", "type": "SECRET"}]}
		}
	}`
	connDoc := `{
		"objectId": "` + connID + `",
		"schemaVersion": "1.0.0",
		"value": {
			"name": "azure-secret-conn",
			"type": "clientSecret",
			"clientSecret": {"directoryId": "old-dir", "applicationId": "old-app", "clientSecret": "` + masked + `", "consumers": ["SVC:com.dynatrace.da"]}
		}
	}`

	var mu sync.Mutex
	var connPut []byte
	mux := http.NewServeMux()
	mux.HandleFunc(azuremonitoringconfig.BaseAPI, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"items":[`+configDoc+`]}`)
	})
	mux.HandleFunc(azuremonitoringconfig.BaseAPI+"/"+configID, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, configDoc)
	})
	mux.HandleFunc(azureconnection.SettingsAPI+"/"+connID, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			connPut = body
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, connDoc)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	setupPlatformCmdTest(t, srv, "json")
	origDryRun := dryRun(context.Background())
	t.Cleanup(func() {
		gFlags.dryRun = origDryRun
		resetCloudFlagVars()
	})
	gFlags.dryRun = false
	resetCloudFlagVars()
	_ = enableAzureMonitoringCmd.Flags().Set("directory-id", "new-dir")

	var runErr error
	out := capturePlatformStdout(t, func() {
		runErr = enableAzureMonitoringCmd.RunE(enableAzureMonitoringCmd, []string{"azure-secret"})
	})
	if runErr != nil {
		t.Fatalf("enable azure monitoring failed: %v\n%s", runErr, out)
	}

	mu.Lock()
	body := connPut
	mu.Unlock()
	if body == nil {
		t.Fatal("no PUT was sent to the linked connection")
	}
	if strings.Contains(string(body), masked) {
		t.Errorf("connection PUT sent the masked secret back:\n%s", body)
	}
	var sent struct {
		Value azureconnection.Value `json:"value"`
	}
	if err := json.Unmarshal(body, &sent); err != nil {
		t.Fatalf("connection PUT is not JSON: %v\n%s", err, body)
	}
	if sent.Value.ClientSecret == nil {
		t.Fatalf("connection PUT carries no clientSecret block:\n%s", body)
	}
	if got := sent.Value.ClientSecret.DirectoryID; got != "new-dir" {
		t.Errorf("directoryId = %q, want new-dir", got)
	}
	if got := sent.Value.ClientSecret.ApplicationID; got != "old-app" {
		t.Errorf("applicationId = %q, want old-app (unchanged)", got)
	}
}
