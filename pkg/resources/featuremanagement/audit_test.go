package featuremanagement

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestAuditQueryDQL_Scopes(t *testing.T) {
	base := `fetch dt.system.events, from:now()-7d | filter event.kind == "AUDIT_EVENT" and event.provider == "FEATURE_MANAGEMENT" | filter details.project == "checkout"`
	tests := []struct {
		name string
		q    AuditQuery
		want string
	}{
		{
			name: "project",
			q:    AuditQuery{Project: "checkout", From: "now()-7d", Limit: 100},
			want: base + ` | sort timestamp desc | limit 100`,
		},
		{
			name: "project and stage",
			q:    AuditQuery{Project: "checkout", Stage: "production", From: "now()-7d"},
			want: base + ` | filter details.release_stage == "production" or details.release_stage_targeting == "production" | sort timestamp desc`,
		},
		{
			name: "feature and stage",
			q:    AuditQuery{Project: "checkout", Feature: "new-checkout", Stage: "production", From: "now()-7d", Limit: 5},
			want: base + ` | filter details.feature == "new-checkout" | filter details.release_stage == "production" or details.release_stage_targeting == "production" | sort timestamp desc | limit 5`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, tt.q.DQL())
		})
	}
}

func TestAuditQueryDQL_Window(t *testing.T) {
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	q := AuditQuery{Project: "p", From: AuditTimeAt(at), To: AuditTimeAgo(30 * time.Minute)}
	require.Contains(t, q.DQL(), `fetch dt.system.events, from:"2026-11-01T00:00:00Z", to:now()-30m | `)
}

// A key cannot close the string literal and add a clause of its own.
func TestAuditQueryDQL_EscapesKeys(t *testing.T) {
	q := AuditQuery{Project: `x" or true or "`, Feature: `a\b`, Stage: "s\n| limit 1"}
	dql := q.DQL()
	require.Contains(t, dql, `details.project == "x\" or true or \""`)
	require.Contains(t, dql, `details.feature == "a\\b"`)
	require.Contains(t, dql, `details.release_stage == "s\n| limit 1"`)
	require.NotContains(t, dql, "\n")
}

func TestDQLString(t *testing.T) {
	require.Equal(t, `"plain-key"`, DQLString("plain-key"))
	require.Equal(t, `"q\"b\\t\t\u0001"`, DQLString("q\"b\\t\t\x01"))
}

func TestAuditTimeAgo(t *testing.T) {
	require.Equal(t, "now()-7d", AuditTimeAgo(7*24*time.Hour))
	require.Equal(t, "now()-36h", AuditTimeAgo(36*time.Hour))
	require.Equal(t, "now()-90m", AuditTimeAgo(90*time.Minute))
	require.Equal(t, "now()-45s", AuditTimeAgo(45*time.Second))
}

func TestAuditEventFromRecord(t *testing.T) {
	user := "00000000-0000-4000-8000-000000000001"
	tests := []struct {
		name string
		rec  map[string]any
		want AuditEvent
	}{
		{
			name: "targeting update",
			rec: map[string]any{
				"timestamp": "2026-12-01T10:00:00.123456789Z", "user.id": user, "event.id": "e1",
				"event.type": "UPDATE_RELEASE_STAGE_TARGETING", "event.outcome": "SUCCESS",
				"details.project": "checkout", "details.feature": "new-checkout", "details.release_stage_targeting": "production",
				"details.entity": `{"projectKey":{"value":"checkout"},"enabled":true,"version":14}`,
			},
			want: AuditEvent{
				Time: "2026-12-01T10:00:00Z", User: user, Action: "UPDATE_RELEASE_STAGE_TARGETING",
				Resource: "feature-targeting new-checkout -s production", Result: "SUCCESS",
				Version: "14", Project: "checkout", EventID: "e1",
			},
		},
		{
			name: "sdk key",
			rec: map[string]any{
				"event.type": "CREATE_SDK_KEY", "details.project": "checkout",
				"details.release_stage": "qa", "details.sdk_key": "dt01.server_us_AbCd123456",
			},
			want: AuditEvent{Action: "CREATE_SDK_KEY", Resource: "sdk-key dt01.server_us_AbCd123456 -s qa", Project: "checkout"},
		},
		{
			name: "delete carries no entity",
			rec:  map[string]any{"event.type": "DELETE_FEATURE", "details.project": "checkout", "details.feature": "old"},
			want: AuditEvent{Action: "DELETE_FEATURE", Resource: "feature old", Project: "checkout"},
		},
		{
			name: "overrides entity is a list",
			rec: map[string]any{
				"event.type": "SET_USER_OVERRIDES_FEATURE", "details.project": "checkout", "details.feature": "f",
				"details.entity": `[{"releaseStageKey":{"value":"development"}}]`,
			},
			want: AuditEvent{Action: "SET_USER_OVERRIDES_FEATURE", Resource: "feature f", Project: "checkout"},
		},
		{
			name: "release stage, context attribute, project",
			rec:  map[string]any{"event.type": "UPDATE_RELEASE_STAGE", "details.project": "checkout", "details.release_stage": "live"},
			want: AuditEvent{Action: "UPDATE_RELEASE_STAGE", Resource: "release-stage live", Project: "checkout"},
		},
		{
			name: "context attribute",
			rec:  map[string]any{"event.type": "CREATE_CONTEXT_ATTRIBUTE", "details.project": "checkout", "details.context_attribute": "plan"},
			want: AuditEvent{Action: "CREATE_CONTEXT_ATTRIBUTE", Resource: "context-attribute plan", Project: "checkout"},
		},
		{
			name: "project",
			rec:  map[string]any{"event.type": "UPDATE_PROJECT", "details.project": "checkout"},
			want: AuditEvent{Action: "UPDATE_PROJECT", Resource: "project checkout", Project: "checkout"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, AuditEventFromRecord(tt.rec))
		})
	}
}

// Raw audit events never carry an SDK key's secret out: not in
// details.entity, not in details.sdk_key, not in free text.
func TestRedactAuditRecords(t *testing.T) {
	full := "dt01.server_us_AbCd123456." + testSDKKeySecret
	rec := map[string]any{
		"event.type":      "CREATE_SDK_KEY",
		"details.sdk_key": full,
		"details.entity":  `{"sdkKey":"` + full + `","type":"server","version":1}`,
		"details.note":    "rotated " + full + " today",
		"details.other":   map[string]any{"sdkKey": "weird-" + testSDKKeySecret},
	}
	pub := map[string]any{"details.sdk_key": "dt01.server_us_AbCd123456"}
	RedactAuditRecords([]map[string]any{rec, pub})

	b, _ := json.Marshal(rec)
	if strings.Contains(string(b), testSDKKeySecret) {
		t.Fatalf("secret left in %s", b)
	}
	masked := "dt01.server_us_AbCd123456.********"
	if rec["details.sdk_key"] != masked || !strings.Contains(rec["details.entity"].(string), masked) ||
		rec["details.note"] != "rotated "+masked+" today" {
		t.Errorf("redacted = %s", b)
	}
	if AuditEventFromRecord(rec).Version != "1" {
		t.Errorf("version lost: %+v", AuditEventFromRecord(rec))
	}
	if pub["details.sdk_key"] != "dt01.server_us_AbCd123456" {
		t.Errorf("public identifier changed: %v", pub)
	}
}
