package featuremanagement

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/Dynatrace/dtctl/internal/diff"
	"github.com/Dynatrace/dtctl/internal/util/format"
	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// ApplyOptions control a typed FM apply.
type ApplyOptions struct {
	// DryRun checks the file and computes the change, and sends nothing.
	DryRun bool
	// Force applies a targeting file that drops or changes an existing
	// rule's id, which re-buckets the rule's users.
	Force bool
}

// Apply actions.
const (
	ApplyCreated   = "created"
	ApplyUpdated   = "updated"
	ApplyUnchanged = "unchanged"
)

// ApplyResult is the outcome of a typed FM apply, or under DryRun what it
// would be.
type ApplyResult struct {
	// Action is ApplyCreated, ApplyUpdated or ApplyUnchanged.
	Action string
	// Key names what was applied: the feature, or the feature and stage.
	Key string
	// Diff is the change in unified form, from what is live to what the
	// file asks for; empty for a create or no change.
	Diff string
	// Feature or Targeting is the resource after the write, or as it would
	// be sent under DryRun.
	Feature   *Feature
	Targeting *FeatureTargeting
	// Warnings are follow-ups, such as rules shadowed by a catch-all rule.
	Warnings []string
}

// readApplyFile parses an apply file into one JSON object, after checking
// its optional kind, which it strips. A file holding several objects (a
// multi-document YAML or a JSON array) is refused with hint.
func readApplyFile(data []byte, kind, hint string) (map[string]any, []byte, error) {
	if n, err := yamlDocuments(data); err != nil {
		return nil, nil, err
	} else if n > 1 {
		return nil, nil, fmt.Errorf("the file holds %d YAML documents, but apply takes one %s; %s", n, kind, hint)
	}
	jsonData, err := format.YAMLToJSON(data)
	if err != nil {
		return nil, nil, err
	}
	if trimmed := strings.TrimSpace(string(jsonData)); strings.HasPrefix(trimmed, "[") {
		return nil, nil, fmt.Errorf("the file holds a list, but apply takes one %s; %s", kind, hint)
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonData, &doc); err != nil || doc == nil {
		return nil, nil, fmt.Errorf("the file must hold one %s object", kind)
	}
	if err := checkKind(doc, kind); err != nil {
		return nil, nil, err
	}
	clean, err := json.Marshal(doc)
	return doc, clean, err
}

// checkKind accepts a document without a kind (the command already names
// the resource) or with the expected one, and strips it before sending. A
// wrong or unknown kind is refused.
func checkKind(doc map[string]any, kind string) error {
	k, ok := doc["kind"]
	if !ok {
		return nil
	}
	if k != kind {
		return fmt.Errorf("the file's kind is %v, but this command applies a %s", k, kind)
	}
	delete(doc, "kind")
	return nil
}

// yamlDocuments counts the non-empty YAML documents in data. JSON is YAML,
// so a JSON file counts as one.
func yamlDocuments(data []byte) (int, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	n := 0
	for {
		var v any
		err := dec.Decode(&v)
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return 0, fmt.Errorf("invalid YAML: %w", err)
		}
		if v != nil {
			n++
		}
	}
}

// fileVersion is the optimistic-locking version a file carries, or
// fallback when it has none.
func fileVersion(doc map[string]any, fallback int) (string, error) {
	v, ok := doc["version"]
	if !ok || v == nil {
		return strconv.Itoa(fallback), nil
	}
	switch n := v.(type) {
	case float64:
		if n != math.Trunc(n) || n < 0 {
			return "", fmt.Errorf("the file's version %v is not a version", v)
		}
		return strconv.FormatInt(int64(n), 10), nil
	case string:
		if _, err := strconv.Atoi(n); err != nil {
			return "", fmt.Errorf("the file's version %q is not a version", n)
		}
		return n, nil
	}
	return "", fmt.Errorf("the file's version %v is not a version", v)
}

// StaleFileError is a typed apply whose file was exported at an older
// version than the live object's: applying it would undo the changes made
// since. It unwraps to a 409, so the agent envelope reports a conflict, as
// the API would on the write.
type StaleFileError struct {
	msg    string
	err    error
	export string
}

func (e *StaleFileError) Error() string { return e.msg }

// Suggestions is the advice the agent envelope carries: the message's, in
// place of the generic advice for a 409.
func (e *StaleFileError) Suggestions() []string {
	return []string{fmt.Sprintf("re-export with '%s', make your edits again, and apply that", e.export)}
}

func (e *StaleFileError) Unwrap() error { return e.err }

// staleFile explains why a file cannot be applied over what: it carries
// version fileVer, and what is at live (0 when unknown, after a 409 on the
// write). err is the API's 409, or nil when the versions were compared
// before writing; any other error is returned as it is.
func staleFile(err error, what, fileVer string, live int, export string) error {
	if err != nil && !errors.Is(err, httpclient.ErrConflict) {
		return err
	}
	now := ""
	if live > 0 {
		now = fmt.Sprintf(" (it is at version %d now)", live)
	}
	msg := fmt.Sprintf("the file is stale: %s changed since the file's version %s%s, so applying it would undo those changes. Re-export it with '%s', make your edits again, and apply that",
		what, fileVer, now, export)
	// A file version above the live one has not been "changed since".
	if n, perr := strconv.Atoi(fileVer); live > 0 && (perr != nil || n > live) {
		msg = fmt.Sprintf("the file's version %s doesn't match the current version %d of %s. Re-export it with '%s', make your edits again, and apply that",
			fileVer, live, what, export)
	}
	if err == nil {
		err = httpclient.NewAPIError(http.StatusConflict, msg, "")
	}
	return &StaleFileError{msg: msg, err: err, export: export}
}

// unifiedDiff renders the change from live to file, both request bodies.
func unifiedDiff(live, file any, what string) (string, error) {
	var l, f any
	for _, p := range []struct {
		in  any
		out *any
	}{{live, &l}, {file, &f}} {
		b, err := json.Marshal(p.in)
		if err != nil {
			return "", err
		}
		if err := json.Unmarshal(b, p.out); err != nil {
			return "", err
		}
	}
	res, err := diff.NewDiffer(diff.DiffOptions{Format: diff.DiffFormatUnified, ContextLines: 3}).Compare(l, f, "live "+what, "file "+what)
	if err != nil || !res.HasChanges {
		return "", err
	}
	return res.Patch, nil
}

// checkNumberRange refuses a NUMBER value from a file whose magnitude is
// above MaxSafeNumber; see ParseNumber.
func checkNumberRange(v any) error {
	var f float64
	switch n := v.(type) {
	case float64:
		f = n
	case json.Number:
		var err error
		if f, err = n.Float64(); err != nil {
			return fmt.Errorf("%s is not a number", n)
		}
	default:
		return nil // not a number: the type check is the server's
	}
	if math.Abs(f) > MaxSafeNumber {
		return fmt.Errorf("%s is outside the range a feature flag number can hold exactly (±%d)", strconv.FormatFloat(f, 'g', -1, 64), int64(MaxSafeNumber))
	}
	return nil
}

// checkFlagValues holds every flag to a value for every variant, and
// variant and flag keys to be unique.
func checkFlagValues(variants []Variant, flags []FeatureFlag) error {
	seen := map[string]bool{}
	for _, v := range variants {
		if v.Key == "" || seen[v.Key] {
			return fmt.Errorf("variant keys must be unique and non-empty")
		}
		seen[v.Key] = true
	}
	flagSeen := map[string]bool{}
	for _, f := range flags {
		if f.Key == "" || flagSeen[f.Key] {
			return fmt.Errorf("flag keys must be unique and non-empty")
		}
		flagSeen[f.Key] = true
		var missing []string
		for _, v := range variants {
			if _, ok := f.Variants[v.Key]; !ok {
				missing = append(missing, v.Key)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("flag %s has no value for variant(s) %s; every flag needs a value for every variant", f.Key, strings.Join(missing, ", "))
		}
		for k, v := range f.Variants {
			if !seen[k] {
				return fmt.Errorf("flag %s has a value for %q, which is not a variant of the feature", f.Key, k)
			}
			if f.Type == sdkfm.FlagTypeNumber {
				if err := checkNumberRange(v); err != nil {
					return fmt.Errorf("flag %s, variant %s: %w", f.Key, k, err)
				}
			}
		}
	}
	return nil
}

// ApplyFeature creates or replaces a feature from a file: the API's read
// model, as get fm feature -o yaml exports it. An existing feature is
// replaced with the version the file carries (the live one when it has
// none), so a feature changed since the export fails with a conflict. A
// member the file leaves out keeps its live value.
func (h *Handler) ApplyFeature(projectKey string, data []byte, opts ApplyOptions) (*ApplyResult, error) {
	doc, clean, err := readApplyFile(data, KindFeature, "export one feature with 'dtctl get fm feature <key> -o yaml'")
	if err != nil {
		return nil, err
	}
	if p, ok := doc["projectKey"]; ok && p != projectKey {
		return nil, fmt.Errorf("the file's projectKey is %v, but the command targets %s; delete projectKey from the file to use it here", p, projectKey)
	}
	key, _ := doc["key"].(string)
	if key == "" {
		return nil, fmt.Errorf("the file has no key")
	}
	var desired sdkfm.FeatureDetails
	if err := json.Unmarshal(clean, &desired); err != nil {
		return nil, err
	}
	if err := checkFlagValues(desired.Variants, desired.Flags); err != nil {
		return nil, err
	}

	current, err := h.sdk.GetFeature(context.Background(), projectKey, key)
	if errors.Is(err, httpclient.ErrNotFound) {
		var body FeatureCreate
		if err := FeatureFile(projectKey).Decode(data, &body); err != nil {
			return nil, err
		}
		if opts.DryRun {
			f := fromSDKFeature(&desired)
			return &ApplyResult{Action: ApplyCreated, Key: key, Feature: &f}, nil
		}
		res, err := h.CreateFeature(projectKey, body)
		if err != nil {
			return nil, err
		}
		return &ApplyResult{Action: ApplyCreated, Key: key, Feature: res.Feature}, nil
	}
	if err != nil {
		return nil, err
	}

	version, err := fileVersion(doc, current.Version)
	if err != nil {
		return nil, err
	}
	// The update replaces the whole feature, and get -o yaml shows only the
	// members this dtctl models, so a member the file leaves out keeps its
	// live value rather than being cleared.
	if desired, err = withLiveMembers(current, doc); err != nil {
		return nil, err
	}
	// get -o yaml lists variants in display order and the API may return
	// them in another: compare both in display order, so applying an
	// unchanged export is no change rather than a write that reorders.
	sortVariants(current.Variants)
	sortVariants(desired.Variants)
	live, body := sdkfm.NewFeatureUpdate(current), sdkfm.NewFeatureUpdate(&desired)
	d, err := unifiedDiff(live, body, "feature "+key)
	if err != nil {
		return nil, err
	}
	if sameJSON(live, body) {
		f := fromSDKFeature(current)
		return &ApplyResult{Action: ApplyUnchanged, Key: key, Feature: &f}, nil
	}
	export := fmt.Sprintf("dtctl get fm feature %s -o yaml", key)
	// A file from an older version would revert what changed since: the
	// write would fail with a 409, and a dry run must not show that revert
	// as the change.
	if version != strconv.Itoa(current.Version) {
		return nil, staleFile(nil, fmt.Sprintf("feature %q", key), version, current.Version, export)
	}
	if opts.DryRun {
		f := fromSDKFeature(&desired)
		return &ApplyResult{Action: ApplyUpdated, Key: key, Diff: d, Feature: &f}, nil
	}
	updated, err := h.sdk.UpdateFeature(context.Background(), projectKey, key, body, version)
	if err != nil {
		return nil, staleFile(err, fmt.Sprintf("feature %q", key), version, 0, export)
	}
	f := fromSDKFeature(updated)
	return &ApplyResult{Action: ApplyUpdated, Key: key, Diff: d, Feature: &f}, nil
}

// withLiveMembers returns the file's feature with every top-level member it
// leaves out taken from the live one.
func withLiveMembers(current *sdkfm.FeatureDetails, doc map[string]any) (sdkfm.FeatureDetails, error) {
	var merged sdkfm.FeatureDetails
	liveJSON, err := json.Marshal(current)
	if err != nil {
		return merged, err
	}
	var live map[string]any
	if err := json.Unmarshal(liveJSON, &live); err != nil {
		return merged, err
	}
	for k, v := range doc {
		live[k] = v
	}
	b, err := json.Marshal(live)
	if err != nil {
		return merged, err
	}
	err = json.Unmarshal(b, &merged)
	return merged, err
}

// ApplyFeatureTargeting replaces one stage's targeting of a feature from a
// file: the API's read model, as get fm feature-targeting <f> -s <stage>
// -o yaml exports it. The file holds exactly one stage; an export of every
// stage is refused. Its projectKey, featureKey and releaseStageKey, where
// present, must be the ones the command targets. It sends the version the file carries (the live one when
// it has none), and refuses a file that drops or changes an existing rule's
// id unless opts.Force.
func (h *Handler) ApplyFeatureTargeting(projectKey, featureKeyOrName, stage string, data []byte, opts ApplyOptions) (*ApplyResult, error) {
	doc, _, err := readApplyFile(data, KindFeatureTargeting,
		fmt.Sprintf("export one stage with 'dtctl get fm feature-targeting %s -s %s -o yaml'", featureKeyOrName, stage))
	if err != nil {
		return nil, err
	}
	current, err := h.GetFeatureTargeting(projectKey, featureKeyOrName, stage)
	if err != nil {
		return nil, err
	}
	for member, want := range map[string]string{"projectKey": projectKey, "featureKey": current.FeatureKey, "releaseStageKey": current.ReleaseStageKey} {
		if got, ok := doc[member]; ok && got != want {
			return nil, fmt.Errorf("the file's %s is %v, but the command targets %s; delete %s from the file to use it here", member, got, want, member)
		}
	}
	if _, ok := doc["targeting"]; !ok {
		return nil, fmt.Errorf("the file has no targeting")
	}
	clean, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var desired sdkfm.FeatureTargetingDetails
	if err := json.Unmarshal(clean, &desired); err != nil {
		return nil, err
	}
	enabled := current.Enabled
	if e, ok := doc["enabled"].(bool); ok {
		enabled = e
	}
	body := FeatureTargetingUpdate{Enabled: enabled, Targeting: desired.Targeting}
	live := FeatureTargetingUpdate{Enabled: current.Enabled, Targeting: current.Targeting}
	what := fmt.Sprintf("feature %s in stage %s", current.FeatureKey, current.ReleaseStageKey)

	if err := h.checkTargeting(projectKey, current.FeatureKey, body.Targeting); err != nil {
		return nil, err
	}
	if err := checkRuleIDs(current.Targeting.Rules, body.Targeting.Rules, opts.Force); err != nil {
		return nil, err
	}
	version, err := fileVersion(doc, current.Version)
	if err != nil {
		return nil, err
	}
	d, err := unifiedDiff(live, body, "targeting")
	if err != nil {
		return nil, err
	}
	key := current.FeatureKey + "/" + current.ReleaseStageKey
	if sameJSON(live, body) {
		return &ApplyResult{Action: ApplyUnchanged, Key: key, Targeting: current, Warnings: ShadowedRules(current.Targeting.Rules)}, nil
	}
	export := fmt.Sprintf("dtctl get fm feature-targeting %s -s %s -o yaml", current.FeatureKey, current.ReleaseStageKey)
	if version != strconv.Itoa(current.Version) {
		return nil, staleFile(nil, "the targeting of "+what, version, current.Version, export)
	}
	if opts.DryRun {
		next := *current
		next.Enabled, next.Targeting = body.Enabled, body.Targeting
		return &ApplyResult{Action: ApplyUpdated, Key: key, Diff: d, Targeting: &next, Warnings: ShadowedRules(next.Targeting.Rules)}, nil
	}
	updated, err := h.sdk.UpdateFeatureTargeting(context.Background(), projectKey, current.FeatureKey, current.ReleaseStageKey, body, version)
	if err != nil {
		return nil, rolloutsDisabledError(staleFile(err, "the targeting of "+what, version, 0, export))
	}
	if updated == nil || updated.ReleaseStageKey == "" {
		if updated, err = h.GetFeatureTargeting(projectKey, current.FeatureKey, current.ReleaseStageKey); err != nil {
			return nil, err
		}
	}
	return &ApplyResult{Action: ApplyUpdated, Key: key, Diff: d, Targeting: updated, Warnings: ShadowedRules(updated.Targeting.Rules)}, nil
}

// checkTargeting runs the targeting write commands' checks on a whole
// targeting: each rule serves one existing variant (the service takes no
// splits), conditions name context
// attributes with their value type and an operator it supports, bucketing
// keys are context attributes, and rollout steps are percentages in time
// order.
func (h *Handler) checkTargeting(projectKey, featureKey string, t Targeting) error {
	f, err := h.GetFeature(projectKey, featureKey)
	if err != nil {
		return err
	}
	attrs, err := h.ListContextAttributes(projectKey)
	if err != nil {
		return fmt.Errorf("read the project's context attributes for the condition value types: %w", err)
	}
	types := NewContextKeyTypes(attrs)
	for i, r := range t.Rules {
		rule := fmt.Sprintf("rule %d", i+1)
		if r.ID != "" {
			rule += " (" + ShortRuleID(r.ID) + ")"
		}
		if len(r.Serve) == 0 {
			return fmt.Errorf("%s serves no variant", rule)
		}
		if err := CheckServe(r.Serve); err != nil {
			return fmt.Errorf("%s serves %s: %w; serve one variant at 100%%", rule, FormatServe(r.Serve), err)
		}
		if s := r.Serve[0]; variantIndex(f.Variants, s.VariantKey) < 0 {
			return fmt.Errorf("%s serves %q, which is not a variant of feature %s (variants: %s)", rule, s.VariantKey, f.Key, variantKeys(f.Variants))
		}
		for _, c := range r.Conditions {
			vt, err := types.typeOf(projectKey, c.ContextKey)
			if err != nil {
				return fmt.Errorf("%s: %w", rule, err)
			}
			if c.ValueType != vt {
				return fmt.Errorf("%s: context key %s is a %s attribute, but the condition's valueType is %s", rule, c.ContextKey, vt, c.ValueType)
			}
			if syntax, known := operatorSyntax[c.Operator]; known && !operatorSupported(vt, syntax) {
				return fmt.Errorf("%s: operator %s does not apply to %s context key %s", rule, c.Operator, vt, c.ContextKey)
			}
			if vt == sdkfm.ConditionValueTypeNumber {
				for _, v := range c.Values {
					if err := checkNumberRange(v); err != nil {
						return fmt.Errorf("%s: condition on %s: %w", rule, c.ContextKey, err)
					}
				}
			}
		}
		if r.BucketingKey != "" {
			if _, err := types.typeOf(projectKey, r.BucketingKey); err != nil {
				return fmt.Errorf("%s: bucketing key: %w", rule, err)
			}
		}
		if r.Rollout != nil {
			for j, s := range r.Rollout.Steps {
				if s.Percentage < 0 || s.Percentage > 100 {
					return fmt.Errorf("%s: rollout step %d is %s%%; a step is a percentage from 0 to 100", rule, j+1, formatPercent(s.Percentage))
				}
				if j > 0 && s.EffectiveTime.Before(r.Rollout.Steps[j-1].EffectiveTime) {
					return fmt.Errorf("%s: rollout step %d takes effect before the step ahead of it; list steps in time order", rule, j+1)
				}
			}
		}
	}
	return nil
}

// checkRuleIDs refuses, unless force, a file that drops an existing rule's
// id (the rule is removed, or kept without its id and so re-created, which
// re-buckets its users) or names an id the stage does not have.
func checkRuleIDs(live, file []TargetingRule, force bool) error {
	var liveIDs, fileIDs []string
	for _, r := range live {
		if r.ID != "" {
			liveIDs = append(liveIDs, r.ID)
		}
	}
	for _, r := range file {
		if r.ID != "" {
			if !slices.Contains(liveIDs, r.ID) {
				return fmt.Errorf("the file names rule id %s, which the stage does not have; rule ids are assigned by the service, so drop the id to add the rule as a new one", r.ID)
			}
			fileIDs = append(fileIDs, r.ID)
		}
	}
	var dropped []string
	for _, id := range liveIDs {
		if !slices.Contains(fileIDs, id) {
			dropped = append(dropped, ShortRuleID(id))
		}
	}
	if len(dropped) > 0 && !force {
		return fmt.Errorf("the file drops rule(s) %s: a removed rule, or one kept without its id, re-buckets its users; pass --force to apply it anyway", strings.Join(dropped, ", "))
	}
	return nil
}
