package cmd

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Dynatrace/dtctl/internal/auth"
	sdksettings "github.com/Dynatrace/dtctl/sdk/api/settings"
)

const settingsObjectsTestPath = "/platform/classic/environment-api/v2/settings/objects"

// runGetSettingsAgainst runs `get settings --schema <s>` through the embedding
// entrypoint against a server that answers the way the Settings API does for a
// schema with owner-based access control: without admin access it lists only
// the caller's own object; with it, every object over two pages (the caller
// holds the scope and permission), or 403 "Missing permission
// settings:objects:admin" (they do not). Like the real API, it refuses any
// other parameter next to nextPageKey, adminAccess included: the page token
// carries it. It returns the agent envelope.
func runGetSettingsAgainst(t *testing.T, adminAccess, adminGranted bool) map[string]any {
	t.Helper()
	item := func(id string) map[string]any {
		return map[string]any{"objectId": id, "schemaId": "builtin:synthetic.schema", "scope": "environment", "summary": id}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path != settingsObjectsTestPath {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		q := r.URL.Query()
		if q.Get("nextPageKey") != "" {
			for _, p := range []string{"pageSize", "schemaIds", "scopes", "fields", "adminAccess"} {
				if q.Get(p) != "" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":{"code":400,"message":"must not be used in combination with nextPageKey query parameter"}}`))
					return
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{item("theirs-2")}, "totalCount": 3})
			return
		}
		if q.Get("adminAccess") != "true" {
			_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{item("mine")}, "totalCount": 1})
			return
		}
		if !adminGranted {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Missing permission settings:objects:admin"}}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{item("mine"), item("theirs-1")}, "totalCount": 3, "nextPageKey": "page-2"})
	}))
	t.Cleanup(srv.Close)
	isolatedConfig(t, safetyLevelConfig(srv.URL, "readwrite-all"))

	argv := []string{"get", "settings", "--schema", "builtin:synthetic.schema"}
	if adminAccess {
		argv = append(argv, "--admin-access")
	}
	_, env := runAgentEnvelope(t, argv)
	return env
}

// settingsIDs returns the objectIds a successful `get settings` envelope lists.
func settingsIDs(t *testing.T, env map[string]any) []string {
	t.Helper()
	require.Equal(t, true, env["ok"], "got %v", env)
	raw, err := json.Marshal(env["result"])
	require.NoError(t, err)
	var items []struct {
		ObjectID string `json:"objectId"`
	}
	require.NoError(t, json.Unmarshal(raw, &items), "result: %s", raw)
	var ids []string
	for _, it := range items {
		ids = append(ids, it.ObjectID)
	}
	return ids
}

// TestGetSettings_AdminAccessListsEveryObject pins #873: with --admin-access
// the listing carries adminAccess=true on its first page and lists other
// users' objects too, across pages; without it, only the caller's own.
func TestGetSettings_AdminAccessListsEveryObject(t *testing.T) {
	require.Equal(t, []string{"mine"}, settingsIDs(t, runGetSettingsAgainst(t, false, true)))
	require.Equal(t, []string{"mine", "theirs-1", "theirs-2"}, settingsIDs(t, runGetSettingsAgainst(t, true, true)))
}

// A refused --admin-access names both gates of settings:objects:admin instead
// of passing the bare 403 through.
func TestGetSettings_AdminAccessDeniedIsActionable(t *testing.T) {
	e := envelopeError(t, runGetSettingsAgainst(t, true, false))
	require.Contains(t, e["message"], "Missing permission settings:objects:admin")
	require.Contains(t, e["operation"], "--admin-access")

	raw, _ := json.Marshal(e["suggestions"])
	all := string(raw)
	require.Contains(t, all, "run 'dtctl auth login' again")
	require.Contains(t, all, "--check-scopes")
	require.Contains(t, all, "ALLOW "+auth.SettingsAdminScope+";")
}

// A 403 on a run with --admin-access that names another permission is not the
// admin-access refusal, and keeps its own message.
func TestGetSettings_OtherForbiddenWithAdminAccessIsUnchanged(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"code":403,"message":"Missing permission settings:objects:read"}}`))
	}))
	t.Cleanup(srv.Close)
	isolatedConfig(t, safetyLevelConfig(srv.URL, "readwrite-all"))

	_, env := runAgentEnvelope(t, []string{"get", "settings", "--schema", "builtin:synthetic.schema", "--admin-access"})
	e := envelopeError(t, env)
	require.Contains(t, e["message"], "Missing permission settings:objects:read")
	raw, _ := json.Marshal(e)
	require.NotContains(t, string(raw), "ALLOW "+auth.SettingsAdminScope,
		"a 403 that is not the admin-access refusal must not get admin-access advice")
}

// apply's flag reaches two APIs; the refusal names the scope it is about.
func TestAdminAccessRefusal_PicksTheRefusedScope(t *testing.T) {
	scopes := []string{auth.WorkflowAdminScope, auth.SettingsAdminScope}

	scope, ok := adminAccessRefusal(errors.New("403: Missing permission settings:objects:admin"), scopes)
	require.True(t, ok)
	require.Equal(t, auth.SettingsAdminScope, scope)

	scope, ok = adminAccessRefusal(errors.New("403: Only admins can request admin access."), scopes)
	require.True(t, ok)
	require.Equal(t, auth.WorkflowAdminScope, scope)

	_, ok = adminAccessRefusal(errors.New("403: Missing permission settings:objects:write"), scopes)
	require.False(t, ok)
}

func TestSettingsAdminScopeMatchesSDK(t *testing.T) {
	require.Equal(t, sdksettings.AdminAccessScope, auth.SettingsAdminScope)
}

// Every command that reaches a settings object declares --admin-access.
func TestSettingsCommandsDeclareAdminAccess(t *testing.T) {
	for _, path := range [][]string{
		{"get", "settings"},
		{"describe", "settings"},
		{"edit", "settings"},
		{"delete", "settings"},
		{"apply"},
	} {
		cmd, _, err := rootCmd.Find(path)
		require.NoError(t, err, "%v", path)
		require.NotNil(t, cmd.Flags().Lookup("admin-access"), "%s has no --admin-access", cmd.CommandPath())
	}
}
