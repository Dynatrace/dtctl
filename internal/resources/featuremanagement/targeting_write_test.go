package featuremanagement

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Dynatrace/dtctl/internal/client"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

var testNow = time.Date(2026, 11, 24, 21, 0, 0, 0, time.UTC)

func TestParseTimeSpec(t *testing.T) {
	tests := []struct {
		in, want, wantErr string
	}{
		{in: "now", want: "2026-11-24T21:00:00Z"},
		{in: "+30m", want: "2026-11-24T21:30:00Z"},
		{in: "+1d", want: "2026-11-25T21:00:00Z"},
		{in: "+2w", want: "2026-12-08T21:00:00Z"},
		{in: "+1mo", want: "2026-12-24T21:00:00Z"},
		{in: "+1y", want: "2027-11-24T21:00:00Z"},
		{in: "+1x", wantErr: "invalid time"},
		{in: "+100y", want: "2126-11-24T21:00:00Z"},
		{in: "+101y", wantErr: "more than 100 years"},
		{in: "+1201mo", wantErr: "more than 100 years"},
		{in: "+9999999999999w", wantErr: "more than 100 years"},
		{in: "+106752d", wantErr: "more than 100 years"},
		{in: "2026-12-01T09:00Z", want: "2026-12-01T09:00:00Z"},
		{in: "2026-12-01T10:00+01:00", want: "2026-12-01T09:00:00Z"},
		{in: "2026-12-01T09:00:30Z", want: "2026-12-01T09:00:30Z"},
		{in: "1796115600", want: "2026-12-01T09:00:00Z"},
		{in: "1796115600000", wantErr: "looks like milliseconds"},
		{in: "2026-12-01T09:00", wantErr: "has no zone"},
		{in: "tomorrow", wantErr: "invalid time"},
	}
	for _, tt := range tests {
		got, err := ParseTimeSpec(tt.in, testNow)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ParseTimeSpec(%q) err = %v, want %q", tt.in, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got.Format(time.RFC3339) != tt.want {
			t.Errorf("ParseTimeSpec(%q) = %v, %v; want %s", tt.in, got, err, tt.want)
		}
	}
}

// A month offset keeps the day of the month, or takes the last day of a
// shorter month instead of running into the next one.
func TestParseTimeSpecCalendarClamp(t *testing.T) {
	tests := []struct {
		now      time.Time
		in, want string
	}{
		{time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC), "+1mo", "2026-02-28T10:00:00Z"},
		{time.Date(2028, 1, 31, 10, 0, 0, 0, time.UTC), "+1mo", "2028-02-29T10:00:00Z"},
		{time.Date(2026, 3, 31, 10, 0, 0, 0, time.UTC), "+1mo", "2026-04-30T10:00:00Z"},
		{time.Date(2026, 1, 31, 10, 0, 0, 0, time.UTC), "+2mo", "2026-03-31T10:00:00Z"},
		{time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC), "+3mo", "2027-02-28T10:00:00Z"},
		{time.Date(2028, 2, 29, 10, 0, 0, 0, time.UTC), "+1y", "2029-02-28T10:00:00Z"},
		{time.Date(2028, 2, 29, 10, 0, 0, 0, time.UTC), "+4y", "2032-02-29T10:00:00Z"},
	}
	for _, tt := range tests {
		got, err := ParseTimeSpec(tt.in, tt.now)
		if err != nil || got.Format(time.RFC3339) != tt.want {
			t.Errorf("ParseTimeSpec(%q) at %s = %v, %v; want %s", tt.in, tt.now.Format(time.RFC3339), got, err, tt.want)
		}
	}
}

func TestParseConditionExpr(t *testing.T) {
	for _, bad := range []struct{ in, wantErr string }{
		{"targetingKey", "want '<context-key> <operator> <values>'"},
		{"targetingKey == a", "unknown operator"},
		{"plan empty x", "takes no values"},
		{"plan =", "needs at least one value"},
		{"d between 1", "takes 2 value(s)"},
		{"n > 1,2", "takes 1 value(s)"},
		{"k = a,,b", "empty value"},
	} {
		if _, err := ParseConditionExpr(bad.in); err == nil || !strings.Contains(err.Error(), bad.wantErr) {
			t.Errorf("ParseConditionExpr(%q) err = %v, want %q", bad.in, err, bad.wantErr)
		}
	}
	for _, tt := range []struct{ in, key, op, values string }{
		{"targetingKey = user-1, user-2", "targetingKey", "=", "user-1|user-2"},
		// Symbolic operators need no spaces; the two-character ones win.
		{"targetingKey=user1,user2,user3", "targetingKey", "=", "user1|user2|user3"},
		{"country!=us", "country", "!=", "us"},
		{"app.version>=2.3.0", "app.version", ">=", "2.3.0"},
		{"n<=5", "n", "<=", "5"},
		{"app.version^1.2.0", "app.version", "^", "1.2.0"},
		{"plan.tier= pro, enterprise", "plan.tier", "=", "pro|enterprise"},
		// Word operators with spaces, including the negated ones.
		{"city contains new york", "city", "contains", "new york"},
		{`country = "us and ca"`, "country", "=", "us and ca"},
		{"brand = sandy andersen", "brand", "=", "sandy andersen"},
		{"plan !exists", "plan", "!exists", ""},
		{"d between 2026-01-01T00:00Z,2026-02-01T00:00Z", "d", "between", "2026-01-01T00:00Z|2026-02-01T00:00Z"},
		// Quoted values hold commas, quotes, backslashes and edge spaces.
		{`city = "Paris, TX",Austin`, "city", "=", "Paris, TX|Austin"},
		{`k = "say \"hi\"" , " padded "`, "k", "=", `say "hi"| padded `},
		{`k = "a\\b",""`, "k", "=", `a\b|`},
		{`k="x"`, "k", "=", "x"},
	} {
		e, err := ParseConditionExpr(tt.in)
		if err != nil || e.ContextKey != tt.key || e.Operator != tt.op || strings.Join(e.Values, "|") != tt.values {
			t.Errorf("ParseConditionExpr(%q) = %+v, %v", tt.in, e, err)
		}
	}
	for _, bad := range []struct{ in, wantErr string }{
		{"countrycontainsus", "want '<context-key> <operator> <values>'"},
		{"k containsx", "unknown operator"},
		{"k=!exists", "unknown operator"},
		{`k = "open`, "unterminated quoted value"},
		{`k = "a"b`, "followed by a comma or the end"},
		{`k = a"b`, "quote the whole value"},
		{`k = "a\nb"`, "escapes only"},
		{"k = a,", "empty value"},
		{"country != us and targetingKey starts-with qa-", "each one is its own --condition flag (--condition 'country != us' --condition 'targetingKey starts-with qa-')"},
		{"country = us AND ca", "quote it"},
	} {
		if _, err := ParseConditionExpr(bad.in); err == nil || !strings.Contains(err.Error(), bad.wantErr) {
			t.Errorf("ParseConditionExpr(%q) err = %v, want %q", bad.in, err, bad.wantErr)
		}
	}
}

// What get and describe print parses back to the same condition.
func TestFormatConditionRoundTrips(t *testing.T) {
	for _, values := range [][]any{
		{"plain", "two words"},
		{"Paris, TX", `say "hi"`, ` padded `, "", `back\slash`},
		{"\u00a0x", "x\v", "\u2003pad"},
	} {
		c := TargetingCondition{ValueType: "STRING", ContextKey: "city", Operator: "IS", Values: values}
		text := FormatCondition(c)
		e, err := ParseConditionExpr(text)
		if err != nil {
			t.Fatalf("ParseConditionExpr(%q): %v", text, err)
		}
		for i, v := range values {
			if e.Values[i] != v {
				t.Errorf("%q: value %d = %q, want %q", text, i, e.Values[i], v)
			}
		}
	}
	if got := FormatCondition(TargetingCondition{ContextKey: "country", Operator: "IS", Values: []any{"us and ca"}}); got != `country = "us and ca"` {
		t.Errorf("a value with spaces was not quoted: %s", got)
	}
	if got := FormatCondition(TargetingCondition{ContextKey: "targetingKey", Operator: "IS", Values: []any{"user-1", "user-2"}}); got != "targetingKey = user-1,user-2" {
		t.Errorf("plain values were quoted: %s", got)
	}
}

func TestParseConditionSelector(t *testing.T) {
	for _, tt := range []struct{ in, key, op, values string }{
		{"country", "country", "", ""},
		{"targetingKey !=", "targetingKey", "!=", ""},
		{"targetingKey!=", "targetingKey", "!=", ""},
		{"plan exists", "plan", "exists", ""},
		{`city = "Paris, TX"`, "city", "=", "Paris, TX"},
	} {
		e, err := ParseConditionSelector(tt.in)
		if err != nil || e.ContextKey != tt.key || e.Operator != tt.op || strings.Join(e.Values, "|") != tt.values {
			t.Errorf("ParseConditionSelector(%q) = %+v, %v", tt.in, e, err)
		}
	}
}

func TestTypedCondition(t *testing.T) {
	types := ContextKeyTypes{"n": "NUMBER", "b": "BOOLEAN", "d": "DATE_TIME", "v": "SEM_VER", "s": "STRING"}
	tests := []struct {
		expr    string
		want    string // JSON of the condition
		wantErr string
	}{
		{expr: "targetingKey = u1,u2", want: `{"valueType":"STRING","contextKey":"targetingKey","operator":"IS","values":["u1","u2"]}`},
		{expr: "n >= 2.5", want: `{"valueType":"NUMBER","contextKey":"n","operator":"GREATER_THAN_OR_EQUAL","values":[2.5]}`},
		{expr: "b = true", want: `{"valueType":"BOOLEAN","contextKey":"b","operator":"IS","values":[true]}`},
		{expr: "d after 2026-01-01T00:00Z", want: `{"valueType":"DATE_TIME","contextKey":"d","operator":"AFTER","values":["1767225600"]}`},
		{expr: "v ^ 2.0.0", want: `{"valueType":"SEM_VER","contextKey":"v","operator":"MATCHES_MAJOR","values":["2.0.0"]}`},
		{expr: "s exists", want: `{"valueType":"STRING","contextKey":"s","operator":"EXISTS"}`},
		{expr: "n contains 1", wantErr: "operator contains does not apply to n (a NUMBER)"},
		{expr: "b = maybe", wantErr: `"maybe" is not true or false`},
		{expr: "n = x", wantErr: `"x" is not a number`},
		{expr: "n = 9007199254740991", want: `{"valueType":"NUMBER","contextKey":"n","operator":"IS","values":[9007199254740991]}`},
		{expr: "n = 9007199254740993", wantErr: "outside the range a feature flag number can hold exactly"},
		{expr: "nope = x", wantErr: `context key "nope" is not a context attribute of project "checkout"`},
	}
	for _, tt := range tests {
		e, err := ParseConditionExpr(tt.expr)
		if err != nil {
			t.Fatalf("ParseConditionExpr(%q): %v", tt.expr, err)
		}
		c, err := types.TypedCondition("checkout", e, testNow)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("TypedCondition(%q) err = %v, want %q", tt.expr, err, tt.wantErr)
			}
			continue
		}
		got, _ := json.Marshal(c)
		if err != nil || string(got) != tt.want {
			t.Errorf("TypedCondition(%q) = %s, %v; want %s", tt.expr, got, err, tt.want)
		}
	}
}

func TestParseServe(t *testing.T) {
	variants := []Variant{{Key: "baseline"}, {Key: "variation-a"}}
	if got, err := ParseServe("variation-a", variants); err != nil || len(got) != 1 || got[0].Percentage != 100 {
		t.Errorf("single = %+v, %v", got, err)
	}
	if got, err := ParseServe("baseline=100", variants); err != nil || len(got) != 1 || got[0].VariantKey != "baseline" {
		t.Errorf("one variant at 100%% = %+v, %v", got, err)
	}
	for _, bad := range []struct{ in, wantErr string }{
		{"other", `unknown variant "other": the feature's variants are baseline, variation-a`},
		{"baseline=50,variation-a=50", "variant splits aren't supported by the service yet"},
		{"baseline=50", "variant splits aren't supported by the service yet"},
		{"baseline=x", "must be a number from 0 to 100"},
	} {
		if _, err := ParseServe(bad.in, variants); err == nil || !strings.Contains(err.Error(), bad.wantErr) {
			t.Errorf("ParseServe(%q) err = %v, want %q", bad.in, err, bad.wantErr)
		}
	}
}

func TestParseRollout(t *testing.T) {
	r, err := ParseRollout([]string{"now=10", "+1d=50,linear", "2026-11-27T21:00Z=100"}, testNow)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Steps) != 3 || r.Steps[1].Transition != sdkfm.RolloutTransitionLinear || !r.Steps[0].EffectiveTime.Equal(testNow) || r.Steps[2].Percentage != 100 {
		t.Errorf("steps = %+v", r.Steps)
	}
	for _, bad := range []struct {
		in      []string
		wantErr string
	}{
		{[]string{"now"}, "want <time>=<percent>"},
		{[]string{"+1d=10", "now=20"}, "time order"},
		{[]string{"now=10,smooth"}, "must be linear or step"},
		{[]string{"now=120"}, "from 0 to 100"},
	} {
		if _, err := ParseRollout(bad.in, testNow); err == nil || !strings.Contains(err.Error(), bad.wantErr) {
			t.Errorf("ParseRollout(%q) err = %v, want %q", bad.in, err, bad.wantErr)
		}
	}
}

func TestResolveRulePosition(t *testing.T) {
	rules := []TargetingRule{{ID: "6f1c2b9e-1"}, {ID: "a93d07e1-2"}, {ID: "a93d0999-3"}}
	tests := []struct {
		in      string
		want    int
		wantErr string
	}{
		{in: "1", want: 0},
		{in: "3", want: 2},
		{in: "0", wantErr: "positions are 1 to 3"},
		{in: "4", wantErr: "positions are 1 to 3"},
		{in: "6F1C", want: 0},
		{in: "a93d07e1", want: 1},
		{in: "a93d0", wantErr: "ambiguous"},
		{in: "ffff", wantErr: `no rule has id "ffff"`},
	}
	for _, tt := range tests {
		got, err := ResolveRulePosition(rules, tt.in)
		if tt.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("ResolveRulePosition(%q) err = %v, want %q", tt.in, err, tt.wantErr)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("ResolveRulePosition(%q) = %d, %v; want %d", tt.in, got, err, tt.want)
		}
	}
}

// A plain number stays a position; one that is out of range but starts a
// rule id says so, and a full id or a prefix with a non-digit is an id.
func TestResolveRulePositionDigitPrefix(t *testing.T) {
	id := "49060335-ab12-4562-b3fc-2c963f66afa6"
	rules := []TargetingRule{{ID: "6f1c2b9e-1"}, {ID: id}}
	_, err := ResolveRulePosition(rules, "49060335")
	want := `position 49060335 is out of range: positions run 1..2; "49060335" looks like the start of rule id 49060335-a..., so pass more of the id (or the full id)`
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
	for _, in := range []string{id, ShortRuleID(id)} {
		if got, err := ResolveRulePosition(rules, in); err != nil || got != 1 {
			t.Errorf("ResolveRulePosition(%q) = %d, %v; want 1", in, got, err)
		}
	}
}

// fakeStage is a stateful Feature Management backend holding one feature's
// targeting in one stage. It enforces optimistic locking like the service.
type fakeStage struct {
	t        *testing.T
	ft       sdkfm.FeatureTargetingDetails
	puts     []map[string]any
	conflict int // answer this many PUTs with 409 after moving the version on
	// concurrent is the other writer behind each of those 409s.
	concurrent func(*sdkfm.FeatureTargetingDetails)
	attrs      []sdkfm.ContextAttributeDetails
}

const writeFeaturePath = sdkfm.BasePath + "/projects/checkout/features/new-checkout"

func newFakeStage(t *testing.T, rules string) (*fakeStage, *Handler) {
	t.Helper()
	fs := &fakeStage{t: t, attrs: []sdkfm.ContextAttributeDetails{
		{Key: "account-id", ContextKey: "account.id", Type: "STRING"},
		{Key: "app-version", ContextKey: "app.version", Type: "SEM_VER"},
	}}
	raw := `{"projectKey":"checkout","featureKey":"new-checkout","releaseStageKey":"production","enabled":true,"version":4,"targeting":{"rules":` + rules + `}}`
	if err := json.Unmarshal([]byte(raw), &fs.ft); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(writeFeaturePath, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.FeatureDetails{ProjectKey: "checkout", Key: "new-checkout",
			Variants: []sdkfm.Variant{{Key: "baseline"}, {Key: "variation-a"}}})
	})
	mux.HandleFunc(sdkfm.BasePath+"/projects/checkout/context-attributes", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(sdkfm.ContextAttributeList{Items: fs.attrs})
	})
	mux.HandleFunc(writeFeaturePath+"/release-stage-targeting/production", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			_ = json.NewEncoder(w).Encode(fs.ft)
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			var sent map[string]any
			_ = json.Unmarshal(body, &sent)
			fs.puts = append(fs.puts, sent)
			if fs.conflict > 0 {
				fs.conflict--
				fs.ft.Version++
				if fs.concurrent != nil {
					fs.concurrent(&fs.ft)
				}
			}
			if r.URL.Query().Get("optimistic-locking-version") != strconv.Itoa(fs.ft.Version) {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":409,"message":"Optimistic locking failed"}}`))
				return
			}
			var upd sdkfm.FeatureTargetingUpdate
			_ = json.Unmarshal(body, &upd)
			for i := range upd.Targeting.Rules {
				if upd.Targeting.Rules[i].ID == "" {
					upd.Targeting.Rules[i].ID = "new00000-" + strconv.Itoa(len(fs.puts))
				}
			}
			fs.ft.Enabled, fs.ft.Targeting = upd.Enabled, upd.Targeting
			fs.ft.Version++
			_ = json.NewEncoder(w).Encode(fs.ft)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := client.NewForTesting(srv.URL, "test-token")
	if err != nil {
		t.Fatal(err)
	}
	return fs, NewHandler(c)
}

const twoRules = `[
 {"id":"6f1c2b9e-0001","conditions":[{"valueType":"STRING","contextKey":"targetingKey","operator":"IS","values":["user-1","user-2"]}],
  "serve":[{"variantKey":"variation-a","percentage":100}],"futureField":"kept"},
 {"id":"a93d07e1-0002","conditions":[],"serve":[{"variantKey":"baseline","percentage":100}]}]`

func str(s string) *string { return &s }

func rulesOf(t *testing.T, put map[string]any) []map[string]any {
	t.Helper()
	targeting, _ := put["targeting"].(map[string]any)
	list, _ := targeting["rules"].([]any)
	out := make([]map[string]any, len(list))
	for i, r := range list {
		out[i], _ = r.(map[string]any)
	}
	return out
}

func TestCreateTargetingRule_InsertsKeepingIDsAndUnknownFields(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	res, err := h.CreateTargetingRule("checkout", "new-checkout", "production", RuleSpec{
		Position:   1,
		Variant:    str("variation-a"),
		Conditions: []string{"account.id = acct-1,acct-2", "app.version >= 2.3.0"},
		Rollout:    []string{"now=10", "+7d=100,linear"},
	}, TargetingWriteOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Position != 0 || res.RuleID == "" {
		t.Errorf("result = %+v", res)
	}
	if len(fs.puts) != 1 {
		t.Fatalf("puts = %d", len(fs.puts))
	}
	rules := rulesOf(t, fs.puts[0])
	if len(rules) != 3 {
		t.Fatalf("rules = %v", rules)
	}
	if _, has := rules[0]["id"]; has {
		t.Errorf("new rule was sent with an id: %v", rules[0])
	}
	if rules[1]["id"] != "6f1c2b9e-0001" || rules[1]["futureField"] != "kept" || rules[2]["id"] != "a93d07e1-0002" {
		t.Errorf("existing rules changed: %v", rules[1:])
	}
	if fs.puts[0]["enabled"] != true {
		t.Errorf("enabled = %v", fs.puts[0]["enabled"])
	}
}

func TestCreateTargetingRule_ValidatesBeforeWriting(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	for _, spec := range []RuleSpec{
		{Variant: str("nope")},
		{Variant: str("baseline"), Conditions: []string{"plan.tier = pro"}},
		{Variant: str("baseline"), Position: 9},
		{Variant: str("baseline"), BucketingKey: str("org.id")},
	} {
		if _, err := h.CreateTargetingRule("checkout", "new-checkout", "production", spec, TargetingWriteOptions{Now: testNow}); err == nil {
			t.Errorf("spec %+v: expected an error", spec)
		}
	}
	if len(fs.puts) != 0 {
		t.Errorf("an invalid rule was written: %v", fs.puts)
	}
}

func TestUpdateTargetingRule_ConditionAddRemove(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	res, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", RuleSpec{
		Rule:                  "6f1c",
		AddConditionValues:    []string{"targetingKey = user-3,user-2"},
		RemoveConditionValues: []string{"targetingKey = user-1"},
	}, TargetingWriteOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Position != 0 || res.RuleID != "6f1c2b9e-0001" {
		t.Errorf("result = %+v", res)
	}
	cond := rulesOf(t, fs.puts[0])[0]["conditions"].([]any)[0].(map[string]any)
	if got := cond["values"].([]any); len(got) != 2 || got[0] != "user-2" || got[1] != "user-3" {
		t.Errorf("values = %v, want [user-2 user-3]", got)
	}
}

func TestUpdateTargetingRule_RemovingLastValueRemovesCondition(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	if _, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", RuleSpec{
		Rule:                  "1",
		RemoveConditionValues: []string{"targetingKey = user-1,user-2"},
	}, TargetingWriteOptions{Now: testNow}); err != nil {
		t.Fatal(err)
	}
	if conds := rulesOf(t, fs.puts[0])[0]["conditions"]; conds != nil {
		t.Errorf("conditions = %v, want none", conds)
	}
}

func TestUpdateTargetingRule_MoveAndShadowWarning(t *testing.T) {
	_, h := newFakeStage(t, twoRules)
	res, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", RuleSpec{Rule: "2", MoveTo: 1}, TargetingWriteOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if res.Position != 0 || res.Targeting.Targeting.Rules[0].ID != "a93d07e1-0002" {
		t.Errorf("result = %+v", res)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "rule 2 will not be evaluated: rule 1 matches all requests" {
		t.Errorf("warnings = %v", res.Warnings)
	}
}

func TestUpdateTargetingRule_RollbackIsANoOpWhenAlreadyAtZero(t *testing.T) {
	fs, h := newFakeStage(t, `[{"id":"r1","serve":[{"variantKey":"baseline","percentage":100}],
	  "rollout":{"steps":[{"effectiveTime":"2026-11-20T00:00:00Z","percentage":0}]}}]`)
	res, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", RuleSpec{Rule: "r1", Rollout: []string{"now=0"}}, TargetingWriteOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	if res.Changed || len(fs.puts) != 0 {
		t.Errorf("changed = %v, puts = %d; want a no-op", res.Changed, len(fs.puts))
	}
}

func TestSetTargetingEnabled(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	res, err := h.SetTargetingEnabled("checkout", "new-checkout", "production", true, TargetingWriteOptions{})
	if err != nil || res.Changed || len(fs.puts) != 0 {
		t.Fatalf("enable an enabled stage: changed = %v, puts = %d, err = %v", res != nil && res.Changed, len(fs.puts), err)
	}
	res, err = h.SetTargetingEnabled("checkout", "new-checkout", "production", false, TargetingWriteOptions{})
	if err != nil || !res.Changed {
		t.Fatalf("disable: %+v, %v", res, err)
	}
	if fs.puts[0]["enabled"] != false || len(rulesOf(t, fs.puts[0])) != 2 {
		t.Errorf("sent = %v", fs.puts[0])
	}
}

func TestClearAndDeleteTargetingRules(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	res, err := h.DeleteTargetingRule("checkout", "new-checkout", "production", "a93d", TargetingWriteOptions{})
	if err != nil || res.RuleID != "a93d07e1-0002" || res.Removed != 1 {
		t.Fatalf("delete: %+v, %v", res, err)
	}
	res, err = h.ClearTargetingRules("checkout", "new-checkout", "production", TargetingWriteOptions{})
	if err != nil || res.Removed != 1 || !res.Changed {
		t.Fatalf("clear: %+v, %v", res, err)
	}
	last := fs.puts[len(fs.puts)-1]
	if fs, ok := last["targeting"].(map[string]any)["rules"].([]any); !ok || len(fs) != 0 {
		t.Errorf("rules sent = %v, want an empty list", last["targeting"])
	}
	if last["enabled"] != true {
		t.Errorf("clear changed enabled: %v", last["enabled"])
	}
	res, err = h.ClearTargetingRules("checkout", "new-checkout", "production", TargetingWriteOptions{})
	if err != nil || res.Changed {
		t.Errorf("clearing an empty stage: %+v, %v", res, err)
	}
}

func TestWriteTargeting_RetriesOnceOnConflict(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	fs.conflict = 1
	res, err := h.SetTargetingEnabled("checkout", "new-checkout", "production", false, TargetingWriteOptions{})
	if err != nil || !res.Changed || len(fs.puts) != 2 {
		t.Fatalf("result = %+v, err = %v, puts = %d; want a retried write", res, err, len(fs.puts))
	}

	fs, h = newFakeStage(t, twoRules)
	fs.conflict = 2
	_, err = h.SetTargetingEnabled("checkout", "new-checkout", "production", false, TargetingWriteOptions{})
	if !errors.Is(err, httpclient.ErrConflict) || !strings.Contains(err.Error(), "changed since it was read; re-run to retry") {
		t.Errorf("err = %v, want a conflict after one retry", err)
	}
	if len(fs.puts) != 2 {
		t.Errorf("puts = %d, want 2", len(fs.puts))
	}
}

// A numeric <rule> names a rule on the first read: when another writer
// inserts a rule ahead of it before the write, the retry still changes that
// rule, and fails when that rule is gone.
func TestWriteTargeting_RetryKeepsTheRuleThePositionNamed(t *testing.T) {
	insertFirst := func(ft *sdkfm.FeatureTargetingDetails) {
		ft.Targeting.Rules = append([]sdkfm.TargetingRule{{ID: "c0ffee00-0003"}}, ft.Targeting.Rules...)
	}
	ids := func(fs *fakeStage) []string {
		var out []string
		for _, r := range fs.ft.Targeting.Rules {
			out = append(out, r.ID)
		}
		return out
	}

	fs, h := newFakeStage(t, twoRules)
	fs.conflict, fs.concurrent = 1, insertFirst
	name := "renamed"
	if _, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", RuleSpec{Rule: "2", Name: &name}, TargetingWriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if r := fs.ft.Targeting.Rules[2]; r.ID != "a93d07e1-0002" || r.Name != name {
		t.Errorf("update after a concurrent insert changed the wrong rule: %+v", fs.ft.Targeting.Rules)
	}

	fs, h = newFakeStage(t, twoRules)
	fs.conflict, fs.concurrent = 1, insertFirst
	if _, err := h.DeleteTargetingRule("checkout", "new-checkout", "production", "2", TargetingWriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := ids(fs); len(got) != 2 || got[0] != "c0ffee00-0003" || got[1] != "6f1c2b9e-0001" {
		t.Errorf("delete after a concurrent insert left %v", got)
	}

	fs, h = newFakeStage(t, twoRules)
	fs.conflict = 1
	fs.concurrent = func(ft *sdkfm.FeatureTargetingDetails) { ft.Targeting.Rules = ft.Targeting.Rules[:1] }
	_, err := h.DeleteTargetingRule("checkout", "new-checkout", "production", "2", TargetingWriteOptions{})
	if err == nil || !strings.Contains(err.Error(), "rule a93d07e1-0002 was removed by another write") || len(fs.ft.Targeting.Rules) != 1 {
		t.Errorf("err = %v, rules = %v; want the retry to refuse", err, ids(fs))
	}
}

func TestWriteTargeting_ExplicitVersionIsNotRetried(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	_, err := h.SetTargetingEnabled("checkout", "new-checkout", "production", false, TargetingWriteOptions{ExpectedVersion: "3"})
	if !errors.Is(err, httpclient.ErrConflict) || len(fs.puts) != 1 {
		t.Errorf("err = %v, puts = %d; want one 409", err, len(fs.puts))
	}
	// A rerun fails the same way, so the error names both versions instead.
	if err == nil || !strings.Contains(err.Error(), "changed since version 3 (--expected-version): it is at version 4 now") ||
		strings.Contains(err.Error(), "re-run") {
		t.Errorf("err = %v", err)
	}
}

// create --position N on a retry goes in front of the rule that was at N on
// the first read, and fails when that rule is gone; count+1 still appends.
func TestCreateTargetingRule_RetryKeepsThePositionsRule(t *testing.T) {
	insertFirst := func(ft *sdkfm.FeatureTargetingDetails) {
		ft.Targeting.Rules = append([]sdkfm.TargetingRule{{ID: "c0ffee00-0003"}}, ft.Targeting.Rules...)
	}
	ids := func(fs *fakeStage) []string {
		var out []string
		for _, r := range fs.ft.Targeting.Rules {
			out = append(out, r.ID)
		}
		return out
	}
	create := func(fs *fakeStage, h *Handler, pos int) error {
		_, err := h.CreateTargetingRule("checkout", "new-checkout", "production", RuleSpec{Variant: str("baseline"), Position: pos}, TargetingWriteOptions{Now: testNow})
		return err
	}

	fs, h := newFakeStage(t, twoRules)
	fs.conflict, fs.concurrent = 1, insertFirst
	if err := create(fs, h, 2); err != nil {
		t.Fatal(err)
	}
	if got := ids(fs); len(got) != 4 || got[1] != "6f1c2b9e-0001" || !strings.HasPrefix(got[2], "new") || got[3] != "a93d07e1-0002" {
		t.Errorf("create --position 2 after a concurrent insert left %v; want the new rule in front of a93d07e1", got)
	}

	fs, h = newFakeStage(t, twoRules)
	fs.conflict, fs.concurrent = 1, insertFirst
	if err := create(fs, h, 3); err != nil {
		t.Fatal(err)
	}
	if got := ids(fs); len(got) != 4 || !strings.HasPrefix(got[3], "new") {
		t.Errorf("create --position 3 (append) after a concurrent insert left %v", got)
	}

	fs, h = newFakeStage(t, twoRules)
	fs.conflict = 1
	fs.concurrent = func(ft *sdkfm.FeatureTargetingDetails) { ft.Targeting.Rules = ft.Targeting.Rules[:1] }
	if err := create(fs, h, 2); err == nil || !strings.Contains(err.Error(), "rule a93d07e1-0002 was removed by another write") {
		t.Errorf("err = %v; want the retry to refuse", err)
	}
	if err := create(fs, h, 5); err == nil || !strings.Contains(err.Error(), "positions are 1 to") {
		t.Errorf("out of range: err = %v", err)
	}
}

// Conditions are rows: a key can appear in several, --add-condition always
// appends, and --remove-condition narrows by key, operator and values.
func TestUpdateTargetingRule_ConditionRows(t *testing.T) {
	conds := func(t *testing.T, fs *fakeStage) []string {
		t.Helper()
		var out []string
		list, _ := rulesOf(t, fs.puts[len(fs.puts)-1])[0]["conditions"].([]any)
		for _, c := range list {
			m := c.(map[string]any)
			out = append(out, fmt.Sprintf("%s %s %v", m["contextKey"], m["operator"], m["values"]))
		}
		return out
	}
	// Rule 1 of twoRules plus a second targetingKey row, as in the UI.
	withNot := strings.Replace(twoRules, `"values":["user-1","user-2"]}]`,
		`"values":["user-1","user-2"]},{"valueType":"STRING","contextKey":"targetingKey","operator":"IS_NOT","values":["user-3"]}]`, 1)
	update := func(t *testing.T, spec RuleSpec) (*fakeStage, error) {
		t.Helper()
		fs, h := newFakeStage(t, withNot)
		spec.Rule = "1"
		_, err := h.UpdateTargetingRule("checkout", "new-checkout", "production", spec, TargetingWriteOptions{Now: testNow})
		return fs, err
	}

	fs, err := update(t, RuleSpec{AddConditions: []string{"targetingKey!=user-4"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := conds(t, fs); len(got) != 3 || got[2] != "targetingKey IS_NOT [user-4]" {
		t.Errorf("after --add-condition: %q", got)
	}
	// Remove runs before add, so one write replaces a condition.
	fs, err = update(t, RuleSpec{RemoveConditions: []string{"targetingKey !="}, AddConditions: []string{"targetingKey != user-5"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := conds(t, fs); len(got) != 2 || got[1] != "targetingKey IS_NOT [user-5]" {
		t.Errorf("after replace: %q", got)
	}

	for _, tt := range []struct {
		name   string
		remove string
		want   int
	}{
		{"by key", "targetingKey", 0},
		{"by key and operator", "targetingKey !=", 1},
		{"exact, values in any order", "targetingKey = user-2,user-1", 1},
		{"exact, no spaces", "targetingKey!=user-3", 1},
	} {
		fs, err := update(t, RuleSpec{RemoveConditions: []string{tt.remove}})
		if err != nil {
			t.Fatalf("%s: %v", tt.name, err)
		}
		if got := conds(t, fs); len(got) != tt.want {
			t.Errorf("%s: conditions = %q", tt.name, got)
		}
	}

	for _, tt := range []struct {
		spec    RuleSpec
		wantErr string
	}{
		{RuleSpec{RemoveConditions: []string{"country"}}, "no condition on the rule matches"},
		{RuleSpec{RemoveConditions: []string{"targetingKey = user-1"}}, "no condition on the rule matches"},
		{RuleSpec{AddConditionValues: []string{"account.id = acct-9"}}, "--add-condition adds one"},
		{RuleSpec{AddConditions: []string{"targetingKey != user-9"}, AddConditionValues: []string{"targetingKey != user-4"}}, "has 2 'targetingKey !=' conditions"},
	} {
		if _, err := update(t, tt.spec); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
			t.Errorf("%+v: err = %v, want %q", tt.spec, err, tt.wantErr)
		}
	}

	if fs, err := update(t, RuleSpec{ClearConditions: true}); err != nil || len(conds(t, fs)) != 0 {
		t.Errorf("--clear-conditions: %v, %v", err, conds(t, fs))
	}
}

// An expected version above the current one has not been "changed since";
// the conflict's advice says what its message says.
func TestConflictError_HigherExpectedVersion(t *testing.T) {
	api := httpclient.NewAPIError(http.StatusConflict, "version mismatch", "")
	err := conflictError(api, "feature \"x\"", "99", 1)
	if !errors.Is(err, httpclient.ErrConflict) || !strings.Contains(err.Error(), "version 99 (--expected-version) doesn't match the current version 1") {
		t.Errorf("err = %v", err)
	}
	var advised interface{ Suggestions() []string }
	if !errors.As(err, &advised) || !strings.Contains(advised.Suggestions()[0], "--expected-version 1") {
		t.Errorf("err = %v, want advice naming --expected-version 1", err)
	}
}

// The service's 412 for a rollout on an environment without stepped
// rollouts reads as that, without the raw API text.
func TestRolloutsDisabledError(t *testing.T) {
	api := httpclient.NewAPIError(http.StatusPreconditionFailed, "Precondition Failed", "Stepped rollouts are not enabled")
	err := rolloutsDisabledError(api)
	if !errors.Is(err, api) || strings.Contains(err.Error(), "API error") || !strings.Contains(err.Error(), "rollouts are not enabled on this environment") {
		t.Errorf("err = %v", err)
	}
	other := httpclient.NewAPIError(http.StatusPreconditionFailed, "Precondition Failed", "")
	if rolloutsDisabledError(other) != other {
		t.Error("an unrelated 412 must pass through")
	}
}

func TestCreateTargetingRule_DefaultsAboveTheCatchAll(t *testing.T) {
	fs, h := newFakeStage(t, twoRules)
	res, err := h.CreateTargetingRule("checkout", "new-checkout", "production", RuleSpec{
		Variant: str("variation-a"), Conditions: []string{"targetingKey = user-3"},
	}, TargetingWriteOptions{Now: testNow})
	if err != nil {
		t.Fatal(err)
	}
	rules := rulesOf(t, fs.puts[0])
	if res.Position != 1 || len(rules) != 3 || rules[2]["id"] != "a93d07e1-0002" || len(res.Warnings) != 0 {
		t.Errorf("position %d, warnings %v, rules %v: want the new rule above the catch-all", res.Position, res.Warnings, rules)
	}
}

// A NUMBER value is kept as typed, but matches the live value the API
// returns as a double whatever its spelling: --remove-condition 'age = 18.0'
// names the condition 'age = 18'.
func TestConditionNumberValuesMatchAcrossSpellings(t *testing.T) {
	for _, tc := range []struct {
		typed string
		live  float64
	}{{"18", 18}, {"18.0", 18}, {"1e2", 100}, {"-0", 0}, {"0.50", 0.5}} {
		n, err := ParseNumber(tc.typed)
		if err != nil {
			t.Fatal(err)
		}
		a := TargetingCondition{ValueType: sdkfm.ConditionValueTypeNumber, Values: []any{tc.live}}
		b := TargetingCondition{ValueType: sdkfm.ConditionValueTypeNumber, Values: []any{n}}
		if !sameConditionValues(a, b) {
			t.Errorf("%s does not match the live %v", tc.typed, tc.live)
		}
	}
}
