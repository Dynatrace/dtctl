package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/client"
	"github.com/Dynatrace/dtctl/internal/resources/awsmonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/resources/azuremonitoringconfig"
	"github.com/Dynatrace/dtctl/internal/resources/gcpmonitoringconfig"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// Synthetic identities for the monitoring-config resolution tests. The
// identifier "conflict-id" is the ID of one config and the description of
// another, so the old name-first lookup selected the wrong object.
const (
	testMonIDConflict  = "conflict-id"
	testMonNameA       = "name-a"
	testMonNameCollide = testMonIDConflict
	testMonIDOther     = "other-id"
	testMonIDDupA      = "dup-id-a"
	testMonIDDupB      = "dup-id-b"
	testMonNameDup     = "dup-name"
)

var monitoringTestConfigs = []monitoringFixtureConfig{
	{ID: testMonIDConflict, Description: testMonNameA},
	{ID: testMonIDOther, Description: testMonNameCollide},
	{ID: testMonIDDupA, Description: testMonNameDup},
	{ID: testMonIDDupB, Description: testMonNameDup},
}

type monitoringFixtureConfig struct {
	ID          string
	Description string
}

func (c monitoringFixtureConfig) document() map[string]any {
	return map[string]any{
		"objectId": c.ID,
		"scope":    "integration-test",
		"value": map[string]any{
			"enabled":     false,
			"description": c.Description,
			"version":     "1.2.3",
		},
	}
}

// monitoringResolutionServer serves the three extension monitoring-configuration
// endpoints, records every request, and lets a test inject a failure status for
// one ID lookup or for the list call.
type monitoringResolutionServer struct {
	*httptest.Server

	mu           sync.Mutex
	requests     []string
	puts         map[string][]byte
	idStatus     map[string]int
	listStatus   map[string]int
	configs      map[string][]monitoringFixtureConfig
	bases        map[string]string
	errorMessage string
}

func newMonitoringResolutionServer(t *testing.T) *monitoringResolutionServer {
	t.Helper()
	s := &monitoringResolutionServer{
		puts:       map[string][]byte{},
		idStatus:   map[string]int{},
		listStatus: map[string]int{},
		bases: map[string]string{
			"aws":   awsmonitoringconfig.BaseAPI,
			"azure": azuremonitoringconfig.BaseAPI,
			"gcp":   gcpmonitoringconfig.BaseAPI,
		},
		configs: map[string][]monitoringFixtureConfig{
			"aws":   monitoringTestConfigs,
			"azure": monitoringTestConfigs,
			"gcp":   monitoringTestConfigs,
		},
	}
	mux := http.NewServeMux()
	for cloud, base := range s.bases {
		cloud, base := cloud, base
		mux.HandleFunc(base, func(w http.ResponseWriter, r *http.Request) {
			s.record(r.Method, r.URL.Path)
			if r.Method != http.MethodGet {
				s.respondError(w, http.StatusMethodNotAllowed)
				return
			}
			if status := s.statusForList(cloud); status != 0 {
				s.respondError(w, status)
				return
			}
			items := make([]map[string]any, 0, len(monitoringTestConfigs))
			for _, cfg := range monitoringTestConfigs {
				items = append(items, cfg.document())
			}
			writeJSON(w, map[string]any{"items": items, "totalCount": len(items)})
		})
		mux.HandleFunc(base+"/", func(w http.ResponseWriter, r *http.Request) {
			s.record(r.Method, r.URL.Path)
			id := strings.TrimPrefix(r.URL.Path, base+"/")
			switch r.Method {
			case http.MethodGet:
				if status := s.statusForID(cloud, id); status != 0 {
					s.respondError(w, status)
					return
				}
				if cfg, ok := findMonitoringFixtureConfig(monitoringTestConfigs, id); ok {
					writeJSON(w, cfg.document())
					return
				}
				s.respondError(w, http.StatusNotFound)
			case http.MethodPut:
				body, _ := io.ReadAll(r.Body)
				s.mu.Lock()
				s.puts[r.URL.Path] = body
				s.mu.Unlock()
				if cfg, ok := findMonitoringFixtureConfig(monitoringTestConfigs, id); ok {
					writeJSON(w, cfg.document())
					return
				}
				s.respondError(w, http.StatusNotFound)
			case http.MethodDelete:
				if _, ok := findMonitoringFixtureConfig(monitoringTestConfigs, id); ok {
					w.WriteHeader(http.StatusNoContent)
					return
				}
				s.respondError(w, http.StatusNotFound)
			default:
				s.respondError(w, http.StatusMethodNotAllowed)
			}
		})
	}
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func findMonitoringFixtureConfig(configs []monitoringFixtureConfig, id string) (monitoringFixtureConfig, bool) {
	for _, cfg := range configs {
		if cfg.ID == id {
			return cfg, true
		}
	}
	return monitoringFixtureConfig{}, false
}

func (s *monitoringResolutionServer) record(method, path string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.requests = append(s.requests, method+" "+path)
}

func (s *monitoringResolutionServer) calls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.requests...)
}

func (s *monitoringResolutionServer) called(method, path string) bool {
	for _, call := range s.calls() {
		if call == method+" "+path {
			return true
		}
	}
	return false
}

func (s *monitoringResolutionServer) putBody(t *testing.T, path string) []byte {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	body, ok := s.puts[path]
	if !ok {
		t.Fatalf("no PUT was sent to %s; requests: %v", path, s.requests)
	}
	return append([]byte(nil), body...)
}

func (s *monitoringResolutionServer) setIDStatus(cloud, id string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.idStatus[cloud+"|"+id] = status
}

func (s *monitoringResolutionServer) statusForID(cloud, id string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.idStatus[cloud+"|"+id]
}

func (s *monitoringResolutionServer) setListStatus(cloud string, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listStatus[cloud] = status
}

func (s *monitoringResolutionServer) statusForList(cloud string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.listStatus[cloud]
}

func (s *monitoringResolutionServer) respondError(w http.ResponseWriter, status int) {
	s.mu.Lock()
	message := s.errorMessage
	s.mu.Unlock()
	if message == "" {
		message = "resolution failed"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{"code": status, "message": message},
	})
}

func newMonitoringTestClient(t *testing.T, srv *monitoringResolutionServer) *client.Client {
	t.Helper()
	c, err := client.NewForTesting(srv.URL, "test-token")
	require.NoError(t, err)
	return c
}

type monitoringResolverCase struct {
	cloud   string
	kind    string
	baseAPI string
	resolve func(string, *client.Client) (id, name string, err error)
}

var monitoringResolverCases = []monitoringResolverCase{
	{
		cloud:   "aws",
		kind:    "AWS monitoring config",
		baseAPI: awsmonitoringconfig.BaseAPI,
		resolve: func(identifier string, c *client.Client) (string, string, error) {
			item, err := resolveAWSMonitoringConfig(identifier, awsmonitoringconfig.NewHandler(c))
			if err != nil {
				return "", "", err
			}
			return item.ObjectID, item.Value.Description, nil
		},
	},
	{
		cloud:   "azure",
		kind:    "Azure monitoring config",
		baseAPI: azuremonitoringconfig.BaseAPI,
		resolve: func(identifier string, c *client.Client) (string, string, error) {
			item, err := resolveAzureMonitoringConfig(identifier, azuremonitoringconfig.NewHandler(c))
			if err != nil {
				return "", "", err
			}
			return item.ObjectID, item.Value.Description, nil
		},
	},
	{
		cloud:   "gcp",
		kind:    "GCP monitoring config",
		baseAPI: gcpmonitoringconfig.BaseAPI,
		resolve: func(identifier string, c *client.Client) (string, string, error) {
			item, err := resolveGCPMonitoringConfig(identifier, gcpmonitoringconfig.NewHandler(c))
			if err != nil {
				return "", "", err
			}
			return item.ObjectID, item.Value.Description, nil
		},
	},
}

// An identifier that is one config's ID and another config's description must
// resolve to the config whose ID it is, without ever listing configs by name.
func TestResolveCloudMonitoringConfigIDWinsOverName(t *testing.T) {
	for _, tc := range monitoringResolverCases {
		t.Run(tc.cloud, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			c := newMonitoringTestClient(t, srv)

			id, name, err := tc.resolve(testMonIDConflict, c)
			require.NoError(t, err)
			require.Equal(t, testMonIDConflict, id)
			require.Equal(t, testMonNameA, name)
			require.Equal(t, []string{"GET " + tc.baseAPI + "/" + testMonIDConflict}, srv.calls(),
				"an ID hit must not trigger the name lookup")
		})
	}
}

// Only 404 and 400 mean "not an ID": both fall back to a name lookup against
// the full list.
func TestResolveCloudMonitoringConfigNameFallback(t *testing.T) {
	for _, tc := range monitoringResolverCases {
		for _, status := range []int{http.StatusNotFound, http.StatusBadRequest} {
			name := http.StatusText(status)
			t.Run(tc.cloud+"/"+name, func(t *testing.T) {
				srv := newMonitoringResolutionServer(t)
				if status != http.StatusNotFound {
					srv.setIDStatus(tc.cloud, testMonNameA, status)
				}
				c := newMonitoringTestClient(t, srv)

				id, desc, err := tc.resolve(testMonNameA, c)
				require.NoError(t, err)
				require.Equal(t, testMonIDConflict, id)
				require.Equal(t, testMonNameA, desc)
				require.Equal(t, []string{
					"GET " + tc.baseAPI + "/" + testMonNameA,
					"GET " + tc.baseAPI,
				}, srv.calls())
			})
		}
	}
}

// Authorization and server failures on the ID lookup must be returned as is,
// never turned into a name lookup or a "not found" message.
func TestResolveCloudMonitoringConfigPropagatesIDLookupErrors(t *testing.T) {
	for _, tc := range monitoringResolverCases {
		for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusInternalServerError, http.StatusServiceUnavailable} {
			name := http.StatusText(status)
			t.Run(tc.cloud+"/"+name, func(t *testing.T) {
				srv := newMonitoringResolutionServer(t)
				srv.errorMessage = "upstream rejected the request"
				srv.setIDStatus(tc.cloud, testMonNameA, status)
				c := newMonitoringTestClient(t, srv)

				_, _, err := tc.resolve(testMonNameA, c)
				require.Error(t, err)
				var apiErr *httpclient.APIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, status, apiErr.StatusCode)
				require.NotContains(t, strings.ToLower(err.Error()), "not found")
				require.Equal(t, []string{"GET " + tc.baseAPI + "/" + testMonNameA}, srv.calls(),
					"a failed ID lookup must not fall back to the name list")
			})
		}
	}
}

// A failure of the name list after a 404/400 must likewise surface unchanged
// instead of being collapsed into "not found".
func TestResolveCloudMonitoringConfigPropagatesListErrors(t *testing.T) {
	for _, tc := range monitoringResolverCases {
		for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
			name := http.StatusText(status)
			t.Run(tc.cloud+"/"+name, func(t *testing.T) {
				srv := newMonitoringResolutionServer(t)
				srv.errorMessage = "listing configs failed"
				srv.setListStatus(tc.cloud, status)
				c := newMonitoringTestClient(t, srv)

				_, _, err := tc.resolve(testMonNameA, c)
				require.Error(t, err)
				var apiErr *httpclient.APIError
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, status, apiErr.StatusCode)
				require.NotContains(t, strings.ToLower(err.Error()), "with name or id")
				require.Equal(t, []string{
					"GET " + tc.baseAPI + "/" + testMonNameA,
					"GET " + tc.baseAPI,
				}, srv.calls())
			})
		}
	}
}

// An ambiguous name is an error that lists every candidate ID, not an arbitrary
// pick.
func TestResolveCloudMonitoringConfigAmbiguousName(t *testing.T) {
	for _, tc := range monitoringResolverCases {
		t.Run(tc.cloud, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			c := newMonitoringTestClient(t, srv)

			_, _, err := tc.resolve(testMonNameDup, c)
			require.Error(t, err)
			msg := err.Error()
			require.Contains(t, msg, "ambiguous "+tc.kind+" name "+`"`+testMonNameDup+`"`)
			require.Contains(t, msg, "ID: "+testMonIDDupA)
			require.Contains(t, msg, "ID: "+testMonIDDupB)
			require.NotContains(t, msg, testMonIDConflict)
			require.NotContains(t, msg, testMonIDOther)
			require.Contains(t, msg, "use the exact ID")
			require.Equal(t, []string{
				"GET " + tc.baseAPI + "/" + testMonNameDup,
				"GET " + tc.baseAPI,
			}, srv.calls())
		})
	}
}

type monitoringCommandCase struct {
	name   string
	cloud  string
	verb   string
	cmd    *cobra.Command
	flags  map[string]string
	dryRun bool
}

func monitoringCommandCases() []monitoringCommandCase {
	return []monitoringCommandCase{
		{name: "enable aws monitoring", cloud: "aws", verb: "enable", cmd: enableAWSMonitoringCmd},
		{name: "enable azure monitoring", cloud: "azure", verb: "enable", cmd: enableAzureMonitoringCmd},
		{name: "enable gcp monitoring", cloud: "gcp", verb: "enable", cmd: enableGCPMonitoringCmd},
		{name: "disable aws monitoring", cloud: "aws", verb: "disable", cmd: disableAWSMonitoringCmd},
		{name: "disable azure monitoring", cloud: "azure", verb: "disable", cmd: disableAzureMonitoringCmd},
		{name: "disable gcp monitoring", cloud: "gcp", verb: "disable", cmd: disableGCPMonitoringCmd},
		{name: "edit aws monitoring", cloud: "aws", verb: "edit", cmd: editAWSMonitoringCmd, flags: map[string]string{"format": "json"}},
		{name: "edit azure monitoring", cloud: "azure", verb: "edit", cmd: editAzureMonitoringCmd, flags: map[string]string{"format": "json"}},
		{name: "edit gcp monitoring", cloud: "gcp", verb: "edit", cmd: editGCPMonitoringCmd, flags: map[string]string{"format": "json"}},
		{name: "update aws monitoring", cloud: "aws", verb: "update", cmd: updateAWSMonitoringConfigCmd, flags: map[string]string{"regions": "us-east-1"}},
		{name: "update azure monitoring", cloud: "azure", verb: "update", cmd: updateAzureMonitoringConfigCmd, flags: map[string]string{"locations": "eastus"}},
		{name: "update gcp monitoring", cloud: "gcp", verb: "update", cmd: updateGCPMonitoringConfigCmd, flags: map[string]string{"locations": "us-central1"}},
		{name: "describe aws monitoring", cloud: "aws", verb: "describe", cmd: describeAWSMonitoringConfigCmd},
		{name: "describe azure monitoring", cloud: "azure", verb: "describe", cmd: describeAzureMonitoringConfigCmd},
		{name: "describe gcp monitoring", cloud: "gcp", verb: "describe", cmd: describeGCPMonitoringConfigCmd},
		{name: "get aws monitoring-configs", cloud: "aws", verb: "get", cmd: getAWSMonitoringConfigCmd},
		{name: "get azure monitoring-configs", cloud: "azure", verb: "get", cmd: getAzureMonitoringConfigCmd},
		{name: "get gcp monitoring-configs", cloud: "gcp", verb: "get", cmd: getGCPMonitoringConfigCmd},
		{name: "delete aws monitoring", cloud: "aws", verb: "delete", cmd: deleteAWSMonitoringConfigCmd},
		{name: "delete azure monitoring", cloud: "azure", verb: "delete", cmd: deleteAzureMonitoringConfigCmd},
		{name: "delete gcp monitoring", cloud: "gcp", verb: "delete", cmd: deleteGCPMonitoringConfigCmd},
	}
}

func resetMonitoringEditFlags() {
	resetCmdFlags(editAWSMonitoringCmd, editAzureMonitoringCmd, editGCPMonitoringCmd)
}

func noOpEditor(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		path := filepath.Join(dir, "noop.bat")
		require.NoError(t, os.WriteFile(path, []byte("@echo off\r\nexit /b 0\r\n"), 0o600))
		return "cmd /c " + path
	}
	path := filepath.Join(dir, "noop.sh")
	require.NoError(t, os.WriteFile(path, []byte("#!/bin/sh\nexit 0\n"), 0o755))
	return path
}

func runMonitoringCommand(t *testing.T, tc monitoringCommandCase, identifier string) (string, error) {
	t.Helper()
	// ExecuteContext in an earlier test can leave a command bound to an
	// invocation whose root flags shadow gFlags. Run this command against
	// context.Background() so setupPlatformCmdTest's output format and the
	// dry-run flag below are the ones the command reads.
	origCtx := tc.cmd.Context()
	tc.cmd.SetContext(context.Background())
	t.Cleanup(func() {
		if origCtx != nil {
			tc.cmd.SetContext(origCtx)
		}
	})
	origDryRun := dryRun(context.Background())
	format, agent := gFlags.outputFormat, gFlags.agentMode
	t.Cleanup(func() {
		gFlags.dryRun = origDryRun
		resetCloudFlagVars()
		resetMonitoringEditFlags()
	})
	resetCloudFlagVars()
	resetMonitoringEditFlags()
	// resetCmdFlags visits inherited persistent flags once a command's flag set
	// has been merged, so restoring the cloud flags also resets --output and
	// --agent and --dry-run to their defaults. Keep the output shape
	// setupPlatformCmdTest asked for and the dry-run mode this case chose.
	gFlags.outputFormat, gFlags.agentMode = format, agent
	gFlags.dryRun = tc.dryRun
	for name, value := range tc.flags {
		require.NoError(t, tc.cmd.Flags().Set(name, value))
	}
	var runErr error
	out := capturePlatformStdout(t, func() {
		runErr = tc.cmd.RunE(tc.cmd, []string{identifier})
	})
	return out, runErr
}

func monitoringCommandBase(t *testing.T, tc monitoringCommandCase) string {
	t.Helper()
	switch tc.cloud {
	case "aws":
		return awsmonitoringconfig.BaseAPI
	case "azure":
		return azuremonitoringconfig.BaseAPI
	case "gcp":
		return gcpmonitoringconfig.BaseAPI
	default:
		t.Fatalf("unknown cloud %q", tc.cloud)
		return ""
	}
}

func assertMonitoringCommandResolvedFirstConfig(t *testing.T, tc monitoringCommandCase, srv *monitoringResolutionServer, out string, runErr error) {
	t.Helper()
	require.NoError(t, runErr, "dtctl %s failed; stdout:\n%s", tc.name, out)
	base := monitoringCommandBase(t, tc)
	switch tc.verb {
	case "describe", "get":
		require.NotEmpty(t, out)
		require.Contains(t, out, testMonNameA)
		require.NotContains(t, out, testMonIDOther)
	case "edit":
		require.Contains(t, out, "Edit cancelled")
	case "delete":
		require.True(t, srv.called("DELETE", base+"/"+testMonIDConflict))
		require.False(t, srv.called("DELETE", base+"/"+testMonIDOther))
	case "enable", "disable", "update":
		body := srv.putBody(t, base+"/"+testMonIDConflict)
		require.Contains(t, string(body), testMonNameA,
			"PUT must carry the selected config's description: %s", body)
		require.NotContains(t, string(body), testMonNameCollide,
			"PUT must not carry the other config's description: %s", body)
	default:
		t.Fatalf("unknown verb %q", tc.verb)
	}
}

// Every monitoring command resolves an ID before considering names: passing an
// identifier that is both one config's ID and another config's description
// selects the config whose ID it is, and never requests the list.
func TestCloudMonitoringCommandsResolveIDBeforeName(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		t.Run(tc.name, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			setupPlatformCmdTest(t, srv.Server, "json")
			if tc.verb == "edit" {
				t.Setenv("EDITOR", noOpEditor(t))
			}

			out, runErr := runMonitoringCommand(t, tc, testMonIDConflict)
			assertMonitoringCommandResolvedFirstConfig(t, tc, srv, out, runErr)

			base := monitoringCommandBase(t, tc)
			require.False(t, srv.called("GET", base), "resolution must not list by name first")
			var wantCalls []string
			switch tc.verb {
			case "describe", "get":
				wantCalls = []string{"GET " + base + "/" + testMonIDConflict}
			case "edit":
				wantCalls = []string{
					"GET " + base + "/" + testMonIDConflict,
					"GET " + base + "/" + testMonIDConflict,
				}
			case "delete":
				wantCalls = []string{
					"GET " + base + "/" + testMonIDConflict,
					"DELETE " + base + "/" + testMonIDConflict,
				}
			case "enable", "disable", "update":
				wantCalls = []string{
					"GET " + base + "/" + testMonIDConflict,
					"PUT " + base + "/" + testMonIDConflict,
				}
			}
			require.Equal(t, wantCalls, srv.calls())
		})
	}
}

// A 404 or 400 from the ID lookup makes every monitoring command fall back to
// resolving the identifier as a name.
func TestCloudMonitoringCommandsFallBackToNameOn404And400(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		for _, status := range []int{http.StatusNotFound, http.StatusBadRequest} {
			t.Run(tc.name+"/"+http.StatusText(status), func(t *testing.T) {
				srv := newMonitoringResolutionServer(t)
				if status != http.StatusNotFound {
					srv.setIDStatus(tc.cloud, testMonNameA, status)
				}
				setupPlatformCmdTest(t, srv.Server, "json")
				if tc.verb == "edit" {
					t.Setenv("EDITOR", noOpEditor(t))
				}

				out, runErr := runMonitoringCommand(t, tc, testMonNameA)
				assertMonitoringCommandResolvedFirstConfig(t, tc, srv, out, runErr)

				base := monitoringCommandBase(t, tc)
				var wantCalls []string
				switch tc.verb {
				case "describe", "get":
					wantCalls = []string{
						"GET " + base + "/" + testMonNameA,
						"GET " + base,
					}
				case "edit":
					wantCalls = []string{
						"GET " + base + "/" + testMonNameA,
						"GET " + base,
						"GET " + base + "/" + testMonIDConflict,
					}
				case "delete":
					wantCalls = []string{
						"GET " + base + "/" + testMonNameA,
						"GET " + base,
						"DELETE " + base + "/" + testMonIDConflict,
					}
				case "enable", "disable", "update":
					wantCalls = []string{
						"GET " + base + "/" + testMonNameA,
						"GET " + base,
						"PUT " + base + "/" + testMonIDConflict,
					}
				}
				require.Equal(t, wantCalls, srv.calls())
			})
		}
	}
}

// describe, get, and delete must agree on what a colliding identifier means:
// for the same identifier X, describe and get show the config whose ID is X,
// and delete removes that same config rather than the other config whose
// description equals X.
func TestCloudMonitoringCommandsSelectSameConfigForCollidingIdentifier(t *testing.T) {
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		t.Run(cloud, func(t *testing.T) {
			var describeCmd, getCmd, deleteCmd *cobra.Command
			switch cloud {
			case "aws":
				describeCmd, getCmd, deleteCmd = describeAWSMonitoringConfigCmd, getAWSMonitoringConfigCmd, deleteAWSMonitoringConfigCmd
			case "azure":
				describeCmd, getCmd, deleteCmd = describeAzureMonitoringConfigCmd, getAzureMonitoringConfigCmd, deleteAzureMonitoringConfigCmd
			case "gcp":
				describeCmd, getCmd, deleteCmd = describeGCPMonitoringConfigCmd, getGCPMonitoringConfigCmd, deleteGCPMonitoringConfigCmd
			}

			srv := newMonitoringResolutionServer(t)
			setupPlatformCmdTest(t, srv.Server, "json")
			base := monitoringCommandBase(t, monitoringCommandCase{cloud: cloud})

			describeOut, err := runMonitoringCommand(t, monitoringCommandCase{
				name: "describe " + cloud + " monitoring", cloud: cloud, verb: "describe", cmd: describeCmd,
			}, testMonIDConflict)
			require.NoError(t, err, describeOut)
			var described struct {
				ObjectID string `json:"objectId"`
			}
			require.NoError(t, json.Unmarshal([]byte(describeOut), &described), describeOut)

			getOut, err := runMonitoringCommand(t, monitoringCommandCase{
				name: "get " + cloud + " monitoring-configs", cloud: cloud, verb: "get", cmd: getCmd,
			}, testMonIDConflict)
			require.NoError(t, err, getOut)
			var got struct {
				ObjectID string `json:"objectId"`
			}
			require.NoError(t, json.Unmarshal([]byte(getOut), &got), getOut)

			require.Equal(t, testMonIDConflict, described.ObjectID)
			require.Equal(t, described.ObjectID, got.ObjectID, "get must show the same config as describe")

			beforeDelete := len(srv.calls())
			_, err = runMonitoringCommand(t, monitoringCommandCase{
				name: "delete " + cloud + " monitoring", cloud: cloud, verb: "delete", cmd: deleteCmd,
			}, testMonIDConflict)
			require.NoError(t, err)

			require.Equal(t, []string{
				"GET " + base + "/" + described.ObjectID,
				"DELETE " + base + "/" + described.ObjectID,
			}, srv.calls()[beforeDelete:], "delete must remove the same config describe showed")
		})
	}
}

// A token with extensions:configurations:write but not
// extensions:configurations:read gets 403 from the ID read, yet DELETE by ID
// must still work. The command tries the supplied identifier directly, without
// falling back to a name lookup.
func TestCloudMonitoringDeleteAllowsWriteOnlyTokenByID(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		if tc.verb != "delete" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			srv.errorMessage = "missing extensions:configurations:read"
			srv.setIDStatus(tc.cloud, testMonIDConflict, http.StatusForbidden)
			setupPlatformCmdTest(t, srv.Server, "json")

			out, runErr := runMonitoringCommand(t, tc, testMonIDConflict)
			require.NoError(t, runErr, "stdout:\n%s", out)

			base := monitoringCommandBase(t, tc)
			require.Equal(t, []string{
				"GET " + base + "/" + testMonIDConflict,
				"DELETE " + base + "/" + testMonIDConflict,
			}, srv.calls(), "write-only token must go from the forbidden ID read straight to DELETE")
		})
	}
}

// When the direct DELETE after a forbidden ID read fails, the identifier was
// not confirmed as an object ID. The command must return the original
// authorization error, not the DELETE failure or "not found", and must not
// attempt a name lookup.
func TestCloudMonitoringDeleteWriteOnlyTokenKeepsAuthErrorWhenDeleteFails(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		if tc.verb != "delete" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			srv.errorMessage = "missing extensions:configurations:read"
			srv.setIDStatus(tc.cloud, testMonNameA, http.StatusForbidden)
			setupPlatformCmdTest(t, srv.Server, "json")

			_, runErr := runMonitoringCommand(t, tc, testMonNameA)
			require.Error(t, runErr)
			var apiErr *httpclient.APIError
			require.ErrorAs(t, runErr, &apiErr)
			require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
			require.Contains(t, runErr.Error(), "missing extensions:configurations:read")

			base := monitoringCommandBase(t, tc)
			require.Equal(t, []string{
				"GET " + base + "/" + testMonNameA,
				"DELETE " + base + "/" + testMonNameA,
			}, srv.calls(), "a failed direct DELETE must not fall back to the name list")
		})
	}
}

// A dry run must never send the direct DELETE that the write-only-token path
// uses for a real delete.
func TestCloudMonitoringDeleteDryRunDoesNotDeleteOnForbiddenRead(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		if tc.verb != "delete" {
			continue
		}
		tc.dryRun = true
		t.Run(tc.name, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			srv.errorMessage = "missing extensions:configurations:read"
			srv.setIDStatus(tc.cloud, testMonIDConflict, http.StatusForbidden)
			setupPlatformCmdTest(t, srv.Server, "json")

			_, runErr := runMonitoringCommand(t, tc, testMonIDConflict)
			require.Error(t, runErr)
			var apiErr *httpclient.APIError
			require.ErrorAs(t, runErr, &apiErr)
			require.Equal(t, http.StatusForbidden, apiErr.StatusCode)

			base := monitoringCommandBase(t, tc)
			require.Equal(t, []string{"GET " + base + "/" + testMonIDConflict}, srv.calls(),
				"a dry run must not send DELETE")
		})
	}
}

// Only a forbidden ID lookup may take the direct-DELETE path. When the ID
// lookup is 404 and the name list is 403, the identifier is not a confirmed
// ID and the command must report the list error without sending DELETE.
func TestCloudMonitoringDeleteDoesNotDirectDeleteWhenListIsForbidden(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		if tc.verb != "delete" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			srv := newMonitoringResolutionServer(t)
			srv.errorMessage = "missing extensions:configurations:read"
			srv.setListStatus(tc.cloud, http.StatusForbidden)
			setupPlatformCmdTest(t, srv.Server, "json")

			_, runErr := runMonitoringCommand(t, tc, testMonNameA)
			require.Error(t, runErr)
			var apiErr *httpclient.APIError
			require.ErrorAs(t, runErr, &apiErr)
			require.Equal(t, http.StatusForbidden, apiErr.StatusCode)

			base := monitoringCommandBase(t, tc)
			require.Equal(t, []string{
				"GET " + base + "/" + testMonNameA,
				"GET " + base,
			}, srv.calls(), "a forbidden list is not a forbidden ID lookup")
		})
	}
}

// A failed ID lookup (authorization or server error) must reach the caller
// unchanged: no command may silently fall back to the name list or turn the
// failure into "not found".
func TestCloudMonitoringCommandsPropagateIDLookupErrors(t *testing.T) {
	for _, tc := range monitoringCommandCases() {
		for _, status := range []int{http.StatusForbidden, http.StatusInternalServerError} {
			t.Run(tc.name+"/"+http.StatusText(status), func(t *testing.T) {
				srv := newMonitoringResolutionServer(t)
				srv.errorMessage = "lookup rejected"
				srv.setIDStatus(tc.cloud, testMonNameA, status)
				setupPlatformCmdTest(t, srv.Server, "json")
				if tc.verb == "edit" {
					t.Setenv("EDITOR", noOpEditor(t))
				}

				out, runErr := runMonitoringCommand(t, tc, testMonNameA)
				require.Error(t, runErr, "stdout:\n%s", out)
				var apiErr *httpclient.APIError
				require.ErrorAs(t, runErr, &apiErr)
				require.Equal(t, status, apiErr.StatusCode)
				require.NotContains(t, strings.ToLower(runErr.Error()), "not found")

				base := monitoringCommandBase(t, tc)
				require.False(t, srv.called("GET", base), "a failed ID lookup must not list configs")
				for _, call := range srv.calls() {
					require.NotContains(t, call, "PUT ", "a failed resolution must not write")
					if tc.verb == "delete" && status == http.StatusForbidden {
						require.Contains(t, []string{
							"GET " + base + "/" + testMonNameA,
							"DELETE " + base + "/" + testMonNameA,
						}, call)
					} else {
						require.Equal(t, "GET "+base+"/"+testMonNameA, call)
					}
				}
				if tc.verb == "delete" && status == http.StatusForbidden {
					require.True(t, srv.called("DELETE", base+"/"+testMonNameA),
						"a write-only token must try the supplied identifier directly")
				}
				require.NotEmpty(t, srv.calls())
			})
		}
	}
}
