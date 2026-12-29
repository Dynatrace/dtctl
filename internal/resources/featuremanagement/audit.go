package featuremanagement

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
)

// KindAuditEvent names a Feature Management audit event in the agent envelope.
const KindAuditEvent = Group + "/audit-event"

// AuditDefaultLimit is how many events `history fm` shows without --limit.
const AuditDefaultLimit = 100

// AuditQuery is what `history fm` asks Grail for. Feature Management writes one
// AUDIT_EVENT per successful write to dt.system.events (event.provider
// FEATURE_MANAGEMENT). The touched resource is in details.*: details.project,
// details.feature, details.release_stage (stages, SDK keys),
// details.release_stage_targeting (a feature's targeting in a stage),
// details.context_attribute, details.sdk_key, details.change_request_bundle.
// details.entity holds the written object as JSON (absent on deletes).
type AuditQuery struct {
	Project string
	Feature string
	Stage   string
	From    string // DQL timestamp expression (AuditTimeAgo, AuditTimeAt)
	To      string // empty means now
	Limit   int    // 0 means no limit
}

// DQL returns the query on one line, pasteable into `dtctl query '...'`.
func (q AuditQuery) DQL() string {
	fetch := "fetch dt.system.events"
	if q.From != "" {
		fetch += ", from:" + q.From
	}
	if q.To != "" {
		fetch += ", to:" + q.To
	}
	parts := []string{
		fetch,
		`filter event.kind == "AUDIT_EVENT" and event.provider == "FEATURE_MANAGEMENT"`,
		"filter details.project == " + DQLString(q.Project),
	}
	if q.Feature != "" {
		parts = append(parts, "filter details.feature == "+DQLString(q.Feature))
	}
	if q.Stage != "" {
		s := DQLString(q.Stage)
		parts = append(parts, "filter details.release_stage == "+s+" or details.release_stage_targeting == "+s)
	}
	parts = append(parts, "sort timestamp desc")
	if q.Limit > 0 {
		parts = append(parts, "limit "+strconv.Itoa(q.Limit))
	}
	return strings.Join(parts, " | ")
}

// DQLString quotes s as a DQL string literal.
func DQLString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
				continue
			}
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// AuditTimeAgo is the DQL expression for d before now, in the largest whole unit.
func AuditTimeAgo(d time.Duration) string {
	switch {
	case d%(24*time.Hour) == 0:
		return "now()-" + strconv.FormatInt(int64(d/(24*time.Hour)), 10) + "d"
	case d%time.Hour == 0:
		return "now()-" + strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return "now()-" + strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	default:
		return "now()-" + strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
}

// AuditTimeAt is the DQL expression for an absolute time.
func AuditTimeAt(t time.Time) string { return DQLString(t.UTC().Format(time.RFC3339)) }

// AuditEvent is one table row. USER holds the ID; cmd swaps in a name.
type AuditEvent struct {
	Time     string `json:"time" yaml:"time" table:"TIME"`
	User     string `json:"user" yaml:"user" table:"USER"`
	Action   string `json:"action" yaml:"action" table:"ACTION"`
	Resource string `json:"resource" yaml:"resource" table:"RESOURCE"`
	Result   string `json:"result" yaml:"result" table:"RESULT"`
	Version  string `json:"version,omitempty" yaml:"version,omitempty" table:"VERSION,wide"`
	Project  string `json:"project,omitempty" yaml:"project,omitempty" table:"PROJECT,wide"`
	EventID  string `json:"eventId,omitempty" yaml:"eventId,omitempty" table:"EVENT-ID,wide"`
}

// AuditEventFromRecord maps one dt.system.events record to its row.
func AuditEventFromRecord(rec map[string]any) AuditEvent {
	return AuditEvent{
		Time:     auditTime(recordString(rec, "timestamp")),
		User:     recordString(rec, "user.id"),
		Action:   recordString(rec, "event.type"),
		Resource: auditResource(rec),
		Result:   recordString(rec, "event.outcome"),
		Version:  auditVersion(recordString(rec, "details.entity")),
		Project:  recordString(rec, "details.project"),
		EventID:  recordString(rec, "event.id"),
	}
}

func auditResource(rec map[string]any) string {
	feature := recordString(rec, "details.feature")
	switch {
	case recordString(rec, "details.release_stage_targeting") != "" && feature != "":
		return "feature-targeting " + feature + " -s " + recordString(rec, "details.release_stage_targeting")
	case recordString(rec, "details.sdk_key") != "":
		return "sdk-key " + recordString(rec, "details.sdk_key") + " -s " + recordString(rec, "details.release_stage")
	case feature != "":
		return "feature " + feature
	case recordString(rec, "details.release_stage") != "":
		return "release-stage " + recordString(rec, "details.release_stage")
	case recordString(rec, "details.context_attribute") != "":
		return "context-attribute " + recordString(rec, "details.context_attribute")
	case recordString(rec, "details.change_request_bundle") != "":
		return "change-request-bundle " + recordString(rec, "details.change_request_bundle")
	case recordString(rec, "details.project") != "":
		return "project " + recordString(rec, "details.project")
	}
	return recordString(rec, "resource")
}

func auditVersion(entity string) string {
	if entity == "" {
		return ""
	}
	var obj struct {
		Version json.Number `json:"version"`
	}
	if err := json.Unmarshal([]byte(entity), &obj); err != nil {
		return ""
	}
	return obj.Version.String()
}

func auditTime(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}

func recordString(rec map[string]any, key string) string {
	switch v := rec[key].(type) {
	case nil:
		return ""
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// auditSDKKeyPattern finds an SDK key with its secret,
// {token}.{platform}_{geo}_{publicRandom}.{secret}, inside any text.
var auditSDKKeyPattern = regexp.MustCompile(`\bdt0[0-9]\.[A-Za-z0-9_]+\.[A-Za-z0-9_-]+`)

// RedactAuditRecords masks SDK key secrets in raw audit records in place, so
// history fm never shows more of a key than get fm sdk-keys does.
// details.entity is the written object as JSON, which for an SDK key write
// may be the key itself. Members named sdkKey or sdk_key are masked whatever
// their shape, and any value that looks like a key is masked wherever it is.
func RedactAuditRecords(records []map[string]any) {
	for _, rec := range records {
		for k, v := range rec {
			rec[k] = redactAuditValue(k, v)
		}
	}
}

func redactAuditValue(name string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, e := range t {
			t[k] = redactAuditValue(k, e)
		}
		return t
	case []any:
		for i, e := range t {
			t[i] = redactAuditValue("", e)
		}
		return t
	case string:
		if isSDKKeyMember(name) {
			if m := sdkfm.MaskSDKKey(t); m != "" {
				return m
			}
			if t == "" || (strings.Count(t, ".") == 1 && sdkfm.SDKKeyPublicID(t+".x") == t) {
				return t // a public identifier alone carries no secret
			}
			return redactedSDKKey
		}
		// A JSON document in a string, such as details.entity.
		if s := strings.TrimSpace(t); strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
			var doc any
			if json.Unmarshal([]byte(s), &doc) == nil {
				before, _ := json.Marshal(doc)
				after, err := json.Marshal(redactAuditValue("", doc))
				if err == nil && string(after) != string(before) {
					return string(after)
				}
			}
		}
		return auditSDKKeyPattern.ReplaceAllStringFunc(t, func(k string) string {
			if m := sdkfm.MaskSDKKey(k); m != "" {
				return m
			}
			return redactedSDKKey
		})
	}
	return v
}

func isSDKKeyMember(name string) bool {
	n := strings.ToLower(name)
	return n == "sdkkey" || n == "sdk_key" || strings.HasSuffix(n, ".sdk_key") || strings.HasSuffix(n, ".sdkkey")
}
