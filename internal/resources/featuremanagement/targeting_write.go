package featuremanagement

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	sdkfm "github.com/Dynatrace/dtctl/sdk/api/featuremanagement"
	"github.com/Dynatrace/dtctl/sdk/httpclient"
)

// FeatureTargetingUpdate is the body of a targeting write.
type FeatureTargetingUpdate = sdkfm.FeatureTargetingUpdate

// TargetingWriteOptions are the write controls every targeting command
// shares.
type TargetingWriteOptions struct {
	// ExpectedVersion, when set, is sent as the optimistic-locking version
	// in place of the one just read, so the write fails with 409 unless the
	// stage is still at it. A write with ExpectedVersion set is never
	// retried.
	ExpectedVersion string
	// Now is the instant `now` and offsets resolve to. Zero means the time
	// the write starts; it is resolved once, so every step of one command
	// agrees.
	Now time.Time
}

// RuleSpec is what a rule write changes. A nil pointer, zero or empty list
// means the flag was not given.
type RuleSpec struct {
	// Rule selects the rule on update and delete: a 1-based position, or a
	// rule id (full or a unique prefix).
	Rule string
	// Position is where create puts the new rule, from 1; zero means last.
	Position int
	// MoveTo moves the rule on update to this 1-based position.
	MoveTo int

	// A rule's conditions are rows, as in the UI: a key can appear in
	// several (targetingKey = a,b and targetingKey != c).
	Conditions            []string // --condition (create): the rule's conditions
	AddConditions         []string // --add-condition: append a row
	RemoveConditions      []string // --remove-condition: '<key>', '<key> <op>' or '<key> <op> <values>'
	ClearConditions       bool     // --clear-conditions
	AddConditionValues    []string // --add-condition-values: '<key> <op> <values>'
	RemoveConditionValues []string // --remove-condition-values

	Variant      *string
	Rollout      []string
	ClearRollout bool
	BucketingKey *string
	Name         *string
}

// needsKeyTypes reports whether the spec names context keys, whose value
// types (and existence) come from the project's context attributes.
func (s RuleSpec) needsKeyTypes() bool {
	return len(s.Conditions)+len(s.AddConditions)+len(s.RemoveConditions)+len(s.AddConditionValues)+len(s.RemoveConditionValues) > 0 ||
		(s.BucketingKey != nil && *s.BucketingKey != "")
}

// TargetingWriteResult is the outcome of a targeting write.
type TargetingWriteResult struct {
	// Targeting is the stage's targeting after the write, or as read when
	// nothing changed.
	Targeting *FeatureTargeting
	// Changed is false when the stage already was what the command asked
	// for, so nothing was sent.
	Changed bool
	// Position is the 0-based index of the rule the command wrote or
	// deleted, or -1 for a whole-stage write (enable, disable, delete
	// --all).
	Position int
	// RuleID is the id of the rule the command wrote or deleted, when the
	// server returned one.
	RuleID string
	// Removed is the number of rules a delete removed.
	Removed int
	// Warnings are rules the write leaves shadowed by a rule that matches all
	// requests.
	Warnings []string
}

// CreateTargetingRule adds a rule to one stage's targeting. Existing rules
// go back unchanged, ids included; the new one goes without an id, which the
// service assigns.
//
// spec.Position places the rule (1-based; one past the last rule appends).
// Without it the rule goes in front of the first rule that matches all
// requests, so it is evaluated, or last when there is none. A retry after a 409 inserts the rule in front of the rule that
// was at that position on the first read, wherever it is now, and fails if
// that rule is gone; a position one past the last rule still appends.
func (h *Handler) CreateTargetingRule(projectKey, featureKeyOrName, stage string, spec RuleSpec, opts TargetingWriteOptions) (*TargetingWriteResult, error) {
	if spec.Variant == nil {
		return nil, fmt.Errorf("--variant is required")
	}
	anchor := &rulePin{flag: "--position", spec: strconv.Itoa(spec.Position)}
	byDefault := spec.Position == 0
	appendAtEnd := byDefault
	return h.writeTargeting(projectKey, featureKeyOrName, stage, opts, spec, func(env *ruleEnv, ft *FeatureTargeting) (int, string, error) {
		rule := TargetingRule{}
		if err := env.apply(&rule, spec); err != nil {
			return 0, "", err
		}
		rules := ft.Targeting.Rules
		at := len(rules)
		if byDefault {
			if i := slices.IndexFunc(rules, MatchesAll); i >= 0 {
				at = i
			}
		}
		switch {
		case anchor.pinned:
			// A retry: in front of the rule that was at the position.
			i, err := anchor.index(rules)
			if err != nil {
				return 0, "", err
			}
			at = i
		case !appendAtEnd:
			if err := checkInsertPosition("--position", spec.Position, len(rules)+1); err != nil {
				return 0, "", err
			}
			if spec.Position == len(rules)+1 {
				appendAtEnd = true
				break
			}
			at = spec.Position - 1
			anchor.id, anchor.pinned = rules[at].ID, true
		}
		out := append([]TargetingRule{}, rules[:at]...)
		out = append(out, rule)
		out = append(out, rules[at:]...)
		ft.Targeting.Rules = out
		return at, "", nil
	})
}

// UpdateTargetingRule changes one rule; what spec leaves unset is kept.
// spec.MoveTo moves it to that 1-based position.
func (h *Handler) UpdateTargetingRule(projectKey, featureKeyOrName, stage string, spec RuleSpec, opts TargetingWriteOptions) (*TargetingWriteResult, error) {
	if spec.Rule == "" {
		return nil, fmt.Errorf("the rule to change is required: a position from 1 or a rule id")
	}
	rule := &rulePin{spec: spec.Rule}
	move := &rulePin{flag: "--move-to", spec: strconv.Itoa(spec.MoveTo)}
	return h.writeTargeting(projectKey, featureKeyOrName, stage, opts, spec, func(env *ruleEnv, ft *FeatureTargeting) (int, string, error) {
		rules := ft.Targeting.Rules
		i, err := rule.index(rules)
		if err != nil {
			return 0, "", err
		}
		target := -1
		if spec.MoveTo != 0 {
			if !move.pinned {
				if err := checkInsertPosition("--move-to", spec.MoveTo, len(rules)); err != nil {
					return 0, "", err
				}
			}
			// The rule at --move-to on the first read is where the rule
			// goes, so a retry after a concurrent insert puts it in that
			// rule's place again.
			if target, err = move.index(rules); err != nil {
				return 0, "", err
			}
		}
		if err := env.apply(&rules[i], spec); err != nil {
			return 0, "", err
		}
		if target >= 0 && target != i {
			moved := rules[i]
			rest := append(append([]TargetingRule{}, rules[:i]...), rules[i+1:]...)
			out := append([]TargetingRule{}, rest[:target]...)
			out = append(out, moved)
			out = append(out, rest[target:]...)
			ft.Targeting.Rules = out
			return target, "", nil
		}
		return i, "", nil
	})
}

// DeleteTargetingRule removes one rule, named by a 1-based position or an
// id.
func (h *Handler) DeleteTargetingRule(projectKey, featureKeyOrName, stage, ruleRef string, opts TargetingWriteOptions) (*TargetingWriteResult, error) {
	if ruleRef == "" {
		return nil, fmt.Errorf("pass the rule to delete (a position from 1 or a rule id), or --all")
	}
	rule := &rulePin{spec: ruleRef}
	deletedAt := -1
	res, err := h.writeTargeting(projectKey, featureKeyOrName, stage, opts, RuleSpec{}, func(_ *ruleEnv, ft *FeatureTargeting) (int, string, error) {
		rules := ft.Targeting.Rules
		i, err := rule.index(rules)
		if err != nil {
			return 0, "", err
		}
		deletedAt = i
		id := rules[i].ID
		ft.Targeting.Rules = append(append([]TargetingRule{}, rules[:i]...), rules[i+1:]...)
		return -1, id, nil
	})
	if res != nil {
		res.Position = deletedAt
	}
	return res, err
}

// rulePin is a rule a <rule> argument (or create's --position) named on the
// first read. writeTargeting re-applies an edit after a 409 on a fresh read,
// where another writer may have inserted, moved or removed rules: the retry
// then finds the same rule by its id rather than the position, which may
// name a different rule by now, and fails if that rule is gone.
type rulePin struct {
	flag, spec string
	id         string
	pinned     bool
}

func (p *rulePin) index(rules []TargetingRule) (int, error) {
	if !p.pinned {
		i, err := ResolveRulePosition(rules, p.spec)
		if err != nil {
			return 0, err
		}
		p.id, p.pinned = rules[i].ID, true
		return i, nil
	}
	for i, r := range rules {
		if p.id != "" && r.ID == p.id {
			return i, nil
		}
	}
	what := "rule " + p.spec
	if p.flag != "" {
		what = p.flag + " " + p.spec
	}
	return 0, fmt.Errorf("%s: rule %s was removed by another write since it was read; re-run against the current rules", what, cmp.Or(p.id, "(no id)"))
}

// ClearTargetingRules removes every rule from a stage and leaves its on/off
// switch as read. The API has no delete for a stage's targeting: a stage
// always has one, possibly with no rules.
func (h *Handler) ClearTargetingRules(projectKey, featureKeyOrName, stage string, opts TargetingWriteOptions) (*TargetingWriteResult, error) {
	return h.writeTargeting(projectKey, featureKeyOrName, stage, opts, RuleSpec{}, func(_ *ruleEnv, ft *FeatureTargeting) (int, string, error) {
		ft.Targeting.Rules = []TargetingRule{}
		return -1, "", nil
	})
}

// SetTargetingEnabled turns targeting on or off in one stage and changes
// nothing else. A stage already in that state is left alone.
func (h *Handler) SetTargetingEnabled(projectKey, featureKeyOrName, stage string, enabled bool, opts TargetingWriteOptions) (*TargetingWriteResult, error) {
	return h.writeTargeting(projectKey, featureKeyOrName, stage, opts, RuleSpec{}, func(_ *ruleEnv, ft *FeatureTargeting) (int, string, error) {
		ft.Enabled = enabled
		return -1, "", nil
	})
}

// ruleEnv is what a rule edit needs from the project: the feature's
// variants and the context keys' value types, each read once per command and
// only when the spec needs it.
type ruleEnv struct {
	projectKey string
	variants   []Variant
	keyTypes   ContextKeyTypes
	now        time.Time
}

// writeTargeting is the read-modify-write every targeting command shares.
// edit changes a copy of the stage's targeting in place and returns the
// position of the rule it wrote (-1 for none) and the id of a rule it
// removed. writeTargeting reads the stage, applies edit to a copy, and sends the whole targeting
// back with the version it read. When the server answers 409 because the
// stage changed in between, it reads and applies edit once more, so an
// unattended rollback survives a concurrent write; a second 409 fails.
func (h *Handler) writeTargeting(projectKey, featureKeyOrName, stage string, opts TargetingWriteOptions, spec RuleSpec, edit func(*ruleEnv, *FeatureTargeting) (int, string, error)) (*TargetingWriteResult, error) {
	env := &ruleEnv{projectKey: projectKey, now: opts.Now}
	if env.now.IsZero() {
		env.now = time.Now()
	}
	env.now = env.now.UTC()

	current, err := h.GetFeatureTargeting(projectKey, featureKeyOrName, stage)
	if err != nil {
		return nil, err
	}
	featureKey := current.FeatureKey
	if featureKey == "" {
		featureKey = featureKeyOrName
	}
	if spec.Variant != nil {
		f, err := h.GetFeature(projectKey, featureKey)
		if err != nil {
			return nil, err
		}
		env.variants = f.Variants
	}
	if spec.needsKeyTypes() {
		attrs, err := h.ListContextAttributes(projectKey)
		if err != nil {
			return nil, fmt.Errorf("read the project's context attributes for the condition value types: %w", err)
		}
		env.keyTypes = NewContextKeyTypes(attrs)
	}

	for attempt := 0; ; attempt++ {
		next, err := copyTargeting(current)
		if err != nil {
			return nil, err
		}
		position, removedID, err := edit(env, next)
		if err != nil {
			return nil, err
		}
		result := &TargetingWriteResult{Targeting: current, Position: position, RuleID: removedID,
			Removed: len(current.Targeting.Rules) - len(next.Targeting.Rules)}
		if result.Removed < 0 {
			result.Removed = 0
		}
		if sameTargeting(current, next, env.now) {
			if position >= 0 && position < len(current.Targeting.Rules) {
				result.RuleID = current.Targeting.Rules[position].ID
			}
			result.Warnings = ShadowedRules(current.Targeting.Rules)
			return result, nil
		}

		version := opts.ExpectedVersion
		if version == "" {
			version = strconv.Itoa(current.Version)
		}
		updated, err := h.sdk.UpdateFeatureTargeting(context.Background(), projectKey, featureKey, current.ReleaseStageKey,
			FeatureTargetingUpdate{Enabled: next.Enabled, Targeting: next.Targeting}, version)
		if err != nil {
			if errors.Is(err, httpclient.ErrConflict) {
				if opts.ExpectedVersion == "" && attempt == 0 {
					if current, err = h.GetFeatureTargeting(projectKey, featureKey, current.ReleaseStageKey); err != nil {
						return nil, err
					}
					continue
				}
				return nil, conflictError(err, fmt.Sprintf("the targeting of feature %q in stage %q", featureKey, current.ReleaseStageKey), opts.ExpectedVersion, current.Version)
			}
			return nil, rolloutsDisabledError(err)
		}
		if updated == nil || updated.ReleaseStageKey == "" {
			// The server returned no body: what was sent is the new state.
			next.Version = current.Version + 1
			updated = next
		}
		result.Targeting = updated
		result.Changed = true
		if position >= 0 && position < len(updated.Targeting.Rules) {
			result.RuleID = updated.Targeting.Rules[position].ID
		}
		result.Warnings = ShadowedRules(updated.Targeting.Rules)
		return result, nil
	}
}

// apply changes one rule as spec says, in a fixed order: conditions cleared
// and removed, then added, then values changed in a row, then variant,
// rollout, bucketing key and name. Removes run before adds, so one write
// replaces a condition.
func (env *ruleEnv) apply(rule *TargetingRule, spec RuleSpec) error {
	if spec.ClearConditions {
		rule.Conditions = nil
	}
	for _, s := range spec.RemoveConditions {
		if err := env.removeConditions(rule, s); err != nil {
			return err
		}
	}
	for _, s := range append(append([]string{}, spec.Conditions...), spec.AddConditions...) {
		c, err := env.condition(s)
		if err != nil {
			return err
		}
		rule.Conditions = append(rule.Conditions, c)
	}
	for _, s := range spec.AddConditionValues {
		if err := env.changeValues(rule, s, true); err != nil {
			return err
		}
	}
	for _, s := range spec.RemoveConditionValues {
		if err := env.changeValues(rule, s, false); err != nil {
			return err
		}
	}
	if spec.Variant != nil {
		serve, err := ParseServe(*spec.Variant, env.variants)
		if err != nil {
			return err
		}
		rule.Serve = serve
	}
	if spec.ClearRollout {
		rule.Rollout = nil
	}
	if len(spec.Rollout) > 0 {
		r, err := ParseRollout(spec.Rollout, env.now)
		if err != nil {
			return err
		}
		if rule.Rollout != nil {
			// Keep members of the rollout this dtctl doesn't know.
			kept := *rule.Rollout
			kept.Steps = r.Steps
			r = &kept
		}
		rule.Rollout = r
	}
	if spec.BucketingKey != nil {
		if k := *spec.BucketingKey; k != "" {
			if _, err := env.keyTypes.typeOf(env.projectKey, k); err != nil {
				return fmt.Errorf("--bucketing-key: %w", err)
			}
		}
		rule.BucketingKey = *spec.BucketingKey
	}
	if spec.Name != nil {
		rule.Name = *spec.Name
	}
	return nil
}

func (env *ruleEnv) condition(s string) (TargetingCondition, error) {
	e, err := ParseConditionExpr(s)
	if err != nil {
		return TargetingCondition{}, err
	}
	return env.keyTypes.TypedCondition(env.projectKey, e, env.now)
}

// changeValues adds or removes values in the rule's one condition with that
// context key and operator; removing the last value removes the condition.
// Values already there (or not there) are skipped. No such condition, or
// two of them, is an error: --add-condition adds a row, and a rule with two
// alike rows has to be told which one.
func (env *ruleEnv) changeValues(rule *TargetingRule, s string, add bool) error {
	flag := "--remove-condition-values"
	if add {
		flag = "--add-condition-values"
	}
	e, err := ParseConditionExpr(s)
	if err != nil {
		return fmt.Errorf("%s: %w", flag, err)
	}
	if !IsListOperator(e.Operator) {
		return fmt.Errorf("%s %q: %s does not take a list of values; use --remove-condition and --add-condition to replace the condition", flag, s, e.Operator)
	}
	c, err := env.keyTypes.TypedCondition(env.projectKey, e, env.now)
	if err != nil {
		return err
	}
	var found []int
	for i, existing := range rule.Conditions {
		if existing.ContextKey == c.ContextKey && existing.Operator == c.Operator {
			found = append(found, i)
		}
	}
	switch len(found) {
	case 0:
		return fmt.Errorf("%s %q: the rule has no '%s %s' condition; --add-condition adds one", flag, s, e.ContextKey, e.Operator)
	case 1:
	default:
		return fmt.Errorf("%s %q: the rule has %d '%s %s' conditions; use --remove-condition and --add-condition to change one", flag, s, len(found), e.ContextKey, e.Operator)
	}
	idx := found[0]
	existing := &rule.Conditions[idx]
	have := map[string]bool{}
	for _, v := range existing.Values {
		have[conditionValueKey(existing.ValueType, v)] = true
	}
	if add {
		for _, v := range c.Values {
			if k := conditionValueKey(c.ValueType, v); !have[k] {
				existing.Values = append(existing.Values, v)
				have[k] = true
			}
		}
		return nil
	}
	drop := map[string]bool{}
	for _, v := range c.Values {
		drop[conditionValueKey(c.ValueType, v)] = true
	}
	kept := existing.Values[:0:0]
	for _, v := range existing.Values {
		if !drop[conditionValueKey(existing.ValueType, v)] {
			kept = append(kept, v)
		}
	}
	if len(kept) == 0 {
		rule.Conditions = append(rule.Conditions[:idx:idx], rule.Conditions[idx+1:]...)
		return nil
	}
	existing.Values = kept
	return nil
}

// removeConditions removes the rows a --remove-condition selector names:
// every condition on a key ('country'), those with a key and operator
// ('targetingKey !='), or the one with exactly these values, in any order
// ('targetingKey != user-3'). A selector that matches nothing is an error,
// since it is most likely a typo.
func (env *ruleEnv) removeConditions(rule *TargetingRule, s string) error {
	e, err := ParseConditionSelector(s)
	if err != nil {
		return fmt.Errorf("--remove-condition: %w", err)
	}
	var want *TargetingCondition
	if len(e.Values) > 0 {
		c, err := env.keyTypes.TypedCondition(env.projectKey, e, env.now)
		if err != nil {
			return fmt.Errorf("--remove-condition: %w", err)
		}
		want = &c
	}
	kept := rule.Conditions[:0:0]
	for _, c := range rule.Conditions {
		match := c.ContextKey == e.ContextKey && (e.Operator == "" || c.Operator == conditionOperators[e.Operator])
		if match && want != nil {
			match = sameConditionValues(c, *want)
		}
		if !match {
			kept = append(kept, c)
		}
	}
	if len(kept) == len(rule.Conditions) {
		return fmt.Errorf("--remove-condition %q: no condition on the rule matches", s)
	}
	rule.Conditions = kept
	return nil
}

// sameConditionValues reports whether two conditions hold the same values,
// in any order.
func sameConditionValues(a, b TargetingCondition) bool {
	if len(a.Values) != len(b.Values) {
		return false
	}
	have := map[string]int{}
	for _, v := range a.Values {
		have[conditionValueKey(a.ValueType, v)]++
	}
	for _, v := range b.Values {
		k := conditionValueKey(b.ValueType, v)
		if have[k] == 0 {
			return false
		}
		have[k]--
	}
	return true
}

// copyTargeting deep-copies a stage's targeting through its JSON encoding,
// which keeps the members dtctl does not declare.
func copyTargeting(ft *FeatureTargeting) (*FeatureTargeting, error) {
	data, err := json.Marshal(ft)
	if err != nil {
		return nil, err
	}
	var out FeatureTargeting
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, err
	}
	if out.Targeting.Rules == nil {
		out.Targeting.Rules = []TargetingRule{}
	}
	return &out, nil
}

// sameTargeting reports whether a write would leave the stage as it is. Two
// rollouts that each hold one percentage from before now on are the same,
// whatever instant each was written at, so `--rollout now=0` on a rule
// already at 0% changes nothing.
func sameTargeting(a, b *FeatureTargeting, now time.Time) bool {
	if a.Enabled != b.Enabled || len(a.Targeting.Rules) != len(b.Targeting.Rules) {
		return false
	}
	for i := range a.Targeting.Rules {
		ra, rb := a.Targeting.Rules[i], b.Targeting.Rules[i]
		if settledRollout(ra.Rollout, now) && settledRollout(rb.Rollout, now) &&
			ra.Rollout.Steps[0].Percentage == rb.Rollout.Steps[0].Percentage {
			ra.Rollout, rb.Rollout = nil, nil
		}
		ja, errA := json.Marshal(ra)
		jb, errB := json.Marshal(rb)
		if errA != nil || errB != nil || string(ja) != string(jb) {
			return false
		}
	}
	return true
}

// settledRollout is a rollout of one step that took effect at or before now.
func settledRollout(r *Rollout, now time.Time) bool {
	return r != nil && len(r.Steps) == 1 && !r.Steps[0].EffectiveTime.After(now)
}
