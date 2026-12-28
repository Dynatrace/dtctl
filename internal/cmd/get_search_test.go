package cmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// searchServer serves a fixed JSON body for every GET under prefix and records
// the query of the last request, so a test can assert what --search sent.
func searchServer(t *testing.T, prefix, body string) *url.URL {
	t.Helper()
	last := &url.URL{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, prefix) {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		*last = *r.URL
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	isolatedConfig(t, safetyLevelConfig(srv.URL, "readonly"))
	return last
}

func runGetJSON(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(append(args, "-o", "json", "--no-agent"), RunOptions{Stdout: &stdout, Stderr: &stderr})
	require.Equal(t, 0, code, stderr.String())
	return stdout.String()
}

// TestGetUsersSearchSendsPartialString: --search on get users is the IAM API's
// partialString, the server-side substring match.
func TestGetUsersSearchSendsPartialString(t *testing.T) {
	last := searchServer(t, "/platform/iam/v1/organizational-levels/environment/",
		`{"results":[{"uid":"u-1","email":"john@example.invalid"}],"totalCount":1}`)
	out := runGetJSON(t, "get", "users", "--search", "john")
	require.True(t, strings.HasSuffix(last.Path, "/users"), last.Path)
	require.Equal(t, "john", last.Query().Get("partialString"))
	require.Contains(t, out, "john@example.invalid")
}

// TestGetGroupsSearchSendsPartialGroupName: --search on get groups is the IAM
// API's partialGroupName.
func TestGetGroupsSearchSendsPartialGroupName(t *testing.T) {
	last := searchServer(t, "/platform/iam/v1/organizational-levels/environment/",
		`{"results":[{"uuid":"g-1","groupName":"admins","type":"LOCAL"}],"totalCount":1}`)
	out := runGetJSON(t, "get", "groups", "--search", "admin")
	require.True(t, strings.HasSuffix(last.Path, "/groups"), last.Path)
	require.Equal(t, "admin", last.Query().Get("partialGroupName"))
	require.Contains(t, out, "admins")
}

// TestGetHubExtensionsSearchFiltersResults: the Hub API has no server-side
// filter, so --search narrows the fetched list case-insensitively by id, name
// or description.
func TestGetHubExtensionsSearchFiltersResults(t *testing.T) {
	searchServer(t, "/platform/hub/v1/catalog/extensions", `{"items":[
		{"id":"com.dynatrace.extension.kafka","name":"Apache Kafka"},
		{"id":"com.dynatrace.extension.redis","name":"Redis","description":"In-memory store"},
		{"id":"com.dynatrace.extension.msk","name":"Amazon MSK","description":"Managed KAFKA"}
	],"totalCount":3}`)
	out := runGetJSON(t, "get", "hub-extensions", "--search", "Kafka")
	require.Contains(t, out, "extension.kafka")
	require.Contains(t, out, "extension.msk")
	require.NotContains(t, out, "extension.redis")

	all := runGetJSON(t, "get", "hub-extensions")
	require.Contains(t, all, "extension.redis")
}
